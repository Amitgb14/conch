package server

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/Amitgb14/conch/internal/chat"
	"github.com/Amitgb14/conch/internal/proto"
)

// chat.search: every chat's journal, open or closed, newest first; each
// hit its chat, turn, who said it and the words around them; all the
// query's words, any case; filtered by agent and kind; capped.
func TestChatSearch(t *testing.T) {
	dir := t.TempDir()
	h := newChatHub(dir)
	put := func(key string, items ...proto.ChatItem) {
		j, err := chat.Open(chat.Path(h.dir, key))
		if err != nil {
			t.Fatal(err)
		}
		for _, it := range items {
			if _, err := j.Put(it); err != nil {
				t.Fatal(err)
			}
		}
		j.Close()
	}
	tool := func(id string, turn int, title string) proto.ChatItem {
		return proto.ChatItem{ID: id, Turn: turn, Kind: proto.ChatKindTool, Tool: &proto.ChatToolCall{Title: title, Kind: "execute"}}
	}
	put("claude-s1",
		proto.ChatItem{ID: "u1", Turn: 1, Kind: proto.ChatKindUser, Text: "Why does the login test fail? Check the retry and the clock."},
		proto.ChatItem{ID: "a1", Turn: 1, Kind: proto.ChatKindAssistant, Text: "The Retry waits on the real CLOCK before its first attempt."},
		proto.ChatItem{ID: "u2", Turn: 2, Kind: proto.ChatKindUser, Text: "thanks", Meta: map[string]string{"rewound": "true"}},
	)
	time.Sleep(20 * time.Millisecond) // the second is newer
	put("codex-s2",
		proto.ChatItem{ID: "u1", Turn: 1, Kind: proto.ChatKindUser, Text: "fix billing"},
		tool("t1", 1, "go test -run TestRetry ./internal/billing # clock skew"),
	)
	h.noteIndex("claude-s1", chatIndexEntry{Agent: "claude", Session: "s1", Cwd: "/src/api", Name: "fix-login-flake"})

	res := h.search(proto.ChatSearchParams{Query: "retry clock"})
	if len(res.Hits) != 3 {
		t.Fatalf("%+v", res.Hits)
	}
	// Newest chat first; within a chat, in order.
	if res.Hits[0].Chat != "codex-s2" || res.Hits[0].Kind != proto.ChatKindTool || res.Hits[1].Chat != "claude-s1" || res.Hits[1].Item != "u1" {
		t.Fatalf("%+v", res.Hits)
	}
	if hit := res.Hits[2]; hit.Agent != "claude" || hit.Cwd != "/src/api" || hit.Name != "fix-login-flake" || hit.Turn != 1 || hit.Kind != proto.ChatKindAssistant {
		t.Fatalf("%+v", hit)
	}
	// A rewound item is not found; all words must be there.
	if r := h.search(proto.ChatSearchParams{Query: "thanks"}); len(r.Hits) != 0 {
		t.Fatalf("rewound: %+v", r.Hits)
	}
	if r := h.search(proto.ChatSearchParams{Query: "retry banana"}); len(r.Hits) != 0 {
		t.Fatalf("one word missing: %+v", r.Hits)
	}
	// Filters and the cap.
	if r := h.search(proto.ChatSearchParams{Query: "retry", Agents: []string{"claude"}}); len(r.Hits) != 2 {
		t.Fatalf("agent filter: %+v", r.Hits)
	}
	if r := h.search(proto.ChatSearchParams{Query: "retry", Kinds: []string{proto.ChatKindUser}}); len(r.Hits) != 1 || r.Hits[0].Item != "u1" {
		t.Fatalf("kind filter: %+v", r.Hits)
	}
	if r := h.search(proto.ChatSearchParams{Query: "retry", Limit: 1}); len(r.Hits) != 1 || !r.More {
		t.Fatalf("cap: %+v", r)
	}
	if r := h.search(proto.ChatSearchParams{Query: "  "}); len(r.Hits) != 0 {
		t.Fatal("an empty query finds nothing")
	}
	// The words around a hit, not the whole of a long answer.
	long := proto.ChatItem{ID: "a9", Turn: 1, Kind: proto.ChatKindAssistant, Text: filepath.Join(stringsRepeat("word ", 200), "needle", stringsRepeat("word ", 200))}
	put("claude-s3", long)
	r := h.search(proto.ChatSearchParams{Query: "needle"})
	if len(r.Hits) != 1 || len(r.Hits[0].Text) > 240 {
		t.Fatalf("snippet %d: %q", len(r.Hits[0].Text), r.Hits[0].Text)
	}
	// The index survives the hub: read back from its file.
	if e, ok := newChatHub(dir).indexEntry("claude-s1"); !ok || e.Cwd != "/src/api" {
		t.Fatalf("index: %+v %v", e, ok)
	}
}

func stringsRepeat(s string, n int) string {
	out := ""
	for i := 0; i < n; i++ {
		out += s
	}
	return out
}

// A chat's title, from its first message as a terminal agent's comes from
// its task: the first line, cut at a word; a slash command or nothing is
// no title.
func TestChatTitle(t *testing.T) {
	for in, want := range map[string]string{
		"Fix the flaky login test":                      "Fix the flaky login test",
		"  fix the\n\nlogin test\nand more lines here ": "fix the",
		"Why does the login retry still fail on CI when every other test in the auth package passes?": "Why does the login retry still fail on CI when…",
		"/clear":       "",
		"/compact now": "",
		"   ":          "",
		"":             "",
	} {
		if got := chatTitle(in); got != want {
			t.Errorf("chatTitle(%q) = %q, want %q", in, got, want)
		}
	}
	items := []proto.ChatItem{
		{Kind: proto.ChatKindUser, Turn: 1, Text: "/clear"},
		{Kind: proto.ChatKindUser, Turn: 2, Text: "also docs", Meta: map[string]string{"steer": "true"}},
		{Kind: proto.ChatKindUser, Turn: 2, Text: "Add a health check"},
	}
	if got := firstChatTitle(items); got != "Add a health check" {
		t.Fatalf("first title %q", got)
	}
}
