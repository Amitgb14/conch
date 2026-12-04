package gitx

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func foldersRepo(t *testing.T) string {
	root := newRepo(t)
	commit(t, root, ".gitignore", "node_modules\nmacos/vendor\nbuild/\n.env\n", "ignore")
	write(t, root, "node_modules/a/index.js", "a\n")
	write(t, root, "web/node_modules/b/index.js", "b\n")
	write(t, root, "web/node_modules/.bin/x", "x\n")
	write(t, root, "macos/vendor/Kit.xcframework/lib.a", "lib\n")
	write(t, root, "build/out.o", "o\n")
	write(t, root, ".env", "T=1\n")
	return root
}

func TestIgnoredFolders(t *testing.T) {
	root := foldersRepo(t)
	for _, tc := range []struct {
		patterns []string
		want     string
	}{
		{nil, ""},
		{[]string{".env", "*.txt"}, ""}, // file patterns are not folders
		{[]string{"node_modules/"}, "node_modules/,web/node_modules/"},
		{[]string{"macos/vendor/"}, "macos/vendor/"},
		{[]string{"vendor/"}, "macos/vendor/"},   // a name alone is that folder at any depth
		{[]string{"acos/vendor/", "out.o/"}, ""}, // a path is matched whole; a file is no folder
		{[]string{"web/*/"}, "web/node_modules/"},
		{[]string{"node_modules/", "macos/vendor/", "node_modules/"}, "macos/vendor/,node_modules/,web/node_modules/"},
		{[]string{"  build/  "}, "build/"},
	} {
		got, err := IgnoredFolders(ctx, root, tc.patterns)
		if err != nil {
			t.Fatal(err)
		}
		if s := strings.Join(got, ","); s != tc.want {
			t.Errorf("IgnoredFolders(%q) = %q, want %q", tc.patterns, s, tc.want)
		}
	}
	if _, err := IgnoredFolders(ctx, t.TempDir(), []string{"node_modules/"}); err == nil {
		t.Error("no error outside a repository")
	}
}

// A folder pattern is IgnoredFolders' to list: as a pathspec it would list
// every file under the folder one by one.
func TestUntrackedFilesSkipsFolderPatterns(t *testing.T) {
	root := foldersRepo(t)
	got, err := UntrackedFiles(ctx, root, []string{".env", "node_modules/", "macos/vendor/"}, true)
	if err != nil {
		t.Fatal(err)
	}
	if s := strings.Join(got, ","); s != ".env" {
		t.Errorf("UntrackedFiles = %q, want only .env", s)
	}
	if got, err := UntrackedFiles(ctx, root, []string{"node_modules/"}, true); err != nil || len(got) != 0 {
		t.Errorf("folder patterns alone: %q %v", got, err)
	}
}

func TestCloneTreeWalk(t *testing.T) {
	watchClones(t, copyBytes)
	src := filepath.Join(t.TempDir(), "src")
	write(t, src, "a/b/c.js", "c\n")
	write(t, src, "top.js", "top\n")
	if err := os.Chmod(filepath.Join(src, "top.js"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("a/b/c.js", filepath.Join(src, "link")); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(src, "empty"), 0o700); err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(t.TempDir(), "dst")
	if err := cloneTreeWalk(src, dst); err != nil {
		t.Fatal(err)
	}
	if s := read(t, filepath.Join(dst, "a/b/c.js")); s != "c\n" {
		t.Errorf("c.js = %q", s)
	}
	if st, err := os.Stat(filepath.Join(dst, "top.js")); err != nil || st.Mode().Perm() != 0o755 {
		t.Errorf("top.js: %v %v", st, err)
	}
	if target, err := os.Readlink(filepath.Join(dst, "link")); err != nil || target != "a/b/c.js" {
		t.Errorf("link: %q %v", target, err)
	}
	if st, err := os.Stat(filepath.Join(dst, "empty")); err != nil || !st.IsDir() || st.Mode().Perm() != 0o700 {
		t.Errorf("empty dir: %v %v", st, err)
	}
	if err := cloneTreeWalk(src, dst); err == nil {
		t.Error("cloned over an existing folder")
	}
}

// Without clones a folder is not copied at all — copying node_modules byte
// for byte into every worktree is the cost this exists to avoid — and
// nothing half made is left.
func TestCloneTreeWalkWithoutClones(t *testing.T) {
	n := 0
	watchClones(t, func(src, dst string) error {
		if n++; n == 2 {
			return ErrNoClone
		}
		return copyBytes(src, dst)
	})
	src := filepath.Join(t.TempDir(), "src")
	write(t, src, "a.js", "a\n")
	write(t, src, "b.js", "b\n")
	write(t, src, "c.js", "c\n")
	dst := filepath.Join(t.TempDir(), "dst")
	if err := cloneTreeWalk(src, dst); !errors.Is(err, ErrNoClone) {
		t.Fatalf("err = %v, want ErrNoClone", err)
	}
	if _, err := os.Lstat(dst); err == nil {
		t.Error("a partial folder was left behind")
	}
}

// The platform's own folder clone, where the filesystem has clones.
func TestCloneTree(t *testing.T) {
	src := filepath.Join(t.TempDir(), "src")
	write(t, src, "x/y.js", "y\n")
	dst := filepath.Join(t.TempDir(), "dst")
	err := CloneTree(src, dst)
	if errors.Is(err, ErrNoClone) {
		t.Skip("no copy-on-write clones on this filesystem")
	}
	if err != nil {
		t.Fatal(err)
	}
	if s := read(t, filepath.Join(dst, "x/y.js")); s != "y\n" {
		t.Errorf("y.js = %q", s)
	}
	write(t, dst, "x/y.js", "changed\n")
	if s := read(t, filepath.Join(src, "x/y.js")); s != "y\n" {
		t.Errorf("writing the clone changed the original: %q", s)
	}
}

func TestTreeSize(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "a", "12345")
	write(t, dir, "sub/b", "123")
	if err := os.Symlink("a", filepath.Join(dir, "link")); err != nil {
		t.Fatal(err)
	}
	got := TreeSize(dir)
	if got != (Cloned{Files: 2, Bytes: 8}) {
		t.Errorf("TreeSize = %+v, want 2 files, 8 bytes (a symlink is neither)", got)
	}
	if got := TreeSize(filepath.Join(dir, "missing")); got != (Cloned{}) {
		t.Errorf("missing folder = %+v", got)
	}
	if got := TreeSize(filepath.Join(dir, "a")); got != (Cloned{Files: 1, Bytes: 5}) {
		t.Errorf("a file = %+v", got)
	}
}
