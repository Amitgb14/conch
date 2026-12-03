package server

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Amitgb14/conch/internal/config"
	"github.com/Amitgb14/conch/internal/proto"
)

func TestComesBackParked(t *testing.T) {
	for _, c := range []struct {
		run   agentRun
		after string
		want  bool
	}{
		{agentRun{State: proto.AgentIdle}, "", true},
		{agentRun{State: proto.AgentDone}, "", true},
		{agentRun{State: proto.AgentWorking}, "", false},
		{agentRun{State: proto.AgentBlocked}, "", false},
		{agentRun{}, "", false}, // a log from before states: running, as it was
		{agentRun{Parked: true, State: proto.AgentWorking}, "", true},
		{agentRun{State: proto.AgentWorking}, config.AfterRestartIdle, true},
		{agentRun{State: proto.AgentBlocked}, config.AfterRestartIdle, true},
		{agentRun{State: proto.AgentWorking}, "bogus", false},
	} {
		if got := comesBackParked(c.run, c.after); got != c.want {
			t.Errorf("%+v after_restart=%q: got %v", c.run, c.after, got)
		}
	}
}

// The run log keeps each agent's state, and a change of state alone is
// written at once — a crash a moment later must not bring an idle agent
// back running, or a working one parked.
func TestRunLogNotesState(t *testing.T) {
	dir := t.TempDir()
	l := loadRunLog(dir, false)
	info := proto.PaneInfo{ID: "p1", State: proto.PaneRunning, Agent: &proto.AgentStatus{Name: "claude", SessionID: "s1", State: proto.AgentWorking}}
	read := func() string {
		var f runLogFile
		b, _ := os.ReadFile(filepath.Join(dir, "agent-runs.json"))
		if err := json.Unmarshal(b, &f); err != nil || len(f.Active) != 1 {
			t.Fatalf("log: %s %v", b, err)
		}
		return f.Active[0].State
	}
	l.note(info, "/a", time.Now())
	if got := read(); got != proto.AgentWorking {
		t.Fatalf("state %q", got)
	}
	info.Agent.State = proto.AgentIdle
	l.note(info, "/a", time.Now())
	if got := read(); got != proto.AgentIdle {
		t.Fatalf("a change of state is written at once: %q", got)
	}
}

func arConfigAfter(t *testing.T, after string) {
	t.Helper()
	load := loadAutoResumeConfig
	loadAutoResumeConfig = func() (config.Config, error) {
		var c config.Config
		c.Agents.AfterRestart = after
		return c, nil
	}
	t.Cleanup(func() { loadAutoResumeConfig = load })
}

// After a crash each agent comes back as it was: an idle one parked, in
// its team, holding nothing; a working one running on its conversation.
// With after_restart = "idle" both come back parked.
func TestAutoResumeKeepsEachStatus(t *testing.T) {
	for _, after := range []string{"", config.AfterRestartIdle} {
		t.Run("after_restart="+after, func(t *testing.T) {
			arConfigAfter(t, after)
			now := time.Now()
			root, _ := filepath.EvalSymlinks(t.TempDir())
			idle, work := filepath.Join(root, "idle"), filepath.Join(root, "work")
			os.MkdirAll(idle, 0o755)
			os.MkdirAll(work, 0o755)
			dir := arEnv(t, runLogFile{Active: []agentRun{
				{Pane: "p1", Agent: "claude", Dir: idle, Session: "11111111-1111-1111-1111-111111111111", Team: "red", State: proto.AgentIdle, Seen: now},
				{Pane: "p2", Agent: "claude", Dir: work, Session: "22222222-2222-2222-2222-222222222222", Team: "blue", State: proto.AgentWorking, Seen: now},
			}})
			s := New(filepath.Join(dir, "s.sock"), dir)
			go s.Run()
			t.Cleanup(s.StopAndWait)
			deadline := time.Now().Add(20 * time.Second)
			var panes []proto.PaneInfo
			for {
				panes = arPanes(s)
				teams := 0
				for _, p := range panes {
					if p.Team != "" {
						teams++
					}
				}
				if teams == 2 {
					break
				}
				if time.Now().After(deadline) {
					t.Fatalf("want both back in their teams: %+v", panes)
				}
				time.Sleep(20 * time.Millisecond)
			}
			if len(panes) != 2 {
				t.Fatalf("want both back once: %+v", panes)
			}
			for _, p := range panes {
				parked := p.Parked != nil
				wantParked := p.Cwd == idle || after == config.AfterRestartIdle
				if parked != wantParked {
					t.Fatalf("%s parked=%v, want %v: %v", p.Cwd, parked, wantParked, p.Command)
				}
				if !parked && !strings.Contains(strings.Join(p.Command, " "), "--resume 22222222") {
					t.Fatalf("not resumed on its conversation: %v", p.Command)
				}
				if want := map[string]string{idle: "red", work: "blue"}[p.Cwd]; p.Team != want {
					t.Fatalf("%s back in team %q, want %q", p.Cwd, p.Team, want)
				}
			}
		})
	}
}
