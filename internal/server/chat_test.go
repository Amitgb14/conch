package server_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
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

	// Another agent asking what this one last said is told from the
	// journal (an @ mention in a chat sends it along).
	var last proto.AgentReply
	if err := chatCall(t, c, proto.MethodAgentReply, proto.PaneRef{ID: info.ID}, &last); err != nil || last.Text != "chose:allow" {
		t.Fatalf("last answer %q %v", last.Text, err)
	}

	// Subscribing again from where a client was sends only what is new.
	// The agent may still be ending its turn, so something new can arrive
	// in between: what must not come back is anything this view already had.
	v.mu.Lock()
	epoch, seq := v.epoch, v.seq
	had := make(map[string]proto.ChatItem, len(v.items))
	for id, it := range v.items {
		had[id] = it
	}
	v.mu.Unlock()
	var again proto.ChatBatch
	if err := chatCall(t, other, proto.MethodChatSubscribe, proto.ChatSubscribeParams{ID: info.ID, Epoch: epoch, Seq: seq}, &again); err != nil {
		t.Fatal(err)
	}
	if again.Reset || len(again.Items) >= len(had) {
		t.Fatalf("%d items of %d, reset %v", len(again.Items), len(had), again.Reset)
	}
	for _, it := range again.Items {
		if old, ok := had[it.ID]; ok && reflect.DeepEqual(old, it) {
			t.Fatalf("sent again unchanged: %+v", it)
		}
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
	err := chatCall(t, c, proto.MethodPaneCreate, proto.PaneCreateParams{Agent: "aider", Chat: true, Cwd: cwd}, nil)
	if err == nil {
		t.Fatal("aider opened as Chat")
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
	// Written down as a chat in its mode, which a crash brings it back in.
	waitChat(t, "the run log to keep its mode", func() bool {
		var f struct {
			Active []struct {
				Pane, Permission string
				Chat             bool
			}
		}
		b, _ := os.ReadFile(filepath.Join(dir, "agent-runs.json"))
		if json.Unmarshal(b, &f) != nil {
			return false
		}
		for _, r := range f.Active {
			if r.Pane == info.ID && r.Chat && r.Permission == proto.ChatPermAcceptEdits {
				return true
			}
		}
		return false
	})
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
	os.WriteFile(filepath.Join(dir, "config.toml"), []byte("[agents.opens_as]\nclaude = \"chat\"\naider = \"chat\"\ngemini = \"chat\"\n"), 0o600)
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
		// Through its own ACP mode.
		"gemini": {"acp", "", "chat"},
		// It cannot, so it opens a terminal whatever config.toml says.
		"aider": {"", "x", "terminal"},
	} {
		a := got[name]
		if a.Chat != want[0] || (a.NoChat != "") != (want[1] != "") || a.OpensAs != want[2] {
			t.Errorf("%s: chat %q no_chat %q opens_as %q", name, a.Chat, a.NoChat, a.OpensAs)
		}
	}
}

// gitRepo makes dir a repository with one commit.
func gitRepo(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for name, body := range files {
		os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644)
	}
	cmd := exec.Command("sh", "-c", "git init -q -b main && git -c user.email=t@t -c user.name=t add -A && git -c user.email=t@t -c user.name=t commit -qm init")
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
}

func readFile(dir, name string) string {
	b, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil {
		return "<gone>"
	}
	return string(b)
}

func encodeClaudeDir(dir string) string {
	var b strings.Builder
	for _, c := range dir {
		if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' {
			b.WriteRune(c)
		} else {
			b.WriteByte('-')
		}
	}
	return b.String()
}

// Checkpoints, rewind and fork with Claude Code: a checkpoint before each
// turn, named on its line; the files restored from it, what was there
// saved first; a rewind refused with nothing touched, since Claude Code
// cannot take its conversation back; and a fork from the latest turn on a
// branch of its own, its conversation copied under a new id.
func TestChatClaudeCheckpointsRestoreAndFork(t *testing.T) {
	fake := buildTool(t, "claudefake")
	c, dir, _ := chatServer(t)
	cwd, _ := filepath.EvalSymlinks(t.TempDir())
	gitRepo(t, cwd, map[string]string{"a.txt": "v1\n"})
	bin := filepath.Join(os.Getenv("HOME"), ".local", "bin")
	os.MkdirAll(bin, 0o700)
	b, _ := os.ReadFile(fake)
	os.WriteFile(filepath.Join(bin, "claude"), b, 0o700)
	var info proto.PaneInfo
	if err := chatCall(t, c, proto.MethodPaneCreate, proto.PaneCreateParams{Agent: "claude", Chat: true, Cwd: cwd}, &info); err != nil {
		t.Fatal(err)
	}
	v := subscribeChat(t, c, info.ID)
	waitChat(t, "the host", func() bool { return v.st().Attached && v.st().State == proto.ChatIdle })
	session := v.st().Session
	chatCall(t, c, proto.MethodChatSend, proto.ChatSendParams{ID: info.ID, Text: "hello"}, nil)
	var end proto.ChatItem
	waitChat(t, "turn 1's line", func() bool {
		var ok bool
		end, ok = v.find(func(it proto.ChatItem) bool { return it.Kind == proto.ChatKindTurn && it.Turn == 1 })
		return ok
	})
	if want := "refs/conch/checkpoints/claude-" + session + "/1"; end.End.Checkpoint != want {
		t.Fatalf("checkpoint %q, want %q", end.End.Checkpoint, want)
	}
	waitChat(t, "idle", func() bool { return v.st().State == proto.ChatIdle })

	// The turn's edits, as an agent would leave them.
	os.WriteFile(filepath.Join(cwd, "a.txt"), []byte("v2\n"), 0o644)
	os.WriteFile(filepath.Join(cwd, "new.txt"), []byte("made\n"), 0o644)

	// What turn 1 changed — the latest, so up to now — and one file's diff.
	var ch proto.ChatChanges
	if err := chatCall(t, c, proto.MethodChatChanges, proto.ChatChangesParams{ID: info.ID, Turn: 1}, &ch); err != nil {
		t.Fatal(err)
	}
	codes := map[string]string{}
	for _, f := range ch.Files {
		codes[f.Path] = f.Code
	}
	if len(ch.Files) != 2 || codes["a.txt"] != "M" || codes["new.txt"] != "A" || ch.From != end.End.Checkpoint || ch.To != "" {
		t.Fatalf("changes %+v", ch)
	}
	var one proto.ChatChanges
	if err := chatCall(t, c, proto.MethodChatChanges, proto.ChatChangesParams{ID: info.ID, Turn: 1, File: "a.txt"}, &one); err != nil || !strings.Contains(one.Diff, "+v2") {
		t.Fatalf("diff %q %v", one.Diff, err)
	}
	if err := chatCall(t, c, proto.MethodChatChanges, proto.ChatChangesParams{ID: info.ID, Turn: 7}, nil); err == nil {
		t.Fatal("changes of a turn with no checkpoint")
	}
	var res proto.ChatRestoreResult
	if err := chatCall(t, c, proto.MethodChatRestore, proto.ChatTurnParams{ID: info.ID, Turn: 1}, &res); err != nil {
		t.Fatal(err)
	}
	if readFile(cwd, "a.txt") != "v1\n" || readFile(cwd, "new.txt") != "<gone>" || !strings.HasPrefix(res.Stash, "refs/conch/stash/") {
		t.Fatalf("a %q new %q stash %q", readFile(cwd, "a.txt"), readFile(cwd, "new.txt"), res.Stash)
	}
	if err := exec.Command("git", "-C", cwd, "rev-parse", "--verify", "-q", res.Stash).Run(); err != nil {
		t.Fatal("what was there was not saved")
	}
	if err := chatCall(t, c, proto.MethodChatRestore, proto.ChatTurnParams{ID: info.ID, Turn: 9}, nil); err == nil {
		t.Fatal("restored a turn with no checkpoint")
	}

	// Claude Code cannot take its conversation back: refused, untouched.
	os.WriteFile(filepath.Join(cwd, "a.txt"), []byte("v3\n"), 0o644)
	err := chatCall(t, c, proto.MethodChatRewind, proto.ChatTurnParams{ID: info.ID, Turn: 1, Files: true}, nil)
	if err == nil || !strings.Contains(err.Error(), "cannot take its conversation back") || readFile(cwd, "a.txt") != "v3\n" {
		t.Fatalf("rewind: %v, a.txt %q", err, readFile(cwd, "a.txt"))
	}

	// Fork from the latest turn: Claude Code's record of the conversation
	// copied under a new id beside a new worktree.
	project := filepath.Join(os.Getenv("HOME"), ".claude", "projects", encodeClaudeDir(cwd))
	os.MkdirAll(project, 0o700)
	os.WriteFile(filepath.Join(project, session+".jsonl"), []byte(
		`{"type":"user","sessionId":"`+session+`","cwd":"`+cwd+`","timestamp":"2026-11-28T10:00:00Z","message":{"role":"user","content":"hello"}}`+"\n"+
			`{"type":"assistant","sessionId":"`+session+`","cwd":"`+cwd+`","timestamp":"2026-11-28T10:00:02Z","message":{"content":[{"type":"text","text":"Hello"}]}}`+"\n"), 0o600)
	if err := chatCall(t, c, proto.MethodChatFork, proto.ChatTurnParams{ID: info.ID, Turn: 0}, nil); err == nil {
		t.Fatal("Claude forked from a turn that is not its latest")
	}
	var fork proto.PaneInfo
	if err := chatCall(t, c, proto.MethodChatFork, proto.ChatTurnParams{ID: info.ID, Turn: 1}, &fork); err != nil {
		t.Fatal(err)
	}
	cmd := strings.Join(fork.Command, " ")
	if !fork.Chat || !strings.Contains(fork.Cwd, "main-fork-1") || strings.Contains(cmd, session) || !strings.Contains(cmd, "-resume") {
		t.Fatalf("fork %+v", fork)
	}
	if readFile(fork.Cwd, "a.txt") != "v3\n" {
		t.Fatalf("the fork's files: a.txt %q", readFile(fork.Cwd, "a.txt"))
	}
	other := dialAgain(t, dir)
	fv := subscribeChat(t, other, fork.ID)
	waitChat(t, "the fork's history", hasText(fv, "Hello"))
	if fv.st().Session == session || fv.st().Session == "" {
		t.Fatal("the fork is the same conversation")
	}
	copied, _ := filepath.Glob(filepath.Join(os.Getenv("HOME"), ".claude", "projects", encodeClaudeDir(fork.Cwd), "*.jsonl"))
	if len(copied) != 1 || !strings.Contains(readFile(filepath.Dir(copied[0]), filepath.Base(copied[0])), fv.st().Session) {
		t.Fatalf("copied %v", copied)
	}
}

// Codex: the conversation taken back to before a turn (its history
// only), later turns dimmed; and a fork through a turn, Codex's own.
func TestChatCodexRewindAndFork(t *testing.T) {
	fake := buildTool(t, "codexfake")
	c, dir, _ := chatServer(t)
	cwd, _ := filepath.EvalSymlinks(t.TempDir())
	gitRepo(t, cwd, map[string]string{"a.txt": "v1\n"})
	bin := filepath.Join(os.Getenv("HOME"), ".local", "bin")
	os.MkdirAll(bin, 0o700)
	b, _ := os.ReadFile(fake)
	os.WriteFile(filepath.Join(bin, "codex"), b, 0o700)
	log := filepath.Join(t.TempDir(), "codex.log")
	var info proto.PaneInfo
	if err := chatCall(t, c, proto.MethodPaneCreate, proto.PaneCreateParams{Agent: "codex", Chat: true, Cwd: cwd, Env: []string{"CODEXFAKE_LOG=" + log}}, &info); err != nil {
		t.Fatal(err)
	}
	v := subscribeChat(t, c, info.ID)
	waitChat(t, "the host", func() bool { return v.st().Attached && v.st().State == proto.ChatIdle })
	for _, text := range []string{"hello", "again"} {
		chatCall(t, c, proto.MethodChatSend, proto.ChatSendParams{ID: info.ID, Text: text}, nil)
		n := v.st().Turn + 1
		waitChat(t, "the turn's line", func() bool {
			_, ok := v.find(func(it proto.ChatItem) bool { return it.Kind == proto.ChatKindTurn && it.Turn == n })
			return ok && v.st().State == proto.ChatIdle
		})
	}
	os.WriteFile(filepath.Join(cwd, "a.txt"), []byte("v2\n"), 0o644)
	if err := chatCall(t, c, proto.MethodChatRewind, proto.ChatTurnParams{ID: info.ID, Turn: 2, Files: true}, nil); err != nil {
		t.Fatal(err)
	}
	if readFile(cwd, "a.txt") != "v1\n" {
		t.Fatalf("a.txt %q", readFile(cwd, "a.txt"))
	}
	waitChat(t, "turn 2 dimmed", func() bool {
		it, _ := v.find(func(it proto.ChatItem) bool { return it.Kind == proto.ChatKindUser && it.Text == "again" })
		return it.Meta["rewound"] == "true"
	})
	if it, _ := v.find(func(it proto.ChatItem) bool { return it.Kind == proto.ChatKindUser && it.Text == "hello" }); it.Meta["rewound"] != "" {
		t.Fatal("turn 1 was dimmed too")
	}
	waitChat(t, "thread/revert", func() bool {
		b, _ := os.ReadFile(log)
		return strings.Contains(string(b), `"beforeTurnId":"turn-2"`)
	})

	var fork proto.PaneInfo
	if err := chatCall(t, c, proto.MethodChatFork, proto.ChatTurnParams{ID: info.ID, Turn: 1}, &fork); err != nil {
		t.Fatal(err)
	}
	if cmd := strings.Join(fork.Command, " "); !strings.Contains(cmd, "-fork -fork-at turn-1") || !strings.Contains(fork.Cwd, "fork-1") {
		t.Fatalf("%s in %s", cmd, fork.Cwd)
	}
	fv := subscribeChat(t, dialAgain(t, dir), fork.ID)
	waitChat(t, "the forked thread", func() bool { return fv.st().Session == v.st().Session+"-fork-turn-1" })
	// The fork starts with the chat as it was through turn 1, and no more.
	waitChat(t, "the fork's history", hasText(fv, "Hello"))
	if _, ok := fv.find(func(it proto.ChatItem) bool { return it.Text == "again" }); ok {
		fv.mu.Lock()
		for _, id := range fv.order {
			t.Logf("%s turn %d %s %q", id, fv.items[id].Turn, fv.items[id].Kind, fv.items[id].Text)
		}
		fv.mu.Unlock()
		t.Fatal("the fork has turns after the one it was forked from")
	}
	// Counted on from the turn it was forked at. The host attaches before
	// it knows (turn 0) and says so once the attach tells it, so this is
	// waited for: a loaded machine shows the moment between (it was flaky).
	waitChat(t, "the fork to count from turn 1", func() bool { return fv.st().Turn == 1 })
	// The turn it brought along names no checkpoint: it is the other chat's.
	if end, _ := fv.find(func(it proto.ChatItem) bool { return it.Kind == proto.ChatKindTurn && it.Turn == 1 }); end.End == nil || end.End.Checkpoint != "" {
		t.Fatalf("%+v", end.End)
	}
}

// Switching a Chat session to another agent keeps it a chat: the same
// pane, the new agent behind conch chat resuming what was written for it,
// the conversation so far still there with who said each answer, a note
// where it changed hands, and "continue" sent in the chat. An agent conch
// speaks no protocol of is refused rather than turning the pane into a
// terminal.
func TestChatSwitchesAgentAndStaysAChat(t *testing.T) {
	claudeBin, codexBin := buildTool(t, "claudefake"), buildTool(t, "codexfake")
	c, _, _ := chatServer(t)
	cwd, _ := filepath.EvalSymlinks(t.TempDir())
	gitRepo(t, cwd, map[string]string{"a.txt": "v1\n"})
	bin := filepath.Join(os.Getenv("HOME"), ".local", "bin")
	os.MkdirAll(bin, 0o700)
	for name, from := range map[string]string{"claude": claudeBin, "codex": codexBin} {
		b, _ := os.ReadFile(from)
		os.WriteFile(filepath.Join(bin, name), b, 0o700)
	}
	var info proto.PaneInfo
	if err := chatCall(t, c, proto.MethodPaneCreate, proto.PaneCreateParams{Agent: "claude", Chat: true, Cwd: cwd, AgentArgs: "--model haiku"}, &info); err != nil {
		t.Fatal(err)
	}
	v := subscribeChat(t, c, info.ID)
	waitChat(t, "the host", func() bool { return v.st().Attached && v.st().State == proto.ChatIdle })
	session := v.st().Session
	chatCall(t, c, proto.MethodChatSend, proto.ChatSendParams{ID: info.ID, Text: "hello"}, nil)
	waitChat(t, "the answer", hasText(v, "Hello"))
	waitChat(t, "idle", func() bool { return v.st().State == proto.ChatIdle })
	os.WriteFile(filepath.Join(cwd, "a.txt"), []byte("v2\n"), 0o644) // turn 1's edit
	// What Claude Code saved of it, as the real one would have.
	project := filepath.Join(os.Getenv("HOME"), ".claude", "projects", encodeClaudeDir(cwd))
	os.MkdirAll(project, 0o700)
	os.WriteFile(filepath.Join(project, session+".jsonl"), []byte(
		`{"type":"user","sessionId":"`+session+`","cwd":"`+cwd+`","timestamp":"2026-11-28T10:00:00Z","message":{"role":"user","content":"hello"}}`+"\n"+
			`{"type":"assistant","sessionId":"`+session+`","cwd":"`+cwd+`","timestamp":"2026-11-28T10:00:02Z","message":{"content":[{"type":"text","text":"Hello"}]}}`+"\n"), 0o600)

	if err := chatCall(t, c, proto.MethodAgentSwitch, proto.AgentSwitchParams{ID: info.ID, To: "aider"}, nil); err == nil || !strings.Contains(err.Error(), "terminal") {
		t.Fatalf("a chat switched to an agent with no chat protocol: %v", err)
	}
	var res proto.AgentSwitchResult
	if err := chatCall(t, c, proto.MethodAgentSwitch, proto.AgentSwitchParams{ID: info.ID, To: "codex"}, &res); err != nil {
		t.Fatal(err)
	}
	if res.Pane.ID != info.ID || !res.Pane.Chat {
		t.Fatalf("switched pane %+v", res.Pane)
	}
	waitChat(t, "Codex behind the chat", func() bool { return v.st().Attached && v.st().Agent == "codex" })
	waitChat(t, "continue answered", hasText(v, "you said: continue"))
	hello, ok := v.find(func(it proto.ChatItem) bool { return it.Kind == proto.ChatKindAssistant && it.Text == "Hello" })
	if !ok || hello.Meta["agent"] != "claude" {
		t.Fatalf("the earlier answer %+v", hello)
	}
	note, ok := v.find(func(it proto.ChatItem) bool { return it.Kind == proto.ChatKindNote && it.Meta["switch"] == "true" })
	if !ok || note.Meta["from"] != "claude" || note.Meta["to"] != "codex" || !strings.Contains(note.Text, "Claude Code to Codex") {
		t.Fatalf("the switch's note %+v", note)
	}
	cont, _ := v.find(func(it proto.ChatItem) bool { return it.Kind == proto.ChatKindUser && it.Text == "continue" })
	if cont.Turn <= note.Turn {
		t.Fatalf("continue in turn %d, the note in %d", cont.Turn, note.Turn)
	}
	// The turns from before the switch still show what they changed: the
	// same worktree, their checkpoints kept under the agent's they began
	// with, and named on their lines.
	end1, _ := v.find(func(it proto.ChatItem) bool { return it.Kind == proto.ChatKindTurn && it.Turn == 1 })
	if end1.End == nil || !strings.Contains(end1.End.Checkpoint, "claude-") {
		t.Fatalf("turn 1's line lost its checkpoint: %+v", end1.End)
	}
	waitChat(t, "turn 2 begun", func() bool {
		_, ok := v.find(func(it proto.ChatItem) bool { return it.Kind == proto.ChatKindTurn && it.Turn == cont.Turn })
		return ok
	})
	var ch proto.ChatChanges
	if err := chatCall(t, c, proto.MethodChatChanges, proto.ChatChangesParams{ID: info.ID, Turn: 1}, &ch); err != nil || len(ch.Files) != 1 || ch.Files[0].Path != "a.txt" {
		t.Fatalf("turn 1's changes after the switch: %+v %v", ch, err)
	}

	// Back to Claude Code: on the model the chat last ran it on, not its
	// default — what it was started with is kept on the way out.
	if was := res.Pane.SwitchedFrom; was == nil || was.Args != "--model haiku" || was.Model != "opus" {
		t.Fatalf("what the switch kept of Claude Code: %+v", was)
	}
	waitChat(t, "Codex at rest", func() bool { return v.st().State == proto.ChatIdle && v.st().Agent == "codex" })
	var back proto.AgentSwitchResult
	if err := chatCall(t, c, proto.MethodAgentSwitch, proto.AgentSwitchParams{ID: info.ID, To: "claude"}, &back); err != nil {
		t.Fatal(err)
	}
	if cmd := strings.Join(back.Pane.Command, " "); !strings.Contains(cmd, "-model opus") || !back.Pane.Chat {
		t.Fatalf("Claude Code back without its model: %s", cmd)
	}
}

// A switch asked for while the agent works waits for the turn, and holds
// the chat's queue meanwhile: a message queued behind the turn goes to the
// agent switched to — in place of "continue" — not to the one being
// replaced, which the switch would cut off mid-turn. Seen live: the
// queue's next message started a turn the same second the switch was made.
func TestChatSwitchWhileWorkingHoldsTheQueue(t *testing.T) {
	claudeBin, codexBin := buildTool(t, "claudefake"), buildTool(t, "codexfake")
	c, _, _ := chatServer(t)
	cwd, _ := filepath.EvalSymlinks(t.TempDir())
	gitRepo(t, cwd, map[string]string{"a.txt": "v1\n"})
	bin := filepath.Join(os.Getenv("HOME"), ".local", "bin")
	os.MkdirAll(bin, 0o700)
	for name, from := range map[string]string{"claude": claudeBin, "codex": codexBin} {
		b, _ := os.ReadFile(from)
		os.WriteFile(filepath.Join(bin, name), b, 0o700)
	}
	var info proto.PaneInfo
	if err := chatCall(t, c, proto.MethodPaneCreate, proto.PaneCreateParams{Agent: "claude", Chat: true, Cwd: cwd}, &info); err != nil {
		t.Fatal(err)
	}
	v := subscribeChat(t, c, info.ID)
	waitChat(t, "the host", func() bool { return v.st().Attached && v.st().State == proto.ChatIdle })
	session := v.st().Session
	project := filepath.Join(os.Getenv("HOME"), ".claude", "projects", encodeClaudeDir(cwd))
	os.MkdirAll(project, 0o700)
	os.WriteFile(filepath.Join(project, session+".jsonl"), []byte(
		`{"type":"user","sessionId":"`+session+`","cwd":"`+cwd+`","timestamp":"2026-11-28T10:00:00Z","message":{"role":"user","content":"slow"}}`+"\n"), 0o600)

	chatCall(t, c, proto.MethodChatSend, proto.ChatSendParams{ID: info.ID, Text: "slow"}, nil)
	waitChat(t, "working", func() bool { return v.st().State == proto.ChatWorking })
	var q proto.ChatSendResult
	chatCall(t, c, proto.MethodChatSend, proto.ChatSendParams{ID: info.ID, Text: "after"}, &q)
	if q.Done != "queued" {
		t.Fatalf("a message while it works: %+v", q)
	}
	var res proto.AgentSwitchResult
	if err := chatCall(t, c, proto.MethodAgentSwitch, proto.AgentSwitchParams{ID: info.ID, To: "codex"}, &res); err != nil || !res.Pending {
		t.Fatalf("switch mid-turn: %+v %v", res, err)
	}
	// Now (Stop First): the turn ends, and the switch goes before the queue.
	chatCall(t, c, proto.MethodChatInterrupt, proto.ChatInterruptParams{ID: info.ID}, nil)
	waitChat(t, "Codex behind the chat", func() bool { return v.st().Attached && v.st().Agent == "codex" })
	waitChat(t, "the queued message answered by Codex", hasText(v, "you said: after"))
	if _, ok := v.find(func(it proto.ChatItem) bool { return it.Text == "you said: after" && it.Meta["agent"] == "claude" }); ok {
		t.Fatal("Claude Code answered the message queued for after the switch")
	}
	if _, ok := v.find(func(it proto.ChatItem) bool { return it.Kind == proto.ChatKindUser && it.Text == "continue" }); ok {
		t.Fatal("continue sent as well as the queued message")
	}
	if st := v.st(); st.Paused {
		t.Fatalf("the queue paused by the switch: %+v", st)
	}
}

// Ask Another Agent: the question of a chat's turn put to another agent
// too, on a branch of its own from the files as they were before that
// turn, given what was said before it and then the question; its chat
// shows the turns before, a note, and the question alone. The two panes
// name each other.
func TestChatAskAnotherAgent(t *testing.T) {
	fake := buildTool(t, "claudefake")
	c, dir, _ := chatServer(t)
	cwd, _ := filepath.EvalSymlinks(t.TempDir())
	gitRepo(t, cwd, map[string]string{"a.txt": "v1\n"})
	bin := filepath.Join(os.Getenv("HOME"), ".local", "bin")
	os.MkdirAll(bin, 0o700)
	b, _ := os.ReadFile(fake)
	os.WriteFile(filepath.Join(bin, "claude"), b, 0o700)
	var info proto.PaneInfo
	if err := chatCall(t, c, proto.MethodPaneCreate, proto.PaneCreateParams{Agent: "claude", Chat: true, Cwd: cwd}, &info); err != nil {
		t.Fatal(err)
	}
	v := subscribeChat(t, c, info.ID)
	waitChat(t, "the host", func() bool { return v.st().Attached && v.st().State == proto.ChatIdle })
	turnDone := func(n int) {
		waitChat(t, fmt.Sprintf("turn %d", n), func() bool {
			_, ok := v.find(func(it proto.ChatItem) bool { return it.Kind == proto.ChatKindTurn && it.Turn == n })
			return ok && v.st().State == proto.ChatIdle
		})
	}
	chatCall(t, c, proto.MethodChatSend, proto.ChatSendParams{ID: info.ID, Text: "hello"}, nil)
	turnDone(1)
	os.WriteFile(filepath.Join(cwd, "a.txt"), []byte("v2\n"), 0o644) // turn 1's edit
	chatCall(t, c, proto.MethodChatSend, proto.ChatSendParams{ID: info.ID, Text: "which file changed?"}, nil)
	turnDone(2)
	os.WriteFile(filepath.Join(cwd, "a.txt"), []byte("v3\n"), 0o644) // turn 2's own edit

	// Refused: an agent that cannot be a chat, and a turn that is not there.
	if err := chatCall(t, c, proto.MethodChatAsk, proto.ChatAskParams{ID: info.ID, Turn: 2, To: "aider"}, nil); err == nil || !strings.Contains(err.Error(), "terminal") {
		t.Fatalf("aider: %v", err)
	}
	if err := chatCall(t, c, proto.MethodChatAsk, proto.ChatAskParams{ID: info.ID, Turn: 9, To: "fake"}, nil); err == nil {
		t.Fatal("asked a turn that is not there")
	}

	var other proto.PaneInfo
	if err := chatCall(t, c, proto.MethodChatAsk, proto.ChatAskParams{ID: info.ID, Turn: 2, To: "fake"}, &other); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(strings.Join(other.Command, " "), " chat -agent fake ") || !other.Chat || other.ChatRace == nil ||
		other.ChatRace.With != info.ID || other.ChatRace.Turn != 2 || other.ChatRace.Question != "which file changed?" {
		t.Fatalf("%+v %+v", other, other.ChatRace)
	}
	// Its files: as they were before turn 2 — turn 1's edit, not turn 2's.
	if b, _ := os.ReadFile(filepath.Join(other.Cwd, "a.txt")); string(b) != "v2\n" {
		t.Fatalf("the other's a.txt %q", b)
	}
	if other.Cwd == cwd || !strings.Contains(other.Branch, "-fake") {
		t.Fatalf("not a branch of its own: %s %s", other.Cwd, other.Branch)
	}
	// This chat names it back.
	var list proto.PaneList
	if err := chatCall(t, c, proto.MethodPaneList, nil, &list); err != nil || len(list.Panes) == 0 {
		t.Fatalf("pane.list: %v %+v", err, list)
	}
	for _, p := range list.Panes {
		if p.ID == info.ID && (p.ChatRace == nil || p.ChatRace.With != other.ID) {
			t.Fatalf("the asking chat does not name the other: %+v", p.ChatRace)
		}
	}

	first := subscribeChat(t, c, other.ID)
	waitChat(t, "the other's host", func() bool { return first.st().Attached })
	// A view taken once it has attached: one taken before can have its
	// reply applied after the reset the attach sent.
	o := subscribeChat(t, dialAgain(t, dir), other.ID)
	waitChat(t, "the other's answer", func() bool {
		_, ok := o.find(func(it proto.ChatItem) bool {
			return it.Kind == proto.ChatKindAssistant && strings.HasPrefix(it.Text, "you said:")
		})
		return ok
	})
	ans, _ := o.find(func(it proto.ChatItem) bool {
		return it.Kind == proto.ChatKindAssistant && strings.HasPrefix(it.Text, "you said:")
	})
	// Given the conversation before, and then the question.
	if !strings.Contains(ans.Text, "hello") || !strings.HasSuffix(strings.TrimSpace(ans.Text), "which file changed?") {
		t.Fatalf("the other was given %q", ans.Text)
	}
	// Its chat: turn 1 carried, a note, the question alone.
	if u, ok := o.find(func(it proto.ChatItem) bool { return it.Kind == proto.ChatKindUser && it.Text == "hello" }); !ok || u.Turn != 1 {
		t.Fatalf("turn 1 not carried: %+v", u)
	}
	if _, ok := o.find(func(it proto.ChatItem) bool {
		return it.Kind == proto.ChatKindUser && it.Text == "which file changed?" && it.Meta["context"] == "carried"
	}); !ok {
		t.Fatal("the question is not there alone")
	}
	if n, ok := o.find(func(it proto.ChatItem) bool { return it.Kind == proto.ChatKindNote && it.Meta["asked"] == "true" }); !ok || !strings.Contains(n.Text, "Claude Code") {
		t.Fatalf("no note: %+v", n)
	}
}

// A chat is shown by its first message, as a terminal agent is by its task,
// until it is named by hand.
func TestChatTitledByItsFirstMessage(t *testing.T) {
	fake := buildTool(t, "claudefake")
	c, _, cwd := chatServer(t)
	bin := filepath.Join(os.Getenv("HOME"), ".local", "bin")
	os.MkdirAll(bin, 0o700)
	b, _ := os.ReadFile(fake)
	os.WriteFile(filepath.Join(bin, "claude"), b, 0o700)
	var info proto.PaneInfo
	if err := chatCall(t, c, proto.MethodPaneCreate, proto.PaneCreateParams{Agent: "claude", Chat: true, Cwd: cwd}, &info); err != nil {
		t.Fatal(err)
	}
	v := subscribeChat(t, c, info.ID)
	waitChat(t, "the host", func() bool { return v.st().Attached && v.st().State == proto.ChatIdle })
	title := func() string {
		var list proto.PaneList
		chatCall(t, c, proto.MethodPaneList, nil, &list)
		for _, p := range list.Panes {
			if p.ID == info.ID {
				return p.DisplayName()
			}
		}
		return ""
	}
	chatCall(t, c, proto.MethodChatSend, proto.ChatSendParams{ID: info.ID, Text: "hello there, fix the login test"}, nil)
	defer func() {
		if t.Failed() {
			var list proto.PaneList
			chatCall(t, c, proto.MethodPaneList, nil, &list)
			for _, p := range list.Panes {
				t.Logf("%s name=%q title=%q custom=%v", p.ID, p.Name, p.Title, p.CustomName)
			}
		}
	}()
	waitChat(t, "the title", func() bool { return title() == "hello there, fix the login test" })
	// Named by hand: that name, not the message.
	chatCall(t, c, proto.MethodPaneRename, proto.PaneRenameParams{ID: info.ID, Name: "mine"}, nil)
	waitChat(t, "the name given", func() bool { return title() == "mine" })
}

// A task can start as a Chat session (chat.task.v1): on its own branch,
// its prompt the chat's first message, answered there.
func TestTaskAsChat(t *testing.T) {
	c, _, cwd := chatServer(t)
	gitRepo(t, cwd, map[string]string{"a.txt": "a\n"})
	var proj proto.ProjectInfo
	if err := chatCall(t, c, proto.MethodProjectAdd, proto.ProjectAddParams{Path: cwd}, &proj); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(proto.Capabilities, proto.CapChatTask) {
		t.Fatal("chat.task.v1 not announced")
	}
	var info proto.PaneInfo
	if err := chatCall(t, c, proto.MethodTaskCreate, proto.TaskCreateParams{ProjectID: proj.ID, Prompt: "hello", Agent: "fake", Chat: true, ChatModel: "fake-small", Branch: "chat-task", Cols: 80, Rows: 20}, &info); err != nil {
		t.Fatal(err)
	}
	if !info.Chat || info.Branch != "chat-task" {
		t.Fatalf("the task's pane: chat=%v branch=%q", info.Chat, info.Branch)
	}
	// Its model is the one asked for: on the host's command line.
	if !strings.Contains(strings.Join(info.Command, " "), "-model fake-small") {
		t.Errorf("the chat's command %q has not its model", info.Command)
	}
	v := subscribeChat(t, c, info.ID)
	waitChat(t, "the task answered in the chat", func() bool {
		_, you := v.find(func(it proto.ChatItem) bool {
			return it.Kind == proto.ChatKindUser && strings.HasPrefix(it.Text, "hello")
		})
		_, answered := v.find(func(it proto.ChatItem) bool {
			return it.Kind == proto.ChatKindAssistant && strings.HasPrefix(it.Text, "Hello, world")
		})
		return you && answered
	})
}

// A message queued to a new chat before its agent is up — the phone's
// first message with its attachments — is sent once it is, not held as
// if conch chat had started again.
func TestChatFirstMessageQueuedBeforeTheHost(t *testing.T) {
	c, _, cwd := chatServer(t)
	var info proto.PaneInfo
	if err := chatCall(t, c, proto.MethodPaneCreate, proto.PaneCreateParams{Agent: "fake", Chat: true, Cwd: cwd, Cols: 80, Rows: 20}, &info); err != nil {
		t.Fatal(err)
	}
	var res proto.ChatSendResult
	if err := chatCall(t, c, proto.MethodChatSend, proto.ChatSendParams{ID: info.ID, Text: "hello", Dispatch: proto.ChatDispatchQueue}, &res); err != nil {
		t.Fatal(err)
	}
	v := subscribeChat(t, c, info.ID)
	defer func() {
		if t.Failed() {
			t.Logf("state %+v queue %+v items %d", v.st(), v.q(), 0)
		}
	}()
	waitChat(t, "the first message answered", func() bool {
		_, ok := v.find(func(it proto.ChatItem) bool {
			return it.Kind == proto.ChatKindAssistant && strings.HasPrefix(it.Text, "Hello, world")
		})
		return ok
	})
	if st := v.st(); st.Paused {
		t.Errorf("paused: %s", st.PausedWhy)
	}
}

// A full queue takes no more: the next message is refused, saying so, and
// is taken again once one has gone — [chat] queue_max, ten by default.
func TestChatQueueHasALimit(t *testing.T) {
	c, dir, cwd := chatServer(t)
	if err := os.WriteFile(filepath.Join(dir, "config.toml"), []byte("[chat]\nqueue_max = 2\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var info proto.PaneInfo
	if err := chatCall(t, c, proto.MethodPaneCreate, proto.PaneCreateParams{Agent: "fake", Chat: true, Cwd: cwd, Cols: 100, Rows: 30}, &info); err != nil {
		t.Fatal(err)
	}
	v := subscribeChat(t, c, info.ID)
	waitChat(t, "the host to attach", func() bool { st := v.st(); return st.Attached && st.State == proto.ChatIdle })
	var sent proto.ChatSendResult
	if err := chatCall(t, c, proto.MethodChatSend, proto.ChatSendParams{ID: info.ID, Text: "slow"}, &sent); err != nil || sent.Done != "sent" {
		t.Fatal(sent, err)
	}
	for _, text := range []string{"one", "two"} {
		if err := chatCall(t, c, proto.MethodChatSend, proto.ChatSendParams{ID: info.ID, Text: text}, &sent); err != nil || sent.Done != "queued" {
			t.Fatal(text, sent, err)
		}
	}
	err := chatCall(t, c, proto.MethodChatSend, proto.ChatSendParams{ID: info.ID, Text: "three"}, &sent)
	if err == nil || !strings.Contains(err.Error(), "queue is full") {
		t.Fatalf("a third past a limit of two: %+v %v", sent, err)
	}
	if q := v.q(); len(q) != 2 || q[0].Text != "one" || q[1].Text != "two" {
		t.Fatalf("the queue: %+v", q)
	}
	// One gone, there is room again.
	if err := chatCall(t, c, proto.MethodChatQueueDrop, proto.ChatQueueParams{ID: info.ID, Item: v.q()[0].ID}, nil); err != nil {
		t.Fatal(err)
	}
	if err := chatCall(t, c, proto.MethodChatSend, proto.ChatSendParams{ID: info.ID, Text: "three"}, &sent); err != nil || sent.Done != "queued" {
		t.Fatal(sent, err)
	}
}
