package chat

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Amitgb14/conch/internal/proto"
)

// The claude backend: Claude Code in stream-json mode, the control
// protocol its Agent SDK speaks, written here in Go so nothing needs
// node. It runs the person's own `claude`, signed in as they are, with
// the pane's environment — accounts and failover keep working.
//
//	claude -p --input-format stream-json --output-format stream-json
//	       --verbose --include-partial-messages --permission-prompts host
//	       --permission-prompt-tool stdio --replay-user-messages
//	       --allow-dangerously-skip-permissions
//	       [--session-id UUID | --resume ID] [--model M] [--permission-mode P]
//
// Messages go in as {"type":"user"} lines; interrupts, permission mode
// and model changes as control requests; the CLI asks before a tool
// (can_use_tool) as a control request of its own, which an approval card
// answers — and AskUserQuestion and ExitPlanMode come the same way, as a
// question and a plan.
//
// The flags were read off `claude --help` of 2.1.332; an older claude is
// refused at start, and the chat falls back to its terminal.

func init() { register("claude", startClaude) }

// ClaudeMinVersion is the oldest Claude Code this backend speaks to.
const ClaudeMinVersion = "2.1.332"

// claude's permission modes, by conch's names.
var claudeModes = map[string]string{
	proto.ChatPermAsk: "manual", proto.ChatPermAcceptEdits: "acceptEdits",
	proto.ChatPermAuto: "auto", proto.ChatPermFull: "bypassPermissions",
}

func claudeMode(conch string) string { return claudeModes[conch] }

func conchMode(claude string) string {
	for k, v := range claudeModes {
		if v == claude {
			return k
		}
	}
	if claude == "default" {
		return proto.ChatPermAsk
	}
	return ""
}

type claudeSession struct {
	p   *proc
	ev  *events
	ids *ids

	mu       sync.Mutex
	info     Info
	nextReq  int
	pending  map[string]chan claudeResponse // our control requests, by request_id
	asks     map[string]claudeAsk           // can_use_tool waiting on the person, by item
	blocks   map[int]*proto.ChatItem        // streaming content blocks, by index
	tools    map[string]*proto.ChatItem     // tool calls by tool_use_id
	todos    string
	turn     bool
	started  time.Time
	stopping bool // an interrupt was asked for this turn
	files    map[string]bool
	why      string
	done     chan struct{}
	steers   map[string]bool // uuids of steered messages not yet given back
	onPlan   bool            // signed in to a plan, not an API key: a turn's cost is no money spent
}

type claudeAsk struct {
	request string
	tool    string
	input   json.RawMessage
	rule    []json.RawMessage
}

type claudeResponse struct {
	ok   bool
	err  string
	body json.RawMessage
}

// NewUUID is a random version 4 UUID: a new Claude Code session's id.
func NewUUID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:])
}

var versionRe = regexp.MustCompile(`\d+(\.\d+)+`)

// versionOK says whether have is at least want, comparing numbers.
func versionOK(have, want string) bool {
	h, w := strings.Split(have, "."), strings.Split(want, ".")
	for i := range max(len(h), len(w)) {
		var a, b int
		if i < len(h) {
			a, _ = strconv.Atoi(h[i])
		}
		if i < len(w) {
			b, _ = strconv.Atoi(w[i])
		}
		if a != b {
			return a > b
		}
	}
	return true
}

// agentVersion is what `PROGRAM --version` says, or "".
func agentVersion(ctx context.Context, argv, env []string, dir string) string {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, argv[0], "--version")
	cmd.Env, cmd.Dir = env, dir
	out, _ := cmd.Output()
	return versionRe.FindString(string(out))
}

// ErrTooOld is an agent older than the protocol conch speaks to it.
type ErrTooOld struct{ Agent, Have, Want string }

func (e *ErrTooOld) Error() string {
	have := e.Have
	if have == "" {
		have = "a version it did not say"
	}
	return fmt.Sprintf("%s is %s; a Chat session needs %s or newer — update it, or open it in Terminal", e.Agent, have, e.Want)
}

func startClaude(ctx context.Context, o Options) (Session, error) {
	version := agentVersion(ctx, o.Argv, o.Env, o.Dir)
	if !versionOK(version, ClaudeMinVersion) || version == "" {
		return nil, &ErrTooOld{Agent: "Claude Code", Have: version, Want: ClaudeMinVersion}
	}
	argv := append([]string{}, o.Argv...)
	argv = append(argv, "-p", "--input-format", "stream-json", "--output-format", "stream-json",
		"--verbose", "--include-partial-messages", "--permission-prompts", "host",
		// Without it a prompt is denied with nothing asked: --permission-prompts
		// host names the host, this says the host is on stdio (the flag the
		// Agent SDK passes; `claude --help` does not list it). Found with the
		// real 2.1.332.
		"--permission-prompt-tool", "stdio",
		// Each message given back as it is taken in: how a steered message
		// is known to have reached a turn of its own (Took).
		"--replay-user-messages",
		// Full Access a choice for later, not what it starts in: without
		// it Claude Code refuses bypassPermissions mid-session ("not
		// launched with --dangerously-skip-permissions"), though the
		// chat offers it. It starts in the permission asked for, as before.
		"--allow-dangerously-skip-permissions")
	sid := o.Resume
	if sid != "" {
		argv = append(argv, "--resume", sid)
		if o.Fork {
			// conch forks a Claude Code conversation by copying what it
			// saved under a new id and resuming that (internal/server).
			return nil, errors.New("Claude Code is forked by conch copying its conversation, not by the backend")
		}
	} else {
		sid = NewUUID()
		argv = append(argv, "--session-id", sid)
	}
	if o.Model != "" {
		argv = append(argv, "--model", o.Model)
	}
	mode := claudeMode(o.Permission)
	if o.Plan {
		mode = "plan"
	}
	if mode != "" {
		argv = append(argv, "--permission-mode", mode)
	}
	p, err := startProc(argv, o.Env, o.Dir)
	if err != nil {
		return nil, err
	}
	caps := proto.ChatCaps{Interrupt: true, Steer: true, Plan: true, SetModel: true, Subagents: true, Images: true,
		Fork: true, ForkLatest: true,
		Permissions: []string{proto.ChatPermAsk, proto.ChatPermAcceptEdits, proto.ChatPermAuto, proto.ChatPermFull}}
	// --fork-session forks a whole conversation, and nothing in the CLI
	// takes one back: conch restores the files from its checkpoints.
	whyNot(&caps, "rewind", "Claude Code's CLI cannot take its conversation back to an earlier turn; conch can put the files back")
	whyNot(&caps, "fork_latest", "Claude Code forks a conversation whole, so only from its latest turn")
	whyNot(&caps, "compact", "send /compact as a message")
	plan := o.Plan
	s := &claudeSession{p: p, ev: newEvents(), ids: newIDs(), pending: map[string]chan claudeResponse{},
		asks: map[string]claudeAsk{}, blocks: map[int]*proto.ChatItem{}, tools: map[string]*proto.ChatItem{}, steers: map[string]bool{},
		files: map[string]bool{}, done: make(chan struct{}),
		info: Info{Session: sid, Version: version, Model: o.Model, Permission: o.Permission, Plan: &plan, Caps: &caps}}
	go s.read()
	go func() {
		<-p.done
		s.mu.Lock()
		s.why = p.exit
		for _, ch := range s.pending {
			close(ch)
		}
		s.pending = map[string]chan claudeResponse{}
		s.mu.Unlock()
		s.ev.end()
		close(s.done)
	}()
	// initialize says what the CLI offers: its commands and models.
	ictx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	r, err := s.control(ictx, map[string]any{"subtype": "initialize", "hooks": nil})
	if err != nil {
		p.close()
		return nil, fmt.Errorf("Claude Code did not start its control protocol: %w", err)
	}
	var init struct {
		Commands []struct {
			Name string `json:"name"`
		} `json:"commands"`
		Models []struct {
			Value string `json:"value"`
		} `json:"models"`
	}
	_ = json.Unmarshal(r, &init)
	s.mu.Lock()
	for _, c := range init.Commands {
		caps.Commands = append(caps.Commands, c.Name)
	}
	for _, m := range init.Models {
		caps.Models = append(caps.Models, m.Value)
	}
	s.mu.Unlock()
	return s, nil
}

func (s *claudeSession) Info() Info {
	s.mu.Lock()
	defer s.mu.Unlock()
	in := s.info
	if in.Caps != nil {
		c := *in.Caps
		in.Caps = &c
	}
	return in
}

func (s *claudeSession) Events() <-chan Event  { return s.ev.ch }
func (s *claudeSession) Done() <-chan struct{} { return s.done }
func (s *claudeSession) Close()                { s.p.close() }

func (s *claudeSession) Why() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.why
}

// control sends a control request and waits for its answer.
func (s *claudeSession) control(ctx context.Context, req map[string]any) (json.RawMessage, error) {
	s.mu.Lock()
	s.nextReq++
	id := fmt.Sprintf("conch-%d", s.nextReq)
	ch := make(chan claudeResponse, 1)
	s.pending[id] = ch
	s.mu.Unlock()
	if err := s.p.send(map[string]any{"type": "control_request", "request_id": id, "request": req}); err != nil {
		return nil, err
	}
	select {
	case r, ok := <-ch:
		if !ok {
			return nil, errors.New("the agent exited")
		}
		if !r.ok {
			return nil, errors.New(r.err)
		}
		return r.body, nil
	case <-ctx.Done():
		s.mu.Lock()
		delete(s.pending, id)
		s.mu.Unlock()
		return nil, ctx.Err()
	}
}

func userLine(text string, files []string) map[string]any {
	return map[string]any{"type": "user", "parent_tool_use_id": nil,
		"message": map[string]any{"role": "user", "content": []any{map[string]any{"type": "text", "text": withFiles(text, files)}}}}
}

func (s *claudeSession) Send(text string, files []string) error {
	s.mu.Lock()
	if s.turn {
		s.mu.Unlock()
		return errors.New("a turn is running")
	}
	s.turn, s.started, s.stopping = true, time.Now(), false
	s.files = map[string]bool{}
	s.mu.Unlock()
	return s.p.send(userLine(text, files))
}

// Steer sends a message while the turn runs: Claude Code takes it into
// the turn at its next step, as it does a message typed while it works.
func (s *claudeSession) Steer(text string) error {
	s.mu.Lock()
	running := s.turn
	s.mu.Unlock()
	if !running {
		return errors.New("no turn is running to steer")
	}
	id := NewUUID()
	s.mu.Lock()
	s.steers[id] = true
	s.mu.Unlock()
	line := userLine(text, nil)
	line["uuid"] = id
	return s.p.send(line)
}

func (s *claudeSession) Rewind(string) error {
	return errors.New("Claude Code's CLI cannot take its conversation back to an earlier turn")
}

func (s *claudeSession) Interrupt() error {
	s.mu.Lock()
	s.stopping = true
	s.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_, err := s.control(ctx, map[string]any{"subtype": "interrupt"})
	return err
}

func (s *claudeSession) Set(p proto.ChatSetParams) error {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if p.Effort != "" {
		return errors.New("Claude Code's effort is set by the model and its settings, not while it runs")
	}
	if p.Model != "" {
		if _, err := s.control(ctx, map[string]any{"subtype": "set_model", "model": p.Model}); err != nil {
			return err
		}
		s.mu.Lock()
		s.info.Model = p.Model
		s.mu.Unlock()
	}
	mode, perm := "", p.Permission
	if p.PlanSet && p.Plan {
		mode = "plan"
	} else if perm != "" || p.PlanSet {
		if perm == "" {
			s.mu.Lock()
			perm = s.info.Permission
			s.mu.Unlock()
		}
		if perm == "" {
			perm = proto.ChatPermAsk
		}
		mode = claudeMode(perm)
		if mode == "" {
			return fmt.Errorf("Claude Code has no permission %q", perm)
		}
	}
	if mode != "" {
		if _, err := s.control(ctx, map[string]any{"subtype": "set_permission_mode", "mode": mode}); err != nil {
			return err
		}
		s.mu.Lock()
		plan := mode == "plan"
		s.info.Plan = &plan
		if perm != "" {
			s.info.Permission = perm
		}
		in := s.info
		s.mu.Unlock()
		s.ev.emit(Event{Info: &Info{Permission: in.Permission, Plan: in.Plan}})
	}
	return nil
}

// Answer answers what can_use_tool asked: an approval, a question or a
// plan.
func (s *claudeSession) Answer(item string, a proto.ChatAnswer) error {
	s.mu.Lock()
	ask, ok := s.asks[item]
	delete(s.asks, item)
	s.mu.Unlock()
	if !ok {
		return fmt.Errorf("%s is not waiting for an answer", item)
	}
	var resp map[string]any
	switch ask.tool {
	case "AskUserQuestion":
		resp = s.questionAnswer(ask, a)
	case "ExitPlanMode":
		resp = s.planAnswer(ask, a)
	default:
		switch {
		case a.Option == "allow" || a.Option == "always":
			resp = map[string]any{"behavior": "allow", "updatedInput": ask.input}
			if a.Option == "always" && len(ask.rule) > 0 {
				resp["updatedPermissions"] = ask.rule
			}
		default:
			msg := "The person denied this."
			if a.Reason != "" {
				msg += " They said: " + a.Reason
			}
			resp = map[string]any{"behavior": "deny", "message": msg}
		}
	}
	return s.p.send(map[string]any{"type": "control_response",
		"response": map[string]any{"subtype": "success", "request_id": ask.request, "response": resp}})
}

// questionAnswer allows AskUserQuestion with the answers in its input,
// question by question, as the SDK hands them over.
func (s *claudeSession) questionAnswer(ask claudeAsk, a proto.ChatAnswer) map[string]any {
	if a.Skipped {
		return map[string]any{"behavior": "deny", "message": "The person skipped these questions."}
	}
	var in map[string]any
	_ = json.Unmarshal(ask.input, &in)
	if in == nil {
		in = map[string]any{}
	}
	qs, _ := in["questions"].([]any)
	answers := map[string]any{}
	for i, q := range qs {
		qm, _ := q.(map[string]any)
		text, _ := qm["question"].(string)
		if i >= len(a.Answers) || text == "" {
			continue
		}
		ans := a.Answers[i]
		parts := append([]string{}, ans.Choices...)
		if ans.Text != "" {
			parts = append(parts, ans.Text)
		}
		answers[text] = strings.Join(parts, ", ")
	}
	in["answers"] = answers
	return map[string]any{"behavior": "allow", "updatedInput": in}
}

// The ways a proposed plan is answered.
const (
	PlanBuildAsk   = "build_ask"
	PlanBuildEdits = "build_accept_edits"
	PlanBuildAuto  = "build_auto"
	PlanKeep       = "keep_planning"
)

// planAnswer builds the plan — leaving plan mode for the permission
// chosen — or keeps planning, with what the person said.
func (s *claudeSession) planAnswer(ask claudeAsk, a proto.ChatAnswer) map[string]any {
	perm := map[string]string{PlanBuildAsk: proto.ChatPermAsk, PlanBuildEdits: proto.ChatPermAcceptEdits, PlanBuildAuto: proto.ChatPermAuto}[a.Option]
	if perm == "" {
		msg := "Keep planning."
		if a.Reason != "" {
			msg += " " + a.Reason
		}
		return map[string]any{"behavior": "deny", "message": msg}
	}
	go func() { _ = s.Set(proto.ChatSetParams{Permission: perm, PlanSet: true}) }()
	return map[string]any{"behavior": "allow", "updatedInput": ask.input}
}

// ---- what claude says ----

type claudeLine struct {
	Type      string          `json:"type"`
	Subtype   string          `json:"subtype"`
	SessionID string          `json:"session_id"`
	Parent    *string         `json:"parent_tool_use_id"`
	Message   json.RawMessage `json:"message"`
	Event     json.RawMessage `json:"event"`
	RequestID string          `json:"request_id"`
	Request   json.RawMessage `json:"request"`
	Response  json.RawMessage `json:"response"`
	// init
	Model          string `json:"model"`
	PermissionMode string `json:"permissionMode"`
	// "none" signed in to a plan; the key's source on an API key.
	APIKeySource string `json:"apiKeySource"`
	// a message given back (--replay-user-messages)
	UUID     string `json:"uuid"`
	IsReplay bool   `json:"isReplay"`
	// result: the turn's model calls (the last one's input is the context
	// it ended with) and each model's window
	Usage      claudeUsage                 `json:"usage"`
	ModelUsage map[string]claudeModelUsage `json:"modelUsage"`
	// a tool's result in full, on the user message carrying it: a Task's
	// totalTokens
	ToolUseResult json.RawMessage `json:"tool_use_result"`
	DurationMS    int64           `json:"duration_ms"`
	Cost          float64         `json:"total_cost_usd"`
	IsError       bool            `json:"is_error"`
	Result        string          `json:"result"`
}

type claudeBlock struct {
	Type      string          `json:"type"`
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Text      string          `json:"text"`
	Thinking  string          `json:"thinking"`
	Input     json.RawMessage `json:"input"`
	ToolUseID string          `json:"tool_use_id"`
	Content   json.RawMessage `json:"content"`
	IsError   bool            `json:"is_error"`
}

func (s *claudeSession) read() {
	for b := range s.p.lines {
		var l claudeLine
		if json.Unmarshal(b, &l) != nil {
			s.ev.emit(Event{Problem: "a line Claude Code sent was not JSON: " + clip(string(b), 200)})
			continue
		}
		s.line(l)
	}
	// Whatever was open ends with the agent.
	s.mu.Lock()
	running := s.turn
	s.turn = false
	s.mu.Unlock()
	if running {
		s.ev.emit(Event{Ended: &proto.ChatTurnEnd{Stop: proto.ChatStopAgentEnded, Error: "Claude Code exited mid-turn"}})
	}
}

func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return cutUTF8(s, n) + "…"
}

func (s *claudeSession) parent(l claudeLine) string {
	if l.Parent == nil {
		return ""
	}
	return *l.Parent
}

func (s *claudeSession) line(l claudeLine) {
	switch l.Type {
	case "system":
		if l.Subtype == "init" {
			info := Info{Session: l.SessionID, Model: l.Model, Permission: conchMode(l.PermissionMode)}
			if l.PermissionMode != "" {
				plan := l.PermissionMode == "plan"
				info.Plan = &plan
			}
			s.mu.Lock()
			if l.APIKeySource != "" {
				s.onPlan = l.APIKeySource == "none"
			}
			if info.Session != "" {
				s.info.Session = info.Session
			}
			if info.Model != "" {
				s.info.Model = info.Model
			}
			if info.Permission != "" {
				s.info.Permission = info.Permission
			}
			if info.Plan != nil {
				s.info.Plan = info.Plan
			}
			s.mu.Unlock()
			s.ev.emit(Event{Info: &info})
		}
	case "stream_event":
		s.streamEvent(l)
	case "assistant":
		s.assistant(l)
	case "user":
		if l.IsReplay {
			s.mu.Lock()
			took := s.steers[l.UUID]
			delete(s.steers, l.UUID)
			s.mu.Unlock()
			if took {
				s.ev.emit(Event{Took: true})
			}
			return
		}
		s.toolResults(l)
	case "result":
		s.result(l)
	case "control_request":
		s.controlRequest(l)
	case "control_response":
		var r struct {
			Subtype   string          `json:"subtype"`
			RequestID string          `json:"request_id"`
			Response  json.RawMessage `json:"response"`
			Error     string          `json:"error"`
		}
		if json.Unmarshal(l.Response, &r) != nil {
			return
		}
		s.mu.Lock()
		ch := s.pending[r.RequestID]
		delete(s.pending, r.RequestID)
		s.mu.Unlock()
		if ch != nil {
			ch <- claudeResponse{ok: r.Subtype == "success", err: r.Error, body: r.Response}
		}
	case "control_cancel_request":
		// The CLI gave up on a question it asked: settled, not answered.
		s.mu.Lock()
		for id, a := range s.asks {
			if a.request == l.RequestID {
				delete(s.asks, id)
				s.mu.Unlock()
				s.settle(id)
				return
			}
		}
		s.mu.Unlock()
	}
}

// begin notes a turn the agent began on its own account: a steered
// message it took as a turn of its own.
func (s *claudeSession) beginLocked() bool {
	if s.turn {
		return false
	}
	s.turn, s.started, s.stopping = true, time.Now(), false
	s.files = map[string]bool{}
	return true
}

func (s *claudeSession) streamEvent(l claudeLine) {
	var e struct {
		Type         string      `json:"type"`
		Index        int         `json:"index"`
		ContentBlock claudeBlock `json:"content_block"`
		Delta        struct {
			Type     string `json:"type"`
			Text     string `json:"text"`
			Thinking string `json:"thinking"`
		} `json:"delta"`
	}
	if json.Unmarshal(l.Event, &e) != nil {
		return
	}
	s.mu.Lock()
	began := s.beginLocked()
	var out *proto.ChatItem
	switch e.Type {
	case "content_block_start":
		kind := map[string]string{"text": proto.ChatKindAssistant, "thinking": proto.ChatKindReasoning}[e.ContentBlock.Type]
		if kind != "" {
			it := &proto.ChatItem{ID: s.ids.next(kind[:1]), Kind: kind, Parent: s.parent(l), Time: time.Now(), Partial: true}
			s.blocks[e.Index] = it
		}
	case "content_block_delta":
		if it := s.blocks[e.Index]; it != nil {
			it.Text += e.Delta.Text + e.Delta.Thinking
			c := *it
			out = &c
		}
	case "message_start":
		s.blocks = map[int]*proto.ChatItem{}
	}
	s.mu.Unlock()
	if began {
		s.ev.emit(Event{Started: true})
	}
	if out != nil {
		s.ev.item(*out)
	}
}

// assistant is a whole message: its text final, its tool calls begun.
func (s *claudeSession) assistant(l claudeLine) {
	var m struct {
		Content []claudeBlock `json:"content"`
		Usage   struct {
			Input       int64 `json:"input_tokens"`
			CacheRead   int64 `json:"cache_read_input_tokens"`
			CacheCreate int64 `json:"cache_creation_input_tokens"`
			Output      int64 `json:"output_tokens"`
		} `json:"usage"`
	}
	if json.Unmarshal(l.Message, &m) != nil {
		return
	}
	s.mu.Lock()
	began := s.beginLocked()
	// A subagent's message: what it has used so far, on its card.
	var spent *proto.ChatItem
	if sub := s.tools[s.parent(l)]; sub != nil && sub.Kind == proto.ChatKindSubagent {
		if n := m.Usage.Input + m.Usage.CacheRead + m.Usage.CacheCreate + m.Usage.Output; n > 0 {
			tc := *sub.Tool
			tc.Tokens = n
			sub.Tool = &tc
			c := *sub
			spent = &c
		}
	}
	streamed := map[string][]*proto.ChatItem{}
	for i := 0; i < 64; i++ {
		if it := s.blocks[i]; it != nil {
			streamed[it.Kind] = append(streamed[it.Kind], it)
		}
	}
	s.blocks = map[int]*proto.ChatItem{}
	var out []proto.ChatItem
	for _, b := range m.Content {
		switch b.Type {
		case "text", "thinking":
			kind := proto.ChatKindAssistant
			text := b.Text
			if b.Type == "thinking" {
				kind, text = proto.ChatKindReasoning, b.Thinking
			}
			if strings.TrimSpace(text) == "" {
				continue
			}
			// The item the text streamed into, now final.
			id := s.ids.next(kind[:1])
			if q := streamed[kind]; len(q) > 0 {
				id, streamed[kind] = q[0].ID, q[1:]
			}
			out = append(out, proto.ChatItem{ID: id, Kind: kind, Text: text, Parent: s.parent(l), Time: time.Now()})
		case "tool_use":
			out = append(out, s.toolUseLocked(b, s.parent(l))...)
		}
	}
	s.mu.Unlock()
	if began {
		s.ev.emit(Event{Started: true})
	}
	for _, it := range out {
		s.ev.item(it)
	}
	if spent != nil {
		s.ev.item(*spent)
	}
}

// toolUseLocked is a tool call as items: the call, and the card its kind
// gets — a diff for an edit, the todo list for TodoWrite, a subagent for
// Task.
func (s *claudeSession) toolUseLocked(b claudeBlock, parent string) []proto.ChatItem {
	var in map[string]any
	_ = json.Unmarshal(b.Input, &in)
	str := func(k string) string { v, _ := in[k].(string); return v }
	now := time.Now()
	if b.Name == "TodoWrite" {
		if s.todos == "" {
			s.todos = s.ids.next("todos")
		}
		it := proto.ChatItem{ID: s.todos, Kind: proto.ChatKindTodos, Time: now, Todos: []proto.ChatTodo{}}
		todos, _ := in["todos"].([]any)
		for _, t := range todos {
			tm, _ := t.(map[string]any)
			text, _ := tm["content"].(string)
			st, _ := tm["status"].(string)
			it.Todos = append(it.Todos, proto.ChatTodo{Text: text, Status: st})
		}
		return []proto.ChatItem{it}
	}
	kind := proto.ChatKindTool
	if b.Name == "Task" || b.Name == "Agent" {
		kind = proto.ChatKindSubagent
	}
	tc := &proto.ChatToolCall{Name: b.Name, Kind: toolKind(b.Name), Title: toolTitle(b.Name, in), Input: string(b.Input),
		Status: "running", Started: now}
	it := &proto.ChatItem{ID: b.ID, Kind: kind, Parent: parent, Time: now, Tool: tc}
	if kind == proto.ChatKindSubagent {
		it.Text = str("description")
	}
	if it.ID == "" {
		it.ID = s.ids.next("t")
	}
	s.tools[it.ID] = it
	out := []proto.ChatItem{*it}
	switch b.Name {
	case "Edit":
		s.files[str("file_path")] = true
		d := Diff(str("file_path"), str("old_string"), str("new_string"), false)
		out = append(out, proto.ChatItem{ID: it.ID + ":diff", Kind: proto.ChatKindDiff, Parent: it.ID, Time: now, Diff: &d})
	case "Write":
		s.files[str("file_path")] = true
		d := Diff(str("file_path"), "", str("content"), false)
		out = append(out, proto.ChatItem{ID: it.ID + ":diff", Kind: proto.ChatKindDiff, Parent: it.ID, Time: now, Diff: &d})
	case "MultiEdit":
		s.files[str("file_path")] = true
		edits, _ := in["edits"].([]any)
		for i, e := range edits {
			em, _ := e.(map[string]any)
			o, _ := em["old_string"].(string)
			n, _ := em["new_string"].(string)
			d := Diff(str("file_path"), o, n, false)
			out = append(out, proto.ChatItem{ID: fmt.Sprintf("%s:diff:%d", it.ID, i), Kind: proto.ChatKindDiff, Parent: it.ID, Time: now, Diff: &d})
		}
	}
	return out
}

func toolKind(name string) string {
	switch name {
	case "Read", "NotebookRead", "LS":
		return "read"
	case "Edit", "Write", "MultiEdit", "NotebookEdit":
		return "edit"
	case "Bash", "BashOutput", "KillShell":
		return "execute"
	case "Grep", "Glob":
		return "search"
	case "WebFetch", "WebSearch":
		return "fetch"
	case "Task", "Agent":
		return "subagent"
	}
	return "other"
}

func toolTitle(name string, in map[string]any) string {
	for _, k := range []string{"command", "file_path", "pattern", "url", "query", "description", "path"} {
		if v, ok := in[k].(string); ok && v != "" {
			return name + " " + clip(oneLine(v), 200)
		}
	}
	return name
}

func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }

// toolResults are what the tools said, in a user message.
func (s *claudeSession) toolResults(l claudeLine) {
	var m struct {
		Content json.RawMessage `json:"content"`
	}
	if json.Unmarshal(l.Message, &m) != nil {
		return
	}
	var blocks []claudeBlock
	if json.Unmarshal(m.Content, &blocks) != nil {
		return // a message of the person's, replayed: the host has it
	}
	s.mu.Lock()
	var out []proto.ChatItem
	for _, b := range blocks {
		if b.Type != "tool_result" {
			continue
		}
		it := s.tools[b.ToolUseID]
		if it == nil {
			continue
		}
		tc := *it.Tool
		tc.Output = resultText(b.Content)
		tc.Status, tc.Ended = "completed", time.Now()
		if b.IsError {
			tc.Status = "failed"
		}
		if it.Kind == proto.ChatKindSubagent {
			var r struct {
				TotalTokens int64 `json:"totalTokens"`
			}
			if json.Unmarshal(l.ToolUseResult, &r) == nil && r.TotalTokens > 0 {
				tc.Tokens = r.TotalTokens
			}
		}
		it.Tool = &tc
		delete(s.tools, b.ToolUseID)
		out = append(out, *it)
	}
	s.mu.Unlock()
	for _, it := range out {
		s.ev.item(it)
	}
}

func resultText(raw json.RawMessage) string {
	var str string
	if json.Unmarshal(raw, &str) == nil {
		return str
	}
	var blocks []claudeBlock
	if json.Unmarshal(raw, &blocks) != nil {
		return ""
	}
	var parts []string
	for _, b := range blocks {
		if b.Type == "text" {
			parts = append(parts, b.Text)
		} else if b.Type != "" {
			parts = append(parts, "["+b.Type+"]")
		}
	}
	return strings.Join(parts, "\n")
}

type claudeUsage struct {
	Iterations []struct {
		Input       int64 `json:"input_tokens"`
		CacheRead   int64 `json:"cache_read_input_tokens"`
		CacheCreate int64 `json:"cache_creation_input_tokens"`
	} `json:"iterations"`
}

type claudeModelUsage struct {
	ContextWindow int64 `json:"contextWindow"`
}

// contextUsed is how full the context is after the turn, 0 to 1: the last
// model call's whole input against the widest window among the models it
// used; 0 when the result does not say.
func contextUsed(u claudeUsage, models map[string]claudeModelUsage) float64 {
	if len(u.Iterations) == 0 {
		return 0
	}
	last := u.Iterations[len(u.Iterations)-1]
	var window int64
	for _, m := range models {
		window = max(window, m.ContextWindow)
	}
	if window <= 0 {
		return 0
	}
	return min(float64(last.Input+last.CacheRead+last.CacheCreate)/float64(window), 1)
}

func (s *claudeSession) result(l claudeLine) {
	if c := contextUsed(l.Usage, l.ModelUsage); c > 0 {
		s.ev.emit(Event{Info: &Info{Context: c}})
	}
	s.mu.Lock()
	if !s.turn {
		s.mu.Unlock()
		return
	}
	end := proto.ChatTurnEnd{DurationMS: l.DurationMS, Cost: l.Cost, Files: len(s.files), Stop: proto.ChatStopDone}
	if s.onPlan {
		// What it would cost at API prices: on a plan nobody pays it.
		end.Cost = 0
	}
	if end.DurationMS == 0 {
		end.DurationMS = time.Since(s.started).Milliseconds()
	}
	switch {
	case s.stopping:
		end.Stop = proto.ChatStopInterrupted
	case l.IsError || l.Subtype != "" && l.Subtype != "success":
		end.Stop, end.Error = proto.ChatStopFailed, l.Result
		if end.Error == "" {
			end.Error = l.Subtype
		}
	}
	s.turn, s.stopping = false, false
	s.tools = map[string]*proto.ChatItem{}
	s.mu.Unlock()
	s.ev.emit(Event{Ended: &end})
}

// controlRequest is the CLI asking: before a tool, mostly.
func (s *claudeSession) controlRequest(l claudeLine) {
	var r struct {
		Subtype     string            `json:"subtype"`
		ToolName    string            `json:"tool_name"`
		Input       json.RawMessage   `json:"input"`
		Suggestions []json.RawMessage `json:"permission_suggestions"`
		ToolUseID   string            `json:"tool_use_id"`
		Reason      string            `json:"decision_reason"`
		BlockedPath string            `json:"blocked_path"`
	}
	if json.Unmarshal(l.Request, &r) != nil || r.Subtype != "can_use_tool" {
		// Anything else it asks (a hook, an MCP message) conch does not
		// offer: said so, so the CLI does not wait for ever.
		_ = s.p.send(map[string]any{"type": "control_response", "response": map[string]any{
			"subtype": "error", "request_id": l.RequestID, "error": "conch does not answer " + r.Subtype}})
		return
	}
	var in map[string]any
	_ = json.Unmarshal(r.Input, &in)
	now := time.Now()
	s.mu.Lock()
	id := s.ids.next("ask")
	s.asks[id] = claudeAsk{request: l.RequestID, tool: r.ToolName, input: r.Input, rule: r.Suggestions}
	mode := s.info.Permission
	s.mu.Unlock()
	var it proto.ChatItem
	switch r.ToolName {
	case "AskUserQuestion":
		q := &proto.ChatQuestionAsk{}
		qs, _ := in["questions"].([]any)
		for i, x := range qs {
			qm, _ := x.(map[string]any)
			a := proto.ChatAsk{ID: strconv.Itoa(i)}
			a.Question, _ = qm["question"].(string)
			a.Header, _ = qm["header"].(string)
			a.Multi, _ = qm["multiSelect"].(bool)
			opts, _ := qm["options"].([]any)
			for _, o := range opts {
				om, _ := o.(map[string]any)
				c := proto.ChatChoice{}
				c.Label, _ = om["label"].(string)
				c.Description, _ = om["description"].(string)
				a.Options = append(a.Options, c)
			}
			q.Questions = append(q.Questions, a)
		}
		it = proto.ChatItem{ID: id, Kind: proto.ChatKindQuestion, Parent: r.ToolUseID, Time: now, Question: q}
	case "ExitPlanMode":
		plan, _ := in["plan"].(string)
		it = proto.ChatItem{ID: id, Kind: proto.ChatKindPlan, Parent: r.ToolUseID, Time: now, Text: plan,
			Approval: &proto.ChatApprovalAsk{Title: "Build this plan?", Options: []proto.ChatOption{
				{ID: PlanBuildAsk, Label: "Build it · Ask", Kind: proto.ChatAllowOnce},
				{ID: PlanBuildEdits, Label: "Build it · Accept edits", Kind: proto.ChatAllowOnce},
				{ID: PlanBuildAuto, Label: "Build it · Auto", Kind: proto.ChatAllowOnce},
				{ID: PlanKeep, Label: "Keep planning", Kind: proto.ChatRejectOnce},
			}}}
	default:
		ask := &proto.ChatApprovalAsk{Title: toolTitle(r.ToolName, in), Why: r.Reason}
		if v, ok := in["command"].(string); ok {
			ask.Detail = v
		} else if v, ok := in["file_path"].(string); ok {
			ask.Detail = v
		}
		if ask.Why == "" {
			ask.Why = "no rule allows " + r.ToolName
			if mode != "" {
				ask.Why += " in " + strings.ReplaceAll(mode, "_", " ") + " mode"
			}
		}
		if r.BlockedPath != "" {
			ask.Why += " (" + r.BlockedPath + ")"
		}
		ask.Options = []proto.ChatOption{{ID: "allow", Label: "Allow once", Kind: proto.ChatAllowOnce}}
		if rule := suggestedRule(r.Suggestions); rule != "" {
			ask.Options = append(ask.Options, proto.ChatOption{ID: "always", Label: "Always allow", Kind: proto.ChatAllowAlways, Rule: rule})
		}
		ask.Options = append(ask.Options, proto.ChatOption{ID: "deny", Label: "Deny", Kind: proto.ChatRejectOnce})
		it = proto.ChatItem{ID: id, Kind: proto.ChatKindApproval, Parent: r.ToolUseID, Time: now, Approval: ask}
	}
	s.ev.item(it)
}

// suggestedRule is the rule "always" would add, as Claude Code writes it.
func suggestedRule(sugs []json.RawMessage) string {
	for _, raw := range sugs {
		var sg struct {
			Type  string `json:"type"`
			Rules []struct {
				ToolName    string `json:"toolName"`
				RuleContent string `json:"ruleContent"`
			} `json:"rules"`
		}
		if json.Unmarshal(raw, &sg) != nil || sg.Type != "addRules" {
			continue
		}
		for _, r := range sg.Rules {
			if r.RuleContent == "" {
				return r.ToolName
			}
			return r.ToolName + "(" + r.RuleContent + ")"
		}
	}
	return ""
}

// settle says an item nobody answered is over.
func (s *claudeSession) settle(id string) { s.ev.emit(Event{Settled: id}) }
