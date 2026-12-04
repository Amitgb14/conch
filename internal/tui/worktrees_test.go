package tui

import (
	"strings"
	"testing"

	"github.com/Amitgb14/conch/internal/proto"
	"github.com/charmbracelet/x/ansi"
)

func TestSavedBytes(t *testing.T) {
	for n, want := range map[int64]string{
		0: "0 B", 512: "512 B", 2048: "2 KB", 5 << 20: "5.0 MB", 3 << 30: "3.0 GB", 1536 << 30: "1.5 TB",
	} {
		if got := savedBytes(n); got != want {
			t.Errorf("savedBytes(%d) = %q, want %q", n, got, want)
		}
	}
	for n, want := range map[int64]string{0: "0B", 900: "900B", 2048: "2.0K", 410 << 20: "410M", 1288 << 20: "1.3G", 12 << 30: "12G"} {
		if got := savedShort(n); got != want {
			t.Errorf("savedShort(%d) = %q, want %q", n, got, want)
		}
	}
}

// Worktrees sit beside Agents and Branches: the section says what copy-on-
// write saved in all of them, a row each says its own, and the main
// checkout is the project rather than one of them.
func TestWorktreesSection(t *testing.T) {
	m, _ := a1Fixture(t, false)
	proj := &m.machines[0].projects[0]
	proj.Worktrees[1].Saved = 3 << 30
	proj.Worktrees = append(proj.Worktrees, proto.WorktreeInfo{Path: "/src/api-fix", Branch: "fix", Saved: 1 << 30},
		proto.WorktreeInfo{Path: "/tmp/triage", Detached: true, Head: "abc1234"})
	m.expanded[sectionID(localMachine, "r1", "worktrees")] = true
	m.rebuild()

	sid := sectionID(localMachine, "r1", "worktrees")
	si := indexOfRow(m.rows, sid)
	if si < 0 {
		t.Fatalf("no worktrees section in %s", render(m.rows))
	}
	if bi := indexOfRow(m.rows, sectionID(localMachine, "r1", "branches")); bi < 0 || bi > si {
		t.Fatalf("worktrees (%d) should follow branches (%d)", si, bi)
	}
	sec := m.rows[si]
	if sec.kind != kindWorktrees || sec.count != 2 {
		t.Fatalf("section %+v, want 2 worktrees (not main, not a detached checkout)", sec)
	}
	if !sec.expandable() {
		t.Fatal("the section should fold")
	}
	_, _, label, _, right := m.rowParts(sec)
	if label != "Worktrees" || ansi.Strip(right) != "4.0G 2" {
		t.Fatalf("section shows %q %q", label, ansi.Strip(right))
	}

	id := worktreeNodeID(localMachine, "r1", "/src/api-feat")
	wi := indexOfRow(m.rows, id)
	if wi != si+1 {
		t.Fatalf("worktree row at %d, want right after the section at %d", wi, si)
	}
	wr := m.rows[wi]
	if wr.kind != kindBranch || wr.branch != "feat" || wr.worktree != "/src/api-feat" {
		t.Fatalf("worktree row %+v", wr)
	}
	if _, _, l, _, r := m.rowParts(wr); l != "feat" || ansi.Strip(r) != "+3 −1 3.0G" {
		t.Fatalf("worktree row shows %q %q", l, ansi.Strip(r))
	}
	// The same branch under Branches says nothing of clones.
	if _, _, _, _, r := m.rowParts(row{kind: kindBranch, machine: localMachine, projectID: "r1", branch: "feat"}); strings.Contains(ansi.Strip(r), "3.0G") {
		t.Fatalf("branch row shows %q", ansi.Strip(r))
	}

	// Opening the section shows its page: the total, and every worktree.
	a1At(t, m, sid)
	got := a2Plain(m.leafLines(m.tab().focused(), 100, 20, false))
	for _, want := range []string{"Worktrees", "4.0 GB saved by copy-on-write", "feat", "fix", "3.0 GB"} {
		if !strings.Contains(got, want) {
			t.Fatalf("page lacks %q:\n%s", want, got)
		}
	}
	if title := m.leafTitle(m.tab().focused()); title != " worktrees · api " {
		t.Fatalf("title %q", title)
	}
	// Enter on a worktree row is its branch's changes.
	a1Open(t, m, id)
	if v := m.tab().focused().view; v.Kind != kindBranch || v.Branch != "feat" {
		t.Fatalf("worktree row opens %+v", v)
	}
}

func TestWorktreesSectionHiddenWithoutWorktrees(t *testing.T) {
	m, _ := a1Fixture(t, false)
	proj := &m.machines[0].projects[0]
	proj.Worktrees = proj.Worktrees[:1] // the main checkout alone
	m.rebuild()
	if i := indexOfRow(m.rows, sectionID(localMachine, "r1", "worktrees")); i >= 0 {
		t.Fatalf("a worktrees section with none: %s", render(m.rows))
	}
}

// A server that does not report savings, or a filesystem without
// clones, shows the worktrees and no figure.
func TestWorktreesSectionNothingSaved(t *testing.T) {
	m, _ := a1Fixture(t, false)
	m.rebuild()
	i := indexOfRow(m.rows, sectionID(localMachine, "r1", "worktrees"))
	if i < 0 {
		t.Fatalf("no section: %s", render(m.rows))
	}
	if _, _, _, _, r := m.rowParts(m.rows[i]); ansi.Strip(r) != "1" {
		t.Fatalf("section right %q", ansi.Strip(r))
	}
	proj := m.machines[0].projects[0]
	for _, w := range []int{1, 20, 39, 100} {
		for _, l := range m.worktreesLines(localMachine, proj, w) {
			if ansi.StringWidth(l) > w {
				t.Fatalf("width %d: line %q is %d wide", w, ansi.Strip(l), ansi.StringWidth(l))
			}
		}
	}
	if got := strings.Join(m.worktreesLines(localMachine, proj, 100), "\n"); strings.Contains(got, "saved") {
		t.Fatalf("a figure with nothing saved:\n%s", ansi.Strip(got))
	}
}

// The project page's Worktrees heading says the total as well.
func TestProjectPageSaysWhatWorktreesSaved(t *testing.T) {
	m, _ := a1Fixture(t, false)
	proj := m.machines[0].projects[0]
	if got := ansi.Strip(strings.Join(m.projectLines(localMachine, proj, 100), "\n")); strings.Contains(got, "saved") {
		t.Fatalf("nothing saved, yet:\n%s", got)
	}
	proj.Worktrees[1].Saved = 5 << 20
	got := ansi.Strip(strings.Join(m.projectLines(localMachine, proj, 100), "\n"))
	if !strings.Contains(got, "Worktrees  2 · 5.0 MB saved by copy-on-write") {
		t.Fatalf("project page:\n%s", got)
	}
}
