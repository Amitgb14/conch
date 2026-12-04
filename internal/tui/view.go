package tui

import (
	"fmt"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"github.com/Amitgb14/conch/internal/gitx"
	"github.com/Amitgb14/conch/internal/keymap"
	"github.com/Amitgb14/conch/internal/proto"
	"github.com/Amitgb14/conch/internal/remote"
)

const statusHeight = 1

// sidebarInner is the content size inside the sidebar border.
func (m Model) sidebarInner() (w, h int) {
	return max(m.sidebarW-2, 1), max(m.height-statusHeight-2, 1)
}

// View renders the whole screen, as the terminal may be given it
// (safeView).
func (m Model) View() string { return safeView(m.view()) }

func (m Model) view() string {
	if m.width == 0 || m.height == 0 {
		return ""
	}
	if m.headerRows > 0 {
		return m.appHeader() + strings.Repeat("\n", m.headerRows) + m.viewBody()
	}
	return m.viewBody()
}

// viewBody is everything under conch's own window's header, which is the
// whole screen anywhere else (appwindow.go).
func (m Model) viewBody() string {
	rows := m.height - statusHeight
	screen := make([]string, rows)
	if !m.zoom {
		sw, sh := m.sidebarInner()
		header := ""
		if m.headerRows == 0 { // conch's own window has them in its header
			header, _ = m.spaceHeader(max(sw-2, 0))
		}
		// The tree keeps its box, in the accent while it has the keys, so
		// it reads as a panel beside the splits — the TUI's own look, which
		// an unboxed column lost.
		sideColor := colorAccent
		if m.focus == focusMain {
			sideColor = colorBorder
		}
		left := frameLines(header, exactly(m.sidebarLines(sw, sh), sh), sw, sideColor)
		for i := range screen {
			if i < len(left) {
				screen[i] = left[i]
			}
			screen[i] = padRight(screen[i], m.sidebarW)
		}
		if len(screen) > 0 {
			bar, _ := m.tabBar(m.mainRect().w)
			screen[0] += bar
		}
	}

	rects, _ := m.leafRects()
	t := m.tab()
	numbers := m.numbersShown()
	for n, l := range t.root.leaves() {
		r, ok := rects[l.id]
		if !ok {
			continue
		}
		focused := l.id == t.focus
		in := m.inner(r)
		body := m.leafInner(l, r)
		content := exactly(m.leafLines(l, body.w, body.h, focused), body.h)
		if body != in {
			banner, _, _, _ := m.switchBanner(l, in.w)
			content = append([]string{banner}, content...)
		}
		if numbers {
			content = numberBadge(content, n+1, in.w)
		}
		var lines []string
		if m.zoom {
			for _, c := range content {
				lines = append(lines, fit(c, in.w))
			}
		} else {
			color := colorBorder
			switch {
			case m.leafDrag == l.id:
				color = colorWarn // being dragged: let go on another split
			case m.leafDrag != 0 && m.leafDrop == l.id:
				color = colorAccent // where it would land, while held
			case m.swapped(l.id):
				color = colorInput // the two that just swapped, for a moment
			case t.sync && l.view.Kind == kindPane:
				color = colorWarn // typing goes to every pane in the tab
			case focused && m.focus == focusMain:
				color = colorInput
			case focused && len(t.root.leaves()) > 1:
				color = colorAccent
			}
			lines = frameLinesLabeled(m.leafTitle(l), m.leafRef(l), content, in.w, color, m.scrollbarMark(l.view, len(content)))
		}
		for i, line := range lines {
			if y := r.y + i; y >= 0 && y < rows {
				screen[y] = splice(screen[y], line, r.x, m.width)
			}
		}
	}
	screen = append(screen, m.statusBar())

	if m.overlay != nil {
		if d, ok := m.overlay.(dimmer); ok && d.dimBackground() {
			// Fade what's behind so only the dialog stands out.
			faded := lipgloss.NewStyle().Foreground(colorBorder)
			for i, l := range screen {
				screen[i] = faded.Render(ansi.Strip(l))
			}
		}
		b := m.overlay.render(m)
		for i, l := range b.lines {
			if y := b.y + i; y >= 0 && y < len(screen) {
				screen[y] = splice(screen[y], l, b.x, m.width)
			}
		}
	}
	for i, l := range screen { // a screen narrower than the sidebar or a dialog
		if ansi.StringWidth(l) > m.width {
			screen[i] = ansi.Truncate(l, m.width, "")
		}
	}
	return strings.Join(screen, "\n")
}

// splice draws s over base starting at column x, keeping what is either side.
func splice(base, s string, x, width int) string {
	base = padRight(base, x)
	return ansi.Cut(base, 0, x) + "\x1b[0m" + s + "\x1b[0m" + ansi.Cut(base, x+ansi.StringWidth(s), width)
}

// ---- sidebar ----

func (m Model) sidebarLines(w, h int) []string {
	header := styleMuted.Render("MACHINES")
	if m.filtering || m.filter != "" {
		cursor := ""
		if m.filtering {
			cursor = "█"
		}
		header = styleAccent.Render("/ ") + m.filter + cursor
		if strings.TrimSpace(m.filter) == waitingFilter {
			header += styleMuted.Render("  agents waiting for you")
		}
	}
	lines := []string{header}
	for i := m.scroll; i < len(m.rows) && len(lines) < h; i++ {
		lines = append(lines, m.rowLine(m.rows[i], w))
	}
	if len(m.rows) <= 1 && (m.cur() != nil || len(m.allPanes()) == 0 && len(m.machines[0].projects) == 0) {
		lines = append(lines, "", styleMuted.Render(" a  add a project"), styleMuted.Render(" c  start an agent"), styleMuted.Render(" n  open a terminal"))
	}
	return lines
}

func (m Model) rowLine(r row, w int) string {
	indent := strings.Repeat("  ", r.depth)
	expander := "  "
	if r.expandable() {
		if m.isOpen(r) {
			expander = "▾ "
		} else {
			expander = "▸ "
		}
	}
	glyph, glyphStyle, label, labelStyle, right := m.rowParts(r)
	// Which agent, between the glyph that says what it is doing and the
	// name somebody gave it. It is drawn apart from the label so it can
	// keep the agent's own colour, which the label's style would take.
	mark, markStyle := "", styleMuted
	// tag says an agent runs over ACP: one conch knows takes the mark of
	// the agent behind it (claude-agent-acp Claude's), so without it the
	// row could not be told from that agent's own.
	tag := ""
	if r.kind == kindPane {
		if p := m.pane(r.machine, r.paneID); p != nil {
			mark, markStyle = m.agentMark(*p)
			label = undoubleMark(label, mark)
			if p.Agent != nil {
				if _, isACP := m.acpBase(p.Agent.Name); isACP {
					tag = acpTag
				}
			}
		}
	}
	if r.kind == kindBranch {
		lead := ansi.StringWidth(indent + expander + glyph + " ")
		label = branchLabel(label, roomForLeft(lead+ansi.StringWidth(label), ansi.StringWidth(ansi.Strip(right)), w)-lead)
	}
	selected := r.id == m.cursor
	// While a row is carried to a tab's section, the section it would land
	// in is marked, as a split's drop target is on the bar.
	if m.rowDrag != "" && m.rowDrop == r.id {
		plain := indent + expander + glyph
		if glyph != "" {
			plain += " "
		}
		return styleSel.Render(spread(plain+mark+label+tag, ansi.Strip(right), w))
	}

	if selected {
		plain := indent + expander + glyph
		if glyph != "" {
			plain += " "
		}
		plain += mark + label + tag
		style := styleSelDim
		if m.focus == focusSidebar && m.overlay == nil {
			style = styleSel
		}
		rightPlain := ansi.Strip(right)
		return style.Render(spread(plain, rightPlain, w))
	}
	left := styleMuted.Render(indent+expander) + glyphStyle.Render(glyph)
	if glyph != "" {
		left += " "
	}
	left += markStyle.Render(mark) + labelStyle.Render(label) + styleMuted.Render(tag)
	line := spread(left, right, w)
	if m.hovering(r.id) {
		// A tint under what the pointer is on, keeping the row's own
		// colours: it says "this is what you would click", nothing more.
		return styleHover.Render(line)
	}
	return line
}

// rowParts describes how a row looks: a status glyph, a label and a
// right-aligned detail.
func (m Model) rowParts(r row) (glyph string, glyphStyle lipgloss.Style, label string, labelStyle lipgloss.Style, right string) {
	glyphStyle, labelStyle = lipgloss.NewStyle(), lipgloss.NewStyle()
	switch r.kind {
	case kindMachine:
		mach := m.machine(r.machine)
		if mach == nil {
			return "?", styleMuted, r.machine, labelStyle, ""
		}
		badge := joinRight(m.costChip(m.machineUsage(mach.id)), m.attentionBadge(mach.id, ""))
		if _, isCloud := mach.cloudID(); isCloud {
			if g, gs, l, ls, rt, ok := m.cloudRow(mach, badge); ok {
				return g, gs, l, ls, rt
			}
		}
		switch {
		case mach.busy != "":
			return spinner[m.spin%len(spinner)], styleWork, mach.label, styleMuted, styleMuted.Render(mach.busy)
		case mach.state == stateAttention && mach.sandboxState != "":
			right := styleMuted.Render(string(mach.sandboxState))
			if spend := m.sandboxSpend(mach, time.Now()); spend != "" {
				right = joinRight(styleMuted.Render(spend), right)
			}
			return "■", styleMuted, mach.label, styleMuted, right
		}
		switch mach.state {
		case stateOnline:
			if spend := m.sandboxSpend(mach, time.Now()); spend != "" {
				badge = joinRight(styleMuted.Render(spend), badge)
			}
			if mach.warning != "" {
				return "●", styleWarn, mach.label, styleBold, joinRight(styleWarn.Render("outdated"), badge)
			}
			return "●", styleOK, mach.label, styleBold, badge
		case stateConnecting:
			return spinner[m.spin%len(spinner)], styleWork, mach.label, styleMuted, styleMuted.Render("connecting")
		case stateAttention:
			return "!", styleWarn, mach.label, styleBold, styleWarn.Render("setup")
		}
		return "○", styleErr, mach.label, styleMuted, styleErr.Render("offline")
	case kindProject:
		proj := m.project(r.machine, r.projectID)
		if proj == nil {
			return "◆", styleAccent, r.projectID, labelStyle, ""
		}
		if proj.Error != "" {
			right = styleErr.Render("git error")
		}
		right = joinRight(right, m.costChip(m.projectUsage(r.machine, proj.ID)))
		return "◆", styleAccent, proj.Name, styleBold, joinRight(right, m.attentionBadge(r.machine, proj.ID))
	case kindBranches:
		return "", glyphStyle, "Branches", styleMuted, styleMuted.Render(fmt.Sprint(r.count))
	case kindWorktrees:
		return "", glyphStyle, "Worktrees", styleMuted, worktreesParts(m.project(r.machine, r.projectID), r.count)
	case kindAgents:
		u := m.projectUsage(r.machine, r.projectID)
		if r.projectID == "" {
			u = m.looseUsage(r.machine)
		}
		return "", glyphStyle, "Agents", styleMuted, joinRight(m.costChip(u), styleMuted.Render(fmt.Sprint(r.count)))
	case kindTerminals:
		return "", glyphStyle, "Terminals", styleMuted, styleMuted.Render(fmt.Sprint(r.count))
	case kindTab:
		return "", glyphStyle, r.label, styleMuted, styleMuted.Render(fmt.Sprint(r.count))
	case kindFolder:
		// A mark of its own, not an arrow: the expander is already one, and
		// a second read as two. It also puts the name where the names of
		// the panes beside it are — a folder and a pane in no folder are
		// the same thing at the same level, and should line up.
		return "▪", glyphStyle, r.label, styleMuted, styleMuted.Render(fmt.Sprint(r.count))
	case kindSSH:
		return "", glyphStyle, "SSH", styleMuted, styleMuted.Render(fmt.Sprint(r.count))
	case kindSavedSSH:
		target := savedSSHTarget(r.id)
		return "○", styleMuted, sshDisplay(target, m.sshInfo[target]), styleMuted, styleMuted.Render("saved")
	case kindCLI:
		return "❯", styleAccent, "CLI", styleBold, styleMuted.Render(fmt.Sprint(r.count))
	case kindWorkspace:
		return "▤", styleAccent, "Workspace", styleBold, styleMuted.Render(fmt.Sprint(r.count))
	case kindSandboxes:
		return "▤", styleAccent, "Sandboxes", styleBold, styleMuted.Render(fmt.Sprint(r.count))
	case kindSandboxProvider:
		return "", glyphStyle, providerLabel(r.branch), styleBold, styleMuted.Render(fmt.Sprint(r.count))
	case kindMore:
		return "", glyphStyle, fmt.Sprintf("… %d more", r.count), styleMuted, ""
	case kindSessions:
		d := m.sessions[sessionsKey(r.machine, r.projectID)]
		if d == nil || d.list == nil {
			return "", glyphStyle, "Sessions", styleMuted, ""
		}
		right = styleMuted.Render(fmt.Sprint(len(d.list)))
		if n := d.troubled(); n > 0 {
			right = joinRight(styleWarn.Render(fmt.Sprintf("⚠%d", n)), right)
		}
		return "", glyphStyle, "Sessions", styleMuted, right
	case kindFiles:
		if r.paneID != "" { // a host a terminal is logged in to
			return "", glyphStyle, "Files", styleMuted, styleMuted.Render(r.label)
		}
		return "", glyphStyle, "Files", styleMuted, ""
	case kindBranch:
		return m.branchParts(r)
	case kindPane:
		if rec := m.endedFor(r.machine, r.paneID); rec != nil {
			name := rec.Name
			if p := m.pane(r.machine, r.paneID); p != nil {
				name = p.DisplayName()
			} else if name == "" {
				name = agentLabel(rec.Agent)
			}
			return "⚠", styleWarn, name, styleMuted, endedRight(*rec)
		}
		p := m.pane(r.machine, r.paneID)
		if p == nil {
			return "?", styleMuted, r.paneID, labelStyle, ""
		}
		g, state, style := m.paneGlyph(*p)
		if mach := m.machine(r.machine); mach != nil && mach.state != stateOnline {
			style, labelStyle = styleMuted, styleMuted // last seen; not live
		}
		if p.State == proto.PaneExited {
			right = style.Render(state)
		} else if p.Branch != "" && !(p.Agent != nil && m.cfg.Agents.HideBranch) {
			right = styleMuted.Render(p.Branch)
		} else if state != "" && p.Agent != nil {
			right = style.Render(state)
		}
		// Who started it, and what it started: a helper reads as somebody's
		// helper, and the agent that asked says how many it has out.
		right = joinRight(right, m.helperChip(r.machine, p.ID))
		right = joinRight(right, backgroundChip(*p))
		// Listed under the pane that started it, the indent already says
		// whose it is; the chip is for a helper listed anywhere else.
		if who := m.forWhom(r.machine, *p); who != "" && !r.nested {
			right = joinRight(styleMuted.Render("↳"+who), right)
		}
		return g, style, p.DisplayName(), labelStyle, joinRight(right, m.costChip(paneUsage(*p)))
	case kindSubagent:
		return m.subagentParts(r)
	case kindJob:
		return m.jobParts(r)
	}
	return "", glyphStyle, r.id, labelStyle, ""
}

func (m Model) branchParts(r row) (string, lipgloss.Style, string, lipgloss.Style, string) {
	proj := m.project(r.machine, r.projectID)
	glyph, glyphStyle := "·", styleMuted
	if proj == nil {
		return glyph, glyphStyle, r.branch, lipgloss.NewStyle(), ""
	}
	var info proto.BranchInfo
	for _, b := range proj.Branches {
		if b.Name == r.branch {
			info = b
		}
	}
	var wt *proto.WorktreeInfo
	for i := range proj.Worktrees {
		if proj.Worktrees[i].Branch == r.branch && (r.worktree == "" || proj.Worktrees[i].Path == r.worktree) {
			wt = &proj.Worktrees[i]
		}
	}
	labelStyle := lipgloss.NewStyle()
	if wt != nil {
		glyph, glyphStyle = "◇", styleAccent
		if wt.Main {
			glyph, glyphStyle, labelStyle = "●", styleOK, styleBold
		}
	}

	// Under Worktrees a row is the checkout: its changes and what its
	// clones saved, the rest being the same branch's row under Branches.
	if r.worktree != "" {
		var parts []string
		if wt != nil && wt.Status != nil && !wt.Status.Clean() {
			parts = append(parts, diffStat(wt.Status.Added, wt.Status.Deleted))
		}
		if wt != nil && wt.Saved > 0 {
			parts = append(parts, styleOK.Render(savedShort(wt.Saved)))
		}
		return glyph, glyphStyle, r.branch, labelStyle, strings.Join(parts, " ")
	}
	var parts []string
	// Agents working on this branch, worst state first.
	if g, style, ok := m.branchAgentGlyph(r.machine, proj.ID, r.branch); ok {
		parts = append(parts, style.Render(g))
	}
	if wt != nil && wt.Operation != "" {
		parts = append(parts, styleWarn.Render(gitx.OperationWord(wt.Operation)))
	}
	if wt != nil && wt.Status != nil {
		switch {
		case wt.Status.Conflicts > 0:
			parts = append(parts, styleErr.Render(fmt.Sprintf("⚠%d", wt.Status.Conflicts)))
		case !wt.Status.Clean():
			stat := diffStat(wt.Status.Added, wt.Status.Deleted)
			if stat == "" {
				stat = styleWarn.Render(fmt.Sprintf("~%d", wt.Status.Files))
			}
			parts = append(parts, stat)
		}
	}
	if info.PR != nil {
		parts = append(parts, prBadge(info.PR))
	}
	if info.Gone {
		parts = append(parts, styleErr.Render("gone"))
	} else if r.branch != proj.Base && (info.BaseAhead > 0 || info.BaseBehind > 0) {
		ab := ""
		if info.BaseAhead > 0 {
			ab += fmt.Sprintf("↑%d", info.BaseAhead)
		}
		if info.BaseBehind > 0 {
			ab += fmt.Sprintf("↓%d", info.BaseBehind)
		}
		parts = append(parts, styleMuted.Render(ab))
	} else if r.branch == proj.Base && (info.Ahead > 0 || info.Behind > 0) {
		parts = append(parts, styleMuted.Render(fmt.Sprintf("⇡%d⇣%d", info.Ahead, info.Behind)))
	}
	return glyph, glyphStyle, r.branch, labelStyle, strings.Join(parts, " ")
}

// prBadge is a compact pull request marker: number plus checks.
func prBadge(pr *proto.PRInfo) string {
	num := fmt.Sprintf("#%d", pr.Number)
	switch {
	case pr.State == "MERGED":
		return stylePRMerged.Render(num)
	case pr.State == "CLOSED":
		return styleMuted.Render(num + "×")
	case pr.Draft:
		return styleMuted.Render(num)
	}
	switch pr.Checks {
	case "pass":
		return styleOK.Render(num + "✓")
	case "fail":
		return styleErr.Render(num + "✗")
	case "pending":
		return styleWarn.Render(num + "●")
	}
	return styleWork.Render(num)
}

// prSummary describes a pull request in words.
func prSummary(pr *proto.PRInfo) string {
	parts := []string{strings.ToLower(pr.State)}
	if pr.Draft {
		parts[0] = "draft"
	}
	switch pr.Checks {
	case "pass":
		parts = append(parts, styleOK.Render(fmt.Sprintf("checks passing %d/%d", pr.Passed, pr.Total)))
	case "fail":
		parts = append(parts, styleErr.Render(fmt.Sprintf("checks failing (%d/%d passed)", pr.Passed, pr.Total)))
	case "pending":
		parts = append(parts, styleWarn.Render(fmt.Sprintf("checks running %d/%d", pr.Passed, pr.Total)))
	}
	switch pr.Review {
	case "APPROVED":
		parts = append(parts, styleOK.Render("approved"))
	case "CHANGES_REQUESTED":
		parts = append(parts, styleErr.Render("changes requested"))
	case "REVIEW_REQUIRED":
		parts = append(parts, styleMuted.Render("review required"))
	}
	return strings.Join(parts, " · ")
}

// branchAgentGlyph summarises agents on a branch by the state most in need
// of attention.
func (m Model) branchAgentGlyph(mid, projectID, branch string) (string, lipgloss.Style, bool) {
	best, bestRank := proto.PaneInfo{}, -1
	rank := map[string]int{proto.AgentIdle: 0, proto.AgentWorking: 1, proto.AgentDone: 2, proto.AgentBlocked: 3}
	mach := m.machine(mid)
	if mach == nil {
		return "", lipgloss.Style{}, false
	}
	for _, p := range mach.panes {
		if p.ProjectID == projectID && p.Branch == branch && p.Agent != nil && rank[p.Agent.State] > bestRank {
			best, bestRank = p, rank[p.Agent.State]
		}
	}
	if bestRank < 0 {
		return "", lipgloss.Style{}, false
	}
	g, _, style := m.paneGlyph(best)
	return g, style, true
}

func (m Model) attentionBadge(mid, projectID string) string {
	waiting, done, working := 0, 0, 0
	mach := m.machine(mid)
	if mach == nil {
		return ""
	}
	_, panes := m.shown(mach)
	for _, p := range panes {
		if projectID != "" && p.ProjectID != projectID || p.Agent == nil {
			continue
		}
		switch p.Agent.State {
		case proto.AgentBlocked:
			waiting++
		case proto.AgentDone:
			done++
		case proto.AgentWorking:
			working++
		}
	}
	var parts []string
	if working > 0 {
		parts = append(parts, styleWork.Render(fmt.Sprintf("%s%d", spinner[m.spin%len(spinner)], working)))
	}
	if waiting > 0 {
		parts = append(parts, styleWarn.Render(fmt.Sprintf("⚑%d", waiting)))
	}
	if done > 0 {
		parts = append(parts, styleOK.Render(fmt.Sprintf("✓%d", done)))
	}
	return strings.Join(parts, " ")
}

func joinRight(a, b string) string {
	switch {
	case a == "":
		return b
	case b == "":
		return a
	}
	return a + " " + b
}

var spinner = []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}

// paneGlyph returns the status glyph, a short state label and its style.
func (m Model) paneGlyph(p proto.PaneInfo) (glyph, label string, style lipgloss.Style) {
	switch {
	case p.State == proto.PaneExited && p.ExitCode == 0:
		return "○", "exited", styleMuted
	case p.State == proto.PaneExited:
		return "✗", fmt.Sprintf("exit %d", p.ExitCode), styleErr
	case p.Agent == nil && p.Alert == proto.AlertActivity:
		return "#", "output", styleWarn // tmux's flags: # activity, ~ silence
	case p.Agent == nil && p.Alert == proto.AlertSilence:
		return "~", "quiet", styleWarn
	case p.Agent == nil:
		return "›", "", styleMuted
	}
	switch {
	case p.Parked != nil: // its program ended to save memory; opening it resumes it
		return "◌", "parked", styleMuted
	case p.Agent.Failed && (p.Agent.State == proto.AgentDone || p.Agent.State == proto.AgentIdle):
		return "✗", "failed", styleErr
	}
	switch p.Agent.State {
	case proto.AgentWorking:
		return spinner[m.spin%len(spinner)], "working", styleWork
	case proto.AgentBlocked:
		return "!", "waiting", styleWarn
	case proto.AgentDone:
		return "✓", "done", styleOK
	default:
		return "○", "idle", styleMuted
	}
}

// inboxCount is how many agents need you, told apart: waiting ones have
// stopped to ask something, done ones finished while nobody watched and
// only want looking at.
func (m Model) inboxCount() (waiting, done int) {
	for _, p := range m.shownPanesAll() {
		switch {
		case p.Agent == nil:
		case p.Agent.State == proto.AgentBlocked:
			waiting++
		case p.Agent.State == proto.AgentDone:
			done++
		}
	}
	return waiting, done
}

// inboxLabel is the status bar's count of them: "⚑ 1 waiting · 1 done",
// either half alone, or nothing.
func inboxLabel(waiting, done int) string {
	switch {
	case waiting > 0 && done > 0:
		return styleWarn.Render(fmt.Sprintf("⚑ %d waiting", waiting)) + styleMuted.Render(" · ") + styleOK.Render(fmt.Sprintf("%d done", done))
	case waiting > 0:
		return styleWarn.Render(fmt.Sprintf("⚑ %d waiting", waiting))
	case done > 0:
		return styleOK.Render(fmt.Sprintf("✓ %d done", done))
	}
	return ""
}

// ---- main area ----

// leafRef is the ID of the pane a split shows, as conch's commands take
// it, for the right end of its border; "" for a split showing anything
// else.
func (m Model) leafRef(l *leaf) string {
	if l.view.Kind != kindPane || m.pane(l.view.Machine, l.view.PaneID) == nil {
		return ""
	}
	return m.paneRef(l.view.Machine, l.view.PaneID)
}

func (m Model) leafTitle(l *leaf) string {
	v := l.view
	mach := m.machine(v.Machine)
	switch v.Kind {
	case kindPane:
		p := m.pane(v.Machine, v.PaneID)
		if rec := m.endedFor(v.Machine, v.PaneID); rec != nil && p == nil {
			return " " + endedPane(*rec).DisplayName() + " · " + rec.Reason() + " "
		}
		if p == nil {
			return " closed "
		}
		t := " " + p.DisplayName() + " "
		if v.Machine != localMachine && mach != nil {
			t = " " + mach.label + " · " + p.DisplayName() + " "
		}
		if p.Agent != nil {
			t += "· " + p.Agent.State + " "
		} else if rec := m.endedFor(v.Machine, v.PaneID); rec != nil {
			t += "· " + rec.Reason() + " · enter in the tree resumes "
		} else if p.State == proto.PaneExited {
			t += fmt.Sprintf("· exited %d ", p.ExitCode)
		}
		if p.Branch != "" {
			t += "· " + p.Branch + " "
		}
		if p.Agent != nil && p.Agent.Tokens != nil {
			t += "· " + tokenSummary(p.Agent.Tokens) + " "
		}
		if sum := m.summaryText(v.Machine, v.PaneID); sum != "" {
			t += "· ✦ " + sum + " "
		}
		if f := m.frames[paneKey(v.Machine, v.PaneID)]; f != nil && f.Offset > 0 {
			t += fmt.Sprintf("· ↑ %d/%d lines back ", f.Offset, f.History)
		}
		return t
	case kindBranch:
		return " changes · " + v.Branch + " "
	case kindSessions:
		if proj := m.project(v.Machine, v.ProjectID); proj != nil {
			return " sessions · " + proj.Name + " "
		}
	case kindReviewQueue:
		return " review queue "
	case kindFiles:
		if v.PaneID != "" {
			return " files · " + m.sshHostOf(v.Machine, v.PaneID) + " "
		}
		if proj := m.project(v.Machine, v.ProjectID); proj != nil {
			t := " files · " + proj.Name + " "
			if v.Branch != "" {
				t += "· " + v.Branch + " "
			}
			return t
		}
		if mach != nil && v.ProjectID == "" {
			return " files · " + mach.label + " "
		}
	case kindBranches:
		if proj := m.project(v.Machine, v.ProjectID); proj != nil {
			return " branches · " + proj.Name + " "
		}
	case kindWorktrees:
		if proj := m.project(v.Machine, v.ProjectID); proj != nil {
			return " worktrees · " + proj.Name + " "
		}
	case kindAgents, kindTerminals, kindSSH:
		what := map[nodeKind]string{kindAgents: "agents", kindTerminals: "terminals", kindSSH: "ssh"}[v.Kind]
		if proj := m.project(v.Machine, v.ProjectID); proj != nil {
			return " " + what + " · " + proj.Name + " "
		}
		return " " + what + " · CLI "
	case kindSavedSSH:
		target := savedSSHTarget(v.Row)
		if name := m.sshInfo[target].Name; name != "" {
			return " " + name + " "
		}
		return " ssh · " + sshName(target) + " "
	case kindProject, kindMore:
		if proj := m.project(v.Machine, v.ProjectID); proj != nil {
			return " " + proj.Name + " "
		}
	case kindWorkspace:
		if mach != nil {
			return " " + mach.label + " · Workspace "
		}
	case kindSandboxes:
		return " sandboxes "
	case kindSandboxProvider:
		return " " + providerLabel(v.Branch) + " sandboxes "
	}
	if mach != nil {
		return " " + mach.label + " "
	}
	return " empty "
}

// tokenSummary is a short usage label: context size and output so far.
func tokenSummary(t *proto.Tokens) string {
	parts := []string{}
	switch {
	case t.Context > 0 && t.ContextSize > 0:
		parts = append(parts, fmt.Sprintf("ctx %s/%s", humanCount(t.Context), humanCount(t.ContextSize)))
	case t.Context > 0:
		parts = append(parts, "ctx "+humanCount(t.Context))
	}
	parts = append(parts, "out "+humanCount(t.Output))
	if t.CostUSD > 0 {
		parts = append(parts, usd(t.CostUSD))
	}
	return strings.Join(parts, " · ")
}

func usd(v float64) string {
	if v < 0.01 {
		return "<$0.01"
	}
	return fmt.Sprintf("$%.2f", v)
}

func humanCount(n int) string {
	switch {
	case n >= 1_000_000:
		return fmt.Sprintf("%.1fM", float64(n)/1e6)
	case n >= 10_000:
		return fmt.Sprintf("%dk", n/1000)
	case n >= 1000:
		return fmt.Sprintf("%.1fk", float64(n)/1000)
	}
	return fmt.Sprint(n)
}

// leafLines renders what a leaf shows into w×h cells, with text selected
// on its page drawn over it.
func (m Model) leafLines(l *leaf, w, h int, focused bool) []string {
	lines := m.leafBody(l, w, h, focused)
	if m.sel != nil && m.sel.leaf == l.id && l.view.Kind != kindPane {
		lines = m.sel.highlight(exactly(lines, h), w)
	}
	return lines
}

// leafBody is what a leaf shows, before a page selection is drawn on it.
func (m Model) leafBody(l *leaf, w, h int, focused bool) []string {
	v := l.view
	if v.empty() {
		closes := ""
		if h := m.keyHint(keymap.CloseSplit); h != "" {
			closes = h + " closes it"
		}
		return centered(w, h, styleMuted.Render("Pick something in the tree for this split"), "",
			styleMuted.Render(closes))
	}
	mach := m.machine(v.Machine)
	if mach != nil && mach.state != stateOnline && v.Kind != kindMachine {
		return m.machineLines(mach, w, h)
	}
	switch v.Kind {
	case kindPane:
		if strings.HasPrefix(v.PaneID, endedPrefix) {
			if rec := m.endedFor(v.Machine, v.PaneID); rec != nil {
				return m.endedLines(*rec, w, h)
			}
		}
		if m.pane(v.Machine, v.PaneID) == nil {
			return centered(w, h, styleMuted.Render("This pane was closed"), "", styleMuted.Render("pick another in the tree"))
		}
		f := m.frames[paneKey(v.Machine, v.PaneID)]
		if f == nil {
			return centered(w, h, styleMuted.Render("connecting…"))
		}
		lines := m.linkLines(v.Machine, v.PaneID, f.Lines, w)
		if focused && m.sel != nil && m.sel.leaf == 0 && m.sel.paneID == m.viewing {
			lines = m.sel.highlight(lines, w)
		}
		if focused && m.scrollMode {
			lines = m.searchMatches(exactly(lines, h), w)
			cursor := selection{ax: m.curX, ay: m.curY, bx: m.curX, by: m.curY}
			lines = m.searchPrompt(cursor.highlight(lines, w), w)
		}
		return lines
	case kindBranch:
		if l.changes != nil {
			return l.changes.render(m, w, h)
		}
	case kindSessions:
		if l.sessions != nil && mach != nil && mach.state == stateOnline {
			return l.sessions.render(m, w, h)
		}
	case kindReviewQueue:
		if l.queue != nil {
			return l.queue.render(m, w, h)
		}
	case kindFiles:
		if l.files != nil {
			return l.files.render(m, w, h)
		}
	case kindBranches:
		if proj := m.project(v.Machine, v.ProjectID); proj != nil {
			return m.branchesLines(v.Machine, *proj, w)
		}
	case kindWorktrees:
		if proj := m.project(v.Machine, v.ProjectID); proj != nil {
			return m.worktreesLines(v.Machine, *proj, w)
		}
	case kindAgents, kindTerminals, kindSSH:
		return m.sectionLines(v.Machine, v.ProjectID, v.Kind, w)
	case kindSavedSSH:
		target := savedSSHTarget(v.Row)
		label := ""
		if mach := m.machineWithTarget(target); mach != nil {
			label = mach.label
		}
		return savedSSHLines(target, m.sshInfo[target], m.hostFolder(target), label, w)
	case kindProject, kindMore:
		if proj := m.project(v.Machine, v.ProjectID); proj != nil {
			return m.projectLines(v.Machine, *proj, w)
		}
	case kindWorkspace:
		if mach != nil {
			return m.workspaceLines(mach, w)
		}
	case kindSandboxes:
		return m.sandboxesLines("", w)
	case kindSandboxProvider:
		return m.sandboxesLines(v.Branch, w)
	}
	if mach == nil {
		return centered(w, h, styleMuted.Render("This machine was removed"))
	}
	return m.machineLines(mach, w, h)
}

// branchesLines is the page of a project's Branches row: every branch, not
// only the ones the tree lists, with where it is checked out and how it
// stands against the base.
func (m Model) branchesLines(mid string, proj proto.ProjectInfo, w int) []string {
	lines := []string{
		fit(styleBold.Render("Branches")+styleMuted.Render(fmt.Sprintf("  %d in %s", len(proj.Branches), proj.Name)), w),
		styleMuted.Render(ansi.Truncate(m.tildify(mid, proj.Path)+" · base "+proj.Base, w, "…")),
		"",
	}
	if len(proj.Branches) == 0 {
		return append(lines, styleMuted.Render("  no branches yet"))
	}
	worktree := map[string]*proto.WorktreeInfo{}
	for i := range proj.Worktrees {
		worktree[proj.Worktrees[i].Branch] = &proj.Worktrees[i]
	}
	var panes []proto.PaneInfo
	if mach := m.machine(mid); mach != nil {
		panes = mach.panes
	}
	branches, _ := listedBranches(proj, panes, true, time.Now())
	for _, b := range branches {
		glyph, style := styleMuted.Render("·"), styleMuted
		right := []string{}
		if wt := worktree[b.Name]; wt != nil {
			glyph, style = styleAccent.Render("◇"), lipgloss.NewStyle()
			if wt.Main {
				glyph, style = styleOK.Render("●"), styleBold
			}
			if wt.Status != nil && !wt.Status.Clean() {
				right = append(right, diffStat(wt.Status.Added, wt.Status.Deleted))
			}
		}
		if g, gs, ok := m.branchAgentGlyph(mid, proj.ID, b.Name); ok {
			right = append(right, gs.Render(g))
		}
		if b.PR != nil {
			right = append(right, prBadge(b.PR))
		}
		switch {
		case b.Gone:
			right = append(right, styleErr.Render("gone"))
		case b.Name != proj.Base && (b.BaseAhead > 0 || b.BaseBehind > 0):
			ab := ""
			if b.BaseAhead > 0 {
				ab += fmt.Sprintf("↑%d", b.BaseAhead)
			}
			if b.BaseBehind > 0 {
				ab += fmt.Sprintf("↓%d", b.BaseBehind)
			}
			right = append(right, styleMuted.Render(ab))
		}
		if !b.Committed.IsZero() {
			right = append(right, styleMuted.Render(ago(b.Committed)))
		}
		left := "  " + glyph + " " + style.Render(b.Name)
		if wt := worktree[b.Name]; wt != nil {
			left += "  " + styleMuted.Render(m.tildify(mid, wt.Path))
		}
		lines = append(lines, fit(spread(left, strings.Join(right, styleMuted.Render(" · ")), w), w))
	}
	hint := "click a branch for its changes · t new task · c start an agent · n terminal"
	return append(lines, "", styleMuted.Render(ansi.Truncate(hint, w, "…")))
}

// sectionPanes are the panes an Agents, Terminals or SSH row lists: a project's,
// or a machine's own when the row belongs to no project, in the order the
// tree shows them.
func (m Model) sectionPanes(mid, projectID string, kind nodeKind) []proto.PaneInfo {
	mach := m.machine(mid)
	if mach == nil {
		return nil
	}
	_, panes := m.shown(mach) // a workspace's page lists only its own
	return m.sectionAmong(mid, projectID, kind, panes)
}

// allSectionPanes is sectionPanes in every workspace: what a folder's
// members are matched against, since a folder is shared by all of them.
func (m Model) allSectionPanes(mid, projectID string, kind nodeKind) []proto.PaneInfo {
	mach := m.machine(mid)
	if mach == nil {
		return nil
	}
	return m.sectionAmong(mid, projectID, kind, mach.panes)
}

// sectionAmong picks a section's panes out of panes.
func (m Model) sectionAmong(mid, projectID string, kind nodeKind, panes []proto.PaneInfo) []proto.PaneInfo {
	var out []proto.PaneInfo
	for _, p := range panes {
		known := p.ProjectID != "" && m.project(mid, p.ProjectID) != nil
		if projectID == "" && known || projectID != "" && p.ProjectID != projectID {
			continue
		}
		if m.paneSection(mid, p.ID) == kind {
			out = append(out, p)
		}
	}
	return out
}

// sectionLines is the page of an Agents, Terminals or SSH row: what runs in
// it, each openable with a click.
func (m Model) sectionLines(mid, projectID string, kind nodeKind, w int) []string {
	what, hint := "Agents", "click an agent to open it · c start an agent · B broadcast · n terminal"
	switch kind {
	case kindTerminals:
		what, hint = "Terminals", "click a terminal to open it · n new terminal · H ssh to a host · B broadcast"
	case kindSSH:
		what, hint = "SSH", "click a session to open it · H ssh to a host · B broadcast"
	}
	where := "CLI"
	if proj := m.project(mid, projectID); proj != nil {
		where = proj.Name
	}
	panes := m.sectionPanes(mid, projectID, kind)
	lines := []string{
		fit(styleBold.Render(what)+styleMuted.Render(fmt.Sprintf("  %d in %s", len(panes), where)), w),
		styleMuted.Render(ansi.Truncate(m.machineLabel(mid), w, "…")),
		"",
	}
	if len(panes) == 0 {
		return append(lines, styleMuted.Render("  none yet"), "", styleMuted.Render(ansi.Truncate(hint, w, "…")))
	}
	for _, p := range panes {
		glyph, state, style := m.paneGlyph(p)
		right := []string{}
		if p.Branch != "" {
			right = append(right, styleMuted.Render(p.Branch))
		}
		if state != "" {
			right = append(right, style.Render(state))
		}
		if p.Agent != nil && p.Agent.Tokens != nil {
			right = append(right, styleMuted.Render(tokenSummary(p.Agent.Tokens)))
		}
		left := "  " + style.Render(glyph) + " " + p.DisplayName()
		lines = append(lines, fit(spread(left, strings.Join(right, styleMuted.Render(" · ")), w), w))
		if sum := m.summaryText(mid, p.ID); sum != "" {
			lines = append(lines, fit("    "+styleAccent.Render("✦ ")+styleMuted.Render(ansi.Truncate(sum, max(w-6, 10), "…")), w))
		}
	}
	return append(lines, "", styleMuted.Render(ansi.Truncate(hint, w, "…")))
}

// machineLabel names a machine for a page heading.
func (m Model) machineLabel(mid string) string {
	if mach := m.machine(mid); mach != nil {
		return mach.label
	}
	return mid
}

func (m Model) projectLines(mid string, proj proto.ProjectInfo, w int) []string {
	lines := []string{styleBold.Render(proj.Name), styleMuted.Render(m.tildify(mid, proj.Path))}
	if proj.Git {
		lines[1] += styleMuted.Render(" · base " + proj.Base)
	}
	if proj.Error != "" {
		lines = append(lines, styleErr.Render(proj.Error))
	}
	lines = append(lines, "")

	var agents []proto.PaneInfo
	mach := m.machine(mid)
	for _, p := range mach.panes {
		if p.ProjectID == proj.ID && (p.Agent != nil || mach.agents[p.ID]) {
			agents = append(agents, p)
		}
	}
	head := styleBold.Render("Agents") + styleMuted.Render(fmt.Sprintf("  %d", len(agents)))
	if line := m.usageLine(usageOf(agents), "usage"); line != "" {
		head = spread(head, styleMuted.Render(line), w)
	}
	lines = append(lines, head)
	if len(agents) == 0 {
		lines = append(lines, styleMuted.Render("  none yet · t starts a task on its own branch"))
	}
	for _, p := range agents {
		g, state, style := m.paneGlyph(p)
		left := fmt.Sprintf("  %s %s", style.Render(g), p.DisplayName())
		right := joinRight(styleMuted.Render(p.Branch), style.Render(state))
		lines = append(lines, spread(left, joinRight(right, m.costChip(paneUsage(p))), w))
		if sum := m.summaryText(mid, p.ID); sum != "" {
			lines = append(lines, "    "+styleAccent.Render("✦ ")+styleMuted.Render(ansi.Truncate(sum, max(w-6, 10), "…")))
		}
	}

	if proj.Git {
		head := styleBold.Render("Worktrees") + styleMuted.Render(fmt.Sprintf("  %d", len(proj.Worktrees)))
		if n := worktreesSaved(linkedWorktrees(proj)); n > 0 {
			head += styleMuted.Render(" · ") + styleOK.Render(savedBytes(n)+" saved by copy-on-write")
		}
		lines = append(lines, "", fit(head, w))
		for _, wt := range proj.Worktrees {
			name := wt.Branch
			if wt.Detached && wt.Branch == "" {
				name = "(detached " + wt.Head[:min(7, len(wt.Head))] + ")"
			}
			if wt.Operation != "" {
				name += " · " + gitx.OperationWord(wt.Operation)
			}
			state := styleMuted.Render("clean")
			if wt.Status != nil && !wt.Status.Clean() {
				state = fmt.Sprintf("%s %s", diffStat(wt.Status.Added, wt.Status.Deleted), styleMuted.Render(count(wt.Status.Files, "file")))
			}
			glyph := styleAccent.Render("◇")
			if wt.Main {
				glyph = styleOK.Render("●")
			}
			lines = append(lines, spread(fmt.Sprintf("  %s %s  %s", glyph, name, styleMuted.Render(m.tildify(mid, wt.Path))), state, w))
		}
	}
	if proj.Git {
		open, failing := 0, 0
		for _, b := range proj.Branches {
			if b.PR != nil && b.PR.State == "OPEN" {
				open++
				if b.PR.Checks == "fail" {
					failing++
				}
			}
		}
		line := styleBold.Render("Pull requests") + styleMuted.Render(fmt.Sprintf("  %d open", open))
		if failing > 0 {
			line += "  " + styleErr.Render(fmt.Sprintf("%d failing checks", failing))
		}
		if proj.PRStatus != "" {
			line += "  " + styleMuted.Render(proj.PRStatus)
		}
		lines = append(lines, "", line)
		for _, b := range proj.Branches {
			if b.PR != nil && b.PR.State == "OPEN" {
				left := fmt.Sprintf("  %s %s", prBadge(b.PR), b.PR.Title)
				lines = append(lines, spread(left, styleMuted.Render(b.Name), w))
			}
		}
	}
	lines = append(lines, m.projectSessionLines(mid, proj, w)...)
	lines = append(lines, "", styleMuted.Render("t new task · c start an agent · n terminal · m menu · x remove from sidebar"))
	return lines
}

// workspaceLines is the page of a machine's Workspace row: its projects,
// each with what runs in it.
func (m Model) workspaceLines(mach *machine, w int) []string {
	shownProjects, panes := m.shown(mach)
	lines := []string{styleBold.Render("Workspace") + styleMuted.Render(fmt.Sprintf("  %d projects on %s", len(shownProjects), mach.label)), ""}
	projects := append([]proto.ProjectInfo(nil), shownProjects...)
	sort.SliceStable(projects, func(i, j int) bool {
		return strings.ToLower(projects[i].Name) < strings.ToLower(projects[j].Name)
	})
	for _, proj := range projects {
		agents, terms := 0, 0
		for _, p := range panes {
			if p.ProjectID != proj.ID {
				continue
			}
			if p.Agent != nil || mach.agents[p.ID] {
				agents++
			} else {
				terms++
			}
		}
		right := styleMuted.Render(fmt.Sprintf("%d agents · %d terminals", agents, terms))
		if proj.Error != "" {
			right = styleErr.Render("git error")
		}
		right = joinRight(m.attentionBadge(mach.id, proj.ID), right)
		left := "  " + styleAccent.Render("◆") + " " + proj.Name + "  " + styleMuted.Render(m.tildify(mach.id, proj.Path))
		lines = append(lines, spread(left, right, w))
	}
	if len(projects) == 0 {
		lines = append(lines, styleMuted.Render("  no projects yet"))
	}
	lines = append(lines, "", styleMuted.Render("a add a project · t new task · B broadcast to project agents · m menu"))
	return lines
}

// sandboxesLines is the page of the Sandboxes row, or of one provider's:
// what conch made, where it is and what runs in it. It says what a
// sandbox costs to leave running, because nothing else does.
func (m Model) sandboxesLines(provider string, w int) []string {
	title := "Sandboxes"
	if provider != "" {
		title = providerLabel(provider) + " sandboxes"
	}
	var boxes []*machine
	for _, mach := range m.machines {
		p, _, ok := remote.ParseSandboxTarget(mach.target)
		if ok && (provider == "" || p == provider) && m.showsMachine(mach) {
			boxes = append(boxes, mach)
		}
	}
	sort.SliceStable(boxes, func(i, j int) bool { return strings.ToLower(boxes[i].label) < strings.ToLower(boxes[j].label) })
	now := time.Now()
	var total, cost, stoppedRate float64
	var anyPriced, allOwn = false, true
	lines := []string{styleBold.Render(title) + styleMuted.Render(fmt.Sprintf("  %d", len(boxes))), ""}
	for _, mach := range boxes {
		p, id, _ := remote.ParseSandboxTarget(mach.target)
		agents, terms := 0, 0
		_, panes := m.shown(mach)
		for _, pane := range panes {
			if pane.Agent != nil || mach.agents[pane.ID] {
				agents++
			} else {
				terms++
			}
		}
		state := styleOK.Render("running")
		switch {
		case mach.busy != "":
			state = styleWork.Render(mach.busy)
		case mach.sandboxState != "":
			state = styleMuted.Render(string(mach.sandboxState))
		case mach.state == stateConnecting:
			state = styleWork.Render("connecting")
		case mach.state == stateAttention:
			state = styleWarn.Render("setup")
		case mach.state != stateOnline:
			state = styleErr.Render("offline")
		}
		right := styleMuted.Render(fmt.Sprintf("%d agents · %d terminals", agents, terms))
		if mach.state != stateOnline {
			right = ""
		}
		if spend := m.sandboxSpend(mach, now); spend != "" {
			right = joinRight(styleMuted.Render(spend), right)
			total += mach.runningFor(now).Hours()
			if c, told, own := m.sandboxCost(mach, now); told {
				cost, anyPriced = cost+c, true
				allOwn = allOwn && own
			}
			stoppedRate += m.sandboxStoppedRate(mach)
		}
		left := "  " + mach.label + "  " + styleMuted.Render(providerLabel(p)+" "+id)
		lines = append(lines, spread(left, joinRight(state, right), w))
	}
	if len(boxes) == 0 {
		lines = append(lines, styleMuted.Render("  none yet · M → New sandbox… makes one"))
	}
	if total > 0 || stoppedRate > 0 {
		var said []string
		if total > 0 {
			running := fmt.Sprintf("running for %s in all", shortDuration(time.Duration(total*float64(time.Hour))))
			if anyPriced {
				// "~" when any of it is conch's arithmetic rather than
				// what the provider has billed.
				running += " · " + map[bool]string{false: "~"}[allOwn] + money(cost)
			}
			said = append(said, running)
		}
		if stoppedRate > 0 {
			// Stopped is not free: the disk stays until the sandbox is
			// deleted, and so does the charge for it.
			said = append(said, "stopped ones keep "+rate(stoppedRate)+" of disk")
		}
		lines = append(lines, "", styleMuted.Render("  "+strings.Join(said, " · ")))
	}
	return append(lines, "", styleMuted.Render("enter opens one · m menu: open a port, snapshot, stop, delete · M new · one that runs, costs"))
}

// machineLines is the machine's page. Every line it returns is kept
// inside cols: the agents it knows have outgrown one line, and the
// hints under them were already a little wider than a narrow page —
// both drew over the panel's own border rather than stopping at it.
func (m Model) machineLines(mach *machine, cols, rows int) []string {
	return truncateAll(m.machinePage(mach, cols, rows), cols)
}

func (m Model) machinePage(mach *machine, cols, rows int) []string {
	working, waiting := 0, 0
	projects, panes := m.shown(mach)
	for _, p := range panes {
		switch {
		case p.Agent.NeedsAttention():
			waiting++
		case p.Agent != nil && p.Agent.State == proto.AgentWorking:
			working++
		}
	}
	where := "this computer"
	if provider, id, ok := remote.ParseSandboxTarget(mach.target); ok {
		where = provider + " sandbox " + id
	} else if mach.target != "" {
		where = "ssh " + mach.target
	}
	lines := []string{styleBold.Render(mach.label) + styleMuted.Render("  "+where)}
	if mach.server.Hostname != "" {
		lines = append(lines, styleMuted.Render(fmt.Sprintf("%s · %s · conch build %s",
			mach.server.Hostname, mach.server.Platform, m.machineBuild(mach)))+" "+m.machineBuildState(mach))
	}
	lines = append(lines, "")
	if mach.busy != "" {
		lines = append(lines, styleWork.Render(mach.busy+" the sandbox…"), "")
	}
	switch mach.state {
	case stateOnline:
		lines = append(lines, styleMuted.Render(fmt.Sprintf("%s · %s · %d working · %d waiting", count(len(projects), "project"), count(len(panes), "pane"), working, waiting)))
		if line := m.usageLine(usageOf(panes), "usage"); line != "" {
			lines = append(lines, styleMuted.Render(line))
		}
		lines = append(lines, m.limitsLines(mach, cols)...)
		if len(mach.agentList) > 0 {
			var parts []string
			for _, a := range mach.agentList {
				label := firstNonEmpty(a.Label, agentLabel(a.Name))
				if a.Installed {
					parts = append(parts, styleOK.Render("✓ "+label+" "+a.Version))
				} else {
					parts = append(parts, styleMuted.Render("○ "+label))
				}
			}
			// The page itself is centred (centered, at the end), from
			// its widest line — so a list packed to the whole width
			// leaves nothing to centre, and one that overflows it ruins
			// the centring for every other line too, which is what
			// eleven agents on one line did.
			lines = append(lines, packParts(parts, packWidth(parts, cols, agentLinesMax), agentLinesMax)...)
			// With none installed the guide's first step says it, below.
			if mach.id != localMachine || !m.guideShown() || m.agentInstalled() {
				lines = append(lines, styleMuted.Render("c  start or install an agent"))
			}
		}
		if mach.warning != "" {
			lines = append(lines, styleWarn.Render(mach.warning))
		}
		if mach.id == localMachine {
			lines = append(lines, m.healthLines(cols)...)
		}
		// c is said once: under the agents, where it also installs one,
		// or here when there is no list to put it under.
		start := "c  start an agent     "
		if len(mach.agentList) > 0 {
			start = ""
		}
		// The guide, while it is up, comes first and says what a and t are
		// for, so the hints under it leave them out rather than repeat them.
		var guide []string
		if mach.id == localMachine {
			guide = m.guideLines()
		}
		lines = append(lines, guide...)
		lines = append(lines, "")
		if len(guide) == 0 {
			lines = append(lines, styleMuted.Render("a  add a project      t  new task in its home"))
		}
		lines = append(lines,
			styleMuted.Render(start+"n  open a terminal    M  add a machine"),
			styleMuted.Render("m  machine menu       ?  all keys"),
		)
	case stateConnecting:
		lines = append(lines, styleWork.Render("connecting…"))
	case stateAttention:
		if _, isCloud := mach.cloudID(); isCloud && mach.sandboxState != "" {
			lines = append(lines, styleMuted.Render(mach.err+": its disk is kept; waking it counts toward the plan's hours"), "",
				styleMuted.Render("m → Wake   (or run: conch cloud machine wake "+mach.label+")"))
			break
		}
		if mach.sandboxState != "" {
			provider, _, _ := mach.sandbox()
			lines = append(lines, styleMuted.Render(mach.err+": its files are kept, nothing runs there"), "",
				styleMuted.Render("m → Start sandbox   (or run: conch sandbox -provider "+provider+" start "+mach.id+")"))
			break
		}
		// Wrapped, not clipped: what to do about a machine that needs
		// setting up is at the end of the sentence — "build conch there
		// again", the capabilities it lacks — and truncateAll would cut
		// exactly that off.
		for _, l := range wrap(mach.err, cols) {
			lines = append(lines, styleWarn.Render(l))
		}
		lines = append(lines, "", styleMuted.Render("m → Install / upgrade conch there   (or run: conch machine upgrade "+mach.id+")"))
	default:
		lines = append(lines, styleErr.Render("offline: "+mach.err))
		if len(panes) > 0 {
			lines = append(lines, styleMuted.Render(fmt.Sprintf("showing %d panes as last seen; they keep running if the machine is up", len(panes))))
		}
		hint := "R  reconnect now (retrying automatically)"
		if mach.id == localMachine {
			hint = "m → Start the server   R  reconnect"
		}
		lines = append(lines, "", styleMuted.Render(hint))
	}
	return centered(cols, rows, lines...)
}

// ---- status bar ----

// ---- layout helpers ----

// exactly pads or cuts lines to n entries.
func exactly(lines []string, n int) []string {
	out := make([]string, n)
	copy(out, lines)
	return out
}

// fit truncates or pads an ANSI string to exactly w cells and resets
// styling so it cannot bleed into what follows.
func fit(s string, w int) string {
	s = ansi.Truncate(s, w, "")
	return padRight(s+"\x1b[0m", w)
}

func padRight(s string, w int) string {
	if n := w - ansi.StringWidth(s); n > 0 {
		return s + strings.Repeat(" ", n)
	}
	return s
}

// branchLabel fits a branch's name in room cells by losing its start
// rather than its end. Branches are named from the outside in — a
// project, a task, then the attempt — so two attempts at one task were
// both "api/greet-by-nam…" in the tree, and the agent's name that tells
// them apart was the part cut off (R63). The agent rows below already
// read "…name/claude".
func branchLabel(name string, room int) string {
	w := ansi.StringWidth(name)
	if w <= room || room < 3 {
		return name // fits, or spread cuts it as it always did
	}
	return ansi.TruncateLeft(name, w-room+1, "…")
}

// roomForLeft is how wide spread lets the left side of a row be, given
// how wide each side wants to be.
func roomForLeft(lw, rw, w int) int {
	if lw+1+rw > w && rw > 0 {
		room := max(w-min(lw, w*2/3)-1, 0)
		switch {
		case room < 3:
			rw = 0
		case rw > room:
			rw = room
		}
	}
	if rw > 0 {
		rw++ // the space before the detail
	}
	return max(w-rw, 0)
}

// spread lays out left and right text across exactly w cells, truncating
// the left side when both don't fit.
func spread(left, right string, w int) string {
	// The left side (usually a name) keeps up to two thirds of the width;
	// the right detail gives way first, losing its start.
	lw, rw := ansi.StringWidth(left), ansi.StringWidth(right)
	if lw+1+rw > w && rw > 0 {
		room := max(w-min(lw, w*2/3)-1, 0)
		switch {
		case room < 3:
			right = ""
		case rw > room:
			right = ansi.TruncateLeft(right, rw-room+1, "…")
		}
		rw = ansi.StringWidth(right)
	}
	if rw > 0 {
		rw++ // keep a space before the detail
	}
	left = ansi.Truncate(left, max(w-rw, 0), "…")
	gap := max(w-ansi.StringWidth(left)-ansi.StringWidth(right), 0)
	return left + strings.Repeat(" ", gap) + right
}

// spreadHint puts a view's key hints to the right of its title, as spread
// does, but one that doesn't fit leaves out whole hints rather than
// cutting one in half — "…load · D download" told nobody what U does.
// The first hints stay, being what the view is for, and so does the last,
// which is usually how to leave; the ones between go from the end.
func spreadHint(title, hint string, w int) string {
	room := max(w-min(ansi.StringWidth(title), w*2/3)-1, 0)
	parts := strings.Split(hint, " · ")
	fits := func() bool { return ansi.StringWidth(strings.Join(parts, " · ")) <= room }
	for len(parts) > 2 && !fits() {
		parts = append(parts[:len(parts)-2:len(parts)-2], parts[len(parts)-1])
	}
	if !fits() {
		parts = parts[:1]
	}
	if !fits() {
		return spread(title, "", w)
	}
	return spread(title, styleMuted.Render(strings.Join(parts, " · ")), w)
}

// centered places content as a left-aligned block in the middle of a w×h area.
func centered(w, h int, content ...string) []string {
	lines := make([]string, h)
	top := max((h-len(content))/2, 0)
	widest := 0
	for _, c := range content {
		widest = max(widest, ansi.StringWidth(c))
	}
	pad := strings.Repeat(" ", max((w-widest)/2, 0))
	for i, c := range content {
		if top+i >= h {
			break
		}
		lines[top+i] = pad + c
	}
	return lines
}

// packWidth is the narrowest width that still holds every part in
// maxLines, which is what makes centring mean anything: packed to the
// whole page the list reaches both edges and the middle is wherever it
// already was. Everything in one line at 200 columns, two balanced ones
// at 120. If not even the full width holds them, that is the width —
// packParts then says how many were left out.
func packWidth(parts []string, cols, maxLines int) int {
	w := 0
	for _, p := range parts {
		w = max(w, ansi.StringWidth(p)) // no line can be narrower than one part
	}
	for ; w < cols; w++ {
		if len(packParts(parts, w, maxLines+1)) <= maxLines {
			return w
		}
	}
	return cols
}

// agentLinesMax is how many lines the machine page gives the agents it
// knows. conch knows eleven now and will know more, which on one line
// ran off the side of the page; wrapped without a limit it would push
// everything under it down the page instead. What is left over is
// counted rather than drawn.
const agentLinesMax = 2

// packParts lays parts out across at most maxLines lines of width w,
// two spaces apart, ending with "+N more" for whatever did not fit. The
// parts are styled, so widths are measured rather than counted. On the
// last line the room that marker needs is kept back before anything is
// put there, or the marker is what does not fit and the agents it
// stands for go missing with no sign of it.
func packParts(parts []string, w, maxLines int) []string {
	const sep = "  "
	more := func(n int) string { return styleMuted.Render(fmt.Sprintf("+%d more", n)) }
	var lines []string
	cur, curW := "", 0
	for i, p := range parts {
		pw := ansi.StringWidth(p)
		need := pw
		if cur != "" {
			need += len(sep)
		}
		room := w
		last := len(lines)+1 >= maxLines
		if last && i < len(parts)-1 {
			room -= len(sep) + ansi.StringWidth(more(len(parts)-i))
		}
		switch {
		case cur == "": // something has to go on the line, wide or not
			cur, curW = p, pw
		case curW+need <= room:
			cur, curW = cur+styleMuted.Render(sep)+p, curW+need
		case !last:
			lines = append(lines, cur)
			cur, curW = p, pw
		default:
			cur += styleMuted.Render(sep) + more(len(parts)-i)
			lines = append(lines, cur)
			return truncateAll(lines, w)
		}
	}
	if cur != "" {
		lines = append(lines, cur)
	}
	return truncateAll(lines, w)
}

// truncateAll is the last word on width: a part too wide for a line of
// its own has to go somewhere, and it goes cut rather than over the edge.
func truncateAll(lines []string, w int) []string {
	for i, l := range lines {
		if ansi.StringWidth(l) > w {
			lines[i] = ansi.Truncate(l, w, "…")
		}
	}
	return lines
}

// agentMarks are the marks in front of an agent's name in the tree, one per
// agent, so which agent a pane runs reads at a glance rather than from the
// name somebody gave the pane. The state glyph in front of them is left
// alone: it says whether the agent wants you, which is the thing worth
// seeing first.
//
// Two sets, because a terminal draws text and a logo is a picture. With
// `[ui] icons = "nerd"` these are Nerd Font glyphs, and each is the shape
// of that agent's own mark wherever a character comes close: Google's own
// logo for Gemini, a starburst for Claude Code (Anthropic's is one), a
// six-fold rosette for Codex (OpenAI's Blossom is three triangles woven
// into six), a cube for Cursor, an ✕ for Grok (xAI's letter, and the
// slash through its mark), pixels for Kilo Code (its wordmark is built
// from them), a
// terminal for OpenCode (terminal-native is the whole identity). Only
// Aider, Amp and Devin have no shape to copy: those three are a plain
// thing that suits the agent, and say so below rather than pretending.
// The real marks would need a terminal's image protocol, which not every
// terminal has and ssh and tmux lose.
//
// The colours are the agents' own where they have one. Four of these
// brands are black and white — Cursor, Grok, OpenCode, Devin — and four
// marks all in white would be one mark, so there the shape carries the
// agent and the colour is only chosen to be legible on a dark terminal
// and on a light one.
//
// Each is in the Private Use Area of the BMP, for the reason the file icons
// are (fileicons.go): a Nerd Fonts v2 font draws nothing in the Material
// range at U+F0000, and a glyph a font has not got is worse than none.
//
// Otherwise they are coloured dots: emoji, so two cells wide where a glyph
// is one, and the width of an emoji is the thing terminals disagree about
// most. Every line the tree draws is measured with ansi.StringWidth and cut
// to fit, so a terminal that draws one wider than it measures shortens the
// name rather than spilling. `icons = "off"` leaves them out.
var (
	agentDots = map[string]string{
		"claude":   "🟠", // terracotta, as Claude's own
		"codex":    "🟢", // OpenAI's familiar green
		"gemini":   "🔵", // Google blue
		"opencode": "🟣",
		"devin":    "🟡",
		// Copilot, Cline, Qwen and Goose: still circles, the supported
		// tier, though only Qwen's has a colour of its own to take.
		"copilot": "🔘", // chosen: GitHub is black and white, which vanishes one way or the other
		"cline":   "🔴", // chosen: Cline's robot is black and white
		"qwen":    "🧿", // the blue of Qwen's mark, as a circle Gemini has not taken
		"goose":   "🟤", // chosen: its own mark is 🪿, which is no circle and older fonts lack
		// The agents conch only runs, from a manifest: squares, since the
		// circles are the supported five and five more hues would be five
		// more things to tell apart. The shape says which tier it is.
		"aider":  "🟩",
		"amp":    "🟧",
		"cursor": "🧊", // a cube, which is Cursor's own mark
		"grok":   "🟦", // xAI's accent blue: its own black and white vanish on one background or the other
		"kilo":   "🟨", // Kilo Code's own yellow
		"pi":     "🟥", // the salmon of its mark; the blue square is Grok's
		// Six coloured squares run out at six agents, so from here a mark
		// is the agent's own shape where an emoji comes close — as Cursor's
		// cube already was — and otherwise something that is still not a
		// circle, chosen for the name.
		"kiro":        "👻", // a ghost, which is Kiro's own mark
		"crush":       "🟪", // Charple, the purple of Charm's own theme
		"droid":       "🟫", // chosen: Factory's rotor is black
		"kimi":        "🔷", // chosen: a blue diamond
		"vibe":        "🔶", // Mistral's orange, as a diamond
		"antigravity": "🛸", // chosen, for the name
		"auggie":      "🧩", // chosen: a piece added, for Augment
		"continue":    "⏩", // chosen, for the name
	}
	// agentDotOther is for an agent conch has no mark for — somebody's own
	// manifest. A blank where every other agent has a mark reads as
	// "conch does not know this is an agent", which is exactly wrong, so
	// the default says what it is: an agent, of a kind conch was not told
	// about. The glyph is a microchip rather than a robot because Nerd
	// Fonts' robot is Font Awesome 5, which a v2 font has not got, and a
	// glyph a font lacks is worse than a plain one.
	agentDotOther   = "🤖"
	agentGlyphOther = "\uf2db" // a microchip: some agent, named by its row
	// agentDotACP and agentGlyphACP are for an agent over ACP whose
	// program conch does not know (proto.ACPBaseAgent says ""): a plug,
	// for the protocol it is plugged in by. One conch knows takes the
	// mark of the agent behind it — claude-agent-acp Claude's.
	agentDotACP = "🔌"
	// acpTag follows the name of an agent over ACP in the tree.
	acpTag        = " ACP"
	agentGlyphACP = "\uf1e6" // Font Awesome's plug
	// agentColors are the agents' own where a brand publishes one, for the
	// glyph in nerd mode; a dot carries its colour in the emoji itself and
	// ignores a foreground. Where the brand is black and white, or has no
	// colour to find, the line says so: a guess written as fact is how a
	// wrong colour outlives the person who guessed it.
	agentColors = map[string]lipgloss.Color{
		"claude":   "#D97757", // Anthropic's terracotta
		"codex":    "#10A37F", // OpenAI's green
		"gemini":   "#4285F4", // Google's blue
		"opencode": "#C792EA",
		"devin":    "#E3B341",
		"copilot":  "#A371F7", // chosen: GitHub's purple, as Copilot's pages use it
		"cline":    "#E5534B", // chosen, to go with its dot
		"qwen":     "#5B7CFF", // Qwen's mark is #082DFF, which a dark terminal would swallow; lighter
		"goose":    "#C8A27A", // chosen, to go with its dot
		"aider":    "#4CAF50", // chosen, not theirs: aider publishes no brand colour
		"amp":      "#FF6B35", // chosen, not theirs
		"cursor":   "#C9D1D9", // its mark is a white cube, so near enough white
		"grok":     "#E8E8E8", // xAI is black and white; white is the half a dark terminal can draw
		"kilo":     "#FEE685", // Kilo Code's own (Salomie)
		// pi's mark is three blocks, #F09082 salmon, #4D9ABF blue and
		// #F1BE58 yellow. The blue, because the salmon sits a shade from
		// Claude Code's terracotta and most trees are full of Claude.
		"pi":          "#4D9ABF",
		"kiro":        "#9046FF", // chosen: the purple kiro.dev is drawn in, not checked against a brand guide
		"crush":       "#6B50FF", // Charple, Crush's own (charmtone)
		"droid":       "#B08968", // chosen, to go with its square: Factory is black and white
		"kimi":        "#3D8BFF", // chosen, to go with its diamond
		"vibe":        "#FA520F", // Mistral's orange, not checked against a brand guide
		"antigravity": "#34A853", // chosen: Google's green, since Gemini has the blue
		"auggie":      "#A78BFA", // chosen
		"continue":    "#9CA3AF", // chosen: Continue's mark is black and white
	}
	agentGlyphs = map[string]string{
		"claude":      "\uf069", // an asterisk, which is the shape of Anthropic's own
		"codex":       "\uf2dc", // six-fold, as OpenAI's Blossom is
		"gemini":      "\uf1a0", // Google's own, the one real logo here
		"opencode":    "\uf120", // a terminal, which is its whole identity
		"devin":       "\uf135", // a rocket: chosen, since Cognition's mark is a wordmark
		"copilot":     "\uf09b", // GitHub's own, whose Copilot it is
		"cline":       "\uf121", // code: chosen, since Font Awesome 4.7 has no robot
		"qwen":        "\uf0c2", // a cloud: chosen, for Alibaba Cloud, which makes it
		"goose":       "\uf099", // a bird, the nearest Font Awesome 4.7 has to a goose
		"aider":       "\uf0c0", // two people: chosen, for pair programming
		"amp":         "\uf0e7", // a bolt: chosen, for the name
		"cursor":      "\uf1b2", // a cube, the shape of Cursor's own mark
		"grok":        "\uf00d", // xAI's letter, and the shape of the slash through its mark
		"kilo":        "\uf009", // pixels, which Kilo Code's wordmark is drawn from
		"pi":          "π",      // its own name, and a character every font has
		"kiro":        "\uf2ac", // a ghost, Kiro's own mark
		"crush":       "\uf0d0", // a wand: chosen, for Charm
		"droid":       "\uf17b", // a droid: chosen, for the name
		"kimi":        "\uf186", // a moon: chosen, for Moonshot, which makes it
		"vibe":        "\uf001", // a note: chosen, for the name
		"antigravity": "\uf197", // a shuttle: chosen, for the name
		"auggie":      "\uf12e", // a puzzle piece, as its dot
		"continue":    "\uf04e", // forward, as its dot
	}
)

// agentMark is the mark for a pane's agent, with the space after it, and
// the colour to draw it in — the agent's own, so Claude's glyph is
// Anthropic's terracotta. It is "" for a pane that is no agent, an agent
// conch has no mark for, or icons off.
func (m Model) agentMark(p proto.PaneInfo) (string, lipgloss.Style) {
	if p.Agent == nil {
		return "", styleMuted
	}
	marks := agentDots
	switch iconMode(m.cfg.UI.Icons) {
	case iconsOff:
		return "", styleMuted
	case iconsNerd:
		marks = agentGlyphs
	}
	name := p.Agent.Name
	acp := false
	if base, isACP := m.acpBase(name); isACP {
		acp = true
		if base != "" {
			name = base // drawn as the agent behind it
		}
	}
	mark, ok := marks[name]
	switch {
	case !ok && acp:
		mark = agentDotACP
		if iconMode(m.cfg.UI.Icons) == iconsNerd {
			mark = agentGlyphACP
		}
	case !ok:
		// An agent from somebody's own manifest: a plain mark rather than
		// none, so the column stays straight and the row still says that
		// this is an agent.
		mark = agentDotOther
		if iconMode(m.cfg.UI.Icons) == iconsNerd {
			mark = agentGlyphOther
		}
	}
	style := styleMuted
	if c, ok := agentColors[name]; ok {
		style = lipgloss.NewStyle().Foreground(c)
	}
	return mark + " ", style
}

// acpBase is whether name is an agent some machine runs over ACP, and the
// agent behind it ("" for a program conch does not know). The agent lists
// say it, so an ACP agent's mark follows its manifest, whatever its name.
func (m Model) acpBase(name string) (string, bool) {
	for _, mach := range m.machines {
		for _, a := range mach.agentList {
			if a.Name == name && a.Protocol == proto.ProtocolACP {
				if a.ACP == nil {
					return "", true
				}
				return proto.ACPBaseAgent(a.ACP.Command), true
			}
		}
	}
	return "", false
}

// undoubleMark drops the agent's own mark from the start of its title,
// since conch has just drawn one of its own in front of it. Pi titles
// its window "π - conch", so the row read "π π - conch" — reported the
// moment it was first started. Only the very same character is dropped,
// never anything that merely looks like a symbol: a title that begins
// with a warning sign means something, and guessing at that is how a
// name loses a word somebody chose.
func undoubleMark(label, mark string) string {
	mark = strings.TrimSpace(mark)
	if mark == "" || !strings.HasPrefix(label, mark) {
		return label
	}
	rest := strings.TrimLeft(strings.TrimPrefix(label, mark), " \t")
	// The separator the mark was holding up: "π - conch" is "conch".
	if r, n := utf8.DecodeRuneInString(rest); n > 0 && strings.ContainsRune("-–—·|:", r) {
		rest = strings.TrimLeft(rest[n:], " \t")
	}
	if rest == "" {
		return label // the title was the mark and nothing else
	}
	return rest
}

// subagentParts draws a subagent under the agent running it: what it was
// asked to do, and what kind of agent it is. One is listed only while it
// runs, so it is always at work.
func (m Model) subagentParts(r row) (string, lipgloss.Style, string, lipgloss.Style, string) {
	glyph, style := spinner[m.spin%len(spinner)], styleWork
	if mach := m.machine(r.machine); mach != nil && mach.state != stateOnline {
		style = styleMuted // last seen; not live
	}
	p := m.pane(r.machine, r.paneID)
	if p == nil || p.Agent == nil {
		return glyph, style, r.label, styleMuted, ""
	}
	for _, a := range p.Agent.Subagents {
		if a.ID != r.label {
			continue
		}
		switch {
		case a.Description != "" && a.Type != "":
			return glyph, style, a.Description, lipgloss.NewStyle(), styleMuted.Render(a.Type)
		case a.Description != "":
			return glyph, style, a.Description, lipgloss.NewStyle(), ""
		case a.Type != "":
			return glyph, style, a.Type, lipgloss.NewStyle(), ""
		}
		break
	}
	return glyph, style, "subagent", lipgloss.NewStyle(), ""
}
