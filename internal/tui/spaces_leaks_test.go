package tui

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"

	"github.com/Amitgb14/conch/internal/proto"
)

// leakFixture is a1Fixture with two workspaces: the first holds what it
// always did — api and the CLI panes p3 and p4, p4 a finished codex — and
// the second, on screen, holds only p9, a finished claude outside every
// project.
func leakFixture(t *testing.T) (*Model, *machine) {
	t.Helper()
	m, _ := a1Fixture(t, true) // a broadcast skips a machine without a client
	mach := m.machines[0]
	mach.panes[3].Agent.State = proto.AgentDone // p4
	mach.panes[3].Agent.Tokens = &proto.Tokens{Input: 5000}
	mach.panes = append(mach.panes, proto.PaneInfo{ID: "p9", Name: "claude", State: proto.PaneRunning,
		Agent: &proto.AgentStatus{Name: "claude", State: proto.AgentDone, Tokens: &proto.Tokens{Input: 700}}})
	m.newSpace()
	m.spaces[1].panes[paneKey(localMachine, "p9")] = true
	m.rebuild()
	return m, mach
}

func paneIDs(panes []proto.PaneInfo) string {
	var ids []string
	for _, p := range panes {
		ids = append(ids, p.ID)
	}
	return strings.Join(ids, ",")
}

func queueIDs(items []queueItem) string {
	var ids []string
	for _, it := range items {
		id := it.paneID
		if id == "" {
			id = "branch:" + it.branch
		}
		ids = append(ids, id)
	}
	return strings.Join(ids, ",")
}

func TestSpaceQueueIsItsOwn(t *testing.T) {
	m, _ := leakFixture(t)
	if got := queueIDs(m.queueItemsAll()); got != "p9" {
		t.Fatalf("second workspace's queue: %s", got)
	}
	m.switchSpace(0)
	got := queueIDs(m.queueItemsAll())
	if strings.Contains(got, "p9") || !strings.Contains(got, "p4") || !strings.Contains(got, "branch:") {
		t.Fatalf("first workspace's queue: %s", got)
	}
}

func TestSpaceBroadcastIsItsOwn(t *testing.T) {
	m, _ := leakFixture(t)
	for _, every := range []bool{true, false} {
		m.cursor = cliID(localMachine)
		if !every {
			m.cursor = machineID(localMachine)
		}
		if _, targets := m.broadcastScope(every); targetIDs(targets) != "p9" {
			t.Fatalf("every=%v in the second workspace: %s", every, targetIDs(targets))
		}
	}
	m.switchSpace(0)
	m.cursor = machineID(localMachine)
	if _, targets := m.broadcastScope(true); strings.Contains(targetIDs(targets), "p9") {
		t.Fatalf("first workspace types into p9: %s", targetIDs(targets))
	}
}

func TestSpaceCLIPagesAreItsOwn(t *testing.T) {
	m, _ := leakFixture(t)
	if got := paneIDs(m.sectionPanes(localMachine, "", kindAgents)); got != "p9" {
		t.Fatalf("second workspace's CLI agents: %s", got)
	}
	if got := paneIDs(m.sectionPanes(localMachine, "", kindTerminals)); got != "" {
		t.Fatalf("second workspace's CLI terminals: %s", got)
	}
	page := ansi.Strip(strings.Join(m.sectionLines(localMachine, "", kindAgents, 60), "\n"))
	if !strings.Contains(page, "1 in CLI") || strings.Contains(page, "codex") {
		t.Fatalf("second workspace's Agents page:\n%s", page)
	}
	for _, l := range m.sectionLines(localMachine, "", kindAgents, 20) {
		if ansi.StringWidth(l) > 20 {
			t.Fatalf("line wider than 20: %q", l)
		}
	}
	if u := m.looseUsage(localMachine); u.agents != 1 || u.input != 700 {
		t.Fatalf("second workspace's CLI usage %+v", u)
	}
	// A click on the page's first pane opens p9, never p4.
	m.clickSectionPane(viewRef{Machine: localMachine, Kind: kindAgents}, branchesPageHeader)
	if m.cursor != paneNodeID(localMachine, "p9") {
		t.Fatalf("click opened %q", m.cursor)
	}
	// The folders still see every pane: they are shared.
	if got := paneIDs(m.allSectionPanes(localMachine, "", kindAgents)); got != "p4,p9" {
		t.Fatalf("every CLI agent: %s", got)
	}

	m.switchSpace(0)
	if got := paneIDs(m.sectionPanes(localMachine, "", kindAgents)); got != "p4" {
		t.Fatalf("first workspace's CLI agents: %s", got)
	}
	if u := m.looseUsage(localMachine); u.agents != 1 || u.input != 5000 {
		t.Fatalf("first workspace's CLI usage %+v", u)
	}
}

func TestSpaceReplacedPaneKeepsWorkspace(t *testing.T) {
	m, mach := leakFixture(t)
	// p9 moves to another account and comes back as p10.
	mach.panes[4].ID = "p10"
	m.replacePane(localMachine, "p9", "p10")
	if !m.spaces[1].panes[paneKey(localMachine, "p10")] {
		t.Fatal("the moved agent left its workspace")
	}
	if _, panes := m.shown(mach); paneIDs(panes) != "p10" {
		t.Fatalf("second workspace shows %s", paneIDs(panes))
	}
	m.switchSpace(0)
	if _, panes := m.shown(mach); strings.Contains(paneIDs(panes), "p10") {
		t.Fatalf("first workspace took the moved agent: %s", paneIDs(panes))
	}
}

func TestSpaceStartedPanesJoin(t *testing.T) {
	m, mach := leakFixture(t)
	m.Update(installStartedMsg{machine: localMachine, agent: "codex",
		info: proto.PaneInfo{ID: "p11", Name: "install codex", State: proto.PaneRunning}})
	if !m.spaces[1].panes[paneKey(localMachine, "p11")] {
		t.Fatal("the install pane did not join the workspace on screen")
	}
	m.receiveAttempts(attemptsDoneMsg{machine: localMachine, shared: true, panes: []proto.PaneInfo{
		{ID: "p12", Name: "claude", State: proto.PaneRunning, Cwd: "/tmp/plain"},
		{ID: "p13", Name: "codex", State: proto.PaneRunning, Cwd: "/tmp/plain"},
	}})
	for _, id := range []string{"p12", "p13"} {
		if !m.spaces[1].panes[paneKey(localMachine, id)] {
			t.Fatalf("attempt %s did not join the workspace on screen", id)
		}
	}
	m.switchSpace(0)
	_, panes := m.shown(mach)
	for _, p := range panes {
		if p.ID == "p11" || p.ID == "p12" || p.ID == "p13" {
			t.Fatalf("first workspace shows the second's panes: %s", paneIDs(panes))
		}
	}
}
