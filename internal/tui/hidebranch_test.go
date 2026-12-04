package tui

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
)

// [agents] hide_branch leaves a long branch off an agent's row, and its
// state takes the place the branch had.
func TestHideBranchOnAgentRows(t *testing.T) {
	m := a5Helpers(t)
	const branch = "conch/a-branch-name-far-too-long-for-the-sidebar"
	p9 := &m.machines[0].panes[len(m.machines[0].panes)-1]
	p9.Branch = branch
	row := func() string {
		i := indexOfRow(m.rows, paneNodeID(localMachine, "p9"))
		if i < 0 {
			t.Fatal("no row for p9")
		}
		_, _, label, _, right := m.rowParts(m.rows[i])
		return ansi.Strip(label + " " + right)
	}
	if got := row(); !strings.Contains(got, branch) || strings.Contains(got, "idle") {
		t.Fatalf("default: the branch in the state's place: %q", got)
	}
	m.cfg.Agents.HideBranch = true
	if got := row(); strings.Contains(got, branch) || !strings.Contains(got, "idle") {
		t.Fatalf("hidden: the state, no branch: %q", got)
	}
	// An agent with no branch reads the same either way.
	p9.Branch = ""
	if got := row(); !strings.Contains(got, "idle") {
		t.Fatalf("no branch: %q", got)
	}
}
