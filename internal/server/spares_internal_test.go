package server

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/Amitgb14/conch/internal/pane"
	"github.com/Amitgb14/conch/internal/proto"
)

func TestSpareKeyForTakesOnlyPlainCreates(t *testing.T) {
	dir, _ := filepath.EvalSymlinks(t.TempDir())
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(dir, link); err != nil {
		t.Fatal(err)
	}
	home, _ := filepath.EvalSymlinks(t.TempDir())
	t.Setenv("HOME", home)

	plain := []proto.PaneCreateParams{
		{Cwd: dir},
		{Cwd: dir, Agent: "claude", Cols: 80, Rows: 24, Name: "mine", NoProject: true},
		{Cwd: dir, Env: []string{}, Command: []string{}}, // empty, not asked for
	}
	for _, cp := range plain {
		k, ok := spareKeyFor(cp)
		if !ok || k.dir != dir || k.agent != cp.Agent || k.noProject != cp.NoProject {
			t.Errorf("%+v: key %+v ok %v", cp, k, ok)
		}
	}
	// The folder resolved: a link to it and it are the same spare's.
	if k, ok := spareKeyFor(proto.PaneCreateParams{Cwd: link}); !ok || k.dir != dir {
		t.Errorf("through a link: %+v %v", k, ok)
	}
	// No folder: home, as a pane would start in.
	if k, ok := spareKeyFor(proto.PaneCreateParams{}); !ok || k.dir != home {
		t.Errorf("no folder: %+v %v", k, ok)
	}

	particular := []proto.PaneCreateParams{
		{Cwd: dir, Prompt: "fix it"},
		{Cwd: dir, Command: []string{"vim"}},
		{Cwd: dir, Env: []string{"A=1"}},
		{Cwd: dir, Agent: "claude", AgentArgs: "--model opus"},
		{Cwd: dir, Agent: "claude", Account: "work"},
		{Cwd: dir, Agent: "claude", Chat: true},
		{Cwd: dir, ChatResume: "s1"},
		{Cwd: dir, ShellTheme: "robbyrussell"},
		{Cwd: dir, SSH: "busybox"},
		{Cwd: filepath.Join(dir, "not-there")},
	}
	for _, cp := range particular {
		if k, ok := spareKeyFor(cp); ok {
			t.Errorf("%+v took a spare (%+v)", cp, k)
		}
	}
}

func TestWantedKinds(t *testing.T) {
	if !wanted("", true, nil) || wanted("", false, []string{"claude"}) {
		t.Error("terminal")
	}
	if !wanted("claude", false, []string{"codex", "claude"}) || wanted("codex", true, []string{"claude"}) || wanted("claude", true, nil) {
		t.Error("agents")
	}
}

func TestSpareSetHoldsReportsUntilDrained(t *testing.T) {
	ss := newSpareSet()
	if ss.hold(proto.AgentReportParams{ID: "p9"}) {
		t.Fatal("held a report for a pane that is no spare")
	}
	// A spare stands in without a program: only its ID is read here.
	sp := &spare{key: spareKey{agent: "claude", dir: "/x"}, taken: make(chan struct{})}
	sp.e = testEntry(t, "p9")
	if !ss.keep(sp) {
		t.Fatal("not kept")
	}
	if got := ss.ids(); len(got) != 1 || got[0] != "p9" {
		t.Fatalf("ids %v", got)
	}
	for i := 0; i < spareReportsMax+10; i++ {
		if !ss.hold(proto.AgentReportParams{ID: "p9", Event: "e"}) {
			t.Fatal("a spare's report not held")
		}
	}
	if len(sp.reports) != spareReportsMax {
		t.Fatalf("%d reports kept", len(sp.reports))
	}
	// Another folder's create does not take it; this one's does.
	if ss.take(spareKey{agent: "claude", dir: "/y"}) != nil {
		t.Fatal("taken for another folder")
	}
	if ss.take(spareKey{agent: "claude", dir: "/x"}) != sp {
		t.Fatal("not taken")
	}
	// Taken, still draining: reports wait behind the held ones.
	if !ss.hold(proto.AgentReportParams{ID: "p9", Event: "late"}) {
		t.Fatal("a report while draining went past the held ones")
	}
	// All of them, the late one last: once taken nothing is dropped.
	if rs := ss.drain(sp); len(rs) != spareReportsMax+1 || rs[len(rs)-2].Event != "e" || rs[len(rs)-1].Event != "late" {
		t.Fatalf("first drain %d", len(rs))
	}
	if ss.drain(sp) != nil {
		t.Fatal("drained twice")
	}
	if ss.hold(proto.AgentReportParams{ID: "p9"}) {
		t.Fatal("held after the pane took over")
	}
	if ss.forget(sp) {
		t.Fatal("forgot a spare already taken")
	}
}

func TestSpareSetMovesAndCloses(t *testing.T) {
	ss := newSpareSet()
	a := &spare{key: spareKey{dir: "/a"}, e: testEntry(t, "p1"), taken: make(chan struct{})}
	ss.keep(a)
	// Kept there: nothing to start.
	if old, ok := ss.startFill(spareKey{dir: "/a"}); ok || old != nil {
		t.Fatal("started a second spare where one is kept")
	}
	// Another folder: the old one is handed back to close.
	old, ok := ss.startFill(spareKey{dir: "/b"})
	if !ok || old != a {
		t.Fatalf("move: %v %v", old, ok)
	}
	// While one is being started, no second.
	if _, ok := ss.startFill(spareKey{dir: "/c"}); ok {
		t.Fatal("two starts of one kind at once")
	}
	ss.endFill("")
	b := &spare{key: spareKey{agent: "claude", dir: "/b"}, e: testEntry(t, "p2"), taken: make(chan struct{})}
	ss.keep(b)
	if gone := ss.unwanted(func(kind string) bool { return kind != "claude" }); len(gone) != 1 || gone[0] != b {
		t.Fatalf("unwanted %v", gone)
	}
	c := &spare{key: spareKey{dir: "/c"}, e: testEntry(t, "p3"), taken: make(chan struct{})}
	ss.keep(c)
	// Before a reload: dropped, and kept again after.
	if got := ss.closeAll(false); len(got) != 1 || got[0] != c {
		t.Fatalf("drop %v", got)
	}
	if !ss.keep(c) {
		t.Fatal("not kept after a reload's drop")
	}
	// Stopping: closed for good.
	ss.closeAll(true)
	if ss.keep(c) {
		t.Fatal("kept after the server stopped")
	}
	if _, ok := ss.startFill(spareKey{dir: "/d"}); ok {
		t.Fatal("a spare started after the server stopped")
	}
}

// testEntry is an entry around a program that sleeps, ended with the test.
func testEntry(t *testing.T, id string) *entry {
	t.Helper()
	p, err := pane.Start(pane.Options{ID: id, Command: []string{"/bin/sleep", "30"}, Cwd: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.Close)
	return newEntry(p, "", nil, nil)
}

// TestServersOwnPanesLeaveTheSpare: only a pane somebody asked for takes
// a spare. The server's own (a task, a resume, a review) started with
// plain parameters is started as before, and the spare stays where it was.
func TestServersOwnPanesLeaveTheSpare(t *testing.T) {
	home, _ := filepath.EvalSymlinks(t.TempDir())
	t.Setenv("HOME", home)
	t.Setenv("SHELL", "/bin/sh")
	for _, k := range []string{"CONCH_SOCKET", "CONCH_PANE_ID", "CONCH_TOKEN", "ZDOTDIR"} {
		t.Setenv(k, "")
	}
	dir, err := os.MkdirTemp("", "sp")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	if err := os.WriteFile(filepath.Join(dir, "config.toml"), []byte("[shell]\nwarm = true\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	s := New(filepath.Join(dir, "s.sock"), dir)
	t.Cleanup(func() {
		s.closeSpares()
		s.mu.Lock()
		var es []*entry
		for _, e := range s.panes {
			es = append(es, e)
		}
		s.mu.Unlock()
		for _, e := range es {
			e.p.Close()
		}
	})
	proj, _ := filepath.EvalSymlinks(t.TempDir())
	key, _ := spareKeyFor(proto.PaneCreateParams{Cwd: proj})
	s.fillSpare(key, proj, 80, 20)
	kept := s.spares.ids()
	if len(kept) != 1 {
		t.Fatalf("spares %v", kept)
	}
	info, perr := s.create(proto.PaneCreateParams{Cwd: proj, Cols: 80, Rows: 20})
	if perr != nil {
		t.Fatal(perr.Message)
	}
	if info.ID == kept[0] {
		t.Fatal("the server's own pane took the spare")
	}
	if got := s.spares.ids(); len(got) != 1 || got[0] != kept[0] {
		t.Fatalf("spares after %v, were %v", got, kept)
	}
	// Somebody asking takes it.
	info, perr = s.createAsked(proto.PaneCreateParams{Cwd: proj, Cols: 80, Rows: 20})
	if perr != nil {
		t.Fatal(perr.Message)
	}
	if info.ID != kept[0] {
		t.Fatalf("asked for: %s, the spare was %s", info.ID, kept[0])
	}
}
