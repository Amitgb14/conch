package server

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"
	"time"

	"github.com/Amitgb14/conch/internal/chat"
	"github.com/Amitgb14/conch/internal/proto"
	"github.com/Amitgb14/conch/internal/sessions"
)

// A Terminal session's chat (#428): the agent's own interface in its
// pane, and beside it — or in its place, ⌘⇧J — the same chat a Chat
// session draws, read from the transcript the agent saves. chat.subscribe
// serves both kinds, so a client has one thing to draw. The transcript's
// epoch and version are the chat's epoch and seq; its turns, numbered and
// stable, become items.
//
// What a Terminal session cannot do is said rather than faked: a message
// is typed into the agent (agent.prompt, which waits for it to finish
// what it is doing), Stop is its own interrupt key, and its questions are
// answered with its keys off its screen, as the app does for any agent.
// Steering, plan mode and changing the model are offered as Continue as
// Chat.

// termWhy is why a Terminal session lacks what a Chat session has.
const termWhy = "a Terminal session: Continue as Chat for this"

// termRoom is a room's part for a Terminal session.
type termRoom struct {
	epoch string
	ver   int64
	// userSeqs are the transcript's user turns, in order: a turn's number
	// is how many of them come at or before it.
	userSeqs  []int
	lastTime  map[int]time.Time // the newest time in each turn, by its number
	firstTime map[int]time.Time // when each turn's message was sent
	files     map[int]map[string]bool
	// ended is the turn line last sent, its ID and how it ended, so it is
	// sent once rather than at every read.
	ended string
	stop  chan struct{}
}

// termState is a Terminal session's state, from its pane.
func termState(info proto.PaneInfo) proto.ChatState {
	st := proto.ChatState{State: proto.ChatIdle, Attached: true, Backend: "terminal",
		Caps: proto.ChatCaps{Interrupt: true, Why: map[string]string{
			"steer": termWhy, "plan": termWhy, "set_model": termWhy, "rewind": termWhy, "fork": termWhy, "permission": termWhy}}}
	if info.Agent == nil {
		st.State = proto.ChatEnded
		return st
	}
	st.Agent, st.Label, st.Session = info.Agent.Name, sessions.AgentName(info.Agent.Name), info.Agent.SessionID
	switch info.Agent.State {
	case proto.AgentWorking:
		st.State = proto.ChatWorking
	case proto.AgentBlocked:
		st.State = proto.ChatBlocked
	}
	if info.State != proto.PaneRunning {
		st.State = proto.ChatEnded
	}
	return st
}

// termRoomFor is pane id's Terminal-session room, made — and its reading
// started — on first subscribe.
func (s *Server) termRoomFor(id string, e *entry) *chatRoom {
	r := s.chats.room(id, true)
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.term == nil {
		r.term = &termRoom{lastTime: map[int]time.Time{}, files: map[int]map[string]bool{}, stop: make(chan struct{})}
		r.state = termState(e.info())
		t := r.term
		goSafe("chat transcript "+id, func() { s.readTranscript(id, r, t) })
	}
	return r
}

// readTranscript reads pane id's transcript while anyone watches its
// chat: faster while the agent works.
func (s *Server) readTranscript(id string, r *chatRoom, t *termRoom) {
	for {
		e, perr := s.get(id)
		if perr != nil {
			return
		}
		r.mu.Lock()
		watched := len(r.subs) > 0
		r.mu.Unlock()
		if !watched {
			s.chats.dropTerm(id, r)
			return
		}
		s.termRefresh(e, r, t)
		wait := 1500 * time.Millisecond
		if st := r.stateNow(); st.State == proto.ChatWorking {
			wait = 600 * time.Millisecond
		}
		select {
		case <-t.stop:
			return
		case <-time.After(wait):
		}
	}
}

func (r *chatRoom) stateNow() proto.ChatState {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.state
}

// dropTerm forgets a Terminal session's room once nobody watches it.
func (h *chatHub) dropTerm(id string, r *chatRoom) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.rooms[id] == r {
		delete(h.rooms, id)
	}
}

// termRefresh reads what changed and tells the subscribers.
func (s *Server) termRefresh(e *entry, r *chatRoom, t *termRoom) {
	info := e.info()
	st := termState(info)
	r.mu.Lock()
	epoch, ver := t.epoch, t.ver
	r.mu.Unlock()
	var items []proto.ChatItem
	reset := false
	if info.Agent != nil && info.Agent.SessionID != "" {
		env := s.sessionEnv()
		if f, ok := chatSession(env, info.Agent.Name, info.Agent.SessionID, info.Cwd); ok {
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			up, err := sessions.ChatSince(ctx, env, f, epoch, ver)
			cancel()
			if err == nil {
				r.mu.Lock()
				if up.Reset {
					t.userSeqs, t.lastTime, t.firstTime, t.files = nil, map[int]time.Time{}, map[int]time.Time{}, map[int]map[string]bool{}
				}
				items = t.convert(up.Turns)
				t.epoch, t.ver, reset = up.Epoch, up.Ver, up.Reset
				r.mu.Unlock()
			}
		}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	// A turn that has finished — the agent at rest after it — gets its
	// line, which the next message's turn leaves where it is.
	if st.State != proto.ChatWorking && st.State != proto.ChatBlocked && len(t.userSeqs) > 0 {
		if end, ok := t.end(len(t.userSeqs), st.State == proto.ChatEnded); ok {
			key := end.ID + "|" + end.End.Stop + "|" + end.Time.String() + "|" + strconv.Itoa(end.End.Files)
			if key != t.ended {
				t.ended = key
				items = append(items, end)
			}
		}
	}
	st.Turn = len(t.userSeqs)
	changed := !sameState(st, r.state)
	r.state = st
	if len(items) == 0 && !changed && !reset {
		return
	}
	for i := range items {
		items[i].Ver = t.ver
	}
	if reset {
		b := proto.ChatBatch{ID: r.pane, Epoch: t.epoch, Seq: t.ver, Reset: true, Items: items, State: &st}
		msg := proto.Message{Event: proto.EventChatBatch, Data: proto.Marshal(b)}
		for c := range r.subs {
			c.send(msg)
		}
		return
	}
	b := proto.ChatBatch{ID: r.pane, Epoch: t.epoch, Seq: t.ver, Items: items, State: &st}
	if b.Items == nil {
		b.Items = []proto.ChatItem{}
	}
	msg := proto.Message{Event: proto.EventChatBatch, Data: proto.Marshal(b)}
	for c := range r.subs {
		c.send(msg)
	}
}

func sameState(a, b proto.ChatState) bool {
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	return string(x) == string(y)
}

// turnOf is the number of the turn transcript turn seq is in.
func (t *termRoom) turnOf(seq int) int {
	n := 0
	for _, u := range t.userSeqs {
		if u <= seq {
			n++
		}
	}
	return n
}

// convert makes transcript turns into items. A message of the person's
// that starts a new turn is preceded by the line ending the turn before.
func (t *termRoom) convert(turns []sessions.ChatTurn) []proto.ChatItem {
	var out []proto.ChatItem
	for _, c := range turns {
		if c.Role == "user" {
			known := false
			for _, u := range t.userSeqs {
				known = known || u == c.Seq
			}
			if !known {
				if n := len(t.userSeqs); n > 0 {
					if end, ok := t.end(n, false); ok {
						out = append(out, end)
					}
				}
				t.userSeqs = append(t.userSeqs, c.Seq)
			}
		}
		turn := t.turnOf(c.Seq)
		for _, at := range []time.Time{c.Time, c.Ended} {
			if at.After(t.lastTime[turn]) {
				t.lastTime[turn] = at
			}
		}
		if c.Role == "user" && !c.Time.IsZero() {
			if t.firstTime == nil {
				t.firstTime = map[int]time.Time{}
			}
			if _, ok := t.firstTime[turn]; !ok {
				t.firstTime[turn] = c.Time
			}
		}
		// The transcript says when a tool was called, not when it ended:
		// the next thing it says is when it had.
		if !c.Time.IsZero() {
			for i := len(out) - 1; i >= 0; i-- {
				if tc := out[i].Tool; tc != nil {
					if tc.Status != "running" && tc.Ended.IsZero() && c.Time.After(tc.Started) {
						ended := *tc
						ended.Ended = c.Time
						out[i].Tool = &ended
					}
					break
				}
			}
		}
		id := "t" + strconv.Itoa(c.Seq)
		it := proto.ChatItem{ID: id, Turn: turn, Time: c.Time}
		switch c.Role {
		case "user":
			it.Kind, it.Text = proto.ChatKindUser, c.Text
		case "assistant":
			it.Kind, it.Text = proto.ChatKindAssistant, c.Text
		case "tool":
			it.Kind = proto.ChatKindTool
			status := "running"
			if c.Done {
				status = "completed"
				if c.Error {
					status = "failed"
				}
			}
			title := c.Text
			if c.Detail != "" {
				title += " " + c.Detail
			}
			it.Tool = &proto.ChatToolCall{Name: c.Text, Title: title, Kind: termToolKind(c.Text), Input: c.Input, Output: c.Output, Status: status, Started: c.Time, Ended: c.Ended}
			if c.Text == "Task" || c.Text == "Agent" {
				it.Kind = proto.ChatKindSubagent
			}
			out = append(out, it)
			if c.InputKind == "diff" && strings.TrimSpace(c.Input) != "" {
				d := termDiff(c.Detail, c.Input)
				out = append(out, proto.ChatItem{ID: id + ":diff", Turn: turn, Kind: proto.ChatKindDiff, Parent: id, Time: c.Time, Diff: &d})
				if t.files[turn] == nil {
					t.files[turn] = map[string]bool{}
				}
				t.files[turn][c.Detail] = true
			}
			continue
		default:
			it.Kind, it.Text = proto.ChatKindNote, c.Text
		}
		out = append(out, it)
	}
	return out
}

// end is turn n's line: how long it took from the message that began it
// to the last thing in it, and the files it changed. Its ID is the turn's
// first message's, so it stays put when later turns come.
func (t *termRoom) end(n int, ended bool) (proto.ChatItem, bool) {
	if n < 1 || n > len(t.userSeqs) {
		return proto.ChatItem{}, false
	}
	start := t.userSeqs[n-1]
	e := proto.ChatTurnEnd{Stop: proto.ChatStopDone, Files: len(t.files[n])}
	if from, ok := t.firstTime[n]; ok && t.lastTime[n].After(from) {
		e.DurationMS = t.lastTime[n].Sub(from).Milliseconds()
	}
	if ended {
		e.Stop = proto.ChatStopAgentEnded
	}
	return proto.ChatItem{ID: "tend" + strconv.Itoa(start), Turn: n, Kind: proto.ChatKindTurn, Time: t.lastTime[n], End: &e}, true
}

// termToolKind is what a tool does, by the names Claude Code and Codex
// give their tools.
func termToolKind(name string) string {
	switch name {
	case "Read", "NotebookRead", "LS", "read_file", "view_image":
		return "read"
	case "Edit", "Write", "MultiEdit", "NotebookEdit", "apply_patch", "edit", "write_file":
		return "edit"
	case "Bash", "BashOutput", "KillShell", "shell", "exec_command", "local_shell":
		return "execute"
	case "Grep", "Glob", "search", "grep":
		return "search"
	case "WebFetch", "WebSearch", "web_search", "fetch":
		return "fetch"
	case "Task", "Agent":
		return "subagent"
	}
	return "other"
}

// termDiff is a transcript's edit as a diff card. The reader writes an
// edit as its old text's lines marked "- " and its new text's marked
// "+ ", a multi-edit's parts between lines of "⋯"; each part's two texts
// are put back together and diffed as a Chat session's edits are.
func termDiff(path, input string) proto.ChatFileDiff {
	d := proto.ChatFileDiff{Path: path}
	var old, new []string
	part := func() {
		if len(old) == 0 && len(new) == 0 {
			return
		}
		p := chat.Diff(path, strings.Join(old, "\n"), strings.Join(new, "\n"), false)
		d.Added += p.Added
		d.Removed += p.Removed
		d.Hunks = append(d.Hunks, p.Hunks...)
		old, new = nil, nil
	}
	for _, l := range strings.Split(input, "\n") {
		switch {
		case l == "⋯":
			part()
		case strings.HasPrefix(l, "-"):
			old = append(old, strings.TrimPrefix(strings.TrimPrefix(l, "-"), " "))
		case strings.HasPrefix(l, "+"):
			new = append(new, strings.TrimPrefix(strings.TrimPrefix(l, "+"), " "))
		}
	}
	part()
	return d
}

// termSubscribe is chat.subscribe on a Terminal session: what the
// transcript has since what the client has.
func (s *Server) termSubscribe(c *client, e *entry, p proto.ChatSubscribeParams) (proto.ChatBatch, *proto.Error) {
	r := s.termRoomFor(p.ID, e)
	r.mu.Lock()
	r.subs[c] = true
	t := r.term
	r.mu.Unlock()
	info := e.info()
	b := proto.ChatBatch{ID: p.ID, Items: []proto.ChatItem{}, Reset: true, QueueSet: true}
	if info.Agent != nil && info.Agent.SessionID != "" {
		env := s.sessionEnv()
		if f, ok := chatSession(env, info.Agent.Name, info.Agent.SessionID, info.Cwd); ok {
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			up, err := sessions.ChatSince(ctx, env, f, p.Epoch, p.Seq)
			cancel()
			if err == nil {
				// A conversion of its own: the room's running one keeps the
				// turns it has counted for the batches it sends.
				conv := &termRoom{lastTime: map[int]time.Time{}, firstTime: map[int]time.Time{}, files: map[int]map[string]bool{}}
				if !up.Reset {
					r.mu.Lock()
					conv.userSeqs = append([]int(nil), t.userSeqs...)
					r.mu.Unlock()
				}
				b.Items = conv.convert(up.Turns)
				if st := termState(info); st.State != proto.ChatWorking && st.State != proto.ChatBlocked {
					if end, ok := conv.end(len(conv.userSeqs), st.State == proto.ChatEnded); ok {
						b.Items = append(b.Items, end)
					}
				}
				for i := range b.Items {
					b.Items[i].Ver = up.Ver
				}
				b.Epoch, b.Seq, b.Reset = up.Epoch, up.Ver, up.Reset
				r.mu.Lock()
				if t.epoch == "" || up.Reset {
					t.epoch, t.ver, t.userSeqs = up.Epoch, up.Ver, conv.userSeqs
					t.lastTime, t.firstTime, t.files = conv.lastTime, conv.firstTime, conv.files
				}
				r.mu.Unlock()
			}
		}
	}
	st := termState(info)
	// Under the room's lock: the transcript reader sets the turns too.
	r.mu.Lock()
	st.Turn = len(t.userSeqs)
	r.mu.Unlock()
	b.State = &st
	return b, nil
}

// importTranscript writes a conversation's saved transcript into a new
// Chat session's journal, as a Terminal session's chat reads it, so a
// conversation continued as Chat keeps what was said in its terminal.
func (s *Server) importTranscript(j interface {
	Put(proto.ChatItem) (proto.ChatItem, error)
}, e *entry, agent, session string) {
	if agent == "" || session == "" {
		return
	}
	env := s.sessionEnv()
	f, ok := chatSession(env, agent, session, e.info().Cwd)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	up, err := sessions.ChatSince(ctx, env, f, "", 0)
	if err != nil || len(up.Turns) == 0 {
		return
	}
	conv := &termRoom{lastTime: map[int]time.Time{}, firstTime: map[int]time.Time{}, files: map[int]map[string]bool{}}
	items := conv.convert(up.Turns)
	if end, ok := conv.end(len(conv.userSeqs), false); ok {
		// A command still running in the last turn was cut by the terminal
		// closing: the turn says it was interrupted, not that it finished.
		for _, it := range items {
			if it.Turn == end.Turn && it.Tool != nil && it.Tool.Status == "running" {
				end.End.Stop = proto.ChatStopInterrupted
			}
		}
		items = append(items, end)
	}
	for _, it := range items {
		if it.Tool != nil && it.Tool.Status == "running" {
			// Whatever was running ended with the terminal it ran in.
			it.EndedAs = proto.ChatEndedAgent
		}
		if _, err := j.Put(it); err != nil {
			return
		}
	}
}
