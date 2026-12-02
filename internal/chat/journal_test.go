package chat

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Amitgb14/conch/internal/proto"
)

func put(t *testing.T, j *Journal, it proto.ChatItem) proto.ChatItem {
	t.Helper()
	out, err := j.Put(it)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestJournalKeepsNewestVersionAndOrder(t *testing.T) {
	path := Path(t.TempDir(), "claude-abc")
	j, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	a := put(t, j, proto.ChatItem{ID: "u1", Turn: 1, Kind: proto.ChatKindUser, Text: "hi"})
	b := put(t, j, proto.ChatItem{ID: "a1", Turn: 1, Kind: proto.ChatKindAssistant, Text: "he", Partial: true})
	b2 := put(t, j, proto.ChatItem{ID: "a1", Turn: 1, Kind: proto.ChatKindAssistant, Text: "hello"})
	if a.Ver != 1 || b.Ver != 1 || b2.Ver != 2 {
		t.Fatalf("vers %d %d %d", a.Ver, b.Ver, b2.Ver)
	}
	epoch, seq := j.Epoch(), j.Seq()
	j.Close()

	j, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer j.Close()
	if j.Epoch() != epoch || j.Seq() != seq {
		t.Fatalf("reopened at %s/%d, was %s/%d", j.Epoch(), j.Seq(), epoch, seq)
	}
	items, reset := j.Since("", 0)
	if !reset || len(items) != 2 || items[0].ID != "u1" || items[1].Text != "hello" || items[1].Ver != 2 {
		t.Fatalf("items %+v reset %v", items, reset)
	}
	// The partial text was never written.
	data, _ := os.ReadFile(path)
	if strings.Contains(string(data), `"he"`) {
		t.Fatalf("partial text on disk: %s", data)
	}
	// Only what changed after a seq the client has.
	put(t, j, proto.ChatItem{ID: "a2", Turn: 1, Kind: proto.ChatKindAssistant, Text: "more"})
	items, reset = j.Since(epoch, seq)
	if reset || len(items) != 1 || items[0].ID != "a2" {
		t.Fatalf("since: %+v reset %v", items, reset)
	}
	// A seq from the future, or another epoch, is everything.
	if _, reset := j.Since(epoch, seq+100); !reset {
		t.Fatal("a seq from the future was trusted")
	}
	if _, reset := j.Since("other", 1); !reset {
		t.Fatal("another epoch was trusted")
	}
	if j.Turn() != 1 {
		t.Fatalf("turn %d", j.Turn())
	}
}

func TestJournalDropsTornLastLine(t *testing.T) {
	path := Path(t.TempDir(), "x")
	j, _ := Open(path)
	put(t, j, proto.ChatItem{ID: "u1", Kind: proto.ChatKindUser, Text: "one"})
	j.Close()
	f, _ := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o600)
	f.WriteString(`{"seq":9,"item":{"id":"u2","kind":"user","text":"to`)
	f.Close()

	j, err := Open(path)
	if err != nil {
		t.Fatal("a torn line was fatal:", err)
	}
	items, _ := j.Since("", 0)
	if len(items) != 1 || items[0].ID != "u1" {
		t.Fatalf("items %+v", items)
	}
	// The next write starts on a line of its own.
	put(t, j, proto.ChatItem{ID: "u3", Kind: proto.ChatKindUser, Text: "three"})
	j.Close()
	j, _ = Open(path)
	defer j.Close()
	if items, _ := j.Since("", 0); len(items) != 2 || items[1].ID != "u3" {
		t.Fatalf("after the torn line: %+v", items)
	}
}

func TestJournalSkipsBadLinesAndEmptyFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "bad.jsonl")
	os.WriteFile(path, []byte("not json\n{\"seq\":3,\"item\":{\"id\":\"n\",\"kind\":\"wat\",\"text\":\"x\"}}\n\n"), 0o600)
	j, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer j.Close()
	items, _ := j.Since("", 0)
	if len(items) != 1 || items[0].Kind != "wat" {
		t.Fatalf("an unknown kind should be kept for the client to draw as a note: %+v", items)
	}
	if j.Epoch() == "" || j.Seq() != 3 {
		t.Fatalf("epoch %q seq %d", j.Epoch(), j.Seq())
	}
	empty, err := Open(filepath.Join(dir, "sub", "new.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	defer empty.Close()
	if items, reset := empty.Since("", 0); len(items) != 0 || !reset {
		t.Fatal(items)
	}
	if _, err := empty.Put(proto.ChatItem{}); err == nil {
		t.Fatal("an item without an id was taken")
	}
}

func TestJournalKeepsAnswerAgainstHostUpdate(t *testing.T) {
	j, _ := Open(Path(t.TempDir(), "x"))
	defer j.Close()
	it := put(t, j, proto.ChatItem{ID: "p1", Kind: proto.ChatKindApproval, Approval: &proto.ChatApprovalAsk{Title: "Run ls"}})
	it.Answer = &proto.ChatAnswer{Option: "allow"}
	it.AnsweredBy = "iPhone"
	put(t, j, it)
	// The host settles the item without knowing it was answered.
	got := put(t, j, proto.ChatItem{ID: "p1", Kind: proto.ChatKindApproval, Approval: &proto.ChatApprovalAsk{Title: "Run ls"}, EndedAs: proto.ChatEndedTurn})
	if got.Answer == nil || got.AnsweredBy != "iPhone" || got.Ver != 3 {
		t.Fatalf("%+v", got)
	}
}

func TestJournalLongOutputGoesBeside(t *testing.T) {
	path := Path(t.TempDir(), "x")
	j, _ := Open(path)
	defer j.Close()
	long := strings.Repeat("é", MaxOutput) // two bytes each: cut at a character
	got := put(t, j, proto.ChatItem{ID: "t1", Kind: proto.ChatKindTool, Tool: &proto.ChatToolCall{Name: "Bash", Output: long}})
	if !got.Tool.More || got.Tool.OutputSize != int64(len(long)) || len(got.Tool.Output) > MaxOutput || !strings.HasPrefix(long, got.Tool.Output) {
		t.Fatalf("more %v size %d len %d", got.Tool.More, got.Tool.OutputSize, len(got.Tool.Output))
	}
	if whole, err := j.Output("t1"); err != nil || whole != long {
		t.Fatalf("output: %d bytes, %v", len(whole), err)
	}
	// The host's next word on the tool, without its output, keeps it.
	got = put(t, j, proto.ChatItem{ID: "t1", Kind: proto.ChatKindTool, Tool: &proto.ChatToolCall{Name: "Bash", Status: "completed"}})
	if !got.Tool.More {
		t.Fatal("the output was forgotten")
	}
	if _, err := j.Output("nope"); err == nil {
		t.Fatal("output of a missing item")
	}
	short := put(t, j, proto.ChatItem{ID: "t2", Kind: proto.ChatKindTool, Tool: &proto.ChatToolCall{Output: "ok"}})
	if short.Tool.More {
		t.Fatal(short.Tool)
	}
	if s, _ := j.Output("t2"); s != "ok" {
		t.Fatal(s)
	}
	Remove(path)
	if m, _ := filepath.Glob(filepath.Join(filepath.Dir(path), "*")); len(m) != 0 {
		t.Fatalf("left behind: %v", m)
	}
}

func TestJournalCompacts(t *testing.T) {
	path := Path(t.TempDir(), "x")
	j, _ := Open(path)
	j.max = 4 << 10
	epoch := j.Epoch()
	for i := 0; i < 200; i++ {
		put(t, j, proto.ChatItem{ID: "a1", Kind: proto.ChatKindAssistant, Text: strings.Repeat("x", 100)})
	}
	if j.Epoch() == epoch {
		t.Fatal("never compacted")
	}
	if st, _ := os.Stat(path); st.Size() > 4<<10 {
		t.Fatalf("still %d bytes", st.Size())
	}
	items, reset := j.Since(epoch, 5)
	if !reset || len(items) != 1 || items[0].Ver != 200 {
		t.Fatalf("after compaction: %d items, reset %v", len(items), reset)
	}
	seq, ep := j.Seq(), j.Epoch()
	j.Close()
	j, _ = Open(path)
	defer j.Close()
	if j.Epoch() != ep || j.Seq() != seq {
		t.Fatalf("reopened %s/%d, want %s/%d", j.Epoch(), j.Seq(), ep, seq)
	}
	if items, _ := j.Since("", 0); len(items) != 1 || items[0].Ver != 200 {
		t.Fatal(items)
	}
}

func TestPathIsSafe(t *testing.T) {
	for _, k := range []string{"../../etc/passwd", "", "...", "claude-1234/x"} {
		p := Path("/d", k)
		if filepath.Dir(p) != "/d" || strings.Contains(filepath.Base(p), "/") || strings.HasPrefix(filepath.Base(p), ".") {
			t.Fatalf("%q → %q", k, p)
		}
	}
	if len(filepath.Base(Path("/d", strings.Repeat("a", 500)))) > 130 {
		t.Fatal("too long")
	}
}
