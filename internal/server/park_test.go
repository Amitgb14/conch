package server_test

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Amitgb14/conch/internal/client"
	"github.com/Amitgb14/conch/internal/proto"
	"github.com/Amitgb14/conch/internal/server"
)

// parkOn turns parking on in the server's config.toml, after minutes of
// SetParkTiming's minute.
func parkOn(t *testing.T, dir string, minutes int) {
	t.Helper()
	body := "[agents]\npark = true\n"
	if minutes > 0 {
		body += "park_after = " + strconv.Itoa(minutes) + "\n"
	}
	if err := os.WriteFile(filepath.Join(dir, "config.toml"), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

// waitPane waits until pane id's info satisfies ok.
func waitPane(t *testing.T, c *client.Client, id, what string, ok func(proto.PaneInfo) bool) proto.PaneInfo {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for {
		p := panesNow(t, c)[id]
		if ok(p) {
			return p
		}
		if time.Now().After(deadline) {
			t.Fatalf("waited for %s: %+v (agent %+v)", what, p, p.Agent)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func readPane(t *testing.T, c *client.Client, id string) string {
	t.Helper()
	var r proto.PaneReadResult
	if err := c.Call(t.Context(), proto.MethodPaneRead, proto.PaneRef{ID: id}, &r); err != nil {
		t.Fatal(err)
	}
	return strings.Join(r.Lines, "\n")
}

func waitScreenHas(t *testing.T, c *client.Client, id, text string) {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for !strings.Contains(readPane(t, c, id), text) {
		if time.Now().After(deadline) {
			t.Fatalf("%s never showed %q:\n%s", id, text, readPane(t, c, id))
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func isParked(p proto.PaneInfo) bool { return p.Parked != nil }

// startIdleClaude is a Claude Code stand-in that said something, finished
// its turn and named its session: what parking waits for.
func startIdleClaude(t *testing.T, c *client.Client, home, dir, name string) (proto.PaneInfo, string) {
	t.Helper()
	return startIdleClaudeWith(t, c, home, dir, name, "")
}

// startIdleClaudeWith is startIdleClaude started with args.
func startIdleClaudeWith(t *testing.T, c *client.Client, home, dir, name, args string) (proto.PaneInfo, string) {
	t.Helper()
	var p proto.PaneInfo
	if err := c.Call(t.Context(), proto.MethodPaneCreate, proto.PaneCreateParams{Agent: "claude", Cwd: dir, Cols: 80, Rows: 20, Name: name, AgentArgs: args}, &p); err != nil {
		t.Fatal(err)
	}
	waitPane(t, c, p.ID, "an agent", func(p proto.PaneInfo) bool { return p.Agent != nil })
	if err := c.Call(t.Context(), proto.MethodPaneSendText, proto.PaneSendTextParams{ID: p.ID, Text: "ANSWER-ON-SCREEN\r"}, nil); err != nil {
		t.Fatal(err)
	}
	waitScreenHas(t, c, p.ID, "ANSWER-ON-SCREEN")
	sid, conv := claudeSession(t, home, dir)
	report(t, c, proto.AgentReportParams{ID: p.ID, Agent: "claude", Event: "Stop", SessionID: sid, TranscriptPath: conv})
	return p, sid
}

// TestParkAnIdleAgentAndWakeItWithAMessage: with parking on, an idle
// agent's program is ended and its pane stays — same id, name, the agent
// still named, its last screen shown — and a message sent to it resumes
// its own conversation there and is delivered once it is ready.
func TestParkAnIdleAgentAndWakeItWithAMessage(t *testing.T) {
	t.Cleanup(server.SetParkTiming(50*time.Millisecond, 20*time.Millisecond, 100*time.Millisecond, 10*time.Second))
	home, log := switchHome(t)
	c, dir := startServer(t)
	if !hasCap(c, proto.CapAgentPark) {
		t.Fatal("agent.park.v1 not announced")
	}
	parkOn(t, dir, 1)
	p, sid := startIdleClaude(t, c, home, dir, "uploader")

	parked := waitPane(t, c, p.ID, "parked", isParked)
	if parked.Parked.Agent != "claude" || parked.Parked.Session != sid || parked.Name != "uploader" {
		t.Fatalf("parked as %+v (%+v)", parked, parked.Parked)
	}
	// Still an agent to everything that asks, in the state it was parked
	// in. Its program is gone.
	if a := parked.Agent; a == nil || a.Name != "claude" || a.State != parked.Parked.State || a.SessionID != sid ||
		(a.State != proto.AgentIdle && a.State != proto.AgentDone) {
		t.Fatalf("a parked pane's agent: %+v", parked.Agent)
	}
	// The same pane, made when it was: mail tells a pane from a new one
	// with its id by that.
	if !parked.Created.Equal(p.Created) {
		t.Fatalf("parked pane made at %v, was %v", parked.Created, p.Created)
	}
	waitScreenHas(t, c, p.ID, "parked to save memory")
	if s := readPane(t, c, p.ID); !strings.Contains(s, "ANSWER-ON-SCREEN") {
		t.Fatalf("the last screen is not kept:\n%s", s)
	}
	if got := launches(t, log, 1); len(got) != 1 {
		t.Fatalf("parking started something: %q", got)
	}
	// Not a switch or a move while parked: there is nothing to move.
	badRequest(t, c.Call(t.Context(), proto.MethodAgentSwitch, proto.AgentSwitchParams{ID: p.ID, To: "codex", Now: true}, nil), "a switch while parked")
	badRequest(t, c.Call(t.Context(), proto.MethodAgentMove, proto.AgentMoveParams{ID: p.ID, Account: "work"}, nil), "a move while parked")

	// A message wakes it at once, and names the turn that will answer.
	var res proto.AgentPromptResult
	if err := c.Call(t.Context(), proto.MethodAgentPrompt, proto.AgentPromptParams{ID: p.ID, Text: "HELD-MESSAGE"}, &res); err != nil {
		t.Fatal(err)
	}
	if res.ID != p.ID || res.Agent != "claude" || res.Turn != 1 {
		t.Fatalf("prompt result: %+v", res)
	}
	second := launches(t, log, 2)[1]
	if !strings.HasPrefix(second, "claude|") || !strings.Contains(second, sid) {
		t.Fatalf("woken as %q", second)
	}
	awake := waitPane(t, c, p.ID, "awake", func(p proto.PaneInfo) bool { return p.Parked == nil && p.Agent != nil })
	if awake.Name != "uploader" || !awake.Created.Equal(p.Created) {
		t.Fatalf("woke as %+v", awake)
	}
	waitScreenHas(t, c, p.ID, "HELD-MESSAGE")
	if n := len(panesNow(t, c)); n != 1 {
		t.Fatalf("%d panes after waking", n)
	}
	var ended proto.EndedList
	if err := c.Call(t.Context(), proto.MethodPaneEndedList, nil, &ended); err != nil {
		t.Fatal(err)
	}
	if len(ended.Ended) != 0 {
		t.Fatalf("parking left ended agents: %+v", ended.Ended)
	}
}

// TestParkingIsOffUntilAskedFor: with no config, and for an agent whose
// session is not known, nothing is parked however long it sits.
func TestParkingIsOffUntilAskedFor(t *testing.T) {
	t.Cleanup(server.SetParkTiming(20*time.Millisecond, time.Millisecond, 100*time.Millisecond, 10*time.Second))
	home, log := switchHome(t)
	c, dir := startServer(t)
	p, _ := startIdleClaude(t, c, home, dir, "")
	time.Sleep(300 * time.Millisecond)
	if got := panesNow(t, c)[p.ID]; got.Parked != nil {
		t.Fatalf("parked with parking off: %+v", got.Parked)
	}

	// On now, but this agent never said which session it is on.
	parkOn(t, dir, 0)
	var q proto.PaneInfo
	if err := c.Call(t.Context(), proto.MethodPaneCreate, proto.PaneCreateParams{Agent: "claude", Cwd: dir, Cols: 80, Rows: 20}, &q); err != nil {
		t.Fatal(err)
	}
	launches(t, log, 2)
	waitPane(t, c, q.ID, "an agent", func(p proto.PaneInfo) bool { return p.Agent != nil })
	report(t, c, proto.AgentReportParams{ID: q.ID, Agent: "claude", Event: "Stop"})
	time.Sleep(300 * time.Millisecond)
	if got := panesNow(t, c)[q.ID]; got.Parked != nil {
		t.Fatalf("parked with no session to resume: %+v", got.Parked)
	}
	// The first, which did, is parked now.
	waitPane(t, c, p.ID, "parked", isParked)
}

// TestParkedAgentWakesWhenOpened: a client that opens a parked pane and
// keeps it open wakes its agent; one that only passes over it does not.
// Typing into it wakes it too, and what was typed arrives once it is
// ready.
func TestParkedAgentWakesWhenOpened(t *testing.T) {
	t.Cleanup(server.SetParkTiming(50*time.Millisecond, 20*time.Millisecond, 300*time.Millisecond, 10*time.Second))
	home, log := switchHome(t)
	c, dir := startServer(t)
	parkOn(t, dir, 1)
	p, sid := startIdleClaude(t, c, home, dir, "")
	waitPane(t, c, p.ID, "parked", isParked)

	viewer, err := client.Dial(filepath.Join(dir, "s.sock"), "viewer")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { viewer.Close() })
	// Passed over: open for less than the look delay.
	if err := viewer.Call(t.Context(), proto.MethodPaneSubscribe, proto.PaneRef{ID: p.ID}, nil); err != nil {
		t.Fatal(err)
	}
	if err := viewer.Call(t.Context(), proto.MethodPaneUnsubscribe, proto.PaneRef{ID: p.ID}, nil); err != nil {
		t.Fatal(err)
	}
	time.Sleep(600 * time.Millisecond)
	if got := panesNow(t, c)[p.ID]; got.Parked == nil {
		t.Fatal("a pane passed over woke")
	}
	if got := launches(t, log, 1); len(got) != 1 {
		t.Fatalf("passing over started %q", got)
	}

	// Opened and kept open.
	if err := viewer.Call(t.Context(), proto.MethodPaneSubscribe, proto.PaneRef{ID: p.ID}, nil); err != nil {
		t.Fatal(err)
	}
	if second := launches(t, log, 2)[1]; !strings.Contains(second, sid) {
		t.Fatalf("woken as %q", second)
	}
	waitPane(t, c, p.ID, "awake", func(p proto.PaneInfo) bool { return p.Parked == nil })

	// Parked again once it is idle with its session known, then woken by
	// typing, which is delivered rather than lost.
	if err := viewer.Call(t.Context(), proto.MethodPaneUnsubscribe, proto.PaneRef{ID: p.ID}, nil); err != nil {
		t.Fatal(err)
	}
	waitPane(t, c, p.ID, "an agent", func(p proto.PaneInfo) bool { return p.Agent != nil })
	report(t, c, proto.AgentReportParams{ID: p.ID, Agent: "claude", Event: "Stop", SessionID: sid})
	waitPane(t, c, p.ID, "parked again", isParked)
	if err := c.Call(t.Context(), proto.MethodPaneSendText, proto.PaneSendTextParams{ID: p.ID, Text: "TYPED-WHILE-PARKED"}, nil); err != nil {
		t.Fatal(err)
	}
	launches(t, log, 3)
	waitPane(t, c, p.ID, "awake", func(p proto.PaneInfo) bool { return p.Parked == nil })
	waitScreenHas(t, c, p.ID, "TYPED-WHILE-PARKED")
}

// TestParkedAgentComesBackParked: an agent parked when the server went —
// a crash, a reboot — comes back parked in the next server rather than
// started, and still wakes on its own conversation.
func TestParkedAgentComesBackParked(t *testing.T) {
	t.Cleanup(server.SetParkTiming(time.Hour, time.Hour, 100*time.Millisecond, 10*time.Second))
	_, log := switchHome(t)
	dir, err := os.MkdirTemp("", "conch")
	if err != nil {
		t.Fatal(err)
	}
	dir, _ = filepath.EvalSymlinks(dir)
	t.Cleanup(func() { os.RemoveAll(dir) })
	sid := "1b2c3d4e-0000-4000-8000-0000000000bb"
	runs := `{"active":[{"pane":"p7","agent":"claude","dir":"` + dir + `","session":"` + sid + `","name":"reviewer","team":"red","parked":true,` +
		`"started":"` + time.Now().Add(-time.Hour).Format(time.RFC3339) + `","seen":"` + time.Now().Format(time.RFC3339) + `"}],"interrupted":[]}`
	if err := os.WriteFile(filepath.Join(dir, "agent-runs.json"), []byte(runs), 0o600); err != nil {
		t.Fatal(err)
	}
	sock := filepath.Join(dir, "s.sock")
	srv := server.New(sock, dir)
	go srv.Run()
	t.Cleanup(srv.StopAndWait)
	var c *client.Client
	for i := 0; i < 100; i++ {
		if c, err = client.Dial(sock, "test"); err == nil {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if c == nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })

	var back proto.PaneInfo
	deadline := time.Now().Add(15 * time.Second)
	for back.ID == "" {
		for _, p := range panesNow(t, c) {
			back = p
		}
		if time.Now().After(deadline) {
			t.Fatal("nothing came back")
		}
		time.Sleep(20 * time.Millisecond)
	}
	if back.Parked == nil || back.Parked.Session != sid || back.Name != "reviewer" || back.Team != "red" {
		t.Fatalf("came back as %+v (%+v)", back, back.Parked)
	}
	time.Sleep(200 * time.Millisecond)
	if b, _ := os.ReadFile(log); len(b) != 0 {
		t.Fatalf("a parked agent was started after the restart: %q", b)
	}
	if err := c.Call(t.Context(), proto.MethodPaneSendKeys, proto.PaneSendKeysParams{ID: back.ID, Keys: []string{"enter"}}, nil); err != nil {
		t.Fatal(err)
	}
	if first := launches(t, log, 1)[0]; !strings.HasPrefix(first, "claude|") || !strings.Contains(first, sid) {
		t.Fatalf("woken as %q", first)
	}
}

// An agent started on a model wakes on that model: the flags it was
// started with are given again beside the resume, and a second park keeps
// them still.
func TestParkedAgentWakesOnItsModel(t *testing.T) {
	t.Cleanup(server.SetParkTiming(50*time.Millisecond, 20*time.Millisecond, 300*time.Millisecond, 10*time.Second))
	home, log := switchHome(t)
	c, dir := startServer(t)
	parkOn(t, dir, 1)
	p, sid := startIdleClaudeWith(t, c, home, dir, "", "--model opus --verbose")
	parked := waitPane(t, c, p.ID, "parked", isParked)
	if parked.Parked.Args != "--model opus" {
		t.Fatalf("parked with args %q", parked.Parked.Args)
	}
	if err := c.Call(t.Context(), proto.MethodPaneSendText, proto.PaneSendTextParams{ID: p.ID, Text: "x"}, nil); err != nil {
		t.Fatal(err)
	}
	second := launches(t, log, 2)[1]
	if !strings.Contains(second, "--model opus") || !strings.Contains(second, sid) {
		t.Fatalf("woken as %q", second)
	}
	waitPane(t, c, p.ID, "awake", func(p proto.PaneInfo) bool { return p.Parked == nil && p.Agent != nil })
	report(t, c, proto.AgentReportParams{ID: p.ID, Agent: "claude", Event: "Stop", SessionID: sid})
	if again := waitPane(t, c, p.ID, "parked again", isParked); again.Parked.Args != "--model opus" {
		t.Fatalf("parked again with args %q", again.Parked.Args)
	}
}

// TestParkedAgentTakesNoTerminalReplies: a raw client's terminal still
// holding the agent's mouse modes sends each move of the pointer as a
// reply. A parked pane neither wakes on it nor shows it.
func TestParkedAgentTakesNoTerminalReplies(t *testing.T) {
	t.Cleanup(server.SetParkTiming(50*time.Millisecond, 20*time.Millisecond, time.Hour, 10*time.Second))
	home, log := switchHome(t)
	c, dir := startServer(t)
	parkOn(t, dir, 1)
	p, _ := startIdleClaude(t, c, home, dir, "")
	waitPane(t, c, p.ID, "parked", isParked)
	waitScreenHas(t, c, p.ID, "parked to save memory")

	for i := range 20 {
		move := fmt.Sprintf("\x1b[<35;%d;7MREPLY-%d", i+1, i)
		if err := c.Call(t.Context(), proto.MethodPaneSendText, proto.PaneSendTextParams{ID: p.ID, Text: move, Reply: true}, nil); err != nil {
			t.Fatal(err)
		}
	}
	time.Sleep(300 * time.Millisecond)
	if s := readPane(t, c, p.ID); strings.Contains(s, "REPLY-") || strings.Contains(s, "<35;") {
		t.Fatalf("a parked pane shows the replies it was sent:\n%s", s)
	}
	if got := panesNow(t, c)[p.ID]; got.Parked == nil {
		t.Fatal("a terminal's reply woke a parked agent")
	}
	if got := launches(t, log, 1); len(got) != 1 {
		t.Fatalf("a reply started %q", got)
	}
}
