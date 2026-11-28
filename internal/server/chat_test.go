package server_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Amitgb14/conch/internal/client"
	"github.com/Amitgb14/conch/internal/proto"
)

var (
	toolMu   sync.Mutex
	toolBins = map[string]string{}
)

// buildTool builds internal/tools/NAME, once.
func buildTool(t *testing.T, name string) string {
	t.Helper()
	toolMu.Lock()
	defer toolMu.Unlock()
	if b, ok := toolBins[name]; ok {
		return b
	}
	dir, err := os.MkdirTemp("", name)
	if err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(dir, name)
	_, file, _, _ := runtime.Caller(0)
	cmd := exec.Command("go", "build", "-o", bin, ".")
	cmd.Dir = filepath.Join(filepath.Dir(file), "..", "tools", name)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build %s: %v: %s", name, err, out)
	}
	toolBins[name] = bin
	return bin
}

// chatView is a client's copy of a chat, kept from chat.batch events.
type chatView struct {
	mu    sync.Mutex
	epoch string
	seq   int64
	items map[string]proto.ChatItem
	order []string
	state proto.ChatState
	queue []proto.ChatQueued
}

func (v *chatView) apply(b proto.ChatBatch) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if b.Reset {
		v.items, v.order = map[string]proto.ChatItem{}, nil
	}
	if v.items == nil {
		v.items = map[string]proto.ChatItem{}
	}
	v.epoch, v.seq = b.Epoch, b.Seq
	for _, it := range b.Items {
		old, ok := v.items[it.ID]
		if !ok {
			v.order = append(v.order, it.ID)
		}
		if !ok || it.Ver >= old.Ver {
			v.items[it.ID] = it
		}
	}
	if b.State != nil {
		v.state = *b.State
	}
	if b.QueueSet {
		v.queue = b.Queue
	}
}

func (v *chatView) find(f func(proto.ChatItem) bool) (proto.ChatItem, bool) {
	v.mu.Lock()
	defer v.mu.Unlock()
	for _, id := range v.order {
		if f(v.items[id]) {
			return v.items[id], true
		}
	}
	return proto.ChatItem{}, false
}

func (v *chatView) st() proto.ChatState {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.state
}

func (v *chatView) q() []proto.ChatQueued {
	v.mu.Lock()
	defer v.mu.Unlock()
	return append([]proto.ChatQueued{}, v.queue...)
}

// subscribeChat subscribes c to pane id's chat and keeps a view of it.
func subscribeChat(t *testing.T, c *client.Client, id string) *chatView {
	t.Helper()
	v := &chatView{}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var b proto.ChatBatch
	if err := c.Call(ctx, proto.MethodChatSubscribe, proto.ChatSubscribeParams{ID: id}, &b); err != nil {
		t.Fatal(err)
	}
	v.apply(b)
	go func() {
		for m := range c.Events {
			if m.Event != proto.EventChatBatch {
				continue
			}
			var b proto.ChatBatch
			if json.Unmarshal(m.Data, &b) == nil && b.ID == id {
				v.apply(b)
			}
		}
	}()
	return v
}

func waitChat(t *testing.T, what string, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func hasText(v *chatView, text string) func() bool {
	return func() bool {
		_, ok := v.find(func(it proto.ChatItem) bool { return it.Text == text })
		return ok
	}
}

func dialAgain(t *testing.T, dir string) *client.Client {
	t.Helper()
	c, err := client.Dial(filepath.Join(dir, "s.sock"), "second")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	return c
}

func chatServer(t *testing.T) (*client.Client, string, string) {
	t.Helper()
	t.Setenv("CONCH_SOCKET", "")
	t.Setenv("CONCH_PANE_ID", "")
	t.Setenv("CONCH_TOKEN", "")
	fake := buildTool(t, "acpfake")
	data := t.TempDir()
	c, dir := startServerWithAgents(t, map[string]string{
		"fake": fmt.Sprintf("agent = \"fake\"\nlabel = \"Fake ACP\"\n[acp]\ncommand = %q\nenv = [\"ACPFAKE_DIR=%s\"]\n", fake, data),
	})
	t.Setenv("CONCH_HOME", dir)
	return c, dir, t.TempDir()
}

func chatCall(t *testing.T, c *client.Client, method string, params, out any) error {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	return c.Call(ctx, method, params, out)
}

// TestChatSessionEndToEnd: a Chat session in a real pane — conch chat
// as its program, an ACP agent behind it — sent to, queued, stopped,
// resumed, and answered from two clients at once, the first answer
// winning.
func TestChatSessionEndToEnd(t *testing.T) {
	c, dir, cwd := chatServer(t)
	var info proto.PaneInfo
	if err := chatCall(t, c, proto.MethodPaneCreate, proto.PaneCreateParams{Agent: "fake", Chat: true, Cwd: cwd, Cols: 100, Rows: 30}, &info); err != nil {
		t.Fatal(err)
	}
	if !info.Chat || !strings.Contains(strings.Join(info.Command, " "), " chat -agent fake ") {
		t.Fatalf("%+v", info)
	}
	v := subscribeChat(t, c, info.ID)
	waitChat(t, "the host to attach", func() bool { st := v.st(); return st.Attached && st.State == proto.ChatIdle })
	st := v.st()
	if st.Agent != "fake" || st.Backend != "acp" || st.Session == "" || st.Caps.Steer || st.Caps.Why["steer"] == "" {
		t.Fatalf("%+v", st)
	}

	// A message, and its answer.
	var sent proto.ChatSendResult
	if err := chatCall(t, c, proto.MethodChatSend, proto.ChatSendParams{ID: info.ID, Text: "hello"}, &sent); err != nil || sent.Done != "sent" {
		t.Fatal(sent, err)
	}
	waitChat(t, "the turn's end", func() bool {
		_, ok := v.find(func(it proto.ChatItem) bool { return it.Kind == proto.ChatKindTurn })
		return ok
	})
	if u, _ := v.find(func(it proto.ChatItem) bool { return it.Kind == proto.ChatKindUser }); u.Text != "hello" || u.Turn != 1 {
		t.Fatalf("%+v", u)
	}
	matches, _ := filepath.Glob(filepath.Join(dir, "chats", "fake-*.jsonl"))
	if len(matches) != 1 {
		t.Fatalf("journal: %v", matches)
	}

	// Steering an agent that cannot be steered is refused, and says why.
	err := chatCall(t, c, proto.MethodChatSend, proto.ChatSendParams{ID: info.ID, Text: "x", Dispatch: proto.ChatDispatchSteer}, nil)
	if err == nil || !strings.Contains(err.Error(), "running turn") {
		t.Fatalf("steer: %v", err)
	}
	if err := chatCall(t, c, proto.MethodChatSet, proto.ChatSetParams{ID: info.ID, Model: "m"}, nil); err == nil {
		t.Fatal("a model change taken by an agent that cannot")
	}

	// While it works a second message is queued; Stop pauses the queue;
	// Resume sends it.
	waitChat(t, "idle", func() bool { return v.st().State == proto.ChatIdle })
	if err := chatCall(t, c, proto.MethodChatSend, proto.ChatSendParams{ID: info.ID, Text: "slow"}, &sent); err != nil || sent.Done != "sent" {
		t.Fatal(sent, err)
	}
	if err := chatCall(t, c, proto.MethodChatSend, proto.ChatSendParams{ID: info.ID, Text: "after", By: "iPhone"}, &sent); err != nil || sent.Done != "queued" {
		t.Fatal(sent, err)
	}
	if err := chatCall(t, c, proto.MethodChatSend, proto.ChatSendParams{ID: info.ID, Text: "x", Dispatch: proto.ChatDispatchNow}, nil); err == nil {
		t.Fatal("sent now while the agent works")
	}
	waitChat(t, "the queue", func() bool { q := v.q(); return len(q) == 1 && q[0].By == "iPhone" })
	waitChat(t, "working", func() bool { return v.st().State == proto.ChatWorking })
	if err := chatCall(t, c, proto.MethodChatInterrupt, proto.ChatInterruptParams{ID: info.ID}, nil); err != nil {
		t.Fatal(err)
	}
	waitChat(t, "paused", func() bool { st := v.st(); return st.Paused && st.State == proto.ChatIdle })
	time.Sleep(200 * time.Millisecond)
	if len(v.q()) != 1 {
		t.Fatal("a paused queue was sent")
	}
	var q []proto.ChatQueued
	if err := chatCall(t, c, proto.MethodChatQueueResume, proto.ChatQueueParams{ID: info.ID}, &q); err != nil {
		t.Fatal(err)
	}
	waitChat(t, "the queued message's answer", hasText(v, "you said: after"))
	if len(v.q()) != 0 || v.st().Paused {
		t.Fatal(v.q(), v.st())
	}

	// An approval, answered from two clients at once: one wins.
	waitChat(t, "idle", func() bool { return v.st().State == proto.ChatIdle })
	chatCall(t, c, proto.MethodChatSend, proto.ChatSendParams{ID: info.ID, Text: "perm"}, nil)
	waitChat(t, "blocked", func() bool { return v.st().State == proto.ChatBlocked })
	ask, _ := v.find(func(it proto.ChatItem) bool { return it.Kind == proto.ChatKindApproval })
	other := dialAgain(t, dir)
	var wg sync.WaitGroup
	errs := make([]error, 2)
	for i, cl := range []*client.Client{c, other} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs[i] = chatCall(t, cl, proto.MethodChatAnswer, proto.ChatAnswerParams{ID: info.ID, Item: ask.ID, Ver: ask.Ver,
				Answer: proto.ChatAnswer{Option: "allow"}, By: fmt.Sprint("device ", i)}, nil)
		}()
	}
	wg.Wait()
	var lost error
	for _, e := range errs {
		if e != nil {
			lost = e
		}
	}
	if (errs[0] == nil) == (errs[1] == nil) || !strings.Contains(lost.Error(), "already answered on device") {
		t.Fatalf("answers: %v", errs)
	}
	var pe *proto.Error
	if !errors.As(lost, &pe) || pe.Code != proto.ErrChatAnswered {
		t.Fatalf("%#v", lost)
	}
	waitChat(t, "the answer to reach the agent", hasText(v, "chose:allow"))
	got, _ := v.find(func(it proto.ChatItem) bool { return it.ID == ask.ID })
	if got.Answer == nil || !strings.HasPrefix(got.AnsweredBy, "device ") {
		t.Fatalf("%+v", got)
	}

	// Subscribing again from where a client was sends only what is new.
	epoch, seq := v.epoch, v.seq
	var again proto.ChatBatch
	if err := chatCall(t, other, proto.MethodChatSubscribe, proto.ChatSubscribeParams{ID: info.ID, Epoch: epoch, Seq: seq}, &again); err != nil {
		t.Fatal(err)
	}
	if again.Reset || len(again.Items) != 0 {
		t.Fatalf("%d items, reset %v", len(again.Items), again.Reset)
	}

	// A client that is not the pane's program cannot speak for it.
	if err := chatCall(t, other, proto.MethodChatHostAttach, proto.ChatHostAttachParams{ID: info.ID}, nil); err == nil {
		t.Fatal("a stranger attached as the host")
	}
	if err := chatCall(t, other, proto.MethodChatHostEvent, proto.ChatHostEventParams{ID: info.ID, Items: []proto.ChatItem{{ID: "x", Kind: "note"}}}, nil); err == nil {
		t.Fatal("a stranger spoke for the chat")
	}
}

func TestChatRefusals(t *testing.T) {
	c, _, cwd := chatServer(t)
	var shell proto.PaneInfo
	if err := chatCall(t, c, proto.MethodPaneCreate, proto.PaneCreateParams{Cwd: cwd, Command: []string{"/bin/sh"}}, &shell); err != nil {
		t.Fatal(err)
	}
	if err := chatCall(t, c, proto.MethodChatSubscribe, proto.ChatSubscribeParams{ID: shell.ID}, nil); err == nil || !strings.Contains(err.Error(), "not a Chat session") {
		t.Fatal(err)
	}
	if err := chatCall(t, c, proto.MethodChatSend, proto.ChatSendParams{ID: "p999", Text: "x"}, nil); err == nil {
		t.Fatal("sent to no pane")
	}
	if err := chatCall(t, c, proto.MethodChatSend, proto.ChatSendParams{ID: shell.ID, Text: "  "}, nil); err == nil {
		t.Fatal("sent nothing")
	}
	// An agent with no protocol conch speaks cannot open as Chat.
	err := chatCall(t, c, proto.MethodPaneCreate, proto.PaneCreateParams{Agent: "gemini", Chat: true, Cwd: cwd}, nil)
	if err == nil {
		t.Fatal("gemini opened as Chat")
	}
}

// TestChatClaudeEndToEnd: Claude Code as a Chat session, played by
// claudefake where conch looks for claude, through an approval with a
// rule, and Continue as Chat resuming the same session.
func TestChatClaudeEndToEnd(t *testing.T) {
	fake := buildTool(t, "claudefake") // before PATH loses go
	c, dir, cwd := chatServer(t)
	bin := filepath.Join(os.Getenv("HOME"), ".local", "bin")
	os.MkdirAll(bin, 0o700)
	b, _ := os.ReadFile(fake)
	os.WriteFile(filepath.Join(bin, "claude"), b, 0o700)
	log := filepath.Join(t.TempDir(), "claude.log")
	var info proto.PaneInfo
	if err := chatCall(t, c, proto.MethodPaneCreate, proto.PaneCreateParams{Agent: "claude", Chat: true, Cwd: cwd,
		Env: []string{"CLAUDEFAKE_LOG=" + log}, ChatPermission: proto.ChatPermAcceptEdits}, &info); err != nil {
		t.Fatal(err)
	}
	v := subscribeChat(t, c, info.ID)
	waitChat(t, "the host", func() bool { return v.st().Attached && v.st().State == proto.ChatIdle })
	st := v.st()
	if st.Backend != "claude" || !st.Caps.Steer || st.Permission != proto.ChatPermAcceptEdits {
		t.Fatalf("%+v", st)
	}
	chatCall(t, c, proto.MethodChatSend, proto.ChatSendParams{ID: info.ID, Text: "bash"}, nil)
	waitChat(t, "the approval", func() bool { return v.st().State == proto.ChatBlocked })
	ask, _ := v.find(func(it proto.ChatItem) bool { return it.Kind == proto.ChatKindApproval })
	if ask.Approval.Options[1].Rule != "Bash(go test:*)" {
		t.Fatal(ask.Approval)
	}
	if err := chatCall(t, c, proto.MethodChatAnswer, proto.ChatAnswerParams{ID: info.ID, Item: ask.ID, Answer: proto.ChatAnswer{Option: "nope"}}, nil); err == nil {
		t.Fatal("an option the approval does not have")
	}
	if err := chatCall(t, c, proto.MethodChatAnswer, proto.ChatAnswerParams{ID: info.ID, Item: ask.ID, Ver: ask.Ver, Answer: proto.ChatAnswer{Option: "always"}}, nil); err != nil {
		t.Fatal(err)
	}
	waitChat(t, "the answer", hasText(v, "ran it (always=true)"))
	// Steering while it works goes into the turn.
	waitChat(t, "idle", func() bool { return v.st().State == proto.ChatIdle })
	chatCall(t, c, proto.MethodChatSend, proto.ChatSendParams{ID: info.ID, Text: "slow"}, nil)
	waitChat(t, "working", func() bool { return v.st().State == proto.ChatWorking })
	var sent proto.ChatSendResult
	if err := chatCall(t, c, proto.MethodChatSend, proto.ChatSendParams{ID: info.ID, Text: "b.go", Dispatch: proto.ChatDispatchSteer}, &sent); err != nil || sent.Done != "steered" {
		t.Fatal(sent, err)
	}
	waitChat(t, "the steer heard", hasText(v, "heard: b.go"))
	session := v.st().Session
	chatCall(t, c, proto.MethodPaneClose, proto.PaneRef{ID: info.ID}, nil)

	// Continue as Chat: the same session, and the journal it had.
	var again proto.PaneInfo
	if err := chatCall(t, c, proto.MethodPaneCreate, proto.PaneCreateParams{Agent: "claude", Chat: true, Cwd: cwd, ChatResume: session,
		Env: []string{"CLAUDEFAKE_LOG=" + log}}, &again); err != nil {
		t.Fatal(err)
	}
	// A client of its own: one view per client, as each reads its events.
	v2 := subscribeChat(t, dialAgain(t, dir), again.ID)
	defer func() {
		if t.Failed() {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			t.Logf("state %+v\nscreen:\n%s", v2.st(), strings.Join(paneScreen(t, ctx, c, again.ID), "\n"))
		}
	}()
	waitChat(t, "the host", func() bool { return v2.st().Attached && v2.st().State == proto.ChatIdle })
	if v2.st().Session != session {
		t.Fatal(v2.st())
	}
	if _, ok := v2.find(func(it proto.ChatItem) bool { return it.Text == "ran it (always=true)" }); !ok {
		t.Fatal("the journal was not kept for the same session")
	}
	b, _ = os.ReadFile(log)
	if !strings.Contains(string(b), "--resume "+session) {
		t.Fatal(string(b))
	}
}

// agent.status says which agents can open as Chat, why the others
// cannot, and how each opens here ([agents.opens_as]).
func TestAgentStatusSaysChat(t *testing.T) {
	_, dir, _ := chatServer(t)
	os.WriteFile(filepath.Join(dir, "config.toml"), []byte("[agents.opens_as]\nclaude = \"chat\"\ngemini = \"chat\"\n"), 0o600)
	c := dialAgain(t, dir)
	var st proto.AgentStatusResult
	if err := chatCall(t, c, proto.MethodAgentStatus, nil, &st); err != nil {
		t.Fatal(err)
	}
	got := map[string]proto.AgentAvailability{}
	for _, a := range st.Agents {
		got[a.Name] = a
	}
	for name, want := range map[string][3]string{
		"claude": {"claude", "", "chat"}, "codex": {"codex", "", "terminal"}, "fake": {"acp", "", "terminal"},
		// It cannot, so it opens a terminal whatever config.toml says.
		"gemini": {"", "x", "terminal"},
	} {
		a := got[name]
		if a.Chat != want[0] || (a.NoChat != "") != (want[1] != "") || a.OpensAs != want[2] {
			t.Errorf("%s: chat %q no_chat %q opens_as %q", name, a.Chat, a.NoChat, a.OpensAs)
		}
	}
}
