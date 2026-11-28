package tui

import (
	"fmt"
	"sort"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"github.com/Amitgb14/conch/internal/proto"
)

// The review queue answers "what needs me now?" across every machine. The
// tree maps the fleet; this orders it. Everything here is read from what
// the TUI already holds — panes, projects, branches, cost — so the view
// costs no server call and is never stale in its own right.

// Why a row is in the queue, most urgent first.
const (
	bandWaiting   = iota // an agent is blocked on an answer
	bandFailed           // the project's check failed on it
	bandDone             // an agent finished and nobody has looked
	bandUnshipped        // commits that are neither pushed nor merged
	bandDirty            // uncommitted work with no agent running
	bandLater            // something the server will do later
)

// queueItem is one thing waiting for a decision.
type queueItem struct {
	band                int
	machine, machineLbl string
	projectID, project  string
	branch              string
	paneID              string // set when an agent is involved
	agent               string
	detail              string    // why it is here, in words
	since               time.Time // when it started needing you
	cost                usage
	check               verifyState // what the project's check came to
	checkText           string
	ciFailed            bool // its pull request's checks failed
	// said is what a waiting agent is asking, in its own words, and work
	// the size of what is uncommitted on the branch: what you would open
	// the row to find out, said on it.
	said, work string
	// limited is when a finished agent's plan limit resets, when that is
	// what stopped it; scheduled is the item a bandLater row stands for.
	limited   time.Time
	scheduled string
}

// key identifies a row across rebuilds, so the selection survives one.
func (it queueItem) key() string {
	k := it.machine + "|" + it.projectID + "|" + it.branch + "|" + it.paneID
	if it.scheduled != "" {
		k += "|" + it.scheduled // only these: older dismissals keep their keys
	}
	return k
}

// state is what the row says right now. Dismissing remembers it, so the row
// comes back when it changes — another file edited, an agent finishing
// again — rather than being hidden for good.
func (it queueItem) state() string {
	return fmt.Sprintf("%d|%s|%d", it.band, it.detail, it.since.Unix())
}

// queueItems collects what needs a decision, most urgent first and, within
// a band, whatever has been waiting longest.
// queueItems is what needs a decision, dismissals taken out and in the order
// they are shown.
func (m Model) queueItems() []queueItem {
	items := m.queueItemsAll()
	if len(m.queueSeen) > 0 {
		kept := items[:0]
		for _, it := range items {
			if was, dismissed := m.queueSeen[it.key()]; !dismissed || was != it.state() {
				kept = append(kept, it)
			}
		}
		items = kept
	}
	sort.SliceStable(items, func(i, j int) bool {
		if items[i].band != items[j].band {
			return items[i].band < items[j].band
		}
		a, b := items[i].since, items[j].since
		if a.IsZero() != b.IsZero() {
			return b.IsZero() // something without a time goes last
		}
		return a.Before(b) // longest wait first
	})
	return items
}

// queueItemsAll is every row the queue knows of, dismissed ones included.
func (m Model) queueItemsAll() []queueItem {
	var items []queueItem
	seen := map[string]bool{} // machine|project|branch, so a branch lands once
	for _, mach := range m.machines {
		if mach.state != stateOnline {
			continue // its panes and branches are a stale cache
		}
		// Only what the workspace on screen shows: another's finished
		// agents are not this one's to review.
		projects, panes := m.shown(mach)
		// Agents first: they hold the branch's place in the queue.
		for _, p := range panes {
			if p.Agent == nil || !p.Agent.NeedsAttention() {
				continue
			}
			band, detail := bandDone, "finished"
			if p.Agent.State == proto.AgentBlocked {
				band, detail = bandWaiting, "waiting for an answer"
			}
			if p.Agent.Failed {
				detail = "stopped with an error"
			}
			if isReviewer(p) && band == bandDone && !p.Agent.Failed {
				detail = "review ready · R hands it to the branch's agent"
			}
			var limited time.Time
			if band == bandDone {
				if resets, hit := mach.limitHit(p.Agent.Name, time.Now()); hit {
					limited = resets
					detail = "stopped at its plan limit, which resets at " + resets.Local().Format("15:04")
					if it := mach.scheduledFor(p.ID); it != nil {
						detail += " · continues at " + it.At.Local().Format("15:04")
					} else {
						detail += " · C continues it then"
					}
				}
			}
			said := ""
			if band == bandWaiting {
				said = oneLine(p.Agent.Message)
			}
			// A helper waiting is waiting on behalf of the agent that
			// started it: say whose, or the queue is a list of strangers.
			detail += m.forWhom(mach.id, p)
			it := queueItem{
				band: band, machine: mach.id, machineLbl: m.machineLabel(mach.id),
				projectID: p.ProjectID, project: m.projectName(mach.id, p.ProjectID),
				branch: p.Branch, paneID: p.ID, agent: p.Agent.Name,
				detail: detail, since: p.Agent.Since, cost: paneUsage(p), said: said,
				work: m.branchWork(mach.id, p.ProjectID, p.Branch), limited: limited,
			}
			if it.since.IsZero() {
				it.since = p.Created
			}
			if p.Branch != "" {
				seen[mach.id+"|"+p.ProjectID+"|"+p.Branch] = true
				it.check, it.checkText = m.verifyOf(mach.id, p.ProjectID, p.Branch)
				it.band = failedFirst(it.band, it.check)
				m.noteCI(&it)
			}
			items = append(items, it)
		}
		// Then branches carrying work nobody has shipped or committed.
		for _, proj := range projects {
			worktrees := map[string]*proto.WorktreeInfo{}
			for i := range proj.Worktrees {
				if w := &proj.Worktrees[i]; w.Branch != "" {
					worktrees[w.Branch] = w
				}
			}
			for _, b := range proj.Branches {
				if b.Name == proj.Base || seen[mach.id+"|"+proj.ID+"|"+b.Name] {
					continue
				}
				// Branches the tree has stopped listing are archaeology, not
				// a to-do list: a branch nobody has touched in a fortnight
				// and isn't checked out has stopped being a decision you owe
				// today. An agent's own row is never filtered this way.
				if b.Worktree == "" && !b.Committed.IsZero() && time.Since(b.Committed) > recentBranchAge {
					continue
				}
				it := queueItem{
					machine: mach.id, machineLbl: m.machineLabel(mach.id),
					projectID: proj.ID, project: proj.Name, branch: b.Name, since: b.Committed,
					work: m.branchWork(mach.id, proj.ID, b.Name),
				}
				w := worktrees[b.Name]
				switch {
				// CI failing on a pull request is yours again, pushed or not.
				case b.PR != nil && b.PR.State == "OPEN" && b.PR.Checks == "fail":
					it.band, it.detail = bandFailed, fmt.Sprintf("CI failed on #%d", b.PR.Number)
				// A pushed branch with an open pull request is somebody
				// else's move, not yours.
				case b.PR != nil && b.PR.State == "OPEN" && b.Ahead == 0:
					continue
				case b.BaseAhead > 0 && (b.Upstream == "" || b.Ahead > 0):
					it.band, it.detail = bandUnshipped, count(b.BaseAhead, "commit")+" not pushed"
					if b.Upstream != "" {
						it.detail = count(b.Ahead, "commit") + " ahead of " + b.Upstream
					}
				case b.BaseAhead > 0:
					it.band, it.detail = bandUnshipped, count(b.BaseAhead, "commit")+" not merged into "+proj.Base
				// A branch with no worktree has nothing uncommitted: there
				// is nowhere for the changes to be.
				case w != nil && !w.Status.Clean():
					it.band, it.detail = bandDirty, count(w.Status.Files, "file")+" uncommitted"
				default:
					continue
				}
				it.check, it.checkText = m.verifyOf(mach.id, proj.ID, b.Name)
				it.band = failedFirst(it.band, it.check)
				m.noteCI(&it)
				items = append(items, it)
			}
		}
		// Last, what will happen later, so it is seen and can be taken away.
		for _, sc := range mach.schedule {
			it := queueItem{band: bandLater, machine: mach.id, machineLbl: m.machineLabel(mach.id),
				detail: scheduledDetail(sc, time.Now()), since: sc.Created, scheduled: sc.ID, paneID: sc.Pane}
			if sc.Task != nil {
				it.projectID, it.project = sc.Task.ProjectID, m.projectName(mach.id, sc.Task.ProjectID)
			} else if p := m.pane(mach.id, sc.Pane); p != nil {
				it.projectID, it.project, it.branch = p.ProjectID, m.projectName(mach.id, p.ProjectID), p.Branch
			}
			items = append(items, it)
		}
	}
	return items
}

// onlineMachines is which machines the queue could see rows on just now.
func (m Model) onlineMachines() map[string]bool {
	out := make(map[string]bool, len(m.machines))
	for _, mach := range m.machines {
		out[mach.id] = mach.state == stateOnline
	}
	return out
}

// filterKey edits the filter as it is typed: the list narrows with every
// letter, enter keeps it, esc throws it away.
func (qv *queueView) filterKey(m *Model, k tea.KeyMsg) tea.Cmd {
	switch k.String() {
	case "esc":
		qv.filter, qv.typing = "", false
	case "enter":
		qv.typing = false
	case "backspace":
		if r := []rune(qv.filter); len(r) > 0 {
			qv.filter = string(r[:len(r)-1])
		}
	default:
		if k.Type == tea.KeyRunes {
			qv.filter += string(k.Runes)
		} else if k.Type == tea.KeySpace {
			qv.filter += " "
		}
	}
	qv.selKey = "" // the rows under the cursor have changed
	return nil
}

// matches reports whether a row answers to every word of the filter, over
// everything the row shows: its project, branch, agent, machine and why it
// is here — so "onenutri failed" or "codex waiting" both work.
func (it queueItem) matches(filter string) bool {
	words := strings.Fields(strings.ToLower(filter))
	if len(words) == 0 {
		return true
	}
	hay := strings.ToLower(strings.Join([]string{
		it.project, it.branch, it.agent, it.machineLbl, it.detail, it.checkText, it.said,
	}, " "))
	for _, w := range words {
		if !strings.Contains(hay, w) {
			return false
		}
	}
	return true
}

// filtered is items narrowed by the filter, and how many that leaves out.
func filterQueue(items []queueItem, filter string) (kept []queueItem, hidden int) {
	if strings.TrimSpace(filter) == "" {
		return items, 0
	}
	for _, it := range items {
		if it.matches(filter) {
			kept = append(kept, it)
		}
	}
	return kept, len(items) - len(kept)
}

// pruneQueueSeen forgets what was dismissed for rows that no longer exist —
// a branch deleted, an agent closed — so the saved dismissals cannot grow
// for ever. It is given every row the queue knows of, dismissed or not.
func pruneQueueSeen(seen map[string]string, all []queueItem, online map[string]bool) {
	if len(seen) == 0 {
		return
	}
	live := make(map[string]bool, len(all))
	for _, it := range all {
		live[it.key()] = true
	}
	for k := range seen {
		machine, _, _ := strings.Cut(k, "|")
		// A machine that is offline has no rows to match against; what was
		// dismissed there waits for it to come back.
		if online[machine] && !live[k] {
			delete(seen, k)
		}
	}
}

// queueLine is one line of the list: a project heading, or a row under it.
// Headings and rows share an index so scrolling, clicking and the selection
// all work on the same list; the selection only ever rests on a row.
type queueLine struct {
	header string
	item   queueItem
	last   bool // the last row of its group, so groups can breathe
}

// queueLines groups the queue by project. A project appears once, and the
// projects themselves are ordered by their most urgent row, so the thing
// that needs answering first is still at the top.
func (m Model) queueLines() []queueLine { return m.queueLinesFor("") }

// queueLinesFor is the list narrowed by a filter; "" is everything.
func (m Model) queueLinesFor(filter string) []queueLine {
	items, _ := filterQueue(m.queueItems(), filter)
	if len(items) == 0 {
		return nil
	}
	spansMachines := false
	for _, it := range items {
		spansMachines = spansMachines || it.machine != items[0].machine
	}
	var order []string
	groups := map[string][]queueItem{}
	for _, it := range items {
		k := it.machine + "|" + it.projectID
		if _, ok := groups[k]; !ok {
			order = append(order, k) // items are sorted, so the first is the most urgent
		}
		groups[k] = append(groups[k], it)
	}
	var lines []queueLine
	for _, k := range order {
		in := groups[k]
		name := in[0].project
		if name == "" {
			name = "(no project)"
		}
		if spansMachines {
			name = in[0].machineLbl + " · " + name
		}
		lines = append(lines, queueLine{header: name})
		for i, it := range in {
			lines = append(lines, queueLine{item: it, last: i == len(in)-1})
		}
	}
	return lines
}

// onRow keeps the selection on a row: it starts at the top of the list,
// which is a heading, and a dismissal can leave it on one.
func (qv *queueView) onRow(list []queueLine) {
	if len(list) == 0 {
		return
	}
	qv.sel = clamp(qv.sel, 0, len(list)-1)
	if _, ok := itemAt(list, qv.sel); ok {
		return
	}
	if i := nextRow(list, qv.sel, 1); i >= 0 {
		qv.sel = i
	} else if i := nextRow(list, qv.sel, -1); i >= 0 {
		qv.sel = i
	}
}

// itemAt is the row at i, if i is a row rather than a heading.
func itemAt(lines []queueLine, i int) (queueItem, bool) {
	if i >= 0 && i < len(lines) && lines[i].header == "" {
		return lines[i].item, true
	}
	return queueItem{}, false
}

// nextRow is the next line at or after i in direction d that is a row.
func nextRow(lines []queueLine, i, d int) int {
	for ; i >= 0 && i < len(lines); i += d {
		if lines[i].header == "" {
			return i
		}
	}
	return -1
}

// branchRisk says what is heading for a merge conflict on a branch: other
// branches touching its files, and files merging it into the base would
// conflict in — "" when nothing is.
func (m Model) branchRisk(machine, projectID, branch string) string {
	proj := m.project(machine, projectID)
	if proj == nil || branch == "" {
		return ""
	}
	for _, w := range proj.Worktrees {
		if w.Branch != branch {
			continue
		}
		var parts []string
		if len(w.Conflicts) > 0 {
			parts = append(parts, "conflicts with "+proj.Base+" in "+listSome(w.Conflicts, 2))
		}
		for _, o := range w.Overlaps {
			parts = append(parts, "also changed on "+o.Branch+": "+listSome(o.Files, 2))
		}
		return strings.Join(parts, " · ")
	}
	return ""
}

// riskLine is one line of the merge-trouble block: a heading — the base
// it conflicts with, or another branch that touched the same files — or a
// file under it.
type riskLine struct {
	text string
	file bool
}

// riskLinesMax is how many lines that block may take. Enough for the files
// that would collide, not so many that the branch's own changes are pushed
// off the page: the file list keeps a floor of its own either way.
const riskLinesMax = 12

// branchRiskLines is what branchRisk says, a file to a line. One line fits
// a queue row, but on the changes page it was the answer to "which
// files?", and it named two of them and left the page to cut off the rest.
func (m Model) branchRiskLines(machine, projectID, branch string) []riskLine {
	proj := m.project(machine, projectID)
	if proj == nil || branch == "" {
		return nil
	}
	for _, w := range proj.Worktrees {
		if w.Branch != branch {
			continue
		}
		var groups []riskLine
		var files [][]string
		if len(w.Conflicts) > 0 {
			groups = append(groups, riskLine{text: "conflicts with " + proj.Base + " in " + count(len(w.Conflicts), "file")})
			files = append(files, w.Conflicts)
		}
		for _, o := range w.Overlaps {
			groups = append(groups, riskLine{text: "also changed on " + o.Branch + " · " + count(len(o.Files), "file")})
			files = append(files, o.Files)
		}
		return riskBlock(groups, files, riskLinesMax)
	}
	return nil
}

// riskBlock lays the headings out with their files under them in at most
// budget lines. Whatever has no room is counted — a branch as well as a
// file — since a block that stops silently is the one-liner again.
func riskBlock(heads []riskLine, files [][]string, budget int) []riskLine {
	var lines []riskLine
	for i, head := range heads {
		rest := len(heads) - i // this heading and the ones after it
		left := budget - len(lines)
		// A heading with no file under it says nothing its count does not,
		// so the headings that cannot have one are counted instead.
		if left < 2 || (rest > 1 && left < 3) {
			lines = append(lines, riskLine{text: fmt.Sprintf("… %d more %s", rest, plural2(rest, "branch", "branches"))})
			break
		}
		lines = append(lines, head)
		room := budget - len(lines)
		if rest > 1 {
			room-- // a line for the branches after this one
		}
		shown := files[i]
		if len(shown) > room {
			shown = shown[:room-1] // a line to count the rest
		}
		for _, f := range shown {
			lines = append(lines, riskLine{text: f, file: true})
		}
		if n := len(files[i]) - len(shown); n > 0 {
			lines = append(lines, riskLine{text: fmt.Sprintf("… %d more", n), file: true})
		}
	}
	return lines
}

// plural2 picks between two forms, for words "s" does not fit.
func plural2(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

// branchWork is the size of what is uncommitted on a branch's worktree —
// "3 files +42 −7" — or "" when nothing is, or it has no worktree.
func (m Model) branchWork(machine, projectID, branch string) string {
	proj := m.project(machine, projectID)
	if proj == nil || branch == "" {
		return ""
	}
	for _, w := range proj.Worktrees {
		if w.Branch != branch || w.Status.Clean() {
			continue
		}
		s := count(w.Status.Files, "file")
		if w.Status.Added > 0 || w.Status.Deleted > 0 {
			s += fmt.Sprintf(" +%d −%d", w.Status.Added, w.Status.Deleted)
		}
		return s
	}
	return ""
}

// oneLine is s on one line, for a row: what an agent asks can run to
// paragraphs, and the row is one line.
func oneLine(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

// noteCI marks a row whose branch's open pull request failed CI, and moves
// it up as a failed check would.
func (m Model) noteCI(it *queueItem) {
	pr := m.branchPR(it.machine, it.projectID, it.branch)
	if pr == nil || pr.State != "OPEN" || pr.Checks != "fail" {
		return
	}
	it.ciFailed = true
	if it.band > bandFailed {
		it.band = bandFailed
	}
	if !strings.Contains(it.detail, "CI failed") {
		it.detail += fmt.Sprintf(" · CI failed on #%d", pr.Number)
	}
}

// failedFirst promotes a row whose check failed, whatever put it in the
// queue: a command that comes back non-zero is the clearest call for
// attention there is. An agent waiting on an answer still outranks it.
func failedFirst(band int, check verifyState) int {
	if check == verifyFailed && band > bandFailed {
		return bandFailed
	}
	return band
}

// count is "1 commit" / "3 commits", reusing the package's plural suffix.
func count(n int, what string) string {
	return fmt.Sprintf("%d %s%s", n, what, plural(n))
}

// queueView is the list itself; like the sessions view it keeps only the
// selection, since the rows are derived on every render.
type queueView struct {
	sel, scroll int
	selKey      string // keeps the selection on the same row across rebuilds
	// filter narrows the list to rows whose project, branch, agent, machine
	// or reason contains every word typed; typing says whether it is being
	// edited, as the tree's filter does.
	filter string
	typing bool
}

const queueListTop = 3 // header, count, blank

func (qv *queueView) render(m Model, w, h int) []string {
	hint := "enter open · v check · o output · f fix · x dismiss · / filter · esc tree"
	title := styleBold.Render("Review queue")
	if qv.typing || qv.filter != "" {
		cursor := ""
		if qv.typing {
			cursor = "█"
		}
		title = styleBold.Render("Review queue") + styleMuted.Render("  / ") + qv.filter + cursor
		hint = "enter keep · esc clear the filter"
		if !qv.typing {
			hint = "enter open · / edit the filter · esc clear it"
		}
	}
	lines := []string{spreadHint(title, hint, w)}
	list := m.queueLinesFor(qv.filter)
	if len(list) == 0 {
		empty := "  Nothing is waiting for you."
		if qv.filter != "" {
			empty = "  Nothing matches " + qv.filter + "."
		}
		return append(lines, "", styleMuted.Render(fit(empty, w)))
	}
	rows, waiting := 0, 0
	for _, l := range list {
		if l.header != "" {
			continue
		}
		rows++
		if l.item.band == bandWaiting {
			waiting++
		}
	}
	summary := count(rows, "thing") + " to look at"
	if waiting > 0 {
		summary += fmt.Sprintf(" · %d waiting on you", waiting)
	}
	if _, hidden := filterQueue(m.queueItems(), qv.filter); hidden > 0 {
		summary += fmt.Sprintf(" · %d hidden by the filter", hidden)
	}
	lines = append(lines, styleMuted.Render(fit("  "+summary, w)), "")

	// Keep the selection on the row it was on, and never on a heading.
	if qv.selKey != "" {
		for i, l := range list {
			if l.header == "" && l.item.key() == qv.selKey {
				qv.sel = i
				break
			}
		}
	}
	qv.onRow(list)
	listH := max(h-queueListTop, 1)
	if qv.sel < qv.scroll {
		qv.scroll = qv.sel
	}
	if qv.sel >= qv.scroll+listH {
		qv.scroll = qv.sel - listH + 1
	}
	qv.scroll = clamp(qv.scroll, 0, max(len(list)-listH, 0))
	// Keep a group's heading on screen with the first of its rows, or the
	// rows below it belong to nothing you can see.
	if qv.scroll > 0 && qv.sel == qv.scroll && list[qv.scroll-1].header != "" {
		qv.scroll--
	}
	if it, ok := itemAt(list, qv.sel); ok {
		qv.selKey = it.key()
	}

	for i := qv.scroll; i < min(qv.scroll+listH, len(list)); i++ {
		l := list[i]
		if l.header != "" {
			lines = append(lines, styleBold.Render(fit(" "+ansi.Truncate(l.header, max(w-2, 4), "…"), w)))
			continue
		}
		it := l.item
		glyph, style := queueGlyph(it.band)
		name := it.branch
		switch {
		case name == "" && it.scheduled != "":
			name = "later"
		case name == "":
			name = "(no branch)"
		}
		right := ""
		if c := m.costChip(it.cost); c != "" {
			right = c + "  "
		}
		if !it.since.IsZero() {
			right += styleMuted.Render(ago(it.since))
		}
		detail := it.detail
		if it.agent != "" {
			detail = agentLabel(it.agent) + " " + detail
		}
		if it.said != "" {
			detail += ": " + it.said
		}
		if it.checkText != "" {
			detail += " · " + it.checkText
		}
		if it.work != "" && it.band != bandDirty {
			detail += " · " + it.work
		}
		if risk := m.branchRisk(it.machine, it.projectID, it.branch); risk != "" && it.scheduled == "" {
			detail += " · ⚠ " + risk
		}
		// The project is in the heading now, so the row is the branch and
		// what it needs; the branch keeps the larger share when space runs out.
		// A short name leaves the rest to the detail rather than to space.
		room := max(w-ansi.StringWidth(right)-8, 10)
		nameRoom := min(max(room*3/5, 10), ansi.StringWidth(name))
		name = ansi.Truncate(name, nameRoom, "…")
		detail = ansi.Truncate(detail, max(room-nameRoom, 6), "…")
		if i == qv.sel {
			// Built from its parts: slicing the drawn line cut multi-byte
			// glyphs in half, which wrapped the row and doubled the one above.
			sel := styleSel
			if m.focus != focusMain {
				sel = styleSelDim
			}
			lines = append(lines, sel.Render(fit(spread("   ▸ "+name+"  "+detail, ansi.Strip(right), w), w)))
			continue
		}
		left := fmt.Sprintf("   %s %s", style.Render(glyph), name)
		left += styleMuted.Render("  " + detail)
		lines = append(lines, spread(left, right, w))
	}
	return lines
}

func queueGlyph(band int) (string, lipgloss.Style) {
	switch band {
	case bandWaiting:
		return "!", styleWarn
	case bandFailed:
		return "✗", styleErr
	case bandDone:
		return "✓", styleOK
	case bandUnshipped:
		return "↑", styleMuted
	case bandLater:
		return "⏲", styleMuted
	default:
		return "·", styleMuted
	}
}

func (qv *queueView) key(m *Model, k tea.KeyMsg) (back bool, cmd tea.Cmd) {
	if qv.typing {
		return false, qv.filterKey(m, k)
	}
	list := m.queueLinesFor(qv.filter)
	qv.onRow(list) // keys can arrive before the first render
	move := func(d, n int) {
		for ; n > 0; n-- {
			i := nextRow(list, qv.sel+d, d)
			if i < 0 {
				return // already at the first or last row
			}
			qv.sel = i
		}
	}
	switch k.String() {
	case "esc":
		if qv.filter != "" {
			qv.filter, qv.selKey = "", ""
			return false, nil // clear the filter before leaving the queue
		}
		return true, nil
	case "q", "left", "h", "tab":
		return true, nil
	case "/":
		qv.typing = true
		return false, nil
	case "up", "k":
		move(-1, 1)
	case "down", "j":
		move(1, 1)
	case "pgup":
		move(-1, 10)
	case "pgdown":
		move(1, 10)
	case "home", "g":
		if i := nextRow(list, 0, 1); i >= 0 {
			qv.sel = i
		}
	case "end", "G":
		if i := nextRow(list, len(list)-1, -1); i >= 0 {
			qv.sel = i
		}
	case "enter", "right", "l":
		if it, ok := itemAt(list, qv.sel); ok {
			return false, qv.open(m, it)
		}
	case "o":
		// The check's own terminal, where its output is.
		if it, ok := itemAt(list, qv.sel); ok {
			if pane := m.verifyPane(it.machine, it.projectID, it.branch); pane != "" {
				return false, m.openPaneRow(it.machine, pane)
			}
			switch state, _ := m.verifyOf(it.machine, it.projectID, it.branch); state {
			case verifyNone:
				m.setFlash("nothing has checked "+queueName(it)+" yet — v runs its project's check", true)
			default:
				m.setFlash("that check's terminal has been closed — v runs it again", true)
			}
		}
	case "f":
		// The failure goes to the agent, with its output: the project's
		// check when it failed, else the pull request's CI.
		if it, ok := itemAt(list, qv.sel); ok {
			switch {
			case it.check == verifyFailed:
				return false, m.fixCheck(it.machine, it.projectID, it.branch)
			case it.ciFailed:
				return false, m.fixCI(it.machine, it.projectID, it.branch)
			}
			m.setFlash("nothing has failed on "+queueName(it)+" to send its agent", true)
		}
	case "R":
		// A reviewer's report goes to the agent that wrote the code.
		if it, ok := itemAt(list, qv.sel); ok {
			return false, m.sendReviewToWriter(it.machine, it.projectID, it.branch)
		}
	case "v":
		if it, ok := itemAt(list, qv.sel); ok {
			if m.verifyCommand(it.projectID) == "" {
				return false, m.askVerifyCommand(it.machine, it.projectID, it.branch)
			}
			if cmd := m.startVerify(it.machine, it.projectID, it.branch); cmd != nil {
				m.setFlash("checking "+queueName(it)+"…", false)
				return false, cmd
			}
			m.setFlash("nothing to check "+queueName(it)+" in: it has no worktree", true)
		}
	case "C":
		// An agent stopped by its plan limit carries on when it resets.
		if it, ok := itemAt(list, qv.sel); ok {
			if it.paneID == "" || it.limited.IsZero() {
				m.setFlash("C continues an agent that stopped at its plan limit; "+queueName(it)+" didn't", true)
				return false, nil
			}
			return false, m.continueAfterLimit(it.machine, it.paneID)
		}
	case "x":
		if it, ok := itemAt(list, qv.sel); ok && it.scheduled != "" {
			// Something scheduled is taken off the schedule, not hidden.
			return false, m.removeScheduled(it.machine, it.scheduled)
		}
		if it, ok := itemAt(list, qv.sel); ok {
			if m.queueSeen == nil {
				m.queueSeen = map[string]string{}
			}
			m.queueSeen[it.key()] = it.state()
			pruneQueueSeen(m.queueSeen, m.queueItemsAll(), m.onlineMachines())
			m.setFlash("dismissed "+queueName(it)+"; it comes back if it changes", false)
			cmd = m.saveState() // dismissals outlive the TUI now
			qv.selKey = ""      // the row is gone; keep the position, not the row
		}
	}
	if it, ok := itemAt(list, qv.sel); ok {
		qv.selKey = it.key()
	}
	return false, cmd
}

// open goes where the row's answer is: an agent waiting needs its pane, and
// anything else needs the diff.
func (qv *queueView) open(m *Model, it queueItem) tea.Cmd {
	if it.band == bandWaiting && it.paneID != "" {
		return m.openPaneRow(it.machine, it.paneID)
	}
	if it.branch != "" {
		return m.openBranch(it.machine, it.projectID, it.branch)
	}
	if it.paneID != "" {
		return m.openPaneRow(it.machine, it.paneID)
	}
	return nil
}

func (qv *queueView) mouse(m *Model, msg tea.MouseMsg, x, y int) tea.Cmd {
	list := m.queueLinesFor(qv.filter)
	qv.onRow(list)
	switch {
	case msg.Button == tea.MouseButtonWheelUp:
		if i := nextRow(list, qv.sel-1, -1); i >= 0 {
			qv.sel = i
		}
	case msg.Button == tea.MouseButtonWheelDown:
		if i := nextRow(list, qv.sel+1, 1); i >= 0 {
			qv.sel = i
		}
	case msg.Action == tea.MouseActionPress && msg.Button == tea.MouseButtonLeft:
		i := qv.scroll + y - queueListTop
		if y < queueListTop || i < 0 || i >= len(list) {
			return nil
		}
		it, ok := itemAt(list, i)
		if !ok {
			return nil // a heading is not a row to open
		}
		if i == qv.sel {
			return qv.open(m, it)
		}
		qv.sel = i
	default:
		return nil
	}
	if it, ok := itemAt(list, qv.sel); ok {
		qv.selKey = it.key()
	}
	return nil
}

// queueName is a row in a sentence: the branch, or the project when a row
// has no branch of its own.
func queueName(it queueItem) string {
	if it.branch != "" {
		return it.branch
	}
	return it.project
}

// queueRow is the synthetic row the queue is shown through; it has no place
// in the tree, so it borrows the focused split.
func queueRow() row { return row{id: "queue", kind: kindReviewQueue} }
