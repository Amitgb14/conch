package tui

import (
	"testing"
	"time"

	"github.com/Amitgb14/conch/internal/proto"
)

// A parked agent says so in the tree, rather than passing for one idle
// with its program still running: it takes a moment to come back.
func TestParkedAgentGlyph(t *testing.T) {
	m, _ := a1Fixture(t, false)
	p := proto.PaneInfo{ID: "p4", Name: "claude", State: proto.PaneRunning,
		Agent:  &proto.AgentStatus{Name: "claude", State: proto.AgentIdle, SessionID: "s1"},
		Parked: &proto.ParkedAgent{Agent: "claude", Session: "s1", Since: time.Now()}}
	if g, label, _ := m.paneGlyph(p); g != "◌" || label != "parked" {
		t.Fatalf("parked: %q %q", g, label)
	}
	// Woken: idle as before.
	p.Parked = nil
	if g, label, _ := m.paneGlyph(p); g != "○" || label != "idle" {
		t.Fatalf("woken: %q %q", g, label)
	}
}
