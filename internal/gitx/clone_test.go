package gitx

import (
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
)

// watchClones records what cloneFile is asked to clone, passing each on to
// clone (the real one, or a stand-in) for the length of the test. The probe
// for whether clones work at all is passed on but not recorded.
func watchClones(t *testing.T, clone func(src, dst string) error) func() []string {
	t.Helper()
	var mu sync.Mutex
	var got []string
	old := cloneFile
	cloneFile = func(src, dst string) error {
		if !strings.HasPrefix(filepath.Base(dst), ".conch-clone-probe") {
			mu.Lock()
			got = append(got, filepath.ToSlash(src))
			mu.Unlock()
		}
		return clone(src, dst)
	}
	t.Cleanup(func() { cloneFile = old })
	return func() []string {
		mu.Lock()
		defer mu.Unlock()
		out := append([]string(nil), got...)
		sort.Strings(out)
		return out
	}
}

// copyBytes stands in for a clone where the filesystem has none (tmpfs on
// Linux CI), so the path through clones runs everywhere.
func copyBytes(src, dst string) error {
	st, err := os.Lstat(src)
	if err != nil {
		return err
	}
	b, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, st.Mode().Perm())
	if err != nil {
		return err
	}
	if _, err := f.Write(b); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Chmod(dst, st.Mode().Perm())
}

// assertClean checks the worktree is clean as git status says and also as
// its index's stat data says, which is all some commands look at:
// `git apply --index` read a file checked out with stale stat data as
// "does not match index".
func assertClean(t *testing.T, wt string) {
	t.Helper()
	if s := git(t, wt, "diff-files", "--name-only"); s != "" {
		t.Errorf("index stat data out of date for:\n%s", s)
	}
	if s := git(t, wt, "status", "--porcelain"); s != "" {
		t.Errorf("worktree not clean:\n%s", s)
	}
}

func read(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// cloneRepo is a main checkout with a little of everything a checkout has.
func cloneRepo(t *testing.T) string {
	root := newRepo(t)
	write(t, root, "src/a.go", "package a\n")
	write(t, root, "src/deep/b.go", "package b\n")
	write(t, root, "run.sh", "#!/bin/sh\necho hi\n")
	if err := os.Chmod(filepath.Join(root, "run.sh"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("src/a.go", filepath.Join(root, "link")); err != nil {
		t.Fatal(err)
	}
	write(t, root, "changes.txt", "v1\n")
	git(t, root, "add", "-A")
	git(t, root, "commit", "-q", "-m", "files")
	return root
}

func TestAddWorktreeClonesMainCheckout(t *testing.T) {
	root := cloneRepo(t)
	clones := watchClones(t, copyBytes)
	// Edited and not committed: the worktree must get the committed text,
	// so this one is not taken from the main checkout.
	write(t, root, "changes.txt", "edited in main\n")
	// Ignored and untracked files are never part of a checkout.
	write(t, root, ".gitignore", "secret\n")
	write(t, root, "secret", "s\n")

	wt := filepath.Join(filepath.Dir(root), "wt")
	if err := AddWorktree(ctx, root, wt, "feat", "main"); err != nil {
		t.Fatal(err)
	}
	want := []string{"README.md", "run.sh", "src/a.go", "src/deep/b.go"}
	var got []string
	for _, src := range clones() {
		rel, _ := filepath.Rel(root, filepath.FromSlash(src))
		if !strings.HasPrefix(rel, "..") {
			got = append(got, filepath.ToSlash(rel))
		}
	}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("cloned %v, want %v", got, want)
	}
	if s := read(t, filepath.Join(wt, "changes.txt")); s != "v1\n" {
		t.Errorf("changes.txt = %q, want the committed v1", s)
	}
	if st, err := os.Stat(filepath.Join(wt, "run.sh")); err != nil || st.Mode().Perm()&0o100 == 0 {
		t.Errorf("run.sh lost its executable bit: %v %v", st, err)
	}
	if target, err := os.Readlink(filepath.Join(wt, "link")); err != nil || target != "src/a.go" {
		t.Errorf("link = %q, %v; want a symlink to src/a.go", target, err)
	}
	if _, err := os.Lstat(filepath.Join(wt, "secret")); err == nil {
		t.Error("an ignored file of the main checkout came along")
	}
	assertClean(t, wt)
	if b := git(t, wt, "branch", "--show-current"); b != "feat" {
		t.Errorf("branch = %q", b)
	}
	// The main checkout is left as it was.
	if s := git(t, root, "status", "--porcelain"); s != "M changes.txt\n?? .gitignore" && s != " M changes.txt\n?? .gitignore" {
		t.Errorf("main checkout status changed:\n%s", s)
	}
}

func TestAddWorktreeClonesOnlyWhatTheBaseShares(t *testing.T) {
	root := cloneRepo(t)
	git(t, root, "checkout", "-q", "-b", "old", "HEAD~1") // README.md only
	commit(t, root, "README.md", "changed on old\n", "old")
	git(t, root, "checkout", "-q", "main")
	clones := watchClones(t, copyBytes)

	wt := filepath.Join(filepath.Dir(root), "wt")
	if err := AddWorktree(ctx, root, wt, "old", ""); err != nil {
		t.Fatal(err)
	}
	if c := clones(); len(c) != 0 {
		t.Errorf("cloned %v from main, which old shares nothing with", c)
	}
	if s := read(t, filepath.Join(wt, "README.md")); s != "changed on old\n" {
		t.Errorf("README.md = %q", s)
	}
	if _, err := os.Stat(filepath.Join(wt, "src")); err == nil {
		t.Error("old has no src, but the worktree does")
	}
	assertClean(t, wt)
}

// A clone that turns out to differ — the main checkout written to between
// looking and cloning — is put right by the checkout that follows.
func TestAddWorktreeRewritesAStaleClone(t *testing.T) {
	root := cloneRepo(t)
	watchClones(t, func(src, dst string) error {
		if err := copyBytes(src, dst); err != nil {
			return err
		}
		if filepath.Base(src) == "a.go" {
			return os.WriteFile(dst, []byte("written meanwhile\n"), 0o644)
		}
		return nil
	})
	wt := filepath.Join(filepath.Dir(root), "wt")
	if err := AddWorktree(ctx, root, wt, "feat", "main"); err != nil {
		t.Fatal(err)
	}
	if s := read(t, filepath.Join(wt, "src/a.go")); s != "package a\n" {
		t.Errorf("src/a.go = %q, want the committed text", s)
	}
	assertClean(t, wt)
}

func TestAddWorktreeWithoutClones(t *testing.T) {
	root := cloneRepo(t)
	clones := watchClones(t, func(string, string) error { return ErrNoClone })
	wt := filepath.Join(filepath.Dir(root), "wt")
	if err := AddWorktree(ctx, root, wt, "feat", "main"); err != nil {
		t.Fatal(err)
	}
	if c := clones(); len(c) != 0 {
		t.Errorf("cloned %v on a filesystem without clones", c)
	}
	assertClean(t, wt)
	if s := read(t, filepath.Join(wt, "src/deep/b.go")); s != "package b\n" {
		t.Errorf("b.go = %q", s)
	}
	if ents, _ := os.ReadDir(filepath.Dir(wt)); len(ents) != 2 { // repo and wt: no probe left
		var names []string
		for _, e := range ents {
			names = append(names, e.Name())
		}
		t.Errorf("parent holds %v", names)
	}
}

// One file that will not clone (a permission, a race) is checked out
// instead, and the rest still clone.
func TestAddWorktreeOneCloneFails(t *testing.T) {
	root := cloneRepo(t)
	clones := watchClones(t, func(src, dst string) error {
		if filepath.Base(src) == "b.go" {
			return errors.New("refused")
		}
		return copyBytes(src, dst)
	})
	wt := filepath.Join(filepath.Dir(root), "wt")
	if err := AddWorktree(ctx, root, wt, "feat", "main"); err != nil {
		t.Fatal(err)
	}
	if len(clones()) < 4 {
		t.Errorf("clones stopped at the failure: %v", clones())
	}
	if s := read(t, filepath.Join(wt, "src/deep/b.go")); s != "package b\n" {
		t.Errorf("b.go = %q", s)
	}
	assertClean(t, wt)
}

// git runs post-checkout after making a worktree; a checkout of conch's
// own must too, since git-lfs and the like hang off it.
func TestAddWorktreeRunsPostCheckout(t *testing.T) {
	root := cloneRepo(t)
	watchClones(t, copyBytes)
	hook := filepath.Join(root, ".git", "hooks", "post-checkout")
	if err := os.WriteFile(hook, []byte("#!/bin/sh\necho \"$1 $3\" > hook-ran\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	wt := filepath.Join(filepath.Dir(root), "wt")
	if err := AddWorktree(ctx, root, wt, "feat", "main"); err != nil {
		t.Fatal(err)
	}
	if s := read(t, filepath.Join(wt, "hook-ran")); s != "0000000000000000000000000000000000000000 1\n" {
		t.Errorf("post-checkout got %q", s)
	}
}

func TestCheckoutDetachedClones(t *testing.T) {
	root := cloneRepo(t)
	clones := watchClones(t, copyBytes)
	wt := filepath.Join(filepath.Dir(root), "triage")
	if err := CheckoutDetached(ctx, root, wt, "main"); err != nil {
		t.Fatal(err)
	}
	if len(clones()) == 0 {
		t.Error("nothing cloned")
	}
	assertClean(t, wt)
	if s := git(t, wt, "rev-parse", "--abbrev-ref", "HEAD"); s != "HEAD" {
		t.Errorf("not detached: %s", s)
	}
}

// The real clone, where the filesystem has one: the copy reads the same,
// and writing it leaves the original alone.
func TestOSCloneFile(t *testing.T) {
	dir := t.TempDir()
	src, dst := filepath.Join(dir, "src"), filepath.Join(dir, "dst")
	if err := os.WriteFile(src, []byte("shared"), 0o640); err != nil {
		t.Fatal(err)
	}
	err := osCloneFile(src, dst)
	if errors.Is(err, ErrNoClone) {
		if _, serr := os.Lstat(dst); serr == nil {
			t.Error("a failed clone left a file behind")
		}
		t.Skip("no copy-on-write clones on this filesystem")
	}
	if err != nil {
		t.Fatal(err)
	}
	if s := read(t, dst); s != "shared" {
		t.Errorf("clone reads %q", s)
	}
	if st, _ := os.Stat(dst); st.Mode().Perm() != 0o640 {
		t.Errorf("clone mode %v", st.Mode().Perm())
	}
	if err := os.WriteFile(dst, []byte("changed"), 0o640); err != nil {
		t.Fatal(err)
	}
	if s := read(t, src); s != "shared" {
		t.Errorf("writing the clone changed the original: %q", s)
	}
	if err := osCloneFile(src, dst); err == nil {
		t.Error("cloned over an existing file")
	}
}

// A sparse main checkout hands its patterns to a new worktree in git's own
// add, which a checkout of every file would ignore: that is left to git.
func TestAddWorktreeSparseLeftToGit(t *testing.T) {
	root := cloneRepo(t)
	git(t, root, "sparse-checkout", "set", "--no-cone", "/README.md")
	clones := watchClones(t, copyBytes)
	wt := filepath.Join(filepath.Dir(root), "wt")
	if err := AddWorktree(ctx, root, wt, "feat", "main"); err != nil {
		t.Fatal(err)
	}
	if c := clones(); len(c) != 0 {
		t.Errorf("cloned %v into a sparse checkout", c)
	}
	if _, err := os.Stat(filepath.Join(wt, "src")); err == nil {
		t.Error("the sparse patterns were not followed")
	}
}

// What a worktree was given by clones is counted: each file that cloned
// and that git then left as it was, by its size.
func TestAddWorktreeClonedCounts(t *testing.T) {
	root := cloneRepo(t)
	watchClones(t, copyBytes)
	wt := filepath.Join(filepath.Dir(root), "wt")
	got, err := AddWorktreeCloned(ctx, root, wt, "feat", "main")
	if err != nil {
		t.Fatal(err)
	}
	var want Cloned
	for _, rel := range []string{"README.md", "run.sh", "src/a.go", "src/deep/b.go", "changes.txt"} {
		st, err := os.Stat(filepath.Join(root, rel))
		if err != nil {
			t.Fatal(err)
		}
		want.Files++
		want.Bytes += st.Size()
	}
	if got != want {
		t.Errorf("cloned %+v, want %+v", got, want)
	}
}

// A clone git had to write over is the checkout's, not a clone's, and
// is not counted.
func TestAddWorktreeClonedSkipsRewritten(t *testing.T) {
	root := cloneRepo(t)
	watchClones(t, func(src, dst string) error {
		if err := copyBytes(src, dst); err != nil {
			return err
		}
		if filepath.Base(src) == "a.go" {
			return os.WriteFile(dst, []byte("written meanwhile\n"), 0o644)
		}
		return nil
	})
	wt := filepath.Join(filepath.Dir(root), "wt")
	got, err := AddWorktreeCloned(ctx, root, wt, "feat", "main")
	if err != nil {
		t.Fatal(err)
	}
	if got.Files != 4 {
		t.Errorf("counted %d files, want 4 (a.go was written over)", got.Files)
	}
}

func TestAddWorktreeClonedNothingWithoutClones(t *testing.T) {
	root := cloneRepo(t)
	watchClones(t, func(string, string) error { return ErrNoClone })
	wt := filepath.Join(filepath.Dir(root), "wt")
	got, err := AddWorktreeCloned(ctx, root, wt, "feat", "main")
	if err != nil {
		t.Fatal(err)
	}
	if got != (Cloned{}) {
		t.Errorf("counted %+v without clones", got)
	}
}
