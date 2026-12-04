package server

import (
	"encoding/json"
	"errors"
	"log"
	"os"
	"path/filepath"
	"sync"
)

// cloneBook is what each worktree saved on disk by being made of
// copy-on-write clones of the main checkout — its tracked files, and each
// local folder cloned whole — kept in clones.json so the figure outlives
// a restart. It is the bytes shared as the worktree was made: edits since
// take back what they change, which no filesystem call reports cheaply,
// so the clients say "saved when made".
type cloneBook struct {
	file string

	mu    sync.Mutex
	saved map[string]map[string]int64 // worktree path → part → bytes; "" is the checkout, "dir/" a folder
}

func loadCloneBook(configDir string) *cloneBook {
	b := &cloneBook{file: filepath.Join(configDir, "clones.json"), saved: map[string]map[string]int64{}}
	raw, err := os.ReadFile(b.file)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			log.Printf("clones: %v", err)
		}
		return b
	}
	var saved struct {
		Worktrees map[string]map[string]int64 `json:"worktrees"`
	}
	if err := json.Unmarshal(raw, &saved); err != nil {
		log.Printf("clones: %s: %v", b.file, err)
		return b
	}
	for path, parts := range saved.Worktrees {
		for part, n := range parts {
			if n > 0 {
				if b.saved[path] == nil {
					b.saved[path] = map[string]int64{}
				}
				b.saved[path][part] = n
			}
		}
	}
	return b
}

// of is what the worktree at path saved, in bytes.
func (b *cloneBook) of(path string) int64 {
	if b == nil {
		return 0
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	var n int64
	for _, v := range b.saved[path] {
		n += v
	}
	return n
}

// set records what part of the worktree at path was cloned: a folder
// cloned again replaces what it was, rather than adding to it.
func (b *cloneBook) set(path, part string, bytes int64) {
	if b == nil || path == "" {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if bytes <= 0 {
		if _, ok := b.saved[path][part]; !ok {
			return
		}
		delete(b.saved[path], part)
	} else {
		if b.saved[path] == nil {
			b.saved[path] = map[string]int64{}
		}
		b.saved[path][part] = bytes
	}
	// Worktrees removed behind conch's back go with the next write.
	for p := range b.saved {
		if p != path && !portExists(p) {
			delete(b.saved, p)
		}
	}
	b.saveLocked()
}

// forget drops a worktree that has been removed.
func (b *cloneBook) forget(path string) {
	if b == nil {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if _, ok := b.saved[path]; !ok {
		return
	}
	delete(b.saved, path)
	b.saveLocked()
}

func (b *cloneBook) saveLocked() {
	saved := struct {
		Worktrees map[string]map[string]int64 `json:"worktrees"`
	}{Worktrees: b.saved}
	raw, _ := json.MarshalIndent(saved, "", "  ")
	tmp := b.file + ".tmp"
	if err := os.WriteFile(tmp, append(raw, '\n'), 0o600); err != nil {
		log.Printf("clones: save: %v", err)
		return
	}
	if err := os.Rename(tmp, b.file); err != nil {
		log.Printf("clones: save: %v", err)
	}
}
