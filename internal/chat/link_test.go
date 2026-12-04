package chat

import (
	"testing"

	"github.com/Amitgb14/conch/internal/proto"
)

// A chat whose agent moved to a session of its own making (/clear) is
// still the chat it was: attaching again after the server reloads names
// the journal it was first kept under, or the server would open an empty
// one by the new session and the conversation would read as gone.
func TestReattachKeepsTheJournal(t *testing.T) {
	l := &ServerLink{items: map[string]keptItem{}, wake: make(chan struct{}, 1)}
	l.attach = &proto.ChatHostAttachParams{ID: "p9", State: proto.ChatState{Agent: "claude", Session: "s1"}}
	l.ever = true
	// The agent's new session reaches the link as its state, as /clear's
	// does, before the server goes.
	l.Event(proto.ChatHostEventParams{State: &proto.ChatState{Agent: "claude", Session: "s2"}})
	p := l.again()
	if p.State.Session != "s2" || p.Journal != "claude-s1" || p.Fresh {
		t.Fatalf("%+v", p)
	}
	// Before any session was named there is no journal to keep.
	l.attach = &proto.ChatHostAttachParams{ID: "p9", State: proto.ChatState{Agent: "claude"}}
	if p := l.again(); p.Journal != "" {
		t.Fatalf("%+v", p)
	}
	// Said by the host itself (a fork's first attach): kept as it is.
	l.attach = &proto.ChatHostAttachParams{ID: "p9", State: proto.ChatState{Agent: "claude", Session: "s3"}, Journal: "claude-s0"}
	if p := l.again(); p.Journal != "claude-s0" {
		t.Fatalf("%+v", p)
	}
}
