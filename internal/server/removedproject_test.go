package server

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/Amitgb14/conch/internal/pane"
	"github.com/Amitgb14/conch/internal/proto"
)

// A project removed while a pane still works in it stays removed: the
// pane is in no project from then on — said at once, and carried so
// through a reload — rather than the reload adding the project back from
// the pane's folder (seen: an agent left running in a worktree brought a
// removed project back at every reinstall).
func TestRemovedProjectStaysRemoved(t *testing.T) {
	a5IsolateEnv(t)
	s, dir := a5Server(t)
	repo := filepath.Join(dir, "api")
	os.MkdirAll(repo, 0o755)
	for _, args := range [][]string{{"init", "-q", "-b", "main"}, {"-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-q", "--allow-empty", "-m", "init"}} {
		if out, err := exec.Command("git", append([]string{"-C", repo}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	info, perr := s.start(proto.PaneCreateParams{Command: []string{"/bin/sleep", "30"}, Cwd: repo, Cols: 40, Rows: 6}, nil, nil)
	if perr != nil {
		t.Fatal(perr)
	}
	t.Cleanup(func() { s.close(info.ID) })
	if info.ProjectID == "" {
		t.Fatal("the pane is in no project to begin with")
	}
	e, _ := s.get(info.ID)
	if s.paneProject(e) == nil {
		t.Fatal("paneProject: none while the project is there")
	}

	if _, perr := s.removeProject(proto.ProjectRemoveParams{ID: info.ProjectID}); perr != nil {
		t.Fatal(perr)
	}
	// At once: the pane says it is in no project, and on no branch of it.
	if got := e.info(); got.ProjectID != "" || got.Branch != "" {
		t.Fatalf("after the remove the pane is in %q on %q", got.ProjectID, got.Branch)
	}
	// What a reload carries: loose, so the new server does not add the
	// project back from the pane's folder.
	if s.paneProject(e) != nil {
		t.Fatal("a reload would carry it in the removed project")
	}

	// And the new server, given that, leaves the project out.
	fd, pid := a5PtyProgram(t, "exec sleep 30")
	s2, _ := a5Server(t)
	st := &reloadState{NextID: 2, Panes: []reloadPane{{Snapshot: pane.Snapshot{ID: "p1", Command: []string{"sleep"}, Cwd: repo, PID: pid, Cols: 40, Rows: 6},
		FD: fd, Dir: repo, Loose: s.paneProject(e) == nil}}}
	b, _ := json.Marshal(st)
	var back reloadState
	if err := json.Unmarshal(b, &back); err != nil {
		t.Fatal(err)
	}
	s2.adopt(&back)
	if list := s2.projects.list(); len(list) != 0 {
		t.Fatalf("the reload added back %+v", list)
	}
	if got := s2.list(); len(got) != 1 || got[0].ProjectID != "" {
		t.Fatalf("after the reload: %+v", got)
	}

	// Added again by hand, the pane is in it again.
	if _, err := s.projects.add(repo, false); err != nil {
		t.Fatal(err)
	}
	if got := e.info(); got.ProjectID != info.ProjectID {
		t.Fatalf("re-added: the pane is in %q", got.ProjectID)
	}
}
