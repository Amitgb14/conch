package tui

import (
	"fmt"

	"github.com/Amitgb14/conch/internal/gitx"
	"github.com/Amitgb14/conch/internal/proto"
	"github.com/charmbracelet/x/ansi"
)

// worktreeNodeID is a branch's row under its project's Worktrees, apart
// from its row under Branches: one row id is one place in the tree.
func worktreeNodeID(mid, pid, path string) string { return "w:" + scoped(mid, pid) + ":" + path }

// linkedWorktrees are the project's checkouts other than the main one
// that are on a branch: a detached checkout (a triage run's) is the
// server's, not somebody's work.
func linkedWorktrees(proj proto.ProjectInfo) []proto.WorktreeInfo {
	var out []proto.WorktreeInfo
	for _, wt := range proj.Worktrees {
		if !wt.Main && wt.Branch != "" {
			out = append(out, wt)
		}
	}
	return out
}

// worktreesSaved is what copy-on-write clones saved across them.
func worktreesSaved(wts []proto.WorktreeInfo) int64 {
	var n int64
	for _, wt := range wts {
		n += wt.Saved
	}
	return n
}

// savedBytes is a size as a person reads one.
func savedBytes(n int64) string {
	const k = 1024
	switch {
	case n >= k*k*k*k:
		return fmt.Sprintf("%.1f TB", float64(n)/(k*k*k*k))
	case n >= k*k*k:
		return fmt.Sprintf("%.1f GB", float64(n)/(k*k*k))
	case n >= k*k:
		return fmt.Sprintf("%.1f MB", float64(n)/(k*k))
	case n >= k:
		return fmt.Sprintf("%d KB", n/k)
	}
	return fmt.Sprintf("%d B", n)
}

// savedShort is savedBytes for a tree row, where every column counts:
// one decimal only while it says something.
func savedShort(n int64) string {
	const k = 1024
	units := []struct {
		size int64
		unit string
	}{{k * k * k * k, "T"}, {k * k * k, "G"}, {k * k, "M"}, {k, "K"}}
	for _, u := range units {
		if n >= u.size {
			v := float64(n) / float64(u.size)
			if v < 10 {
				return fmt.Sprintf("%.1f%s", v, u.unit)
			}
			return fmt.Sprintf("%.0f%s", v, u.unit)
		}
	}
	return fmt.Sprintf("%dB", n)
}

// worktreesParts is the Worktrees section's row: what clones saved in
// them all, in green with no word for it — a sidebar has no room for
// one, and the page says it — then how many there are.
func worktreesParts(proj *proto.ProjectInfo, count int) string {
	right := styleMuted.Render(fmt.Sprint(count))
	if proj == nil {
		return right
	}
	if n := worktreesSaved(linkedWorktrees(*proj)); n > 0 {
		right = joinRight(styleOK.Render(savedShort(n)), right)
	}
	return right
}

// worktreesLines is the Worktrees page: each checkout, its changes and
// what copy-on-write saved it.
func (m Model) worktreesLines(mid string, proj proto.ProjectInfo, w int) []string {
	wts := linkedWorktrees(proj)
	lines := []string{
		fit(styleBold.Render("Worktrees")+styleMuted.Render(fmt.Sprintf("  %d in %s", len(wts), proj.Name)), w),
	}
	if n := worktreesSaved(wts); n > 0 {
		lines = append(lines, fit(styleOK.Render(savedBytes(n)+" saved by copy-on-write")+
			styleMuted.Render(" · shared with the main checkout as each was made"), w))
	}
	lines = append(lines, "")
	if len(wts) == 0 {
		return append(lines, fit(styleMuted.Render("  none yet · t starts a task in a worktree of its own"), w))
	}
	for _, wt := range wts {
		name := wt.Branch
		if wt.Operation != "" {
			name += " · " + gitx.OperationWord(wt.Operation)
		}
		state := styleMuted.Render("clean")
		if wt.Status != nil && !wt.Status.Clean() {
			state = fmt.Sprintf("%s %s", diffStat(wt.Status.Added, wt.Status.Deleted), styleMuted.Render(count(wt.Status.Files, "file")))
		}
		if wt.Saved > 0 {
			state = joinRight(state, styleOK.Render(savedBytes(wt.Saved)))
		}
		lines = append(lines, spread(fmt.Sprintf("  %s %s", styleAccent.Render("◇"), name), state, w))
		lines = append(lines, fit(styleMuted.Render("    "+ansi.Truncate(m.tildify(mid, wt.Path), max(w-4, 1), "…")), w))
	}
	return lines
}
