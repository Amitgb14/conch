package server

import (
	"os"
	"path/filepath"
	"testing"
)

func TestCloneBook(t *testing.T) {
	dir := t.TempDir()
	wt := filepath.Join(dir, "wt")
	if err := os.Mkdir(wt, 0o755); err != nil {
		t.Fatal(err)
	}
	b := loadCloneBook(dir)
	if got := b.of(wt); got != 0 {
		t.Fatalf("empty book says %d", got)
	}
	b.set(wt, "", 100)
	b.set(wt, "node_modules/", 1000)
	// A folder cloned again (removed, then copied back) is counted once.
	b.set(wt, "node_modules/", 900)
	b.set(wt, "zero/", 0)
	if got := b.of(wt); got != 1000 {
		t.Fatalf("of = %d, want 100 + 900", got)
	}
	// Kept across a restart.
	if got := loadCloneBook(dir).of(wt); got != 1000 {
		t.Fatalf("after reload = %d", got)
	}
	// A worktree gone from disk is dropped when anything is next written.
	gone := filepath.Join(dir, "gone")
	b.set(gone, "", 5)
	os.Remove(gone)
	b.set(wt, "", 100)
	if got := loadCloneBook(dir).of(gone); got != 0 {
		t.Fatalf("a worktree not on disk kept %d", got)
	}
	b.forget(wt)
	if got := loadCloneBook(dir).of(wt); got != 0 {
		t.Fatalf("forgotten worktree says %d", got)
	}
	var nilBook *cloneBook
	nilBook.set(wt, "", 1)
	nilBook.forget(wt)
	if nilBook.of(wt) != 0 {
		t.Fatal("nil book")
	}
}

func TestCloneBookBadFile(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "clones.json"), []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := loadCloneBook(dir).of("x"); got != 0 {
		t.Fatalf("bad file gave %d", got)
	}
	// Negative sizes in a hand-edited file are not believed.
	if err := os.WriteFile(filepath.Join(dir, "clones.json"), []byte(`{"worktrees":{"x":{"":-5,"a/":7}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := loadCloneBook(dir).of("x"); got != 7 {
		t.Fatalf("got %d, want 7", got)
	}
}
