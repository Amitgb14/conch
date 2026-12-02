// Package chat is Agent Chat's model and its two halves: the journal the
// server keeps of each Chat session, and the host — `conch chat` — that
// runs an agent over its own protocol in a pane and reports what it does
// as proto.ChatItems.
package chat

import (
	"bufio"
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/Amitgb14/conch/internal/proto"
)

// The journal is an append-only file of JSON lines, one per change to an
// item, in $CONCH_HOME/chats on the agent's machine. JSON lines rather
// than a database: no cgo, nothing new to depend on, and a torn last
// line — the machine stopped mid-write — is dropped on load rather than
// costing the conversation.
//
// Every line carries the item whole, with the sequence number it was
// written at. A client that has a chat up to some Seq is sent the items
// written after it; one whose Epoch is not this journal's — it was
// compacted since — is sent everything.

const (
	// MaxJournal is the size past which a journal is compacted: rewritten
	// with only each item's newest version, under a new epoch.
	MaxJournal = 50 << 20
	// MaxOutput is how much of a tool's output is kept in its item; the
	// rest goes to a file beside the journal, fetched on request.
	MaxOutput = 64 << 10
)

// line is one line of a journal.
type line struct {
	Seq   int64           `json:"seq"`
	Epoch string          `json:"epoch,omitempty"` // on the first line only
	Item  *proto.ChatItem `json:"item,omitempty"`
}

// Journal is one chat's journal, open for writing.
type Journal struct {
	path string

	mu    sync.Mutex
	f     *os.File
	size  int64
	epoch string
	seq   int64
	items map[string]*entry
	order []string // item IDs in the order each first appeared
	// max is the size that sets off compaction, MaxJournal but for tests.
	max int64
}

type entry struct {
	item proto.ChatItem
	seq  int64 // when it was last written
}

// Path is where the chat keyed key is kept in dir. The key is the agent
// and its session; anything a file name cannot hold is replaced.
func Path(dir, key string) string {
	return filepath.Join(dir, safeName(key)+".jsonl")
}

func safeName(s string) string {
	var b strings.Builder
	for _, r := range s {
		if r == '-' || r == '_' || r == '.' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	out := strings.TrimLeft(b.String(), ".")
	if out == "" {
		out = "chat"
	}
	if len(out) > 120 {
		out = out[:120]
	}
	return out
}

// Open opens the journal at path, making it if it is not there, and reads
// what it has. A line that cannot be read is skipped; one cut short at
// the end is dropped and the file truncated to the last whole line, so the
// next write starts clean.
func Open(path string) (*Journal, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	j := &Journal{path: path, items: map[string]*entry{}, max: MaxJournal}
	data, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	whole := len(data)
	if i := bytes.LastIndexByte(data, '\n'); i < len(data)-1 {
		whole = i + 1 // a torn last line, or none written whole at all
	}
	sc := bufio.NewScanner(bytes.NewReader(data[:whole]))
	sc.Buffer(make([]byte, 0, 64<<10), 64<<20)
	for sc.Scan() {
		var l line
		if json.Unmarshal(sc.Bytes(), &l) != nil {
			continue
		}
		if l.Epoch != "" && j.epoch == "" {
			j.epoch = l.Epoch
		}
		if l.Seq > j.seq {
			j.seq = l.Seq
		}
		if l.Item != nil && l.Item.ID != "" {
			j.keep(*l.Item, l.Seq)
		}
	}
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, err
	}
	if whole < len(data) {
		if err := f.Truncate(int64(whole)); err != nil {
			f.Close()
			return nil, err
		}
	}
	if _, err := f.Seek(int64(whole), 0); err != nil {
		f.Close()
		return nil, err
	}
	j.f, j.size = f, int64(whole)
	if j.epoch == "" {
		// A new journal, or one whose first line was lost: a new epoch,
		// so no client trusts a Seq it had of something else.
		j.epoch = newEpoch()
		if err := j.writeLocked(line{Epoch: j.epoch, Seq: j.seq}); err != nil {
			f.Close()
			return nil, err
		}
	}
	return j, nil
}

func newEpoch() string {
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func (j *Journal) keep(it proto.ChatItem, seq int64) {
	if e, ok := j.items[it.ID]; ok {
		e.item, e.seq = it, seq
		return
	}
	j.items[it.ID] = &entry{item: it, seq: seq}
	j.order = append(j.order, it.ID)
}

func (j *Journal) writeLocked(l line) error {
	b, err := json.Marshal(l)
	if err != nil {
		return err
	}
	b = append(b, '\n')
	n, err := j.f.Write(b)
	j.size += int64(n)
	return err
}

// Close closes the file.
func (j *Journal) Close() error {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.f == nil {
		return nil
	}
	err := j.f.Close()
	j.f = nil
	return err
}

// Epoch and Seq are where the journal is: what a client up to date has.
func (j *Journal) Epoch() string {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.epoch
}

func (j *Journal) Seq() int64 {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.seq
}

// Get is item id as it is now.
func (j *Journal) Get(id string) (proto.ChatItem, bool) {
	j.mu.Lock()
	defer j.mu.Unlock()
	e, ok := j.items[id]
	if !ok {
		return proto.ChatItem{}, false
	}
	return e.item, true
}

// Turn is the newest turn any item is in.
func (j *Journal) Turn() int {
	j.mu.Lock()
	defer j.mu.Unlock()
	t := 0
	for _, e := range j.items {
		t = max(t, e.item.Turn)
	}
	return t
}

// Since is every item written after seq, in the order they first
// appeared, and whether that is everything (epoch is not this journal's,
// or seq is from its future).
func (j *Journal) Since(epoch string, seq int64) (items []proto.ChatItem, reset bool) {
	j.mu.Lock()
	defer j.mu.Unlock()
	reset = epoch != j.epoch || seq > j.seq || seq < 0
	if reset {
		seq = 0
	}
	items = []proto.ChatItem{}
	for _, id := range j.order {
		if e := j.items[id]; e.seq > seq {
			items = append(items, e.item)
		}
	}
	return items, reset
}

// Put writes item as it is now, with the next Ver and Seq, and returns it
// so. A partial item is kept and counted but not written: only an item's
// final text goes to disk. A tool's output past MaxOutput goes to a file
// of its own, the item keeping the first of it.
func (j *Journal) Put(it proto.ChatItem) (proto.ChatItem, error) {
	if it.ID == "" {
		return it, errors.New("an item needs an id")
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.f == nil {
		return it, errors.New("the journal is closed")
	}
	if prev, ok := j.items[it.ID]; ok {
		it.Ver = prev.item.Ver + 1
		// An answer is the server's to record, and the host's next word on
		// the item does not know it.
		if it.Answer == nil && prev.item.Answer != nil {
			it.Answer, it.AnsweredBy, it.AnsweredAt = prev.item.Answer, prev.item.AnsweredBy, prev.item.AnsweredAt
		}
		if it.Tool != nil && prev.item.Tool != nil && it.Tool.Output == "" && prev.item.Tool.Output != "" {
			it.Tool.Output, it.Tool.OutputSize, it.Tool.More = prev.item.Tool.Output, prev.item.Tool.OutputSize, prev.item.Tool.More
		}
	} else {
		it.Ver = 1
	}
	if it.Tool != nil && len(it.Tool.Output) > MaxOutput {
		if err := os.WriteFile(j.outputPath(it.ID), []byte(it.Tool.Output), 0o600); err != nil {
			return it, err
		}
		t := *it.Tool
		t.OutputSize = int64(len(t.Output))
		t.Output = cutUTF8(t.Output, MaxOutput)
		t.More = true
		it.Tool = &t
	}
	j.seq++
	j.keep(it, j.seq)
	if it.Partial {
		return it, nil
	}
	if err := j.writeLocked(line{Seq: j.seq, Item: &it}); err != nil {
		return it, err
	}
	if j.size > j.max {
		if err := j.compactLocked(); err != nil {
			return it, fmt.Errorf("compacting %s: %w", j.path, err)
		}
	}
	return it, nil
}

// cutUTF8 is s cut to at most n bytes, at a character's start.
func cutUTF8(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && s[n]&0xc0 == 0x80 {
		n--
	}
	return s[:n]
}

func (j *Journal) outputPath(id string) string {
	return strings.TrimSuffix(j.path, ".jsonl") + "." + safeName(id) + ".out"
}

// Output is a tool item's whole output: the file beside the journal when
// it was too long for the item, else the item's own.
func (j *Journal) Output(id string) (string, error) {
	j.mu.Lock()
	e, ok := j.items[id]
	path := j.outputPath(id)
	j.mu.Unlock()
	if !ok || e.item.Tool == nil {
		return "", fmt.Errorf("no tool call %q in this chat", id)
	}
	if !e.item.Tool.More {
		return e.item.Tool.Output, nil
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return e.item.Tool.Output, nil // the first of it, rather than nothing
	}
	return string(b), nil
}

// compactLocked rewrites the journal with each item's newest version
// alone, under a new epoch: every client is then sent the whole chat.
// It is written beside the journal and renamed over it, so a crash
// leaves one or the other whole.
func (j *Journal) compactLocked() error {
	tmp := j.path + ".tmp"
	f, err := os.OpenFile(tmp, os.O_RDWR|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	epoch := newEpoch()
	w := bufio.NewWriter(f)
	var size int64
	put := func(l line) error {
		b, err := json.Marshal(l)
		if err != nil {
			return err
		}
		n, err := w.Write(append(b, '\n'))
		size += int64(n)
		return err
	}
	err = put(line{Epoch: epoch, Seq: j.seq})
	for _, id := range j.order {
		if err != nil {
			break
		}
		e := j.items[id]
		if e.item.Partial {
			continue
		}
		it := e.item
		err = put(line{Seq: j.seq, Item: &it})
	}
	if err == nil {
		err = w.Flush()
	}
	if err == nil {
		err = os.Rename(tmp, j.path)
	}
	if err != nil {
		f.Close()
		os.Remove(tmp)
		return err
	}
	j.f.Close()
	j.f, j.size, j.epoch = f, size, epoch
	for _, e := range j.items {
		e.seq = j.seq
	}
	return nil
}

// Remove deletes the journal and the files beside it.
func Remove(path string) {
	os.Remove(path)
	matches, _ := filepath.Glob(strings.TrimSuffix(path, ".jsonl") + ".*.out")
	for _, m := range matches {
		os.Remove(m)
	}
}
