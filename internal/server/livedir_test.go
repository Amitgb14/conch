package server

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/Amitgb14/conch/internal/detect"
	"github.com/Amitgb14/conch/internal/proto"
)

// paneUpdates collects the pane.updated events a listener saw for pane id.
func paneUpdates(ev *a5Events, id string) []proto.PaneInfo {
	ev.mu.Lock()
	defer ev.mu.Unlock()
	var out []proto.PaneInfo
	for _, m := range ev.msgs {
		var p proto.PaneInfo
		if m.Event == proto.EventPaneUpdated && json.Unmarshal(m.Data, &p) == nil && p.ID == id {
			out = append(out, p)
		}
	}
	return out
}

func resolvedDir(t *testing.T, d string) string {
	t.Helper()
	r, err := filepath.EvalSymlinks(d)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// startShellPane starts an interactive /bin/sh in start and returns it.
func startShellPane(t *testing.T, s *Server, start string) (*entry, proto.PaneInfo) {
	t.Helper()
	res, perr := s.dispatch(&client{subs: map[string]*subscription{}}, proto.Message{Method: proto.MethodPaneCreate,
		Params: proto.Marshal(proto.PaneCreateParams{Command: []string{"/bin/sh"}, Cwd: start, Env: []string{"PS1=$ ", "ENV="},
			Cols: 60, Rows: 8, NoProject: true})})
	if perr != nil {
		t.Fatal(perr)
	}
	info := res.(proto.PaneInfo)
	return a5Entry(t, s, info.ID), info
}

// A shell that cds: the pane's Dir follows it and clients are told, while
// Cwd stays where the pane started. A program started from it shows its
// own folder — an agent started after a cd is where it runs.
func TestPaneDirFollowsCd(t *testing.T) {
	a5IsolateEnv(t)
	if _, err := detect.ProcessDir(os.Getpid()); errors.Is(err, detect.ErrDirUnsupported) {
		t.Skip("this build cannot read a process's folder; TestPaneDirFromOSC7 covers it")
	}
	s, _ := a5Server(t)
	ev := a5Listen(t, s)
	start, there, other := t.TempDir(), t.TempDir(), t.TempDir()
	e, info := startShellPane(t, s, start)

	a5WaitFor(t, "the starting folder", func() bool { s.observe(e); return e.info().Dir == resolvedDir(t, start) })

	e.p.SendText("cd '"+there+"'\n", false)
	a5WaitFor(t, "pane.updated after cd", func() bool {
		s.observe(e)
		u := paneUpdates(ev, info.ID)
		return len(u) > 0 && u[len(u)-1].Dir == resolvedDir(t, there)
	})
	if got := e.info(); got.Cwd != info.Cwd {
		t.Fatalf("Cwd moved with the shell: %q, want %q", got.Cwd, info.Cwd)
	}

	// The shell stays put; what it runs is elsewhere and in front.
	e.p.SendText("(cd '"+other+"' && exec sleep 30)\n", false)
	a5WaitFor(t, "the folder of the program in front", func() bool { s.observe(e); return e.info().Dir == resolvedDir(t, other) })
	e.p.SendKeys([]string{"ctrl+c"})
	a5WaitFor(t, "back at the shell", func() bool { s.observe(e); return e.info().Dir == resolvedDir(t, there) })
}

// A build that cannot ask the system (macOS without cgo) takes what the
// shell reports with OSC 7; with neither, Dir is empty, and an exited
// pane has none.
func TestPaneDirFromOSC7(t *testing.T) {
	a5IsolateEnv(t)
	old := processDir
	t.Cleanup(func() { processDir = old })
	processDir = func(int) (string, error) { return "", detect.ErrDirUnsupported }
	s, _ := a5Server(t)
	ev := a5Listen(t, s)
	e, info := startShellPane(t, s, t.TempDir())

	s.observe(e)
	if d := e.info().Dir; d != "" {
		t.Fatalf("before any report: %q", d)
	}
	e.p.SendText(`printf '\033]7;file://localhost/reported/here\007'`+"\n", false)
	a5WaitFor(t, "pane.updated with the reported folder", func() bool {
		s.observe(e)
		u := paneUpdates(ev, info.ID)
		return len(u) > 0 && u[len(u)-1].Dir == "/reported/here"
	})

	e.p.SendText("exit\n", false)
	a5WaitFor(t, "the pane to end", func() bool { return e.info().State != proto.PaneRunning })
	if d := e.info().Dir; d != "" {
		t.Fatalf("an exited pane has Dir %q", d)
	}
}
