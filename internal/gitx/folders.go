package gitx

import (
	"context"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
)

// IgnoredFolders lists the folders of the checkout at dir that git ignores
// whole and that a folder pattern — one ending in "/" — names, each with
// its trailing slash. A pattern with no other slash is a folder's name at
// any depth, as in .gitignore ("node_modules/"); any other is matched
// against the folder's path from the top ("macos/vendor/", "web/*/").
// Folders are listed by git, one line each, so a node_modules of a
// hundred thousand files costs no more than its name.
func IgnoredFolders(ctx context.Context, dir string, patterns []string) ([]string, error) {
	var pats []string
	for _, p := range patterns {
		if p = strings.TrimSpace(p); strings.HasSuffix(p, "/") && strings.Trim(p, "/") != "" {
			pats = append(pats, strings.Trim(p, "/"))
		}
	}
	if len(pats) == 0 {
		return nil, nil
	}
	out, err := run(ctx, dir, "ls-files", "--others", "--ignored", "--exclude-standard", "--directory", "-z")
	if err != nil {
		return nil, err
	}
	var folders []string
	for _, ent := range splitNUL(out) {
		name, ok := strings.CutSuffix(ent, "/")
		if !ok {
			continue // a file
		}
		for _, p := range pats {
			match := false
			if strings.Contains(p, "/") {
				match, _ = path.Match(p, name)
			} else {
				match, _ = path.Match(p, path.Base(name))
			}
			if match {
				folders = append(folders, ent)
				break
			}
		}
	}
	sort.Strings(folders)
	return folders, nil
}

// CloneTree makes dst, which must not exist, a copy-on-write clone of the
// folder src and everything in it. It never copies bytes: where the
// filesystem has no clones it returns ErrNoClone and leaves nothing at dst.
func CloneTree(src, dst string) error {
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	return osCloneTree(src, dst)
}

// cloneTreeWalk clones src into dst a file at a time, making its folders
// and symlinks as they are.
func cloneTreeWalk(src, dst string) (err error) {
	if _, err := os.Lstat(dst); err == nil {
		return &fs.PathError{Op: "clone", Path: dst, Err: fs.ErrExist}
	}
	defer func() {
		if err != nil {
			os.RemoveAll(dst)
		}
	}()
	type dirMode struct {
		path string
		mode fs.FileMode
	}
	var dirs []dirMode
	err = filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(src, p)
		to := filepath.Join(dst, rel)
		info, err := d.Info()
		if err != nil {
			return err
		}
		switch {
		case d.IsDir():
			// Writable while it is filled; its own mode is set after.
			dirs = append(dirs, dirMode{to, info.Mode().Perm()})
			return os.Mkdir(to, 0o700)
		case d.Type()&fs.ModeSymlink != 0:
			target, err := os.Readlink(p)
			if err != nil {
				return err
			}
			return os.Symlink(target, to)
		case info.Mode().IsRegular():
			return cloneFile(p, to)
		}
		return nil // a socket or a pipe: nothing to copy
	})
	if err != nil {
		return err
	}
	for i := len(dirs) - 1; i >= 0; i-- { // deepest first
		if err := os.Chmod(dirs[i].path, dirs[i].mode); err != nil {
			return err
		}
	}
	return nil
}

// TreeSize is the regular files under path and their bytes — what a
// folder cloned whole (CloneTree) shares with the one it came from.
// Symlinks are neither; a path that is not there is nothing.
func TreeSize(path string) Cloned {
	var c Cloned
	_ = filepath.WalkDir(path, func(_ string, d fs.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() {
			return nil
		}
		if info, err := d.Info(); err == nil {
			c.Files++
			c.Bytes += info.Size()
		}
		return nil
	})
	return c
}
