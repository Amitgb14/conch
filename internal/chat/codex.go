package chat

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Amitgb14/conch/internal/proto"
)

// The codex backend: `codex app-server`, Codex's JSON-RPC over stdio —
// thread/start and thread/resume, turn/start, turn/steer and
// turn/interrupt, item/* as the turn goes, and approvals and questions as
// requests of the server's own. Read off the schema `codex app-server
// generate-ts` writes for codex-cli 0.171.0; an older codex is refused at
// start. Messages carry no "jsonrpc" member, as app-server's do not.

func init() { register("codex", startCodex) }

// CodexMinVersion is the oldest Codex this backend speaks to.
const CodexMinVersion = "0.171.0"

// codex's approval policy and sandbox, by conch's permission.
var codexPerms = map[string][2]string{
	proto.ChatPermAsk:         {"untrusted", "workspace-write"},
	proto.ChatPermAcceptEdits: {"on-request", "workspace-write"},
	proto.ChatPermAuto:        {"never", "workspace-write"},
	proto.ChatPermFull:        {"never", "danger-full-access"},
}

type codexMsg struct {
	ID     json.RawMessage `json:"id,omitempty"`
	Method string          `json:"method,omitempty"`
	Params json.RawMessage `json:"params,omitempty"`
	Result json.RawMessage `json:"result,omitempty"`
	Error  *struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	} `json:"error,omitempty"`
}

type codexSession struct {
	p   *proc
	ev  *events
	ids *ids

	mu      sync.Mutex
	info    Info
	next    int
	pending map[string]chan codexMsg
	asks    map[string]codexAsk // by item
	thread  string
	turn    string // the turn running, "" when none
	busy    bool   // a turn was asked for and has not ended
	text    map[string]*proto.ChatItem
	tools   map[string]*proto.ChatItem
	todos   string
	files   map[string]bool
	started time.Time
	why     string
	done    chan struct{}
}

type codexAsk struct {
	id     json.RawMessage
	method string
	qids   []string
}

func startCodex(ctx context.Context, o Options) (Session, error) {
	version := agentVersion(ctx, o.Argv, o.Env, o.Dir)
	if version == "" || !versionOK(version, CodexMinVersion) {
		return nil, &ErrTooOld{Agent: "Codex", Have: version, Want: CodexMinVersion}
	}
	// The subcommand straight after the program: conch's own flags for
	// Codex (its hooks, -c ...) are app-server's options too, and go
	// after it, as `codex app-server --help` has them.
	argv := append([]string{o.Argv[0], "app-server"}, o.Argv[1:]...)
	p, err := startProc(argv, o.Env, o.Dir)
	if err != nil {
		return nil, err
	}
	caps := proto.ChatCaps{Interrupt: true, Steer: true, SetModel: true, Subagents: true, Rewind: true, Fork: true,
		Efforts:     []string{"minimal", "low", "medium", "high", "xhigh"},
		Permissions: []string{proto.ChatPermAsk, proto.ChatPermAcceptEdits, proto.ChatPermAuto, proto.ChatPermFull}}
	whyNot(&caps, "plan", "conch does not set Codex's plan mode yet")
	whyNot(&caps, "compact", "conch cannot compact a Codex thread yet")
	perm := o.Permission
	if _, ok := codexPerms[perm]; !ok {
		perm = proto.ChatPermAsk
	}
	s := &codexSession{p: p, ev: newEvents(), ids: newIDs(), pending: map[string]chan codexMsg{}, asks: map[string]codexAsk{},
		text: map[string]*proto.ChatItem{}, tools: map[string]*proto.ChatItem{}, files: map[string]bool{}, done: make(chan struct{}),
		info: Info{Version: version, Model: o.Model, Effort: o.Effort, Permission: perm, Caps: &caps}}
	go s.read()
	go func() {
		<-p.done
		s.mu.Lock()
		s.why = p.exit
		for _, ch := range s.pending {
			close(ch)
		}
		s.pending = map[string]chan codexMsg{}
		busy := s.busy
		s.busy = false
		s.mu.Unlock()
		if busy {
			s.ev.emit(Event{Ended: &proto.ChatTurnEnd{Stop: proto.ChatStopAgentEnded, Error: "Codex exited mid-turn"}})
		}
		s.ev.end()
		close(s.done)
	}()
	ictx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	fail := func(err error) (Session, error) {
		p.close()
		return nil, err
	}
	if _, err := s.call(ictx, "initialize", map[string]any{"clientInfo": map[string]any{"name": "conch", "title": "conch", "version": proto.Version}, "capabilities": nil}); err != nil {
		return fail(fmt.Errorf("Codex did not start its app server: %w", err))
	}
	if err := p.send(map[string]any{"method": "initialized"}); err != nil {
		return fail(err)
	}
	pol := codexPerms[perm]
	params := map[string]any{"cwd": o.Dir, "approvalPolicy": pol[0], "sandbox": pol[1]}
	if o.Model != "" {
		params["model"] = o.Model
	}
	var res json.RawMessage
	if o.Resume != "" && o.Fork {
		// A new thread from the old one, through the turn named.
		params["threadId"] = o.Resume
		if o.ForkAt != "" {
			params["lastTurnId"] = o.ForkAt
		}
		res, err = s.call(ictx, "thread/fork", params)
		if err != nil {
			return fail(fmt.Errorf("thread %s was not forked: %w", o.Resume, err))
		}
	} else if o.Resume != "" {
		params["threadId"] = o.Resume
		params["excludeTurns"] = !o.Replay
		res, err = s.call(ictx, "thread/resume", params)
		if err != nil {
			return fail(fmt.Errorf("thread %s was not reopened: %w", o.Resume, err))
		}
	} else {
		res, err = s.call(ictx, "thread/start", params)
		if err != nil {
			return fail(fmt.Errorf("thread/start: %w", err))
		}
	}
	var r struct {
		Thread struct {
			ID    string `json:"id"`
			Turns []struct {
				Items []json.RawMessage `json:"items"`
			} `json:"turns"`
		} `json:"thread"`
		Model           string `json:"model"`
		ReasoningEffort string `json:"reasoningEffort"`
	}
	_ = json.Unmarshal(res, &r)
	if r.Thread.ID == "" {
		return fail(errors.New("Codex named no thread"))
	}
	s.mu.Lock()
	s.thread, s.info.Session = r.Thread.ID, r.Thread.ID
	if r.Model != "" {
		s.info.Model = r.Model
	}
	if r.ReasoningEffort != "" && s.info.Effort == "" {
		s.info.Effort = r.ReasoningEffort
	}
	s.mu.Unlock()
	if o.Replay {
		for _, t := range r.Thread.Turns {
			for _, raw := range t.Items {
				s.threadItem(raw, true, true)
			}
		}
	}
	return s, nil
}

func (s *codexSession) Info() Info {
	s.mu.Lock()
	defer s.mu.Unlock()
	in := s.info
	if in.Caps != nil {
		c := *in.Caps
		in.Caps = &c
	}
	return in
}

func (s *codexSession) Events() <-chan Event  { return s.ev.ch }
func (s *codexSession) Done() <-chan struct{} { return s.done }
func (s *codexSession) Close()                { s.p.close() }

func (s *codexSession) Why() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.why
}

func (s *codexSession) call(ctx context.Context, method string, params any) (json.RawMessage, error) {
	s.mu.Lock()
	s.next++
	id := strconv.Itoa(s.next)
	ch := make(chan codexMsg, 1)
	s.pending[id] = ch
	s.mu.Unlock()
	if err := s.p.send(map[string]any{"id": s.next, "method": method, "params": params}); err != nil {
		return nil, err
	}
	select {
	case m, ok := <-ch:
		if !ok {
			return nil, errors.New("the agent exited")
		}
		if m.Error != nil {
			return nil, errors.New(m.Error.Message)
		}
		return m.Result, nil
	case <-ctx.Done():
		s.mu.Lock()
		delete(s.pending, id)
		s.mu.Unlock()
		return nil, ctx.Err()
	}
}

func codexInput(text string, files []string) []any {
	return []any{map[string]any{"type": "text", "text": withFiles(text, files), "text_elements": []any{}}}
}

func (s *codexSession) Send(text string, files []string) error {
	s.mu.Lock()
	if s.busy {
		s.mu.Unlock()
		return errors.New("a turn is running")
	}
	s.busy, s.started = true, time.Now()
	s.files = map[string]bool{}
	pol := codexPerms[s.info.Permission]
	params := map[string]any{"threadId": s.thread, "input": codexInput(text, files), "approvalPolicy": pol[0]}
	if s.info.Model != "" {
		params["model"] = s.info.Model
	}
	if s.info.Effort != "" {
		params["effort"] = s.info.Effort
	}
	if pol[1] == "danger-full-access" {
		params["sandboxPolicy"] = map[string]any{"type": "dangerFullAccess"}
	}
	s.mu.Unlock()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		res, err := s.call(ctx, "turn/start", params)
		if err != nil {
			s.mu.Lock()
			busy := s.busy
			s.busy, s.turn = false, ""
			s.mu.Unlock()
			if busy {
				s.ev.emit(Event{Ended: &proto.ChatTurnEnd{Stop: proto.ChatStopFailed, Error: err.Error()}})
			}
			return
		}
		var r struct {
			Turn struct {
				ID string `json:"id"`
			} `json:"turn"`
		}
		if json.Unmarshal(res, &r) == nil && r.Turn.ID != "" {
			s.mu.Lock()
			if s.busy && s.turn == "" {
				s.turn = r.Turn.ID
			}
			s.mu.Unlock()
		}
	}()
	return nil
}

func (s *codexSession) Steer(text string) error {
	s.mu.Lock()
	thread, turn := s.thread, s.turn
	s.mu.Unlock()
	if turn == "" {
		return errors.New("no turn is running to steer")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	_, err := s.call(ctx, "turn/steer", map[string]any{"threadId": thread, "input": codexInput(text, nil), "expectedTurnId": turn})
	return err
}

// Rewind takes the thread back to before the turn Codex calls ref: its
// history only, the files being conch's to put back.
func (s *codexSession) Rewind(ref string) error {
	if ref == "" {
		return errors.New("Codex did not name that turn, so it cannot be rewound to")
	}
	s.mu.Lock()
	thread, busy := s.thread, s.busy
	s.mu.Unlock()
	if busy {
		return errors.New("stop the turn running first")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	_, err := s.call(ctx, "thread/revert", map[string]any{"threadId": thread, "beforeTurnId": ref})
	return err
}

func (s *codexSession) Interrupt() error {
	s.mu.Lock()
	thread, turn := s.thread, s.turn
	s.mu.Unlock()
	if turn == "" {
		return errors.New("no turn is running")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_, err := s.call(ctx, "turn/interrupt", map[string]any{"threadId": thread, "turnId": turn})
	return err
}

// Set changes what the next turn runs with: Codex takes the model, the
// effort and the approval policy with each turn/start.
func (s *codexSession) Set(p proto.ChatSetParams) error {
	if p.PlanSet {
		return errors.New("conch does not set Codex's plan mode yet")
	}
	if p.Permission != "" {
		if _, ok := codexPerms[p.Permission]; !ok {
			return fmt.Errorf("Codex has no permission %q", p.Permission)
		}
	}
	s.mu.Lock()
	if p.Model != "" {
		s.info.Model = p.Model
	}
	if p.Effort != "" {
		s.info.Effort = p.Effort
	}
	if p.Permission != "" {
		s.info.Permission = p.Permission
	}
	in := Info{Model: s.info.Model, Effort: s.info.Effort, Permission: s.info.Permission}
	s.mu.Unlock()
	s.ev.emit(Event{Info: &in})
	return nil
}

func (s *codexSession) Answer(item string, a proto.ChatAnswer) error {
	s.mu.Lock()
	ask, ok := s.asks[item]
	delete(s.asks, item)
	s.mu.Unlock()
	if !ok {
		return fmt.Errorf("%s is not waiting for an answer", item)
	}
	var result any
	if ask.method == "item/tool/requestUserInput" {
		answers := map[string]any{}
		for i, qid := range ask.qids {
			var picked []string
			if !a.Skipped && i < len(a.Answers) {
				picked = append(picked, a.Answers[i].Choices...)
				if a.Answers[i].Text != "" {
					picked = append(picked, a.Answers[i].Text)
				}
			}
			answers[qid] = map[string]any{"answers": append([]string{}, picked...)}
		}
		result = map[string]any{"answers": answers}
	} else {
		decision := map[string]string{"allow": "accept", "always": "acceptForSession", "deny": "decline"}[a.Option]
		if decision == "" {
			decision = "cancel"
		}
		result = map[string]any{"decision": decision}
	}
	return s.p.send(map[string]any{"id": ask.id, "result": result})
}

// ---- what codex says ----

func (s *codexSession) read() {
	for b := range s.p.lines {
		var m codexMsg
		if json.Unmarshal(b, &m) != nil {
			s.ev.emit(Event{Problem: "a line Codex sent was not JSON: " + clip(string(b), 200)})
			continue
		}
		switch {
		case m.Method == "" && len(m.ID) > 0:
			s.mu.Lock()
			key := strings.Trim(string(m.ID), `"`)
			ch := s.pending[key]
			delete(s.pending, key)
			s.mu.Unlock()
			if ch != nil {
				ch <- m
			}
		case len(m.ID) > 0:
			s.request(m)
		default:
			s.notification(m)
		}
	}
}

func (s *codexSession) notification(m codexMsg) {
	var p struct {
		TurnID string          `json:"turnId"`
		ItemID string          `json:"itemId"`
		Delta  string          `json:"delta"`
		Item   json.RawMessage `json:"item"`
		Turn   struct {
			ID         string `json:"id"`
			Status     string `json:"status"`
			DurationMS int64  `json:"durationMs"`
			Error      *struct {
				Message string `json:"message"`
			} `json:"error"`
		} `json:"turn"`
		Plan []struct {
			Step   string `json:"step"`
			Status string `json:"status"`
		} `json:"plan"`
		Message string `json:"message"`
	}
	_ = json.Unmarshal(m.Params, &p)
	switch m.Method {
	case "turn/started":
		s.mu.Lock()
		began := !s.busy
		s.busy, s.turn = true, p.Turn.ID
		if began {
			s.started = time.Now()
			s.files = map[string]bool{}
		}
		s.mu.Unlock()
		if began {
			s.ev.emit(Event{Started: true})
		}
	case "turn/completed":
		s.mu.Lock()
		if !s.busy {
			s.mu.Unlock()
			return
		}
		end := proto.ChatTurnEnd{DurationMS: p.Turn.DurationMS, Files: len(s.files), Stop: proto.ChatStopDone, Ref: p.Turn.ID}
		if end.DurationMS == 0 {
			end.DurationMS = time.Since(s.started).Milliseconds()
		}
		s.busy, s.turn = false, ""
		s.text = map[string]*proto.ChatItem{}
		s.tools = map[string]*proto.ChatItem{}
		s.mu.Unlock()
		switch p.Turn.Status {
		case "interrupted":
			end.Stop = proto.ChatStopInterrupted
		case "failed":
			end.Stop = proto.ChatStopFailed
		}
		if p.Turn.Error != nil {
			end.Error = p.Turn.Error.Message
		}
		s.ev.emit(Event{Ended: &end})
	case "item/started":
		s.threadItem(p.Item, false, false)
	case "item/completed":
		s.threadItem(p.Item, true, false)
	case "item/agentMessage/delta", "item/reasoning/summaryTextDelta", "item/reasoning/textDelta":
		kind := proto.ChatKindAssistant
		if m.Method != "item/agentMessage/delta" {
			kind = proto.ChatKindReasoning
		}
		s.mu.Lock()
		it := s.text[p.ItemID]
		if it == nil {
			it = &proto.ChatItem{ID: p.ItemID, Kind: kind, Time: time.Now()}
			s.text[p.ItemID] = it
		}
		it.Text += p.Delta
		c := *it
		s.mu.Unlock()
		c.Partial = true
		s.ev.item(c)
	case "item/commandExecution/outputDelta":
		s.mu.Lock()
		it := s.tools[p.ItemID]
		var c proto.ChatItem
		if it != nil {
			tc := *it.Tool
			tc.Output += p.Delta
			if len(tc.Output) > MaxOutput {
				tc.Output = tc.Output[len(tc.Output)-MaxOutput:]
			}
			it.Tool = &tc
			c = *it
		}
		s.mu.Unlock()
		if it != nil {
			c.Partial = true
			s.ev.item(c)
		}
	case "turn/plan/updated":
		s.mu.Lock()
		if s.todos == "" {
			s.todos = s.ids.next("todos")
		}
		it := proto.ChatItem{ID: s.todos, Kind: proto.ChatKindTodos, Time: time.Now(), Todos: []proto.ChatTodo{}}
		s.mu.Unlock()
		for _, st := range p.Plan {
			status := map[string]string{"inProgress": "in_progress", "completed": "completed"}[st.Status]
			if status == "" {
				status = "pending"
			}
			it.Todos = append(it.Todos, proto.ChatTodo{Text: st.Step, Status: status})
		}
		s.ev.item(it)
	case "error", "warning":
		if p.Message != "" {
			s.ev.emit(Event{Problem: p.Message})
		}
	case "serverRequest/resolved":
		var r struct {
			RequestID json.RawMessage `json:"requestId"`
		}
		_ = json.Unmarshal(m.Params, &r)
		s.mu.Lock()
		for id, a := range s.asks {
			if string(a.id) == string(r.RequestID) {
				delete(s.asks, id)
				s.mu.Unlock()
				s.ev.emit(Event{Settled: id})
				return
			}
		}
		s.mu.Unlock()
	}
}

func codexStatus(st string) string {
	switch st {
	case "completed":
		return "completed"
	case "failed", "declined":
		return "failed"
	}
	return "running"
}

// threadItem is one of Codex's items as conch's. done says it has
// completed; replay that it is history, reported once.
func (s *codexSession) threadItem(raw json.RawMessage, done, replay bool) {
	var it struct {
		Type             string            `json:"type"`
		ID               string            `json:"id"`
		Text             string            `json:"text"`
		Summary          []string          `json:"summary"`
		Content          []json.RawMessage `json:"content"`
		Command          string            `json:"command"`
		Status           string            `json:"status"`
		AggregatedOutput *string           `json:"aggregatedOutput"`
		Changes          []struct {
			Path string `json:"path"`
			Kind struct {
				Type string `json:"type"`
			} `json:"kind"`
			Diff string `json:"diff"`
		} `json:"changes"`
		Server string          `json:"server"`
		Tool   json.RawMessage `json:"tool"`
		Prompt string          `json:"prompt"`
	}
	if json.Unmarshal(raw, &it) != nil || it.ID == "" {
		return
	}
	now := time.Now()
	tool := func(name, kind, title string) proto.ChatItem {
		s.mu.Lock()
		defer s.mu.Unlock()
		t := s.tools[it.ID]
		if t == nil {
			t = &proto.ChatItem{ID: it.ID, Kind: proto.ChatKindTool, Time: now, Tool: &proto.ChatToolCall{Started: now}}
			s.tools[it.ID] = t
		}
		tc := *t.Tool
		tc.Name, tc.Kind, tc.Title, tc.Status = name, kind, title, codexStatus(it.Status)
		if done && tc.Status == "running" {
			tc.Status = "completed"
		}
		if it.AggregatedOutput != nil {
			tc.Output = *it.AggregatedOutput
		}
		if tc.Status != "running" {
			tc.Ended = now
		}
		t.Tool = &tc
		return *t
	}
	switch it.Type {
	case "userMessage":
		if !replay {
			return // the host wrote what it sent
		}
		var text []string
		for _, c := range it.Content {
			var u struct {
				Type, Text string
			}
			if json.Unmarshal(c, &u) == nil && u.Type == "text" {
				text = append(text, u.Text)
			}
		}
		s.ev.item(proto.ChatItem{ID: it.ID, Kind: proto.ChatKindUser, Time: now, Text: strings.Join(text, "\n")})
	case "agentMessage", "reasoning":
		if !done {
			return // its deltas say it as it comes
		}
		kind, text := proto.ChatKindAssistant, it.Text
		if it.Type == "reasoning" {
			kind, text = proto.ChatKindReasoning, strings.Join(it.Summary, "\n\n")
		}
		s.mu.Lock()
		delete(s.text, it.ID)
		s.mu.Unlock()
		if strings.TrimSpace(text) != "" {
			s.ev.item(proto.ChatItem{ID: it.ID, Kind: kind, Time: now, Text: text})
		}
	case "commandExecution":
		s.ev.item(tool("shell", "execute", it.Command))
	case "fileChange":
		var paths []string
		for _, c := range it.Changes {
			paths = append(paths, c.Path)
		}
		t := tool("apply_patch", "edit", "Edit "+strings.Join(paths, ", "))
		s.ev.item(t)
		if done {
			s.mu.Lock()
			for _, p := range paths {
				s.files[p] = true
			}
			s.mu.Unlock()
		}
		for i, c := range it.Changes {
			d := unifiedDiff(c.Path, c.Diff)
			d.Created = c.Kind.Type == "add"
			s.ev.item(proto.ChatItem{ID: fmt.Sprintf("%s:diff:%d", it.ID, i), Kind: proto.ChatKindDiff, Parent: it.ID, Time: now, Diff: &d})
		}
	case "mcpToolCall", "dynamicToolCall":
		var name string
		_ = json.Unmarshal(it.Tool, &name)
		if it.Server != "" {
			name = it.Server + "." + name
		}
		s.ev.item(tool(name, "other", name))
	case "webSearch":
		s.ev.item(tool("web_search", "fetch", "Web search"))
	case "collabAgentToolCall":
		t := tool("agent", "subagent", "Subagent")
		t.Kind, t.Text = proto.ChatKindSubagent, it.Prompt
		s.ev.item(t)
	case "plan":
		if done {
			s.ev.item(proto.ChatItem{ID: it.ID, Kind: proto.ChatKindPlan, Time: now, Text: it.Text})
		}
	case "contextCompaction":
		if done {
			s.ev.item(proto.ChatItem{ID: it.ID, Kind: proto.ChatKindNote, Time: now, Text: "The conversation was compacted."})
		}
	}
}

// unifiedDiff is a unified diff's hunks as a card.
func unifiedDiff(path, diff string) proto.ChatFileDiff {
	d := proto.ChatFileDiff{Path: path}
	var cur strings.Builder
	flush := func() {
		if cur.Len() > 0 {
			d.Hunks = append(d.Hunks, cur.String())
			cur.Reset()
		}
	}
	for _, l := range strings.Split(strings.TrimSuffix(diff, "\n"), "\n") {
		switch {
		case strings.HasPrefix(l, "@@"):
			flush()
		case strings.HasPrefix(l, "+++"), strings.HasPrefix(l, "---"), strings.HasPrefix(l, "diff "), strings.HasPrefix(l, "index "):
			continue
		case strings.HasPrefix(l, "+"):
			d.Added++
		case strings.HasPrefix(l, "-"):
			d.Removed++
		}
		if cur.Len() > 0 || strings.HasPrefix(l, "@@") {
			cur.WriteString(l + "\n")
		}
	}
	flush()
	return d
}

// request is the server asking conch: an approval or a question become
// items; anything else is refused, so it does not wait for ever.
func (s *codexSession) request(m codexMsg) {
	var p struct {
		ItemID    string `json:"itemId"`
		Reason    string `json:"reason"`
		Command   string `json:"command"`
		Cwd       string `json:"cwd"`
		GrantRoot string `json:"grantRoot"`
		Questions []struct {
			ID       string `json:"id"`
			Header   string `json:"header"`
			Question string `json:"question"`
			IsOther  bool   `json:"isOther"`
			Options  []struct {
				Label       string `json:"label"`
				Description string `json:"description"`
			} `json:"options"`
		} `json:"questions"`
	}
	_ = json.Unmarshal(m.Params, &p)
	now := time.Now()
	s.mu.Lock()
	id := s.ids.next("ask")
	perm := s.info.Permission
	s.mu.Unlock()
	why := p.Reason
	if why == "" {
		why = "Codex asks in " + strings.ReplaceAll(perm, "_", " ") + " mode"
	}
	options := []proto.ChatOption{
		{ID: "allow", Label: "Allow once", Kind: proto.ChatAllowOnce},
		{ID: "always", Label: "Allow for this session", Kind: proto.ChatAllowAlways},
		{ID: "deny", Label: "Deny", Kind: proto.ChatRejectOnce},
	}
	var item proto.ChatItem
	switch m.Method {
	case "item/commandExecution/requestApproval":
		item = proto.ChatItem{ID: id, Kind: proto.ChatKindApproval, Parent: p.ItemID, Time: now,
			Approval: &proto.ChatApprovalAsk{Title: "Run " + clip(oneLine(p.Command), 200), Detail: p.Command, Why: why, Options: options}}
	case "item/fileChange/requestApproval":
		title := "Change files"
		if p.GrantRoot != "" {
			title = "Write under " + p.GrantRoot
		}
		item = proto.ChatItem{ID: id, Kind: proto.ChatKindApproval, Parent: p.ItemID, Time: now,
			Approval: &proto.ChatApprovalAsk{Title: title, Why: why, Options: options}}
	case "item/tool/requestUserInput":
		q := &proto.ChatQuestionAsk{}
		var qids []string
		for _, x := range p.Questions {
			a := proto.ChatAsk{ID: x.ID, Header: x.Header, Question: x.Question}
			for _, o := range x.Options {
				a.Options = append(a.Options, proto.ChatChoice{Label: o.Label, Description: o.Description})
			}
			q.Questions = append(q.Questions, a)
			qids = append(qids, x.ID)
		}
		s.mu.Lock()
		s.asks[id] = codexAsk{id: m.ID, method: m.Method, qids: qids}
		s.mu.Unlock()
		s.ev.item(proto.ChatItem{ID: id, Kind: proto.ChatKindQuestion, Parent: p.ItemID, Time: now, Question: q})
		return
	default:
		_ = s.p.send(map[string]any{"id": m.ID, "error": map[string]any{"code": -32601, "message": "conch does not answer " + m.Method}})
		return
	}
	s.mu.Lock()
	s.asks[id] = codexAsk{id: m.ID, method: m.Method}
	s.mu.Unlock()
	s.ev.item(item)
}
