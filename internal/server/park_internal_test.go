package server

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/Amitgb14/conch/internal/pane"
	"github.com/Amitgb14/conch/internal/proto"
)

// A reload keeps a parked pane parked — the agent, its session and its
// account to resume — and state from an older build, which parked
// nothing, loads with nothing parked.
func TestAdoptKeepsAParkedAgent(t *testing.T) {
	a5IsolateEnv(t)
	s, dir := a5Server(t)
	fd1, pid1 := a5PtyProgram(t, "exec sleep 30")
	fd2, pid2 := a5PtyProgram(t, "exec sleep 30")
	since := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	made := time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC)
	st := &reloadState{NextID: 3, Panes: []reloadPane{
		{Snapshot: pane.Snapshot{ID: "p1", Command: []string{"sleep"}, Cwd: dir, PID: pid1, Cols: 40, Rows: 6}, FD: fd1, Dir: dir, Loose: true,
			Account: "work", Parked: &proto.ParkedAgent{Agent: "claude", Session: "s1", Account: "work", Since: since, Title: "Fix the upload"},
			Created: made},
		{Snapshot: pane.Snapshot{ID: "p2", Command: []string{"sleep"}, Cwd: dir, PID: pid2, Cols: 40, Rows: 6}, FD: fd2, Dir: dir, Loose: true},
	}}
	b, _ := json.Marshal(st)
	var back reloadState
	if err := json.Unmarshal(b, &back); err != nil {
		t.Fatal(err)
	}
	s.adopt(&back)
	list := s.list()
	if len(list) != 2 {
		t.Fatalf("after the reload: %+v", list)
	}
	p := list[0]
	if p.Parked == nil || p.Parked.Session != "s1" || p.Parked.Account != "work" || !p.Parked.Since.Equal(since) {
		t.Fatalf("parked after the reload: %+v", p.Parked)
	}
	if p.Agent == nil || p.Agent.Name != "claude" || p.Agent.State != proto.AgentIdle || p.Title != "Fix the upload" {
		t.Fatalf("a parked pane's agent after the reload: %+v %q", p.Agent, p.Title)
	}
	// Made when it first was, through the reload too; and so mail held
	// for it, or a reply owed to it, still finds it rather than taking it
	// for a new pane with its id.
	if !p.Created.Equal(made) {
		t.Fatalf("made at %v after the reload, was %v", p.Created, made)
	}
	if why, gone := s.mailFree("p1", made, true, time.Now()); why != "" || gone {
		t.Fatalf("mail to a parked pane: %q gone=%v", why, gone)
	}
	// One that finished while nobody looked is done still, parked: what
	// counts it among those that need looking at.
	if e, perr := s.get("p1"); perr == nil {
		e.mu.Lock()
		e.parked.State = proto.AgentDone
		e.mu.Unlock()
		if a := e.info().Agent; a == nil || a.State != proto.AgentDone {
			t.Fatalf("parked done: %+v", a)
		}
	}
	if list[1].Parked != nil || list[1].Agent != nil {
		t.Fatalf("an older pane came back parked: %+v", list[1])
	}
	var m map[string]json.RawMessage
	b, _ = json.Marshal(reloadPane{})
	json.Unmarshal(b, &m)
	if _, ok := m["parked"]; ok {
		t.Fatalf("a pane not parked writes parked: %s", b)
	}
}

// The placeholder shows as much of the last screen as fits above its
// note, blank rows below what was said left out, and an empty screen
// as nothing.
func TestParkedScreen(t *testing.T) {
	lines := []string{"one", "two", "three", "four", "", ""}
	if got := parkedScreen(lines, 6); got != "two\nthree\nfour" {
		t.Errorf("6 rows: %q", got)
	}
	if got := parkedScreen(lines, 20); got != "one\ntwo\nthree\nfour" {
		t.Errorf("20 rows: %q", got)
	}
	if got := parkedScreen(lines, 3); got != "" {
		t.Errorf("3 rows: %q", got)
	}
	if got := parkedScreen(lines, 1); got != "" {
		t.Errorf("1 row: %q", got)
	}
	if got := parkedScreen(nil, 24); got != "" {
		t.Errorf("nothing: %q", got)
	}
	// The command runs under /bin/sh and never in the person's shell.
	if c := parkedCommand(); c[0] != "/bin/sh" || !strings.Contains(c[2], parkedNote) || !strings.Contains(c[2], "exec sleep") {
		t.Errorf("placeholder: %q", c)
	}
}

// A Chat session is never parked: its program is conch chat, and waking
// would bring its agent back as a terminal instead.
func TestAChatIsNotParked(t *testing.T) {
	a5IsolateEnv(t)
	s, dir := a5Server(t)
	fd, pid := a5PtyProgram(t, "exec sleep 30")
	s.adopt(&reloadState{NextID: 2, Panes: []reloadPane{
		{Snapshot: pane.Snapshot{ID: "p1", Command: []string{"sleep"}, Cwd: dir, PID: pid, Cols: 40, Rows: 6}, FD: fd, Dir: dir, Loose: true},
	}})
	e, perr := s.get("p1")
	if perr != nil {
		t.Fatal(perr)
	}
	if why := s.unparkable(e, time.Now(), 0); why == "a chat session" {
		t.Fatalf("a plain pane called a chat")
	}
	e.mu.Lock()
	e.chat = true
	e.mu.Unlock()
	if why := s.unparkable(e, time.Now(), 0); why != "a chat session" {
		t.Fatalf("a chat: %q", why)
	}
}
