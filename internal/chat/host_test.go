package chat

import (
	"context"
	"github.com/charmbracelet/x/vt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Amitgb14/conch/internal/proto"
)

// fakeLink is a server as far as the host can tell: it keeps what it was
// told, and sends what a test says.
type fakeLink struct {
	mu       sync.Mutex
	attaches []proto.ChatHostAttachParams
	turn     int
	items    map[string]proto.ChatItem
	order    []string
	states   []proto.ChatState
	partials int
	cmds     chan proto.ChatHostCommand
	sends    []string
	// queueWhy makes Send queue, saying why; resumes counts Resume.
	queueWhy string
	sendErr  error // the server refusing chat.send
	resumes  int
}

func newFakeLink() *fakeLink {
	return &fakeLink{items: map[string]proto.ChatItem{}, cmds: make(chan proto.ChatHostCommand, 16)}
}

func (l *fakeLink) Attach(_ context.Context, p proto.ChatHostAttachParams) (proto.ChatHostAttachResult, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.attaches = append(l.attaches, p)
	return proto.ChatHostAttachResult{Turn: l.turn}, nil
}

func (l *fakeLink) Event(p proto.ChatHostEventParams) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, it := range p.Items {
		if it.Partial {
			l.partials++
		}
		if _, ok := l.items[it.ID]; !ok {
			l.order = append(l.order, it.ID)
		}
		l.items[it.ID] = it
	}
	if p.State != nil {
		l.states = append(l.states, *p.State)
	}
}

func (l *fakeLink) Commands() <-chan proto.ChatHostCommand { return l.cmds }

// Send is the server sending what was typed straight on.
func (l *fakeLink) Send(_ context.Context, text string) (proto.ChatSendResult, error) {
	l.mu.Lock()
	l.sends = append(l.sends, text)
	queue, refuse := l.queueWhy, l.sendErr
	l.mu.Unlock()
	if refuse != nil {
		return proto.ChatSendResult{}, refuse
	}
	if queue != "" {
		return proto.ChatSendResult{Done: "queued", Why: queue}, nil
	}
	l.cmds <- proto.ChatHostCommand{Op: proto.ChatCmdSend, Text: text}
	return proto.ChatSendResult{Done: "sent"}, nil
}

func (l *fakeLink) Resume(context.Context) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.resumes++
	return nil
}

func (l *fakeLink) Answer(_ context.Context, item string, a proto.ChatAnswer) error {
	l.cmds <- proto.ChatHostCommand{Op: proto.ChatCmdAnswer, Item: item, Answer: &a}
	return nil
}

func (l *fakeLink) Interrupt(_ context.Context, force bool) error {
	op := proto.ChatCmdInterrupt
	if force {
		op = proto.ChatCmdForce
	}
	l.cmds <- proto.ChatHostCommand{Op: op}
	return nil
}

func (l *fakeLink) count() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.partials
}

func (l *fakeLink) state() proto.ChatState {
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.states) == 0 {
		return proto.ChatState{}
	}
	return l.states[len(l.states)-1]
}

func (l *fakeLink) find(f func(proto.ChatItem) bool) (proto.ChatItem, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, id := range l.order {
		if it := l.items[id]; f(it) {
			return it, true
		}
	}
	return proto.ChatItem{}, false
}

func kindIs(kind string) func(proto.ChatItem) bool {
	return func(it proto.ChatItem) bool { return it.Kind == kind }
}

func waitFor(t *testing.T, what string, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func (l *fakeLink) waitState(t *testing.T, state string) proto.ChatState {
	t.Helper()
	waitFor(t, "state "+state, func() bool { return l.state().State == state })
	return l.state()
}

// outBuf is a pane's screen, safe to read while the host writes.
type outBuf struct {
	mu sync.Mutex
	b  strings.Builder
}

func (o *outBuf) Write(p []byte) (int, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.b.Write(p)
}

func (o *outBuf) String() string {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.b.String()
}

type hostRun struct {
	link *fakeLink
	out  *outBuf
	keys *io.PipeWriter
	errc chan error
	stop context.CancelFunc
}

func runHost(t *testing.T, backend, fake string, o HostOptions, env ...string) *hostRun {
	t.Helper()
	r := &hostRun{out: &outBuf{}, errc: make(chan error, 1)}
	if o.Link == nil {
		r.link = newFakeLink()
		o.Link = r.link
	} else if fl, ok := o.Link.(*fakeLink); ok {
		r.link = fl
	}
	in, keys := io.Pipe()
	r.keys = keys
	o.In, o.Out, o.Backend, o.Agent, o.Pane = in, r.out, backend, backend, "p1"
	o.Start.Argv = []string{fakes[fake]}
	o.Start.Env = append(os.Environ(), env...)
	if o.Start.Dir == "" {
		o.Start.Dir = t.TempDir()
	}
	ctx, cancel := context.WithCancel(context.Background())
	r.stop = cancel
	go func() { r.errc <- RunHost(ctx, o) }()
	t.Cleanup(func() {
		cancel()
		keys.Close()
		select {
		case <-r.errc:
		case <-time.After(15 * time.Second):
			t.Error("the host never ended")
		}
	})
	return r
}

func (r *hostRun) send(text string) {
	r.link.cmds <- proto.ChatHostCommand{ID: "p1", Op: proto.ChatCmdSend, Text: text}
}

func TestHostTurnThroughTheServer(t *testing.T) {
	r := runHost(t, "claude", "claudefake", HostOptions{})
	r.link.waitState(t, proto.ChatIdle)
	r.link.mu.Lock()
	at := append([]proto.ChatHostAttachParams{}, r.link.attaches...)
	r.link.mu.Unlock()
	if len(at) != 1 || at[0].ID != "p1" || at[0].State.Session == "" || !at[0].Fresh {
		t.Fatalf("attach %+v", at)
	}
	r.send("hello")
	waitFor(t, "the turn's end", func() bool { _, ok := r.link.find(kindIs(proto.ChatKindTurn)); return ok })
	u, _ := r.link.find(kindIs(proto.ChatKindUser))
	a, _ := r.link.find(kindIs(proto.ChatKindAssistant))
	end, _ := r.link.find(kindIs(proto.ChatKindTurn))
	if u.Text != "hello" || u.Turn != 1 || a.Text != "Hello" || a.Turn != 1 || a.Partial || end.End.Stop != proto.ChatStopDone || end.Turn != 1 {
		t.Fatalf("user %+v\nassistant %+v\nend %+v", u, a, end)
	}
	st := r.link.waitState(t, proto.ChatIdle)
	if st.Turn != 1 || st.Stop != proto.ChatStopDone || st.Caps.Steer != true {
		t.Fatalf("%+v", st)
	}
	waitFor(t, "the log", func() bool { return strings.Contains(r.out.String(), "Hello") })
	if s := r.out.String(); !strings.Contains(s, "\x1b]7501;") || !strings.Contains(s, "state=done") {
		t.Fatalf("no status: %q", s)
	}
	// A command for another pane is not this host's.
	r.link.cmds <- proto.ChatHostCommand{ID: "other", Op: proto.ChatCmdSend, Text: "nope"}
	r.send("again")
	waitFor(t, "turn 2", func() bool { return r.link.state().Turn == 2 && r.link.state().State == proto.ChatIdle })
	if _, ok := r.link.find(func(it proto.ChatItem) bool { return it.Text == "nope" }); ok {
		t.Fatal("took another pane's command")
	}
}

func TestHostTypedLineGoesThroughTheServer(t *testing.T) {
	r := runHost(t, "claude", "claudefake", HostOptions{})
	r.link.waitState(t, proto.ChatIdle)
	r.keys.Write([]byte("hi there\r"))
	waitFor(t, "the answer", func() bool {
		_, ok := r.link.find(func(it proto.ChatItem) bool { return it.Text == "you said: hi there" })
		return ok
	})
	r.link.mu.Lock()
	defer r.link.mu.Unlock()
	if len(r.link.sends) != 1 || r.link.sends[0] != "hi there" {
		t.Fatal(r.link.sends)
	}
}

// A message of several lines pasted into the host's terminal, as
// agent.prompt does (the emulator's Paste, then Enter), is one message.
// The host asks for bracketed paste for it: without, every line break
// came in as Enter and a check's output reached the agent as a message
// a line, each queued behind the last (seen live).
func TestHostTakesAPastedMessageWhole(t *testing.T) {
	r := runHost(t, "claude", "claudefake", HostOptions{})
	r.link.waitState(t, proto.ChatIdle)
	emu := vt.NewEmulator(80, 24)
	if _, err := emu.Write([]byte(r.out.String())); err != nil {
		t.Fatal(err)
	}
	// What the emulator sends the program, passed on until the Enter: the
	// emulator is not closed under a read, which it does not guard.
	copied := make(chan struct{})
	go func() {
		defer close(copied)
		buf := make([]byte, 256)
		for {
			n, err := emu.Read(buf)
			r.keys.Write(buf[:n])
			if err != nil || n > 0 && buf[n-1] == '\r' {
				return
			}
		}
	}()
	defer func() { <-copied }()
	emu.Paste("The check failed:\n\nok one\nok two\nFAIL three")
	emu.SendText("\r")
	waitFor(t, "the send", func() bool { r.link.mu.Lock(); defer r.link.mu.Unlock(); return len(r.link.sends) > 0 })
	time.Sleep(200 * time.Millisecond) // any further lines would be sends by now
	r.link.mu.Lock()
	defer r.link.mu.Unlock()
	if len(r.link.sends) != 1 || r.link.sends[0] != "The check failed:\n\nok one\nok two\nFAIL three" {
		t.Fatalf("%q", r.link.sends)
	}
}

// The same paste cut anywhere by the reads, its end marker included.
func TestHostTakesAPasteCutAcrossReads(t *testing.T) {
	r := runHost(t, "claude", "claudefake", HostOptions{})
	r.link.waitState(t, proto.ChatIdle)
	for _, piece := range []string{"\x1b[200~", "line one\nli", "ne two\x1b[20", "1~", "\r"} {
		r.keys.Write([]byte(piece))
		time.Sleep(20 * time.Millisecond)
	}
	waitFor(t, "the send", func() bool { r.link.mu.Lock(); defer r.link.mu.Unlock(); return len(r.link.sends) > 0 })
	time.Sleep(200 * time.Millisecond)
	r.link.mu.Lock()
	defer r.link.mu.Unlock()
	if len(r.link.sends) != 1 || r.link.sends[0] != "line one\nline two" {
		t.Fatalf("%q", r.link.sends)
	}
}

// A line the server refuses for a full queue is said, and not sent to
// the agent some other way: that would go round the limit.
func TestHostSaysAFullQueueAndSendsNothing(t *testing.T) {
	r := runHost(t, "claude", "claudefake", HostOptions{})
	r.link.waitState(t, proto.ChatIdle)
	r.link.mu.Lock()
	r.link.sendErr = &proto.Error{Code: proto.ErrQueueFull, Message: "the queue is full (10 waiting, [chat] queue_max)"}
	r.link.mu.Unlock()
	r.keys.Write([]byte("one more\r"))
	waitFor(t, "the refusal", func() bool { return strings.Contains(r.out.String(), "not sent: the queue is full") })
	time.Sleep(200 * time.Millisecond)
	if _, ok := r.link.find(func(it proto.ChatItem) bool { return it.Kind == proto.ChatKindUser }); ok {
		t.Fatal("sent to the agent past the full queue")
	}
}

func TestHostApprovalBlocksAndSettles(t *testing.T) {
	r := runHost(t, "claude", "claudefake", HostOptions{})
	r.link.waitState(t, proto.ChatIdle)
	r.send("bash")
	st := r.link.waitState(t, proto.ChatBlocked)
	_ = st
	ask, _ := r.link.find(kindIs(proto.ChatKindApproval))
	waitFor(t, "the menu", func() bool { return strings.Contains(r.out.String(), "1. Allow once") })
	// The pane's own key answers it through the server.
	r.keys.Write([]byte("2"))
	r.link.waitState(t, proto.ChatIdle)
	if a, _ := r.link.find(func(it proto.ChatItem) bool { return it.Text == "ran it (always=true)" }); a.ID == "" {
		t.Fatal("the answer did not reach the agent")
	}
	got, _ := r.link.find(func(it proto.ChatItem) bool { return it.ID == ask.ID })
	if got.EndedAs != "" {
		t.Fatalf("an answered approval was settled as %q", got.EndedAs)
	}
}

func TestHostTurnEndsWithApprovalOpen(t *testing.T) {
	r := runHost(t, "acp", "acpfake", HostOptions{})
	r.link.waitState(t, proto.ChatIdle)
	r.send("perm")
	r.link.waitState(t, proto.ChatBlocked)
	r.link.cmds <- proto.ChatHostCommand{Op: proto.ChatCmdInterrupt}
	r.link.waitState(t, proto.ChatIdle)
	ask, _ := r.link.find(kindIs(proto.ChatKindApproval))
	if ask.EndedAs != proto.ChatEndedInterrupted {
		t.Fatalf("approval %+v", ask)
	}
	tool, _ := r.link.find(kindIs(proto.ChatKindTool))
	if tool.EndedAs != proto.ChatEndedInterrupted {
		t.Fatalf("tool left open: %+v", tool)
	}
	if st := r.link.state(); st.Stop != proto.ChatStopInterrupted {
		t.Fatal(st)
	}
}

func TestHostAgentExitsAndResumesOnNextMessage(t *testing.T) {
	log := filepath.Join(t.TempDir(), "claude.log")
	r := runHost(t, "claude", "claudefake", HostOptions{}, "CLAUDEFAKE_LOG="+log)
	st := r.link.waitState(t, proto.ChatIdle)
	session := st.Session
	r.send("exit")
	st = r.link.waitState(t, proto.ChatEnded)
	if !strings.Contains(st.Error, "boom") || st.Stop != proto.ChatStopAgentEnded {
		t.Fatalf("%+v", st)
	}
	end, _ := r.link.find(kindIs(proto.ChatKindTurn))
	if end.End == nil || end.End.Stop != proto.ChatStopAgentEnded {
		t.Fatalf("%+v", end)
	}
	r.send("hello")
	waitFor(t, "the answer after a restart", func() bool {
		_, ok := r.link.find(func(it proto.ChatItem) bool { return it.Text == "Hello" })
		return ok
	})
	if l := readLog(t, log); !strings.Contains(l, "--resume "+session) {
		t.Fatalf("not resumed:\n%s", l)
	}
	if st := r.link.waitState(t, proto.ChatIdle); st.Session != session || st.Turn != 2 {
		t.Fatalf("%+v", st)
	}
}

func TestHostUnresponsiveThenForce(t *testing.T) {
	// The fake waits on its approval and ignores an interrupt.
	r := runHost(t, "claude", "claudefake", HostOptions{StopWait: 200 * time.Millisecond})
	r.link.waitState(t, proto.ChatIdle)
	r.send("bash")
	r.link.waitState(t, proto.ChatBlocked)
	r.keys.Write([]byte{0x1b}) // Esc: the agent's own interrupt
	waitFor(t, "unresponsive", func() bool { return r.link.state().Unresponsive })
	r.link.cmds <- proto.ChatHostCommand{Op: proto.ChatCmdForce}
	st := r.link.waitState(t, proto.ChatEnded)
	if st.Unresponsive {
		t.Fatal("still unresponsive after it ended")
	}
	ask, _ := r.link.find(kindIs(proto.ChatKindApproval))
	if ask.EndedAs != proto.ChatEndedAgent {
		t.Fatalf("approval %+v", ask)
	}
}

// /clear leaves the agent remembering nothing of the chat above: a new
// session, said where it happened, so what is above is not read as if the
// agent still knew it. A session first named, or the same again, is not.
func TestHostSaysAClearedContext(t *testing.T) {
	r := runHost(t, "claude", "claudefake", HostOptions{})
	r.link.waitState(t, proto.ChatIdle)
	first := r.link.state().Session
	r.send("hello")
	waitFor(t, "the answer", func() bool {
		_, ok := r.link.find(func(it proto.ChatItem) bool { return it.Text == "Hello" })
		return ok
	})
	if _, ok := r.link.find(func(it proto.ChatItem) bool { return it.Meta["cleared"] != "" }); ok {
		t.Fatal("a note with no clearing")
	}
	r.send("/clear")
	waitFor(t, "the note", func() bool {
		_, ok := r.link.find(func(it proto.ChatItem) bool { return it.Kind == proto.ChatKindNote && it.Meta["cleared"] == "true" })
		return ok
	})
	n, _ := r.link.find(func(it proto.ChatItem) bool { return it.Meta["cleared"] == "true" })
	if n.Turn != 2 || !strings.Contains(n.Text, "remembers nothing above") || r.link.state().Session == first {
		t.Fatalf("note %+v, session %q", n, r.link.state().Session)
	}
}

// A turn's line says how full the agent's context was as it ended.
func TestHostTurnEndSaysTheContext(t *testing.T) {
	r := runHost(t, "claude", "claudefake", HostOptions{})
	r.link.waitState(t, proto.ChatIdle)
	r.send("hello")
	waitFor(t, "the end", func() bool { _, ok := r.link.find(kindIs(proto.ChatKindTurn)); return ok })
	end, _ := r.link.find(kindIs(proto.ChatKindTurn))
	if end.End.Context != 0.2 || r.link.state().Context != 0.2 {
		t.Fatalf("end %+v, state %v", end.End, r.link.state().Context)
	}
}

func TestHostStreamsPartials(t *testing.T) {
	r := runHost(t, "codex", "codexfake", HostOptions{Flush: 2 * time.Millisecond})
	r.link.waitState(t, proto.ChatIdle)
	r.send("hello")
	waitFor(t, "the end", func() bool { _, ok := r.link.find(kindIs(proto.ChatKindTurn)); return ok })
	if r.link.count() == 0 {
		t.Fatal("nothing streamed")
	}
	if a, _ := r.link.find(kindIs(proto.ChatKindAssistant)); a.Partial || a.Text != "Hello" {
		t.Fatalf("%+v", a)
	}
}

func TestHostSteerAfterTheTurnEndedIsATurn(t *testing.T) {
	r := runHost(t, "codex", "codexfake", HostOptions{})
	r.link.waitState(t, proto.ChatIdle)
	r.link.cmds <- proto.ChatHostCommand{Op: proto.ChatCmdSteer, Text: "late"}
	waitFor(t, "the answer", func() bool {
		_, ok := r.link.find(func(it proto.ChatItem) bool { return it.Text == "you said: late" })
		return ok
	})
}

func TestHostSteersARunningTurn(t *testing.T) {
	r := runHost(t, "codex", "codexfake", HostOptions{})
	r.link.waitState(t, proto.ChatIdle)
	r.send("slow")
	r.link.waitState(t, proto.ChatWorking)
	waitFor(t, "work", func() bool { return r.link.count() > 0 })
	r.link.cmds <- proto.ChatHostCommand{Op: proto.ChatCmdSteer, Text: "b.go"}
	waitFor(t, "heard", func() bool {
		_, ok := r.link.find(func(it proto.ChatItem) bool { return it.Text == "heard: b.go" })
		return ok
	})
	u, _ := r.link.find(func(it proto.ChatItem) bool { return it.Kind == proto.ChatKindUser && it.Text == "b.go" })
	if u.Meta["steer"] != "true" || u.Turn != 1 {
		t.Fatalf("%+v", u)
	}
}

// Claude Code takes a steered message at its next tool step; a turn with
// none finishes first and answers it as a turn of its own. The message is
// then that turn's, not the one it was typed in — as the real 2.1.332
// does, which says so by echoing it (--replay-user-messages).
func TestHostSteerTakenAfterTheTurnMovesToItsTurn(t *testing.T) {
	r := runHost(t, "claude", "claudefake", HostOptions{})
	r.link.waitState(t, proto.ChatIdle)
	r.send("list")
	r.link.waitState(t, proto.ChatWorking)
	waitFor(t, "work", func() bool { return r.link.count() > 0 })
	r.link.cmds <- proto.ChatHostCommand{Op: proto.ChatCmdSteer, Text: "and stop"}
	waitFor(t, "the answer", func() bool {
		_, ok := r.link.find(func(it proto.ChatItem) bool { return it.Text == "you said: and stop" })
		return ok
	})
	a, _ := r.link.find(func(it proto.ChatItem) bool { return it.Text == "you said: and stop" })
	waitFor(t, "the message moved", func() bool {
		u, _ := r.link.find(func(it proto.ChatItem) bool { return it.Kind == proto.ChatKindUser && it.Text == "and stop" })
		return u.Turn == a.Turn && a.Turn == 2 && u.Meta["steer"] == "true"
	})
	// Taken within its turn, a steer stays there.
	r.send("slow")
	waitFor(t, "slow", func() bool { return r.link.state().Turn == 3 && r.link.state().State == proto.ChatWorking })
	r.link.cmds <- proto.ChatHostCommand{Op: proto.ChatCmdSteer, Text: "b.go"}
	waitFor(t, "heard", func() bool {
		u, _ := r.link.find(func(it proto.ChatItem) bool { return it.Kind == proto.ChatKindUser && it.Text == "b.go" })
		h, ok := r.link.find(func(it proto.ChatItem) bool { return it.Text == "heard: b.go" })
		return ok && u.Turn == 3 && h.Turn == 3
	})
}

func TestHostResumeAsksTheJournalFirst(t *testing.T) {
	l := newFakeLink()
	l.turn = 7
	r := runHost(t, "codex", "codexfake", HostOptions{Link: l, Start: Options{Resume: "thr-9"}})
	r.link.waitState(t, proto.ChatIdle)
	// The journal had it, so its history was not given again.
	if _, ok := l.find(kindIs(proto.ChatKindUser)); ok {
		t.Fatal("history replayed into a chat that has it")
	}
	r.send("hello")
	waitFor(t, "turn 8", func() bool { return l.state().Turn == 8 })
	l2 := newFakeLink()
	r2 := runHost(t, "codex", "codexfake", HostOptions{Link: l2, Start: Options{Resume: "thr-9"}})
	r2.link.waitState(t, proto.ChatIdle)
	if u, ok := l2.find(kindIs(proto.ChatKindUser)); !ok || u.Text != "earlier" {
		t.Fatal("a chat with nothing of it was not given its history")
	}
}

func TestHostStandalone(t *testing.T) {
	out := &outBuf{}
	in, keys := io.Pipe()
	errc := make(chan error, 1)
	go func() {
		errc <- RunHost(context.Background(), HostOptions{Agent: "acp", Backend: "acp", In: in, Out: out,
			Start: Options{Argv: []string{fakes["acpfake"]}, Env: os.Environ(), Dir: t.TempDir()}, Prompt: "hello"})
	}()
	waitFor(t, "the answer", func() bool { return strings.Contains(out.String(), "state=done") })
	keys.Write([]byte{0x04}) // ctrl+d leaves
	select {
	case err := <-errc:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("ctrl+d did not leave")
	}
}

func TestHostFailsToStart(t *testing.T) {
	l := newFakeLink()
	err := RunHost(context.Background(), HostOptions{Agent: "claude", Backend: "claude", Pane: "p1", Link: l,
		Start: Options{Argv: []string{fakes["claudefake"]}, Env: append(os.Environ(), "CLAUDEFAKE_VERSION=1.0.0"), Dir: t.TempDir()}})
	if err == nil {
		t.Fatal("started")
	}
	st := l.state()
	if st.Stop != "too_old" || !strings.Contains(st.Error, "Terminal") || len(l.attaches) != 1 {
		t.Fatalf("%+v %d", st, len(l.attaches))
	}
}

func TestNextKeyAndSanitize(t *testing.T) {
	for in, want := range map[string]string{"\x1b": "escape", "\r": "enter", "\x7f": "backspace", "\x03": "ctrl+c", "\x04": "ctrl+d", "\x15": "ctrl+u", "\x1b[200~a\rb\x1b[201~": "paste"} {
		if k, _ := nextKey([]byte(in)); k.name != want {
			t.Errorf("%q → %q", in, k.name)
		}
	}
	if k, n := nextKey([]byte("\x1b[1;5A")); k.name != "" || n != 6 {
		t.Error("a sequence was not skipped whole", k, n)
	}
	if sanitize("a\x1b]7501;x\x07b\n") != "a]7501;xb\n" {
		t.Error(sanitize("a\x1b]7501;x\x07b\n"))
	}
	if appName("claude code!") != "claudecode" || appName("") != "chat" {
		t.Error(appName("claude code!"))
	}
}

func TestHostSaysATypedLineWasQueuedAndEnterResumes(t *testing.T) {
	l := newFakeLink()
	l.queueWhy = "the queue is paused: stopped"
	r := runHost(t, "claude", "claudefake", HostOptions{Link: l})
	r.link.waitState(t, proto.ChatIdle)
	r.keys.Write([]byte("later\r"))
	waitFor(t, "queued said", func() bool {
		return strings.Contains(r.out.String(), "later (queued — the queue is paused: stopped; Enter on an empty line")
	})
	r.keys.Write([]byte("\r"))
	waitFor(t, "resumed", func() bool { l.mu.Lock(); defer l.mu.Unlock(); return l.resumes == 1 })
	// Nothing paused: an empty line does nothing.
	r.keys.Write([]byte("\r"))
	time.Sleep(100 * time.Millisecond)
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.resumes != 1 {
		t.Fatal(l.resumes)
	}
}

// A reply cut short by Stop was left streaming for ever: the turn's end
// makes what streamed final.
func TestHostTurnEndSettlesStreamingText(t *testing.T) {
	r := runHost(t, "claude", "claudefake", HostOptions{Flush: 2 * time.Millisecond})
	r.link.waitState(t, proto.ChatIdle)
	r.send("slow")
	waitFor(t, "work", func() bool { return r.link.count() > 0 })
	r.link.cmds <- proto.ChatHostCommand{Op: proto.ChatCmdInterrupt}
	r.link.waitState(t, proto.ChatIdle)
	a, ok := r.link.find(kindIs(proto.ChatKindAssistant))
	if !ok || a.Partial || a.Text != "working" {
		t.Fatalf("%+v", a)
	}
}

func TestHostRewindsOnlyWhenNotWorking(t *testing.T) {
	r := runHost(t, "codex", "codexfake", HostOptions{})
	r.link.waitState(t, proto.ChatIdle)
	r.send("slow")
	r.link.waitState(t, proto.ChatWorking)
	r.link.cmds <- proto.ChatHostCommand{Op: proto.ChatCmdRewind, Item: "turn-1"}
	waitFor(t, "refused", func() bool {
		_, ok := r.link.find(func(it proto.ChatItem) bool { return strings.HasPrefix(it.Text, "Not rewound: stop the turn") })
		return ok
	})
	r.link.cmds <- proto.ChatHostCommand{Op: proto.ChatCmdInterrupt}
	r.link.waitState(t, proto.ChatIdle)
	r.link.cmds <- proto.ChatHostCommand{Op: proto.ChatCmdRewind, Item: "turn-1"}
	waitFor(t, "rewound", func() bool {
		_, ok := r.link.find(func(it proto.ChatItem) bool {
			return it.Text == "The conversation was taken back to before that message."
		})
		return ok
	})
}

// A message with context — what Ask Another Agent carries of the
// conversation before the question — reaches the agent whole, while the
// chat shows the question alone, marked as carrying it.
func TestHostSendsContextUnseen(t *testing.T) {
	log := filepath.Join(t.TempDir(), "claude.log")
	r := runHost(t, "claude", "claudefake", HostOptions{}, "CLAUDEFAKE_LOG="+log)
	r.link.waitState(t, proto.ChatIdle)
	r.link.cmds <- proto.ChatHostCommand{ID: "p1", Op: proto.ChatCmdSend, Text: "which file?", Context: "Earlier: we edited a.txt."}
	waitFor(t, "the turn", func() bool { _, ok := r.link.find(kindIs(proto.ChatKindTurn)); return ok })
	u, _ := r.link.find(kindIs(proto.ChatKindUser))
	if u.Text != "which file?" || u.Meta["context"] != "carried" {
		t.Fatalf("%+v", u)
	}
	if l := readLog(t, log); !strings.Contains(l, "Earlier: we edited a.txt.") || !strings.Contains(l, "which file?") {
		t.Fatalf("the agent was not given both:\n%s", l)
	}
}
