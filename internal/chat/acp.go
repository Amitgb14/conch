package chat

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/Amitgb14/conch/internal/acp"
	"github.com/Amitgb14/conch/internal/proto"
)

// The acp backend: any agent that speaks the Agent Client Protocol —
// Gemini CLI, Goose, Kimi, Qwen Code, an [acp] manifest — through
// internal/acp, the same client `conch acp` uses. The protocol has no way
// to add to a running turn, rewind or fork a conversation, and those are
// said to be missing rather than faked.

func init() { register("acp", startACP) }

type acpSession struct {
	ev  *events
	ids *ids
	c   *acp.Client
	ctx context.Context

	mu     sync.Mutex
	info   Info
	sid    string
	text   *proto.ChatItem // the message or thought streaming in now
	tools  map[string]*proto.ChatItem
	todos  string
	asks   map[string]chan acp.PermissionOutcome
	replay bool // updates are a reopened session's history
	// showReplay reports that history as items: a chat that has none of
	// it. One that has it already would be given it twice.
	showReplay bool
	turnRun    bool
	started    time.Time
	why        string
	done       chan struct{}
}

func startACP(ctx context.Context, o Options) (Session, error) {
	s := &acpSession{ev: newEvents(), ids: newIDs(), ctx: ctx, tools: map[string]*proto.ChatItem{},
		asks: map[string]chan acp.PermissionOutcome{}, done: make(chan struct{})}
	c, err := acp.Start(ctx, acp.Options{Argv: o.Argv, Env: o.Env, Dir: o.Dir, Events: s})
	if err != nil {
		return nil, err
	}
	s.c = c
	caps := proto.ChatCaps{Interrupt: true}
	whyNot(&caps, "steer", "the Agent Client Protocol cannot add to a running turn")
	whyNot(&caps, "rewind", "the Agent Client Protocol cannot rewind a conversation")
	whyNot(&caps, "fork", "the Agent Client Protocol cannot fork a conversation")
	whyNot(&caps, "plan", "the Agent Client Protocol has no plan mode")
	whyNot(&caps, "set_model", "the Agent Client Protocol cannot change the model while a session runs")
	s.info = Info{Caps: &caps}
	if c.Init.AgentInfo != nil {
		s.info.Version = c.Init.AgentInfo.Version
	}
	if o.Resume != "" {
		s.mu.Lock()
		s.sid, s.replay, s.showReplay = o.Resume, true, o.Replay
		s.mu.Unlock()
		err := c.LoadSession(ctx, o.Resume)
		s.mu.Lock()
		s.replay = false
		s.flushTextLocked()
		s.mu.Unlock()
		if err != nil {
			c.Close()
			// Starting afresh and calling it a resume is the one thing
			// this must not do.
			return nil, fmt.Errorf("session %s was not reopened: %w", o.Resume, err)
		}
	} else {
		id, err := c.NewSession(ctx)
		if err != nil {
			if len(c.Init.AuthMethods) > 0 {
				err = fmt.Errorf("%w — it may need signing in first", err)
			}
			c.Close()
			return nil, err
		}
		s.sid = id
	}
	s.info.Session = s.sid
	go func() {
		<-c.Done()
		s.mu.Lock()
		if s.why == "" {
			s.why = "the agent exited"
			if e := c.Stderr(); e != "" {
				s.why += ": " + lastLines(e, 6)
			}
		}
		s.mu.Unlock()
		s.ev.end()
		close(s.done)
	}()
	return s, nil
}

func lastLines(s string, n int) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, "\n")
}

func (s *acpSession) Info() Info {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.info
}

func (s *acpSession) Events() <-chan Event  { return s.ev.ch }
func (s *acpSession) Done() <-chan struct{} { return s.done }
func (s *acpSession) Close()                { s.c.Close() }

func (s *acpSession) Why() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.why
}

func (s *acpSession) Send(text string, files []string) error {
	s.mu.Lock()
	if s.turnRun {
		s.mu.Unlock()
		return errors.New("a turn is running")
	}
	s.turnRun, s.started = true, time.Now()
	sid := s.sid
	s.mu.Unlock()
	go func() {
		stop, err := s.c.Prompt(s.ctx, sid, withFiles(text, files))
		s.mu.Lock()
		s.flushTextLocked()
		s.turnRun = false
		end := proto.ChatTurnEnd{DurationMS: time.Since(s.started).Milliseconds()}
		s.mu.Unlock()
		switch {
		case err != nil:
			end.Stop, end.Error = proto.ChatStopFailed, err.Error()
			select {
			case <-s.c.Done():
				end.Stop = proto.ChatStopAgentEnded
			default:
			}
		case stop == acp.StopCancelled:
			end.Stop = proto.ChatStopInterrupted
		default:
			end.Stop = proto.ChatStopDone
		}
		s.ev.emit(Event{Ended: &end})
	}()
	return nil
}

// withFiles names a message's attachments in it, as paths the agent can
// read, since a text prompt is what every ACP agent takes.
func withFiles(text string, files []string) string {
	if len(files) == 0 {
		return text
	}
	return text + "\n\nAttached: " + strings.Join(files, ", ")
}

func (s *acpSession) Steer(string) error {
	return errors.New("the Agent Client Protocol cannot add to a running turn")
}

func (s *acpSession) Rewind(string) error {
	return errors.New("the Agent Client Protocol cannot rewind a conversation")
}

func (s *acpSession) Interrupt() error {
	s.mu.Lock()
	sid := s.sid
	s.mu.Unlock()
	return s.c.Cancel(sid)
}

func (s *acpSession) Answer(item string, a proto.ChatAnswer) error {
	s.mu.Lock()
	ch, ok := s.asks[item]
	delete(s.asks, item)
	s.mu.Unlock()
	if !ok {
		return fmt.Errorf("%s is not waiting for an answer", item)
	}
	out := acp.PermissionOutcome{Outcome: "cancelled"}
	if a.Option != "" {
		out = acp.PermissionOutcome{Outcome: "selected", OptionID: a.Option}
	}
	ch <- out
	return nil
}

func (s *acpSession) Set(p proto.ChatSetParams) error {
	switch {
	case p.Model != "":
		return errors.New("the Agent Client Protocol cannot change the model while a session runs")
	case p.PlanSet:
		return errors.New("the Agent Client Protocol has no plan mode")
	case p.Effort != "":
		return errors.New("the Agent Client Protocol has no effort to set")
	case p.Permission != "":
		return errors.New("the agent decides what it asks over the Agent Client Protocol")
	}
	return nil
}

// ---- acp.Events ----

// Update implements acp.Events.
func (s *acpSession) Update(sessionID string, up acp.Update) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if sessionID != "" && s.sid != "" && sessionID != s.sid {
		return
	}
	if s.replay && !s.showReplay {
		return
	}
	switch up.SessionUpdate {
	case "agent_message_chunk", "agent_thought_chunk", "user_message_chunk":
		var b acp.ContentBlock
		if json.Unmarshal(up.Content, &b) != nil {
			return
		}
		text := blockText(b)
		if text == "" {
			return
		}
		kind := map[string]string{"agent_message_chunk": proto.ChatKindAssistant,
			"agent_thought_chunk": proto.ChatKindReasoning, "user_message_chunk": proto.ChatKindUser}[up.SessionUpdate]
		if kind == proto.ChatKindUser && !s.replay {
			return // the host writes what it sent
		}
		if s.text != nil && s.text.Kind != kind {
			s.flushTextLocked()
		}
		if s.text == nil {
			s.text = &proto.ChatItem{ID: s.ids.next(kind[:1]), Kind: kind, Time: time.Now()}
		}
		s.text.Text += text
		it := *s.text
		it.Partial = true
		s.ev.item(it)
	case "tool_call", "tool_call_update":
		s.flushTextLocked()
		t := s.tools[up.ToolCallID]
		if t == nil {
			t = &proto.ChatItem{ID: up.ToolCallID, Kind: proto.ChatKindTool, Time: time.Now(),
				Tool: &proto.ChatToolCall{Status: "running", Started: time.Now()}}
			if t.ID == "" {
				t.ID = s.ids.next("t")
			}
			s.tools[up.ToolCallID] = t
		}
		tc := *t.Tool
		if up.Title != nil {
			tc.Title = *up.Title
		}
		if up.Kind != "" {
			tc.Kind = up.Kind
		}
		switch up.Status {
		case "completed", "failed":
			tc.Status, tc.Ended = up.Status, time.Now()
		case "pending", "in_progress":
			tc.Status = "running"
		}
		out, diffs := toolContent(up.Content)
		if out != "" {
			tc.Output = out
		}
		t.Tool = &tc
		s.ev.item(*t)
		for i, d := range diffs {
			s.ev.item(proto.ChatItem{ID: fmt.Sprintf("%s:diff:%d", t.ID, i), Kind: proto.ChatKindDiff, Parent: t.ID, Time: time.Now(), Diff: &d})
		}
	case "plan":
		s.flushTextLocked()
		if s.todos == "" {
			s.todos = s.ids.next("todos")
		}
		it := proto.ChatItem{ID: s.todos, Kind: proto.ChatKindTodos, Time: time.Now(), Todos: []proto.ChatTodo{}}
		for _, e := range up.Entries {
			it.Todos = append(it.Todos, proto.ChatTodo{Text: e.Content, Status: e.Status})
		}
		s.ev.item(it)
	}
}

// flushTextLocked writes the text streaming in as final.
func (s *acpSession) flushTextLocked() {
	if s.text == nil {
		return
	}
	s.ev.item(*s.text)
	s.text = nil
}

func blockText(b acp.ContentBlock) string {
	switch b.Type {
	case "text":
		return b.Text
	case "resource_link":
		return "[" + b.Name + "](" + b.URI + ")"
	case "":
		return ""
	}
	return "[" + b.Type + "]"
}

// toolContent is a tool call's text, and its edits as diffs.
func toolContent(raw json.RawMessage) (string, []proto.ChatFileDiff) {
	if len(raw) == 0 {
		return "", nil
	}
	var items []acp.ToolCallContent
	if json.Unmarshal(raw, &items) != nil {
		return "", nil
	}
	var text []string
	var diffs []proto.ChatFileDiff
	for _, it := range items {
		switch it.Type {
		case "content":
			if it.Content != nil {
				text = append(text, blockText(*it.Content))
			}
		case "diff":
			old := ""
			if it.OldText != nil {
				old = *it.OldText
			}
			diffs = append(diffs, Diff(it.Path, old, it.NewText, it.OldText == nil))
		case "terminal":
			text = append(text, "[terminal "+it.TerminalID+"]")
		}
	}
	return strings.Join(text, "\n"), diffs
}

// Problem implements acp.Events.
func (s *acpSession) Problem(msg string) { s.ev.emit(Event{Problem: msg}) }

// Permission implements acp.Events: an approval item, and the agent kept
// waiting until it is answered or the turn is cancelled.
func (s *acpSession) Permission(ctx context.Context, p acp.PermissionParams) acp.PermissionOutcome {
	if len(p.Options) == 0 {
		return acp.PermissionOutcome{Outcome: "cancelled"}
	}
	title := p.ToolCall.Kind
	if p.ToolCall.Title != nil && *p.ToolCall.Title != "" {
		title = *p.ToolCall.Title
	}
	ask := &proto.ChatApprovalAsk{Title: title, Why: "the agent asks before it does this"}
	for _, o := range p.Options {
		ask.Options = append(ask.Options, proto.ChatOption{ID: o.OptionID, Label: o.Name, Kind: o.Kind})
	}
	id := s.ids.next("ask")
	ch := make(chan acp.PermissionOutcome, 1)
	s.mu.Lock()
	s.flushTextLocked()
	s.asks[id] = ch
	s.mu.Unlock()
	s.ev.item(proto.ChatItem{ID: id, Kind: proto.ChatKindApproval, Parent: p.ToolCall.ToolCallID, Time: time.Now(), Approval: ask})
	select {
	case out := <-ch:
		return out
	case <-ctx.Done():
	case <-s.ctx.Done():
	}
	s.mu.Lock()
	delete(s.asks, id)
	s.mu.Unlock()
	return acp.PermissionOutcome{Outcome: "cancelled"}
}
