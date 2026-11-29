package server

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Amitgb14/conch/internal/adapter"
	"github.com/Amitgb14/conch/internal/detect"
	"github.com/Amitgb14/conch/internal/pane"
	"github.com/Amitgb14/conch/internal/proto"
)

// A reload between a switch being asked for and its moment keeps it, and
// a switched pane still says where its conversation came from; state from
// an older build, which says neither, loads with neither.
func TestAdoptKeepsASwitch(t *testing.T) {
	a5IsolateEnv(t)
	s, dir := a5Server(t)
	fd1, pid1 := a5PtyProgram(t, "exec sleep 30")
	fd2, pid2 := a5PtyProgram(t, "exec sleep 30")
	at := time.Date(2026, 11, 24, 10, 0, 0, 0, time.UTC)
	st := &reloadState{NextID: 3, Panes: []reloadPane{
		{Snapshot: pane.Snapshot{ID: "p1", Command: []string{"sleep"}, Cwd: dir, PID: pid1, Cols: 40, Rows: 6}, FD: fd1, Dir: dir, Loose: true,
			SwitchedFrom: &proto.SwitchOrigin{Agent: "claude", Session: "s1", At: at},
			Switch:       &proto.AgentSwitchParams{ID: "p1", To: "claude", NoContinue: true}},
		{Snapshot: pane.Snapshot{ID: "p2", Command: []string{"sleep"}, Cwd: dir, PID: pid2, Cols: 40, Rows: 6}, FD: fd2, Dir: dir, Loose: true},
	}}
	// Through JSON, as a reload carries it.
	b, _ := json.Marshal(st)
	var back reloadState
	if err := json.Unmarshal(b, &back); err != nil {
		t.Fatal(err)
	}
	s.adopt(&back)
	list := s.list()
	if len(list) != 2 || list[0].SwitchedFrom == nil || list[0].SwitchedFrom.Session != "s1" || !list[0].SwitchedFrom.At.Equal(at) {
		t.Fatalf("after the reload: %+v", list)
	}
	if list[1].SwitchedFrom != nil {
		t.Fatalf("an older pane gained an origin: %+v", list[1].SwitchedFrom)
	}
	sw, ok := s.switcher.get("p1")
	if !ok || sw.params.To != "claude" || !sw.params.NoContinue {
		t.Fatalf("the waiting switch: %+v %v", sw, ok)
	}
	if _, ok := s.switcher.get("p2"); ok {
		t.Fatal("a switch nobody asked for")
	}
	// The waiting one goes no further than a pane running no agent: it is
	// dropped, and said to have failed.
	s.lookForSwitches(time.Now())
	if _, ok := s.switcher.get("p1"); ok {
		t.Fatal("a switch for a pane with no agent is still waiting")
	}
}

// The "continue" a switch owes its new agent was a goroutine, which a
// reload does not carry: a switch made just before one left the agent
// waiting. It is carried in the state, and sent once the agent is ready.
func TestAdoptSendsAPendingContinue(t *testing.T) {
	a5IsolateEnv(t)
	s, dir := a5Server(t)
	// What the agent is sent comes back marked, and only as its output.
	fd, pid := a5PtyProgram(t, "stty -echo; exec awk '{ print \"got:\" $0; fflush() }'")
	tr := detect.TrackerState{Hint: "claude", HookState: "idle", Seen: true}
	st := &reloadState{NextID: 2, Panes: []reloadPane{
		{Snapshot: pane.Snapshot{ID: "p1", Command: []string{"awk"}, Cwd: dir, PID: pid, Cols: 40, Rows: 6}, FD: fd, Dir: dir, Loose: true,
			Tracker: tr, Continue: true},
	}}
	b, _ := json.Marshal(st)
	var back reloadState
	if err := json.Unmarshal(b, &back); err != nil {
		t.Fatal(err)
	}
	s.adopt(&back)
	e := a5Entry(t, s, "p1")
	a5WaitFor(t, "continue sent", func() bool {
		return strings.Contains(strings.Join(e.p.PlainLines(), "\n"), "got:continue")
	})
	e.mu.Lock()
	owed := e.continuing
	e.mu.Unlock()
	if owed {
		t.Fatal("still owed a continue after it was sent")
	}
}

// What a reload writes says it too.
func TestReloadStateNamesTheSwitch(t *testing.T) {
	rp := reloadPane{SwitchedFrom: &proto.SwitchOrigin{Agent: "codex"}, Switch: &proto.AgentSwitchParams{ID: "p4", To: "claude"}}
	b, _ := json.Marshal(rp)
	var m map[string]json.RawMessage
	json.Unmarshal(b, &m)
	if _, ok := m["switched_from"]; !ok {
		t.Fatalf("%s", b)
	}
	if _, ok := m["switch"]; !ok {
		t.Fatalf("%s", b)
	}
	b, _ = json.Marshal(reloadPane{})
	m = nil
	json.Unmarshal(b, &m)
	if _, ok := m["switch"]; ok {
		t.Fatalf("an empty pane writes a switch: %s", b)
	}
	if _, ok := m["continue"]; ok {
		t.Fatalf("an empty pane writes a continue: %s", b)
	}
}

// Each agent says how a conversation would reach it, so a menu can say
// "full history" or "handoff document" before anything is asked, and
// grey out an agent that cannot be given a first message.
func TestAgentsSayHowASwitchReachesThem(t *testing.T) {
	a5IsolateEnv(t)
	s, _ := a5Server(t)
	agents := filepath.Join(s.configDir, "agents")
	os.MkdirAll(agents, 0o755)
	// One somebody described without saying how to pass a first message.
	if err := os.WriteFile(filepath.Join(agents, "tinker.toml"), []byte("agent = \"tinker\"\n\n[run]\nbinary = \"tinker\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var err error
	if s.adapters, err = adapter.New("/usr/local/bin/conch", s.configDir); err != nil {
		t.Fatal(err)
	}
	sh := filepath.Join(t.TempDir(), "finds-nothing")
	os.WriteFile(sh, []byte("#!/bin/sh\nexit 1\n"), 0o755)
	t.Setenv("SHELL", sh)
	got := map[string]string{}
	for _, a := range s.findAgents() {
		got[a.Name] = a.SwitchTo
	}
	for name, want := range map[string]string{"claude": proto.SwitchNative, "codex": proto.SwitchNative,
		"gemini": proto.SwitchNative, "qwen": proto.SwitchNative, "copilot": proto.SwitchHandoff, "pi": proto.SwitchHandoff, "aider": proto.SwitchNever, "tinker": proto.SwitchNever} {
		if got[name] != want {
			t.Errorf("%s: %q, want %q", name, got[name], want)
		}
	}
}

// A Chat session is mid-turn as its chat says, not as its hooks last did:
// Claude Code's Stop hook comes seconds after a stopped turn has ended in
// the chat, and a switch waiting for it waited those seconds (13, live).
func TestMidTurnOfAChatIsItsChats(t *testing.T) {
	s := &Server{chats: newChatHub(t.TempDir())}
	info := proto.PaneInfo{ID: "p1", Chat: true, Agent: &proto.AgentStatus{Name: "claude", State: proto.AgentWorking}}
	// No chat yet: the hooks' word.
	if s.midTurn(info) == "" {
		t.Fatal("working, by its hooks, with no chat to ask")
	}
	r := s.chats.room("p1", true)
	r.state.State = proto.ChatIdle
	if why := s.midTurn(info); why != "" {
		t.Fatalf("the chat's turn has ended: %q", why)
	}
	r.state.State = proto.ChatBlocked
	if s.midTurn(info) == "" {
		t.Fatal("waiting on an answer is mid-turn")
	}
	r.state.State, r.sent = proto.ChatIdle, true
	if s.midTurn(info) == "" {
		t.Fatal("a message sent and not yet begun is mid-turn")
	}
	// A pane that is no chat goes by its hooks.
	r.sent = false
	if s.midTurn(proto.PaneInfo{ID: "p1", Agent: &proto.AgentStatus{Name: "claude", State: proto.AgentWorking}}) == "" {
		t.Fatal("a terminal agent working")
	}
}

// The journal a host's attach opens: the one it names, when it is this
// agent's (a chat whose agent took a new session at /clear, attaching
// again after a reload), else the one its session names.
func TestChatAttachJournal(t *testing.T) {
	for _, c := range []struct {
		p    proto.ChatHostAttachParams
		want string
	}{
		{proto.ChatHostAttachParams{State: proto.ChatState{Agent: "claude", Session: "s2"}}, "claude-s2"},
		{proto.ChatHostAttachParams{State: proto.ChatState{Agent: "claude", Session: "s2"}, Journal: "claude-s1"}, "claude-s1"},
		// Another agent's, or a path: not taken.
		{proto.ChatHostAttachParams{State: proto.ChatState{Agent: "claude", Session: "s2"}, Journal: "codex-s1"}, "claude-s2"},
		{proto.ChatHostAttachParams{State: proto.ChatState{Agent: "claude", Session: "s2"}, Journal: "claude-../../x"}, "claude-s2"},
		{proto.ChatHostAttachParams{State: proto.ChatState{Agent: "claude"}, Journal: "claude-s1"}, "claude-"},
	} {
		if got := attachJournal(c.p); got != c.want {
			t.Errorf("%+v: %q, want %q", c.p, got, c.want)
		}
	}
}
