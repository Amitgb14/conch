package detect

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// canonical resolves symlinks, since the system answers with the real
// path (/private/var/… for macOS's temporary folders).
func canonical(t *testing.T, dir string) string {
	t.Helper()
	d, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func skipUnsupported(t *testing.T, err error) {
	t.Helper()
	if errors.Is(err, ErrDirUnsupported) {
		t.Skip("this build cannot read a process's folder (macOS without cgo)")
	}
}

func TestProcessDirOfThisProcess(t *testing.T) {
	got, err := ProcessDir(os.Getpid())
	skipUnsupported(t, err)
	if err != nil {
		t.Fatal(err)
	}
	wd, _ := os.Getwd()
	if got != canonical(t, wd) {
		t.Fatalf("ProcessDir = %q, want %q", got, canonical(t, wd))
	}
}

// Another process, started in a folder of its own: the folder a shell's
// child runs in, which is what a pane shows.
func TestProcessDirOfAChild(t *testing.T) {
	dir := t.TempDir()
	sub := filepath.Join(dir, "a folder with spaces")
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("sleep", "30")
	cmd.Dir = sub
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	got, err := ProcessDir(cmd.Process.Pid)
	skipUnsupported(t, err)
	if err != nil {
		t.Fatal(err)
	}
	if got != canonical(t, sub) {
		t.Fatalf("ProcessDir = %q, want %q", got, canonical(t, sub))
	}
}

func TestProcessDirOfNoProcess(t *testing.T) {
	for _, pid := range []int{0, -1} {
		if _, err := ProcessDir(pid); err == nil {
			t.Errorf("ProcessDir(%d) gave no error", pid)
		}
	}
	// A process that has ended.
	cmd := exec.Command("true")
	if err := cmd.Run(); err != nil {
		t.Fatal(err)
	}
	_, err := ProcessDir(cmd.Process.Pid)
	skipUnsupported(t, err)
	if err == nil {
		t.Error("ProcessDir of an ended process gave no error")
	}
}
