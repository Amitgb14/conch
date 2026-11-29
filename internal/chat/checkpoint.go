package chat

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/Amitgb14/conch/internal/proto"
)

// Checkpoints: before each turn of a Chat session the server saves the
// worktree's whole state — every file git does not ignore, tracked or
// not — as a commit under refs/conch/checkpoints/, so a turn's edits can
// be undone and a fork can start from where a turn left things. It is
// written through an index of its own, so the person's index, worktree
// and branch are never touched; restoring writes files and nothing else.
// Before files are restored, what is there is saved the same way under
// refs/conch/stash/, so nothing is lost by it.

// CheckpointRef is the ref turn's checkpoint is kept under.
func CheckpointRef(key string, turn int) string {
	return "refs/conch/checkpoints/" + safeName(key) + "/" + strconv.Itoa(turn)
}

// StashRef is where what was in the worktree is kept before files are
// restored over it.
func StashRef(key string, at time.Time) string {
	return "refs/conch/stash/" + safeName(key) + "/" + strconv.FormatInt(at.Unix(), 10)
}

// git runs git in dir with the extra environment, returning its output.
func git(ctx context.Context, dir string, env []string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", append([]string{"-c", "core.quotepath=off", "-C", dir}, args...)...)
	// conch's own commits: the person's name stays off them, and a machine
	// with no identity set can still make them.
	cmd.Env = append(append(os.Environ(), "GIT_AUTHOR_NAME=conch", "GIT_AUTHOR_EMAIL=conch@localhost",
		"GIT_COMMITTER_NAME=conch", "GIT_COMMITTER_EMAIL=conch@localhost"), env...)
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("git %s: %v: %s", strings.Join(args, " "), err, strings.TrimSpace(errb.String()))
	}
	return strings.TrimSpace(out.String()), nil
}

// snapshotTree writes the worktree's state as a tree, through an index of
// its own, and returns it with HEAD (empty in a repository with no
// commit yet).
func snapshotTree(ctx context.Context, dir string) (tree, head string, err error) {
	tmp, err := os.CreateTemp("", "conch-index")
	if err != nil {
		return "", "", err
	}
	tmp.Close()
	os.Remove(tmp.Name()) // git makes it; an empty file is not an index
	defer os.Remove(tmp.Name())
	env := []string{"GIT_INDEX_FILE=" + tmp.Name()}
	head, _ = git(ctx, dir, nil, "rev-parse", "--verify", "-q", "HEAD")
	if head != "" {
		if _, err := git(ctx, dir, env, "read-tree", head); err != nil {
			return "", "", err
		}
	}
	if _, err := git(ctx, dir, env, "add", "-A", "--", "."); err != nil {
		return "", "", err
	}
	tree, err = git(ctx, dir, env, "write-tree")
	return tree, head, err
}

// Snapshot saves the worktree at dir as a commit and points ref at it.
func Snapshot(ctx context.Context, dir, ref, message string) (string, error) {
	tree, head, err := snapshotTree(ctx, dir)
	if err != nil {
		return "", err
	}
	args := []string{"commit-tree", tree, "-m", message}
	if head != "" {
		args = append(args, "-p", head)
	}
	sha, err := git(ctx, dir, nil, args...)
	if err != nil {
		return "", err
	}
	if _, err := git(ctx, dir, nil, "update-ref", ref, sha); err != nil {
		return "", err
	}
	return sha, nil
}

// Branch is the branch checked out at dir, or "" when it is detached.
func Branch(ctx context.Context, dir string) string {
	b, _ := git(ctx, dir, nil, "symbolic-ref", "--short", "-q", "HEAD")
	return b
}

// Resolve is ref's commit, or "" when there is none.
func Resolve(ctx context.Context, dir, ref string) string {
	sha, _ := git(ctx, dir, nil, "rev-parse", "--verify", "-q", ref+"^{commit}")
	return sha
}

// Restore makes the worktree at dir what commit was: its files written
// back and the files made since — not ignored — removed. The index and
// the branch are left as they are.
func Restore(ctx context.Context, dir, commit string) error {
	if commit == "" {
		return errors.New("no checkpoint to restore")
	}
	now, _, err := snapshotTree(ctx, dir)
	if err != nil {
		return err
	}
	made, err := git(ctx, dir, nil, "diff", "--name-only", "--no-renames", "--diff-filter=A", commit, now)
	if err != nil {
		return err
	}
	root, err := git(ctx, dir, nil, "rev-parse", "--show-toplevel")
	if err != nil {
		return err
	}
	for _, f := range strings.Split(made, "\n") {
		if f = strings.TrimSpace(f); f != "" {
			os.Remove(filepath.Join(root, f))
		}
	}
	tmp, err := os.CreateTemp("", "conch-index")
	if err != nil {
		return err
	}
	tmp.Close()
	os.Remove(tmp.Name())
	defer os.Remove(tmp.Name())
	env := []string{"GIT_INDEX_FILE=" + tmp.Name()}
	if _, err := git(ctx, root, env, "read-tree", commit); err != nil {
		return err
	}
	_, err = git(ctx, root, env, "checkout-index", "-a", "-f")
	return err
}

// Prune drops the refs under prefix whose commit is older than keep.
func Prune(ctx context.Context, dir, prefix string, keep time.Duration) {
	out, err := git(ctx, dir, nil, "for-each-ref", "--format=%(refname) %(committerdate:unix)", prefix)
	if err != nil {
		return
	}
	cut := time.Now().Add(-keep).Unix()
	for _, l := range strings.Split(out, "\n") {
		ref, at, ok := strings.Cut(strings.TrimSpace(l), " ")
		if !ok {
			continue
		}
		if t, err := strconv.ParseInt(at, 10, 64); err == nil && t < cut {
			_, _ = git(ctx, dir, nil, "update-ref", "-d", ref)
		}
	}
}

// DropAll removes every ref under prefix: a session's checkpoints when
// the session goes.
func DropAll(ctx context.Context, dir, prefix string) {
	out, err := git(ctx, dir, nil, "for-each-ref", "--format=%(refname)", prefix)
	if err != nil {
		return
	}
	for _, ref := range strings.Split(out, "\n") {
		if ref = strings.TrimSpace(ref); ref != "" {
			_, _ = git(ctx, dir, nil, "update-ref", "-d", ref)
		}
	}
}

// treeOrNow is to, or the worktree's state now when to is "".
func treeOrNow(ctx context.Context, dir, to string) (string, error) {
	if to != "" {
		return to, nil
	}
	tree, _, err := snapshotTree(ctx, dir)
	return tree, err
}

// Changes are the files that differ from checkpoint from to to — another
// checkpoint, or "" for the worktree as it is now — with the lines added
// and removed: what a turn changed.
func Changes(ctx context.Context, dir, from, to string) ([]proto.FileChange, error) {
	if from == "" {
		return nil, errors.New("no checkpoint to compare from")
	}
	to, err := treeOrNow(ctx, dir, to)
	if err != nil {
		return nil, err
	}
	names, err := git(ctx, dir, nil, "diff", "--name-status", "--no-renames", "-z", from, to)
	if err != nil {
		return nil, err
	}
	nums, err := git(ctx, dir, nil, "diff", "--numstat", "--no-renames", "-z", from, to)
	if err != nil {
		return nil, err
	}
	counts := map[string][2]int{}
	binary := map[string]bool{}
	for _, rec := range strings.Split(nums, "\x00") {
		parts := strings.SplitN(rec, "\t", 3)
		if len(parts) != 3 {
			continue
		}
		if parts[0] == "-" {
			binary[parts[2]] = true
			continue
		}
		a, _ := strconv.Atoi(parts[0])
		d, _ := strconv.Atoi(parts[1])
		counts[parts[2]] = [2]int{a, d}
	}
	var out []proto.FileChange
	f := strings.Split(names, "\x00")
	for i := 0; i+1 < len(f); i += 2 {
		code, path := strings.TrimSpace(f[i]), f[i+1]
		if code == "" || path == "" {
			continue
		}
		c := counts[path]
		out = append(out, proto.FileChange{Path: path, Code: code[:1], Added: c[0], Deleted: c[1], Binary: binary[path]})
	}
	return out, nil
}

// FileDiff is path's unified diff from checkpoint from to to ("" for now).
func FileDiff(ctx context.Context, dir, from, to, path string) (string, error) {
	if from == "" {
		return "", errors.New("no checkpoint to compare from")
	}
	to, err := treeOrNow(ctx, dir, to)
	if err != nil {
		return "", err
	}
	return git(ctx, dir, nil, "diff", "--no-renames", "--no-ext-diff", from, to, "--", path)
}
