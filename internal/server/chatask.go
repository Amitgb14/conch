package server

import (
	"context"
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/Amitgb14/conch/internal/adapter"
	"github.com/Amitgb14/conch/internal/chat"
	"github.com/Amitgb14/conch/internal/proto"
	"github.com/Amitgb14/conch/internal/sessions"
)

// askContextMax is how much of the conversation before the question the
// other agent is given, newest kept: enough to know what was going on,
// short of filling its context with it.
const askContextMax = 48 << 10

// chatAsk puts the question of turn p.Turn of a chat to agent p.To too
// (Ask Another Agent): a Chat session of its own on a new branch, its
// files as they were before that turn, given what was said before it and
// then the question; its chat starting with the turns before. The two
// panes name each other (chatRace), so a client shows them side by side
// and keeps one.
func (s *Server) chatAsk(p proto.ChatAskParams) (proto.PaneInfo, *proto.Error) {
	e, perr := s.get(p.ID)
	if perr != nil {
		return proto.PaneInfo{}, perr
	}
	r, perr := s.chatRoomFor(p.ID)
	if perr != nil {
		return proto.PaneInfo{}, perr
	}
	ad, ok := s.registry().Get(p.To)
	if !ok {
		return proto.PaneInfo{}, proto.Errorf(proto.ErrBadRequest, "conch can't launch %q", p.To)
	}
	if b, why := adapter.ChatBackend(ad); b == "" {
		return proto.PaneInfo{}, proto.Errorf(proto.ErrBadRequest, "%s", why)
	}
	r.mu.Lock()
	st, key, cwd := r.state, r.key, r.cwd
	var items []proto.ChatItem
	if r.j != nil {
		items, _ = r.j.Since("", 0)
	}
	r.mu.Unlock()
	question := ""
	for _, it := range items {
		if it.Kind == proto.ChatKindUser && it.Turn == p.Turn && it.Meta["steer"] == "" && it.Meta["rewound"] == "" {
			question = it.Text
			break
		}
	}
	if strings.TrimSpace(question) == "" {
		return proto.PaneInfo{}, proto.Errorf(proto.ErrNotFound, "turn %d asked nothing to put to another agent", p.Turn)
	}
	proj := e.project
	if proj == nil || cwd == "" {
		return proto.PaneInfo{}, proto.Errorf(proto.ErrBadRequest, "another agent works on a branch of its own, and %s is in no project", p.ID)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	// The files as they were before the turn.
	files := chat.Resolve(ctx, cwd, chat.CheckpointRef(key, p.Turn))
	if files == "" {
		return proto.PaneInfo{}, proto.Errorf(proto.ErrNotFound, "there is no checkpoint of the files before turn %d", p.Turn)
	}
	head := chat.Resolve(ctx, cwd, "HEAD")
	branch := chat.Branch(ctx, cwd)
	if branch == "" {
		branch = "chat"
	}
	name := ""
	for i := 1; i < 100; i++ {
		n := branch + "-" + p.To
		if i > 1 {
			n = fmt.Sprintf("%s-%d", n, i)
		}
		if _, taken := proj.branchWorktree(n); !taken && chat.Resolve(ctx, cwd, "refs/heads/"+n) == "" {
			name = n
			break
		}
	}
	if name == "" {
		return proto.PaneInfo{}, proto.Errorf(proto.ErrBadRequest, "no free branch name for %s", p.To)
	}
	path, _, perr := s.projects.addWorktree(proj, name, head)
	if perr != nil {
		return proto.PaneInfo{}, perr
	}
	if err := chat.Restore(ctx, path, files); err != nil {
		return proto.PaneInfo{}, proto.Errorf(proto.ErrInternal, "the files for %s: %v", p.To, err)
	}
	from := sessions.AgentName(st.Agent)
	cp := proto.PaneCreateParams{Agent: p.To, Chat: true, Cwd: path, Name: e.info().DisplayName() + " · " + ad.Label()}
	note := proto.ChatItem{ID: fmt.Sprintf("asked-%d", time.Now().UnixNano()), Kind: proto.ChatKindNote, Time: time.Now(),
		Text: fmt.Sprintf("Asked of %s too · the conversation with %s through turn %d, carried over", ad.Label(), from, p.Turn-1),
		Meta: map[string]string{"asked": "true", "from": st.Agent, "to": p.To}}
	// Before its host can attach: the seed is read when it does, and one
	// set after would leave its chat without the turns before.
	info, perr := s.start(cp, nil, func(ne *entry) {
		s.chats.mu.Lock()
		s.chats.seeds[ne.p.ID()] = forkSeed{from: chat.Path(s.chats.dir, key), turn: p.Turn - 1, agent: st.Agent, note: &note}
		s.chats.mu.Unlock()
		ne.chatRace = &proto.ChatRace{With: p.ID, Turn: p.Turn, Question: question}
	})
	if perr != nil {
		return info, perr
	}
	e.mu.Lock()
	e.chatRace = &proto.ChatRace{With: info.ID, Turn: p.Turn, Question: question}
	e.mu.Unlock()
	s.broadcast(proto.EventPaneUpdated, e.info())
	go s.askWhenReady(info.ID, question, askContext(items, p.Turn, from))
	return info, nil
}

// askContext is what was said before turn, for another agent to read
// before the question: each message and answer, newest kept within
// askContextMax.
func askContext(items []proto.ChatItem, turn int, from string) string {
	var lines []string
	for _, it := range items {
		if it.Turn >= turn || it.Turn < 1 || it.Meta["rewound"] != "" || strings.TrimSpace(it.Text) == "" {
			continue
		}
		switch it.Kind {
		case proto.ChatKindUser:
			lines = append(lines, "User: "+it.Text)
		case proto.ChatKindAssistant:
			who := from
			if a := it.Meta["agent"]; a != "" {
				who = sessions.AgentName(a)
			}
			lines = append(lines, who+": "+it.Text)
		}
	}
	if len(lines) == 0 {
		return ""
	}
	body := strings.Join(lines, "\n\n")
	if len(body) > askContextMax {
		body = "…" + body[len(body)-askContextMax:]
	}
	return "You are joining a conversation the user had with " + from + " in this project; the files are as they were " +
		"before the message below. What was said before it:\n\n" + body + "\n\nNow answer the user's next message yourself:"
}

// askWhenReady sends the question to a chat asked by chat.ask once its
// agent is ready, with what was said before it as unseen context.
func (s *Server) askWhenReady(id, question, carried string) {
	deadline := time.Now().Add(2 * time.Minute)
	for time.Now().Before(deadline) {
		select {
		case <-s.quit:
			return
		case <-time.After(300 * time.Millisecond):
		}
		r := s.chats.room(id, false)
		if r == nil {
			continue
		}
		r.mu.Lock()
		st := r.state
		r.mu.Unlock()
		if st.Attached && st.State == proto.ChatIdle {
			if _, perr := s.chatSend(proto.ChatSendParams{ID: id, Text: question, Context: carried, By: "conch"}); perr != nil {
				log.Printf("ask: %s: the question was not sent: %s", id, perr.Message)
			}
			return
		}
	}
	log.Printf("ask: %s was not ready for the question within two minutes", id)
}
