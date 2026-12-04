package server

import (
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Amitgb14/conch/internal/proto"
)

// pipeClient is a client whose messages a test reads.
func chatPipeClient(t *testing.T) (*client, chan proto.ChatBatch) {
	t.Helper()
	a, b := net.Pipe()
	t.Cleanup(func() { a.Close(); b.Close() })
	c := &client{conn: proto.NewConn(a), subs: map[string]*subscription{}}
	batches := make(chan proto.ChatBatch, 64)
	go func() {
		r := proto.NewConn(b)
		for {
			m, err := r.Read()
			if err != nil {
				return
			}
			if m.Event == proto.EventChatBatch {
				var cb proto.ChatBatch
				if json.Unmarshal(m.Data, &cb) == nil {
					batches <- cb
				}
			}
		}
	}()
	return c, batches
}

// A Terminal session's chat: chat.subscribe reads its transcript as items
// — a message, a reply, and the turn's line once the agent is at rest —
// and goes on sending what it appends; what a Terminal session cannot do
// is refused with the way to it.
func TestChatSubscribeReadsATerminalSession(t *testing.T) {
	s, home, work := shareFixture(t)
	e := agentPane(t, s, "p1", "claude", work, "exec sleep 30")
	t.Cleanup(func() { e.p.Close(); s.chats.drop("p1") })
	s.report(e, proto.AgentReportParams{ID: "p1", Agent: "claude", Event: "Stop", SessionID: "c1"})

	c, batches := chatPipeClient(t)
	b, perr := s.chatSubscribe(c, proto.ChatSubscribeParams{ID: "p1"})
	if perr != nil {
		t.Fatal(perr)
	}
	if !b.Reset || b.Epoch == "" || b.State == nil || b.State.Backend != "terminal" || b.State.Caps.Steer || b.State.Caps.Why["steer"] == "" {
		t.Fatalf("%+v %+v", b, b.State)
	}
	kinds := []string{}
	for _, it := range b.Items {
		kinds = append(kinds, it.Kind)
	}
	if strings.Join(kinds, ",") != "user,assistant,turn" || b.Items[0].Text != "Why does deploy fail on arm64?" || b.Items[1].Turn != 1 {
		t.Fatalf("items %v %+v", kinds, b.Items)
	}

	// The agent goes on: a tool with an edit, and a second message.
	path := filepath.Join(home, ".claude", "projects", claudeProjectName(work), "c1.jsonl")
	f, _ := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o600)
	f.WriteString(strings.Join([]string{
		`{"type":"user","cwd":"` + work + `","timestamp":"2026-09-14T10:01:00Z","message":{"role":"user","content":"Install it then"}}`,
		`{"type":"assistant","cwd":"` + work + `","timestamp":"2026-09-14T10:01:05Z","message":{"content":[{"type":"tool_use","id":"tu1","name":"Edit","input":{"file_path":"Makefile","old_string":"CC=gcc\n","new_string":"CC=aarch64-gcc\n"}}]}}`,
		`{"type":"user","cwd":"` + work + `","timestamp":"2026-09-14T10:01:06Z","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"tu1","content":"ok"}]}}`,
	}, "\n") + "\n")
	f.Close()
	var got []proto.ChatItem
	deadline := time.After(15 * time.Second)
	for {
		select {
		case cb := <-batches:
			got = append(got, cb.Items...)
		case <-deadline:
			for _, it := range got {
				if it.Tool != nil {
					t.Logf("tool %+v", *it.Tool)
				}
				if it.Diff != nil {
					t.Logf("diff %+v", *it.Diff)
				}
			}
			t.Fatalf("got %d items", len(got))
		}
		var tool, diff, user bool
		for _, it := range got {
			// Ended when the transcript next said something: its result, a second on.
			tool = tool || it.Kind == proto.ChatKindTool && it.Tool.Name == "Edit" && it.Tool.Status == "completed" && it.Turn == 2 &&
				it.Tool.Ended.Sub(it.Tool.Started) == time.Second
			diff = diff || it.Kind == proto.ChatKindDiff && it.Diff.Path == "Makefile" && it.Diff.Added == 1 && it.Diff.Removed == 1
			user = user || it.Kind == proto.ChatKindUser && it.Text == "Install it then"
		}
		var took bool
		for _, it := range got {
			// The turn from its message to its last word: five seconds.
			took = took || it.Kind == proto.ChatKindTurn && it.Turn == 2 && it.End.DurationMS == 6000
		}
		if tool && diff && user && took {
			break
		}
	}

	// Steering, answering and settings are a Chat session's.
	if _, perr := s.chatSend(proto.ChatSendParams{ID: "p1", Text: "x", Dispatch: proto.ChatDispatchSteer}); perr == nil || !strings.Contains(perr.Message, "Continue as Chat") {
		t.Fatalf("steer: %v", perr)
	}
	if perr := s.chatSet(proto.ChatSetParams{ID: "p1", Model: "m"}); perr == nil || !strings.Contains(perr.Message, "Continue as Chat") {
		t.Fatalf("set: %v", perr)
	}
	if _, perr := s.chatAnswer(proto.ChatAnswerParams{ID: "p1", Item: "t0"}); perr == nil {
		t.Fatal("answered in a Terminal session's chat")
	}

	// Nobody watching: the reading stops and the room goes.
	s.chatUnsubscribe(c, "p1")
	deadline = time.After(10 * time.Second)
	for s.chats.room("p1", false) != nil {
		select {
		case <-deadline:
			t.Fatal("the room outlived its last subscriber")
		case <-time.After(50 * time.Millisecond):
		}
	}
}

// A message typed in a Terminal session's chat goes to the agent as one
// typed at its prompt.
func TestChatSendTypesIntoATerminalSession(t *testing.T) {
	s, _, work := shareFixture(t)
	out := filepath.Join(t.TempDir(), "typed")
	e := agentPane(t, s, "p1", "claude", work, "exec cat > "+out)
	t.Cleanup(func() { e.p.Close() })
	r, perr := s.chatSend(proto.ChatSendParams{ID: "p1", Text: "hello there"})
	if perr != nil || r.Done != "sent" {
		t.Fatal(r, perr)
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		b, _ := os.ReadFile(out)
		if strings.Contains(string(b), "hello there") {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("typed %q", b)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func TestTermDiffAndKinds(t *testing.T) {
	// As the transcript reader writes an edit: "- " and "+ " lines, a
	// text's trailing newline an empty last line.
	d := termDiff("a.go", "- keep\n- x := 1\n- \n+ keep\n+ x := 2\n+ y := 3\n+ ")
	if d.Added != 2 || d.Removed != 1 || len(d.Hunks) != 1 || !strings.Contains(d.Hunks[0], "\n keep\n") {
		t.Fatalf("%+v %q", d, d.Hunks)
	}
	// A multi-edit's parts, each its own hunk.
	m := termDiff("b.go", "- a\n+ b\n⋯\n- c\n+ d")
	if m.Added != 2 || m.Removed != 2 || len(m.Hunks) != 2 {
		t.Fatalf("%+v", m)
	}
	if e := termDiff("c.go", ""); len(e.Hunks) != 0 {
		t.Fatal(e)
	}
	for name, kind := range map[string]string{"Bash": "execute", "shell": "execute", "apply_patch": "edit", "Read": "read", "Grep": "search", "Task": "subagent", "mcp__x": "other"} {
		if termToolKind(name) != kind {
			t.Errorf("%s → %s", name, termToolKind(name))
		}
	}
}

// Continue as Chat: a Chat session resuming a conversation the agent had
// in its terminal starts with that conversation, read from what it saved,
// and counts its turns on from it.
func TestChatContinuedFromTheTerminalKeepsTheConversation(t *testing.T) {
	s, _, work := shareFixture(t)
	e := agentPane(t, s, "p1", "claude", work, "exec sleep 30")
	t.Cleanup(func() { e.p.Close(); s.chats.drop("p1") })
	c, _ := chatPipeClient(t)
	c.pane = "p1" // the pane's own program, as the walk would find it
	r, perr := s.chatHostAttach(c, proto.ChatHostAttachParams{ID: "p1", Fresh: true,
		State: proto.ChatState{Agent: "claude", Session: "c1", State: proto.ChatStarting}})
	if perr != nil {
		t.Fatal(perr)
	}
	if r.Turn != 1 {
		t.Fatalf("turn %d", r.Turn)
	}
	b, perr := s.chatSubscribe(c, proto.ChatSubscribeParams{ID: "p1"})
	if perr != nil {
		t.Fatal(perr)
	}
	kinds := []string{}
	for _, it := range b.Items {
		kinds = append(kinds, it.Kind)
	}
	if strings.Join(kinds, ",") != "user,assistant,turn" || b.Items[1].Text != "The cross compiler is missing." {
		t.Fatalf("%v %+v", kinds, b.Items)
	}
	// Attached again — the server reloaded — nothing is read twice.
	if _, perr := s.chatHostAttach(c, proto.ChatHostAttachParams{ID: "p1", State: proto.ChatState{Agent: "claude", Session: "c1", State: proto.ChatIdle}}); perr != nil {
		t.Fatal(perr)
	}
	again, _ := s.chatSubscribe(c, proto.ChatSubscribeParams{ID: "p1"})
	if len(again.Items) != 3 {
		t.Fatalf("%d items", len(again.Items))
	}
}

// TestChatContinuedMidTurnSaysItWasCut: a conversation continued as a chat
// while its terminal was still running a command was cut there. Its last
// turn says so — not "Worked for …" as if it had finished — and the
// command is marked ended with the terminal rather than left running.
func TestChatContinuedMidTurnSaysItWasCut(t *testing.T) {
	s, home, work := shareFixture(t)
	f := filepath.Join(home, ".claude", "projects", claudeProjectName(work), "c2.jsonl")
	os.WriteFile(f, []byte(strings.Join([]string{
		`{"type":"user","cwd":"` + work + `","timestamp":"2026-09-14T10:00:00Z","message":{"role":"user","content":"run the tests"}}`,
		`{"type":"assistant","cwd":"` + work + `","timestamp":"2026-09-14T10:00:05Z","message":{"content":[{"type":"tool_use","id":"t1","name":"Bash","input":{"command":"go test ./...","description":"Run the tests"}}]}}`,
	}, "\n")+"\n"), 0o644)
	e := agentPane(t, s, "p1", "claude", work, "exec sleep 30")
	t.Cleanup(func() { e.p.Close(); s.chats.drop("p1") })
	c, _ := chatPipeClient(t)
	c.pane = "p1"
	if _, perr := s.chatHostAttach(c, proto.ChatHostAttachParams{ID: "p1", Fresh: true,
		State: proto.ChatState{Agent: "claude", Session: "c2", State: proto.ChatStarting}}); perr != nil {
		t.Fatal(perr)
	}
	b, perr := s.chatSubscribe(c, proto.ChatSubscribeParams{ID: "p1"})
	if perr != nil {
		t.Fatal(perr)
	}
	var end *proto.ChatTurnEnd
	ran := false
	for _, it := range b.Items {
		if it.Kind == proto.ChatKindTurn {
			end = it.End
		}
		if it.Tool != nil {
			ran = true
			if it.Tool.Status == "running" && it.EndedAs == "" {
				t.Fatalf("the command is left running: %+v", it)
			}
		}
	}
	if !ran || end == nil || end.Stop != proto.ChatStopInterrupted {
		t.Fatalf("ran %v, end %+v in %+v", ran, end, b.Items)
	}
}
