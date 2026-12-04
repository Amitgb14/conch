package server

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Amitgb14/conch/internal/proto"
)

// TestRunLogKeepsAChatsMode: a Chat session is written down as one, with
// the mode its host last reported — set from the chat's pill, so a crash
// or a reboot brings it back in that mode — whichever of the two is heard
// first, and forgotten with the pane.
func TestRunLogKeepsAChatsMode(t *testing.T) {
	dir := t.TempDir()
	l := loadRunLog(dir, false)
	// The host attaches (and says its mode) before the pane is noted.
	l.chatMode("p1", proto.ChatPermFull)
	info := proto.PaneInfo{ID: "p1", State: proto.PaneRunning, Chat: true, Agent: &proto.AgentStatus{Name: "claude", SessionID: "s1"}}
	l.note(info, "/d", time.Now())
	if r := l.active["p1"]; !r.Chat || r.Permission != proto.ChatPermFull {
		t.Fatalf("chat not noted with its mode: %+v", r)
	}
	// Changed from the pill: written at once, not at the next look.
	l.chatMode("p1", proto.ChatPermAsk)
	var f runLogFile
	b, _ := os.ReadFile(filepath.Join(dir, "agent-runs.json"))
	if err := json.Unmarshal(b, &f); err != nil || len(f.Active) != 1 || f.Active[0].Permission != proto.ChatPermAsk || !f.Active[0].Chat {
		t.Fatalf("on disk: %s %v", b, err)
	}
	// The same mode again writes nothing new.
	l.chatMode("p1", proto.ChatPermAsk)
	// A terminal agent has no mode to keep.
	l.note(proto.PaneInfo{ID: "p2", State: proto.PaneRunning, Agent: &proto.AgentStatus{Name: "claude"}}, "/d", time.Now())
	if r := l.active["p2"]; r.Chat || r.Permission != "" {
		t.Fatalf("terminal agent: %+v", r)
	}
	// Gone with the pane: a new pane of the same id starts on its own.
	l.forget("p1")
	l.note(proto.PaneInfo{ID: "p1", State: proto.PaneRunning, Chat: true, Agent: &proto.AgentStatus{Name: "claude"}}, "/d", time.Now())
	if r := l.active["p1"]; r.Permission != "" {
		t.Fatalf("a closed chat's mode outlived it: %+v", r)
	}
	// A log from before chats were written down loads as a terminal run.
	var old agentRun
	if err := json.Unmarshal([]byte(`{"pane":"p9","agent":"claude","dir":"/d"}`), &old); err != nil || old.Chat || old.Permission != "" {
		t.Fatalf("old run: %+v %v", old, err)
	}
}

// TestAutoResumeBringsAChatBackInItsMode: after a crash, a Chat session
// comes back as a Chat session on its conversation in the mode it had —
// not parked (a chat cannot be) and not as a terminal, even when idle.
func TestAutoResumeBringsAChatBackInItsMode(t *testing.T) {
	arConfig(t, false)
	now := time.Now()
	root, _ := filepath.EvalSymlinks(t.TempDir())
	api := filepath.Join(root, "api")
	os.MkdirAll(api, 0o755)
	dir := arEnv(t, runLogFile{Active: []agentRun{
		{Pane: "p1", Agent: "claude", Dir: api, Session: "s-chat", Chat: true, Permission: proto.ChatPermFull,
			State: proto.AgentIdle, Started: now.Add(-time.Hour), Seen: now},
	}})
	s := New(filepath.Join(dir, "s.sock"), dir)
	go s.Run()
	t.Cleanup(s.StopAndWait)

	deadline := time.Now().Add(20 * time.Second)
	for {
		for _, p := range arPanes(s) {
			cmd := strings.Join(p.Command, " ")
			if p.Parked != nil {
				t.Fatalf("a chat was parked: %+v", p)
			}
			if !strings.Contains(cmd, " chat ") {
				continue
			}
			if !strings.Contains(cmd, "-resume s-chat") || !strings.Contains(cmd, "-permission full") || p.Cwd != api {
				t.Fatalf("back wrong: %s in %s", cmd, p.Cwd)
			}
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("no chat came back: %+v", arPanes(s))
		}
		time.Sleep(20 * time.Millisecond)
	}
}
