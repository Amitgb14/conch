package server_test

import (
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/Amitgb14/conch/internal/client"
	"github.com/Amitgb14/conch/internal/proto"
	"github.com/Amitgb14/conch/internal/server"
)

// spareShell makes $SHELL a stand-in that writes its pid to log as it
// starts and prints it, then waits: which shell a pane got, and when it
// was started, can be read from the log and its screen.
func spareShell(t *testing.T) (log string) {
	t.Helper()
	home := a5Env(t)
	log = filepath.Join(home, "shells")
	sh := filepath.Join(home, "fsh")
	script := "#!/bin/sh\necho $$ >> " + log + "\necho started-pid-$$\nexec cat >/dev/null\n"
	if err := os.WriteFile(sh, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SHELL", sh)
	return log
}

func logLines(path string) []string {
	b, _ := os.ReadFile(path)
	return strings.Fields(string(b))
}

func waitLines(t *testing.T, path string, n int) []string {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for {
		l := logLines(path)
		if len(l) >= n {
			return l
		}
		if time.Now().After(deadline) {
			t.Fatalf("%d started, want %d", len(l), n)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// stays checks that path still has exactly n lines a moment later: no
// program started that should not have.
func stays(t *testing.T, path string, n int) {
	t.Helper()
	time.Sleep(300 * time.Millisecond)
	if l := logLines(path); len(l) != n {
		t.Fatalf("%d started, want %d: %v", len(l), n, l)
	}
}

// pidOf is the pid a pane's stand-in shell printed.
func pidOf(t *testing.T, c *client.Client, id string) string {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for {
		scr := readPane(t, c, id)
		if i := strings.Index(scr, "started-pid-"); i >= 0 {
			if f := strings.Fields(scr[i+len("started-pid-"):]); len(f) > 0 {
				return f[0]
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s printed no pid:\n%s", id, scr)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// spareAmong is the one pid in the log that is no listed pane's: the
// shells start at nearly the same moment, so the log's order says nothing.
func spareAmong(t *testing.T, log string, n int, known ...string) string {
	t.Helper()
	var left []string
	for _, pid := range waitLines(t, log, n) {
		if !slices.Contains(known, pid) {
			left = append(left, pid)
		}
	}
	if len(left) != 1 {
		t.Fatalf("pids %v not a listed pane's (listed %v)", left, known)
	}
	return left[0]
}

func warm(t *testing.T, dir, body string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, "config.toml"), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func create(t *testing.T, c *client.Client, cp proto.PaneCreateParams) proto.PaneInfo {
	t.Helper()
	var p proto.PaneInfo
	if err := c.Call(t.Context(), proto.MethodPaneCreate, cp, &p); err != nil {
		t.Fatal(err)
	}
	return p
}

func alive(pid string) bool {
	n, err := strconv.Atoi(pid)
	return err == nil && syscall.Kill(n, 0) == nil
}

func waitDead(t *testing.T, pid string) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for alive(pid) {
		if time.Now().After(deadline) {
			t.Fatalf("spare %s still running", pid)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// TestWarmSpareTerminal: with [shell] warm, a terminal is kept started
// behind the last one, hidden from everybody; the next plain terminal in
// that folder is it — already started, at the size asked — and another
// is started behind it. Anything particular starts its own; another
// folder moves the spare there.
func TestWarmSpareTerminal(t *testing.T) {
	log := spareShell(t)
	c, dir := startServer(t)
	col := a5Collect(c)
	warm(t, dir, "[shell]\nwarm = true\n")
	proj, _ := filepath.EvalSymlinks(t.TempDir())

	a := create(t, c, proto.PaneCreateParams{Cwd: proj, Cols: 80, Rows: 20})
	aPid := pidOf(t, c, a.ID)
	spare := spareAmong(t, log, 2, aPid) // a, and the spare behind it
	stays(t, log, 2)
	if ps := panesNow(t, c); len(ps) != 1 {
		t.Fatalf("the spare is listed: %v", ps)
	}

	b := create(t, c, proto.PaneCreateParams{Cwd: proj, Cols: 90, Rows: 25, Name: "second"})
	if b.ID == a.ID || b.Cols != 90 || b.Rows != 25 || b.Name != "second" {
		t.Fatalf("b = %+v", b)
	}
	// b is the spare: started before it was asked for.
	if got := pidOf(t, c, b.ID); got != spare {
		t.Fatalf("b runs %s, the spare was %s", got, spare)
	}
	spare = spareAmong(t, log, 3, aPid, spare) // the next spare
	stays(t, log, 3)
	if ps := panesNow(t, c); len(ps) != 2 {
		t.Fatalf("%d panes listed", len(ps))
	}

	// Asked for variables: a shell of its own, and the spare stays.
	v := create(t, c, proto.PaneCreateParams{Cwd: proj, Env: []string{"X=1"}})
	vPid := pidOf(t, c, v.ID)
	if vPid == spare {
		t.Fatal("a pane asking for variables took the spare")
	}
	waitLines(t, log, 4)
	stays(t, log, 4)

	// Another folder: its own shell, and the spare moves there.
	other, _ := filepath.EvalSymlinks(t.TempDir())
	o1 := create(t, c, proto.PaneCreateParams{Cwd: other})
	o1Pid := pidOf(t, c, o1.ID)
	waitDead(t, spare)
	moved := spareAmong(t, log, 6, aPid, spare, vPid, o1Pid, pidOf(t, c, b.ID))
	stays(t, log, 6)
	o2 := create(t, c, proto.PaneCreateParams{Cwd: other})
	if got := pidOf(t, c, o2.ID); got != moved {
		t.Fatalf("o2 runs %s, the moved spare was %s", got, moved)
	}

	// Every pane announced once, and no spare ever. Events reach the
	// collector on their own goroutine, so the last pane's may still be on
	// its way when create returns: wait for five, then make sure no sixth
	// follows.
	created := func() int {
		col.mu.Lock()
		defer col.mu.Unlock()
		n := 0
		for _, m := range col.msgs {
			if m.Event == proto.EventPaneCreated {
				n++
			}
		}
		return n
	}
	for end := time.Now().Add(10 * time.Second); created() < 5 && time.Now().Before(end); {
		time.Sleep(20 * time.Millisecond)
	}
	time.Sleep(300 * time.Millisecond)
	if n := created(); n != 5 {
		t.Fatalf("%d pane.created events for 5 panes", n)
	}
}

// TestWarmSpareIsOffUntilAskedFor: no config, no spare.
func TestWarmSpareIsOffUntilAskedFor(t *testing.T) {
	log := spareShell(t)
	c, _ := startServer(t)
	proj, _ := filepath.EvalSymlinks(t.TempDir())
	create(t, c, proto.PaneCreateParams{Cwd: proj})
	waitLines(t, log, 1)
	stays(t, log, 1)
}

// TestWarmSpareThatEndedIsNotUsed: a spare whose program has gone is
// passed over, and a shell started for the pane.
func TestWarmSpareThatEndedIsNotUsed(t *testing.T) {
	log := spareShell(t)
	c, dir := startServer(t)
	warm(t, dir, "[shell]\nwarm = true\n")
	proj, _ := filepath.EvalSymlinks(t.TempDir())
	a := create(t, c, proto.PaneCreateParams{Cwd: proj})
	aPid := pidOf(t, c, a.ID)
	spare := spareAmong(t, log, 2, aPid)
	pid, _ := strconv.Atoi(spare)
	if err := syscall.Kill(pid, syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	waitDead(t, spare)
	time.Sleep(100 * time.Millisecond)
	b := create(t, c, proto.PaneCreateParams{Cwd: proj})
	if got := pidOf(t, c, b.ID); got == spare || got == aPid {
		t.Fatalf("b runs %s (spare %s, a %s)", got, spare, aPid)
	}
}

// TestWarmSpareTurnedOff: a spare kept while warm was on is not given out
// once it is off, and is ended.
func TestWarmSpareTurnedOff(t *testing.T) {
	log := spareShell(t)
	c, dir := startServer(t)
	warm(t, dir, "[shell]\nwarm = true\n")
	proj, _ := filepath.EvalSymlinks(t.TempDir())
	a := create(t, c, proto.PaneCreateParams{Cwd: proj})
	aPid := pidOf(t, c, a.ID)
	spare := spareAmong(t, log, 2, aPid)
	warm(t, dir, "[shell]\nwarm = false\n")
	b := create(t, c, proto.PaneCreateParams{Cwd: proj})
	if got := pidOf(t, c, b.ID); got == spare {
		t.Fatal("took a spare no longer asked for")
	}
	waitDead(t, spare)
	stays(t, log, 3)
}

// TestWarmSpareEndsWithTheServer: a spare's program does not outlive the
// server that kept it.
func TestWarmSpareEndsWithTheServer(t *testing.T) {
	log := spareShell(t)
	dir, err := os.MkdirTemp("", "conch")
	if err != nil {
		t.Fatal(err)
	}
	dir, _ = filepath.EvalSymlinks(dir)
	t.Cleanup(func() { os.RemoveAll(dir) })
	warm(t, dir, "[shell]\nwarm = true\n")
	sock := filepath.Join(dir, "s.sock")
	srv := server.New(sock, dir)
	go srv.Run()
	var c *client.Client
	for i := 0; i < 100; i++ {
		if c, err = client.Dial(sock, "test"); err == nil {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if err != nil {
		t.Fatal(err)
	}
	proj, _ := filepath.EvalSymlinks(t.TempDir())
	create(t, c, proto.PaneCreateParams{Cwd: proj})
	started := waitLines(t, log, 2)
	c.Close()
	srv.StopAndWait()
	waitDead(t, started[0])
	waitDead(t, started[1])
}

// TestWarmSpareAgentKeepsWhatItReported: an agent kept warm reports from
// the moment it starts, before anybody has taken it; what it said is the
// pane's once it is taken — its session above all. A start with a prompt
// is its own.
func TestWarmSpareAgentKeepsWhatItReported(t *testing.T) {
	_, launches := switchHome(t)
	c, dir := startServer(t)
	warm(t, dir, "[agents]\nwarm = [\"claude\"]\n")
	proj, _ := filepath.EvalSymlinks(t.TempDir())

	a := create(t, c, proto.PaneCreateParams{Agent: "claude", Cwd: proj, Cols: 80, Rows: 20})
	waitLaunches(t, launches, 2)
	n, _ := strconv.Atoi(strings.TrimPrefix(a.ID, "p"))
	spareID := "p" + strconv.Itoa(n+1)
	// Its start-up hook, as Claude sends it; not refused, though nobody
	// can see the pane yet.
	const sid = "5e5e5e5e-0000-4000-8000-000000000001"
	report(t, c, proto.AgentReportParams{ID: spareID, Agent: "claude", Event: "SessionStart", SessionID: sid})
	if _, listed := panesNow(t, c)[spareID]; listed {
		t.Fatal("the spare is listed")
	}
	// A pane that is no spare and does not exist is still refused.
	if err := c.Call(t.Context(), proto.MethodAgentReport, proto.AgentReportParams{ID: "p999", Agent: "claude", Event: "Stop"}, nil); err == nil {
		t.Fatal("a report for no pane at all was taken")
	}

	b := create(t, c, proto.PaneCreateParams{Agent: "claude", Cwd: proj, Cols: 80, Rows: 20})
	if b.ID != spareID {
		t.Fatalf("b is %s, the spare was %s", b.ID, spareID)
	}
	waitPane(t, c, b.ID, "the session it reported", func(p proto.PaneInfo) bool {
		return p.Agent != nil && p.Agent.SessionID == sid
	})
	waitLaunches(t, launches, 3)

	// A first message: started for it, with it.
	create(t, c, proto.PaneCreateParams{Agent: "claude", Cwd: proj, Prompt: "say-hello-please"})
	l := waitLaunches(t, launches, 4)
	if !strings.Contains(l[3], "say-hello-please") {
		t.Fatalf("launches %q", l)
	}
}

func waitLaunches(t *testing.T, path string, n int) []string {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for {
		b, _ := os.ReadFile(path)
		l := strings.Split(strings.TrimSpace(string(b)), "\n")
		if len(b) > 0 && len(l) >= n {
			return l
		}
		if time.Now().After(deadline) {
			t.Fatalf("%d launches, want %d: %q", len(l), n, b)
		}
		time.Sleep(20 * time.Millisecond)
	}
}
