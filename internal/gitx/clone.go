package gitx

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// ErrNoClone is what a clone says on a system or filesystem that cannot
// share a file's blocks with another.
var ErrNoClone = errors.New("gitx: copy-on-write clones are not supported here")

// cloneFile makes dst a copy-on-write clone of src: a new file that shares
// src's blocks on disk until either is written. It is a variable so tests
// can watch it, or make it fail as a filesystem without clones does.
var cloneFile = osCloneFile

// cloneInto clones the regular file src to dst, making dst's directory.
// dst must not exist.
func cloneInto(src, dst string) error {
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	return cloneFile(src, dst)
}

// CloneFile is cloneFile for other packages: a copy-on-write copy of the
// regular file src at dst, which must not exist, or an error — the caller
// copies the bytes instead.
func CloneFile(src, dst string) error { return cloneFile(src, dst) }

// Cloned is what a checkout was given by copy-on-write clones rather
// than written: files and their bytes, which it shares with the main
// checkout until either side changes them. It is what a worktree saved
// as it was made; edits since take back only what they change.
type Cloned struct {
	Files int
	Bytes int64
}

// addCloned runs `git worktree add OPTS PATH REF...`, whose checkout will
// be target, sharing what it can with the main checkout at root.
//
// Every worktree is a whole checkout of its own, and most of its files are
// byte for byte the main checkout's. Where the filesystem can clone (APFS,
// Btrfs, XFS), those files are cloned from the main checkout rather than
// written: the worktree shares their blocks until one side changes, so a
// new worktree costs almost nothing on disk. Only a file whose blob is the
// one target has, at the same mode, and which the main checkout has not
// changed, is cloned; git then checks every file and writes whatever did
// not clone or does not match, so the result is git's own checkout
// whatever happened in between. Where nothing clones, it is a plain
// `git worktree add`.
func addCloned(ctx context.Context, root, path, target string, opts []string, ref ...string) (Cloned, error) {
	plan := clonePlan(ctx, root, target)
	if len(plan) == 0 || !clonesInto(root, plan[0], filepath.Dir(path)) {
		args := append(append([]string{"worktree", "add"}, opts...), path)
		_, err := run(ctx, root, append(args, ref...)...)
		return Cloned{}, err
	}
	args := append(append([]string{"worktree", "add", "--no-checkout"}, opts...), path)
	if _, err := run(ctx, root, append(args, ref...)...); err != nil {
		return Cloned{}, err
	}
	got, err := cloneCheckout(ctx, root, path, plan)
	if err != nil {
		// Leave nothing half made behind, as git does when its add fails.
		_, _ = run(context.WithoutCancel(ctx), root, "worktree", "remove", "--force", path)
		return Cloned{}, err
	}
	return got, nil
}

// clonePlan lists the files of target that the main checkout at root has
// as they are in target: the same blob and mode in its index, and not
// changed since (as far as the index's stat data says). Regular files
// only: a symlink or a submodule is git's to write.
//
// A sparse main checkout gets no plan: git's own add gives the new
// worktree its sparse patterns, which a checkout of every file would not.
func clonePlan(ctx context.Context, root, target string) []string {
	if out, _ := run(ctx, root, "config", "--bool", "core.sparseCheckout"); strings.TrimSpace(string(out)) == "true" {
		return nil
	}
	tree, err := run(ctx, root, "ls-tree", "-r", "-z", "--full-tree", target)
	if err != nil {
		return nil
	}
	want := map[string]string{} // path → "mode sha"
	for _, ent := range splitNUL(tree) {
		meta, p, ok := strings.Cut(ent, "\t")
		f := strings.Fields(meta) // mode type sha
		if !ok || len(f) != 3 || f[1] != "blob" || (f[0] != "100644" && f[0] != "100755") {
			continue
		}
		want[p] = f[0] + " " + f[2]
	}
	if len(want) == 0 {
		return nil
	}
	index, err := run(ctx, root, "ls-files", "-s", "-z")
	if err != nil {
		return nil
	}
	// diff-files without a refresh names every file whose stat data moved,
	// changed or not; leaving those out costs only a clone.
	changed := map[string]bool{}
	if out, err := run(ctx, root, "diff-files", "--name-only", "-z"); err == nil {
		for _, p := range splitNUL(out) {
			changed[p] = true
		}
	} else {
		return nil
	}
	var plan []string
	for _, ent := range splitNUL(index) {
		meta, p, ok := strings.Cut(ent, "\t")
		f := strings.Fields(meta) // mode sha stage
		if !ok || len(f) != 3 || f[2] != "0" || changed[p] {
			continue
		}
		if want[p] == f[0]+" "+f[1] {
			plan = append(plan, p)
		}
	}
	return plan
}

// clonesInto says whether a file of root clones into dir: the main
// checkout's filesystem has clones and dir is on it.
func clonesInto(root, rel, dir string) bool {
	probe := filepath.Join(dir, fmt.Sprintf(".conch-clone-probe-%d", os.Getpid()))
	os.Remove(probe)
	err := cloneFile(filepath.Join(root, filepath.FromSlash(rel)), probe)
	os.Remove(probe)
	return err == nil
}

// cloneCheckout fills the worktree at path, made with --no-checkout, by
// cloning plan from root and having git check out the rest. It returns
// what stayed a clone.
func cloneCheckout(ctx context.Context, root, path string, plan []string) (Cloned, error) {
	type clone struct {
		dst string
		st  os.FileInfo
	}
	var made []clone
	for _, rel := range plan {
		src := filepath.Join(root, filepath.FromSlash(rel))
		if st, err := os.Lstat(src); err != nil || !st.Mode().IsRegular() {
			continue
		}
		dst := filepath.Join(path, filepath.FromSlash(rel))
		err := cloneInto(src, dst)
		if errors.Is(err, ErrNoClone) {
			break // git writes the rest
		}
		// Any other failure leaves the file to git as well.
		if err == nil {
			if st, err := os.Lstat(dst); err == nil {
				made = append(made, clone{dst, st})
			}
		}
	}
	if _, err := run(ctx, path, "read-tree", "HEAD"); err != nil {
		return Cloned{}, err
	}
	// Index the clones, reading each: one that differs stays marked as
	// changed and is written over below. Exit 1 says some did.
	if _, _, err := runCodes(ctx, path, []int{1}, "update-index", "-q", "--refresh"); err != nil {
		return Cloned{}, err
	}
	// -f writes over what is there but not up to date; a file that is,
	// which every clone that matched now is, git leaves alone. -u records
	// the stat data of what it writes: without it those entries look
	// changed to anything that does not refresh first (`git apply --index`).
	if _, err := run(ctx, path, "checkout-index", "-a", "-f", "-u"); err != nil {
		return Cloned{}, err
	}
	// A clone git wrote over is a new file (git writes beside and
	// renames), so only those still the file that was cloned count.
	var got Cloned
	for _, c := range made {
		if st, err := os.Lstat(c.dst); err == nil && os.SameFile(st, c.st) && st.ModTime().Equal(c.st.ModTime()) {
			got.Files++
			got.Bytes += st.Size()
		}
	}
	head, err := run(ctx, path, "rev-parse", "HEAD")
	if err != nil {
		return Cloned{}, err
	}
	// What `git worktree add` itself runs after its checkout. `git hook`
	// is git 2.36's; an older git has no way to run one for us.
	_, err = run(ctx, path, "hook", "run", "--ignore-missing", "post-checkout", "--",
		strings.Repeat("0", len(strings.TrimSpace(string(head)))), strings.TrimSpace(string(head)), "1")
	var ge *gitError
	if errors.As(err, &ge) && strings.Contains(ge.stderr, "is not a git command") {
		err = nil
	}
	if err != nil {
		return Cloned{}, err
	}
	return got, nil
}
