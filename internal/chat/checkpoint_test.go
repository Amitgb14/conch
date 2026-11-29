package chat

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// repo is a scratch git repository with one commit, an identity of its
// own.
func repo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	for _, args := range [][]string{{"init", "-q"}, {"config", "user.email", "t@t"}, {"config", "user.name", "t"}} {
		if out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", err, out)
		}
	}
	write(t, dir, "a.go", "package a\n")
	write(t, dir, ".gitignore", "build/\n")
	if out, err := exec.Command("sh", "-c", "cd "+dir+" && git add -A && git commit -qm init").CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	return dir
}

func write(t *testing.T, dir, name, body string) {
	t.Helper()
	os.MkdirAll(filepath.Dir(filepath.Join(dir, name)), 0o755)
	if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func read(dir, name string) string {
	b, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil {
		return "<gone>"
	}
	return string(b)
}

func gitOut(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, _ := exec.Command("git", append([]string{"-C", dir}, args...)...).Output()
	return strings.TrimSpace(string(out))
}

func TestCheckpointRestoresTheWorktreeAndNothingElse(t *testing.T) {
	ctx := context.Background()
	dir := repo(t)
	// Work in progress before the turn: an edit, a staged file, an
	// untracked one, and something ignored.
	write(t, dir, "a.go", "package a // mine\n")
	write(t, dir, "staged.go", "package a\n")
	exec.Command("git", "-C", dir, "add", "staged.go").Run()
	write(t, dir, "notes.txt", "draft\n")
	write(t, dir, "build/out.bin", "x")
	index := gitOut(t, dir, "diff", "--cached", "--name-only")
	head := gitOut(t, dir, "rev-parse", "HEAD")

	ref := CheckpointRef("claude-s1", 1)
	sha, err := Snapshot(ctx, dir, ref, "before turn 1")
	if err != nil {
		t.Fatal(err)
	}
	if Resolve(ctx, dir, ref) != sha {
		t.Fatal("the ref does not name the checkpoint")
	}
	// Making it touched nothing.
	if gitOut(t, dir, "diff", "--cached", "--name-only") != index || gitOut(t, dir, "rev-parse", "HEAD") != head || read(dir, "a.go") != "package a // mine\n" {
		t.Fatal("snapshot touched the index, the branch or the worktree")
	}

	// The turn: edits, a new file, a deleted one, even a commit.
	write(t, dir, "a.go", "package a // agent\n")
	write(t, dir, "new.go", "package a\n")
	os.Remove(filepath.Join(dir, "notes.txt"))
	write(t, dir, "build/out.bin", "y")
	exec.Command("sh", "-c", "cd "+dir+" && git add new.go && git commit -qm agent").Run()

	if err := Restore(ctx, dir, sha); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{"a.go": "package a // mine\n", "staged.go": "package a\n", "notes.txt": "draft\n", "new.go": "<gone>", "build/out.bin": "y"} {
		if got := read(dir, name); got != want {
			t.Errorf("%s = %q, want %q", name, got, want)
		}
	}
	// The branch keeps the agent's commit: restoring writes files only.
	if gitOut(t, dir, "rev-parse", "HEAD") == head {
		t.Fatal("restore moved the branch")
	}
	if err := Restore(ctx, dir, ""); err == nil {
		t.Fatal("restored nothing")
	}
}

func TestCheckpointInARepositoryWithNoCommit(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	exec.Command("git", "-C", dir, "init", "-q").Run()
	write(t, dir, "first.txt", "one\n")
	sha, err := Snapshot(ctx, dir, CheckpointRef("k", 1), "x")
	if err != nil || sha == "" {
		t.Fatal(err)
	}
	write(t, dir, "first.txt", "two\n")
	if err := Restore(ctx, dir, sha); err != nil || read(dir, "first.txt") != "one\n" {
		t.Fatal(err, read(dir, "first.txt"))
	}
	if _, err := Snapshot(ctx, t.TempDir(), "refs/conch/x", "x"); err == nil {
		t.Fatal("a checkpoint outside a repository")
	}
}

func TestCheckpointPruneAndDrop(t *testing.T) {
	ctx := context.Background()
	dir := repo(t)
	for i := 1; i <= 3; i++ {
		if _, err := Snapshot(ctx, dir, CheckpointRef("k", i), "x"); err != nil {
			t.Fatal(err)
		}
	}
	Prune(ctx, dir, "refs/conch/checkpoints/", time.Hour)
	if Resolve(ctx, dir, CheckpointRef("k", 2)) == "" {
		t.Fatal("pruned a new checkpoint")
	}
	Prune(ctx, dir, "refs/conch/checkpoints/", -time.Hour)
	if Resolve(ctx, dir, CheckpointRef("k", 2)) != "" {
		t.Fatal("kept an old checkpoint")
	}
	Snapshot(ctx, dir, CheckpointRef("k", 1), "x")
	Snapshot(ctx, dir, CheckpointRef("other", 1), "x")
	DropAll(ctx, dir, "refs/conch/checkpoints/k/")
	if Resolve(ctx, dir, CheckpointRef("k", 1)) != "" || Resolve(ctx, dir, CheckpointRef("other", 1)) == "" {
		t.Fatal("dropped the wrong refs")
	}
	if !strings.HasPrefix(StashRef("k", time.Unix(5, 0)), "refs/conch/stash/k/5") {
		t.Fatal(StashRef("k", time.Unix(5, 0)))
	}
}

func TestBranch(t *testing.T) {
	dir := repo(t)
	b := Branch(context.Background(), dir)
	if b == "" {
		t.Fatal("no branch")
	}
	exec.Command("git", "-C", dir, "checkout", "-q", "--detach").Run()
	if Branch(context.Background(), dir) != "" {
		t.Fatal("a detached HEAD named a branch")
	}
}

// What a turn changed: from its checkpoint to the next one, or to the
// worktree as it is now for the latest — untracked files too, ignored
// ones not.
func TestCheckpointChanges(t *testing.T) {
	ctx := context.Background()
	dir := repo(t)
	before, _ := Snapshot(ctx, dir, CheckpointRef("k", 1), "x")
	write(t, dir, "a.go", "package a\n\nvar x = 1\n")
	write(t, dir, "new.go", "package a\n")
	os.Remove(filepath.Join(dir, ".gitignore"))
	write(t, dir, "build/out.bin", "y") // ignored no longer: .gitignore went, so it counts
	after, _ := Snapshot(ctx, dir, CheckpointRef("k", 2), "x")
	write(t, dir, "later.go", "package a\n")

	files, err := Changes(ctx, dir, before, after)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, f := range files {
		got[f.Path] = fmt.Sprintf("%s+%d-%d", f.Code, f.Added, f.Deleted)
	}
	if got["a.go"] != "M+2-0" || got["new.go"] != "A+1-0" || got[".gitignore"] != "D+0-1" || got["later.go"] != "" {
		t.Fatalf("%v", got)
	}
	// To now: what was written since the last checkpoint too.
	now, err := Changes(ctx, dir, before, "")
	if err != nil || len(now) != len(files)+1 {
		t.Fatalf("%v %+v", err, now)
	}
	d, err := FileDiff(ctx, dir, before, after, "a.go")
	if err != nil || !strings.Contains(d, "+var x = 1") || !strings.HasPrefix(d, "diff --git") {
		t.Fatalf("%v %q", err, d)
	}
	if d, _ := FileDiff(ctx, dir, before, "", "later.go"); !strings.Contains(d, "+package a") {
		t.Fatalf("%q", d)
	}
	if _, err := Changes(ctx, dir, "", after); err == nil {
		t.Fatal("changes from nothing")
	}
}
