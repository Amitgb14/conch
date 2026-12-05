package server

import (
	"context"
	"fmt"
	"log"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Amitgb14/conch/internal/accounts"
	"github.com/Amitgb14/conch/internal/adapter"
	"github.com/Amitgb14/conch/internal/config"
	"github.com/Amitgb14/conch/internal/detect"
	"github.com/Amitgb14/conch/internal/gitx"
	"github.com/Amitgb14/conch/internal/pane"
	"github.com/Amitgb14/conch/internal/proto"
	"github.com/Amitgb14/conch/internal/remote"
	"github.com/Amitgb14/conch/internal/sessions"
	"github.com/Amitgb14/conch/internal/usage"
)

// detectInterval is how often each pane's agent status, title and branch
// are re-evaluated. Hook reports and input trigger an evaluation immediately.
const detectInterval = 500 * time.Millisecond

// entry is a pane plus the server's view of the agent inside it.
type entry struct {
	p   *pane.Pane
	dir string // working directory, symlinks resolved

	// evalMu serialises evaluate+broadcast so update events go out in order.
	evalMu sync.Mutex

	mu       sync.Mutex
	tracker  *detect.Tracker
	watchers int // subscribed clients
	// listening is the TCP ports the pane's programs listen on, as the
	// last look found them (listening.go).
	listening []int
	// liveDir is the folder the program in front was in at the last look
	// (PaneInfo.Dir), "" when it could not be told.
	liveDir string
	// jobs is what the pane's agent left running below it, as the last
	// look found them (background.go).
	jobs    []proto.BackgroundJob
	project *project // nil when the pane is outside any project
	// chat says the pane is a Chat session: its program is conch chat
	// (chat.go). Set when it starts so and when its host attaches, which
	// is how a reload learns it again.
	chat bool

	screen        []string // cached plain screen
	screenVersion uint64
	// lastActive is when the pane last printed, guarded by mu. It says
	// whether anything is happening here, which is what tells a sandbox
	// nobody is using from one an agent is working in.
	lastActive time.Time

	// sent is what the last pane.updated told clients, so a change made
	// outside this pane — a checkout moving its branch, say — is noticed
	// too. Comparing only within a call would miss it: both samples
	// already have the new value.
	sent     shown
	sentOnce bool

	transcript *usage.Transcript // the agent session's, once a hook names it
	usage      *usageSource      // for agents without such hooks; watch goroutine only
	tokens     *proto.Tokens

	monitor paneMonitor // guarded by mu; see monitor.go

	// login is the host the program in front is logged in to when it is
	// ssh, guarded by mu (sshfiles.go).
	login   remote.Login
	loginOK bool

	// turns counts the agent starting work, guarded by mu: what tells a
	// prompt's end from a state left over from before it (see prompt.go).
	turns int
	// typed is when somebody last typed into the pane, guarded by mu:
	// mail waits a moment after it (mail.go).
	typed time.Time

	// lineage is the pane that started this one, then its creator, and so
	// on; guarded by mu. Empty for a pane started from outside the panes.
	lineage []string

	// subagents are the agents the pane's agent runs in its own process
	// (subagents.go); guarded by mu.
	subagents subagents

	// permissions are what the permission rules answered here, newest
	// last, and answered when the last of them was; guarded by mu
	// (permissions.go).
	permissions []proto.PermissionRecord
	answered    time.Time

	// launched is the agent the pane was started to run, if any: it counts
	// as one before the agent's process is seen, which a queue starting
	// work against a limit must not wait for.
	launched string
	// account is the account the agent was started on, "" for its own
	// (accounts.go). Set before the pane is listed and never changed: a
	// conversation lives in its account's folder, so an agent is never
	// moved to another.
	account string
	// team is the team the pane was put in by hand (pane.team), "" for
	// none: its clients apply config.toml's rules to that.
	team string
	// movedFrom is the account its agent was first moved off, so clients
	// can offer the move back; replaces is the pane it took over from
	// (accountmove.go). Both guarded by mu.
	movedFrom string
	replaces  string
	// switchedFrom is the agent and session its conversation was switched
	// from (switch.go), guarded by mu.
	switchedFrom *proto.SwitchOrigin
	// continuing is a "continue" waiting for the agent to be ready
	// (continueWhenReady), guarded by mu: carried through a reload, whose
	// new process has none of the old one's goroutines.
	continuing bool
	// chatRace is the chat answering the same question (chat.ask).
	chatRace *proto.ChatRace
	// chatTitle is a chat's title from its first message: what a terminal
	// agent's own title is to its pane (chatsearch.go).
	chatTitle string
	// agentArgs are the flags its agent was started with, as the person
	// (or a switch back) gave them: a switch away keeps their model and
	// effort for the way back. Set at start, carried through a reload.
	agentArgs string
	// parked is the agent this pane will resume when it is woken, while
	// the placeholder holds its place (park.go); lastInput is when it
	// was last typed into or sent a message. Both guarded by mu.
	parked    *proto.ParkedAgent
	lastInput time.Time
	// created, when set, is when the pane was first made, kept through
	// parking and waking, which start a program in its place: the pane is
	// the same one, and mail tells a pane from a new one with its id by
	// when it was made. Set before the entry is listed, never changed.
	created time.Time
}

func newEntry(p *pane.Pane, dir string, t *detect.Tracker, proj *project) *entry {
	return &entry{p: p, dir: dir, tracker: t, project: proj, screenVersion: ^uint64(0)}
}

func (e *entry) info() proto.PaneInfo {
	// What a program or an agent named itself is drawn on somebody's
	// terminal by every client — the TUI, the app, a phone — so its
	// control characters go here, once: a title or a name carrying OSC 52
	// would otherwise write that person's clipboard, and a line break
	// would break the layout.
	info := e.p.Info()
	if !e.created.IsZero() {
		info.Created = e.created
	}
	info.Name = gitx.Printable(info.Name)
	info.Title = gitx.Printable(adapter.CleanTitle(e.p.Title()))
	e.mu.Lock()
	proj := e.project
	st := e.tracker.Status()
	info.Monitor, info.Alert = e.monitor.info()
	info.LastActive = e.lastActive
	info.Account = e.account
	info.Team = e.team
	info.Chat = e.chat
	info.MovedFrom, info.Replaces = e.movedFrom, e.replaces
	if e.switchedFrom != nil {
		sf := *e.switchedFrom
		info.SwitchedFrom = &sf
	}
	if e.chatRace != nil {
		cr := *e.chatRace
		info.ChatRace = &cr
	}
	if info.Title == "" && e.chatTitle != "" {
		info.Title = e.chatTitle
	}
	turns := e.turns
	subs := append([]proto.Subagent(nil), e.subagents.list...)
	for i := range subs {
		subs[i].Description = gitx.Printable(subs[i].Description)
	}
	if e.loginOK && info.State == proto.PaneRunning {
		info.SSH = gitx.Printable(e.login.Host)
	}
	if len(e.lineage) > 0 {
		info.CreatedBy = e.lineage[0]
	}
	if info.State == proto.PaneRunning {
		info.Listening = slices.Clone(e.listening)
		info.Dir = gitx.Printable(e.liveDir)
	}
	var jobs []proto.BackgroundJob
	if st.State != detect.StateWorking {
		for _, j := range e.jobs {
			j.Ports = slices.Clone(j.Ports)
			jobs = append(jobs, j)
		}
	}
	e.mu.Unlock()
	if proj != nil {
		info.ProjectID = proj.id
		if wt, ok := proj.worktreeFor(e.dir); ok {
			info.Branch = wt.Branch
		}
	}
	if info.State == proto.PaneRunning && st.Agent != "" {
		e.mu.Lock()
		tokens := e.tokens
		e.mu.Unlock()
		info.Agent = &proto.AgentStatus{
			Name: st.Agent, State: st.State, Source: st.Source, Reason: gitx.Printable(st.Reason),
			Message: gitx.Printable(st.Message), SessionID: st.SessionID, Since: st.Since, Tokens: tokens, Failed: st.Failed,
			Turn: turns, Subagents: subs, Background: len(jobs), Jobs: jobs,
		}
	}
	// A parked pane is its agent's still, idle or done as it was parked,
	// under the title it gave itself: older clients show it so, and
	// nothing that addresses the agent by its pane stops finding it.
	if pk := e.parkedOf(); pk != nil {
		rec := *pk
		info.Parked = &rec
		if info.State == proto.PaneRunning {
			state := proto.AgentIdle
			if pk.State == proto.AgentDone {
				state = proto.AgentDone
			}
			info.Agent = &proto.AgentStatus{Name: pk.Agent, State: state, Source: "parked", Reason: "parked",
				SessionID: pk.Session, Since: pk.Since}
			if pk.Title != "" {
				info.Title = gitx.Printable(pk.Title)
			}
		}
	}
	return info
}

func (e *entry) explain() detect.Explanation {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.tracker.Explain()
}

// watch evaluates the pane periodically until it exits.
func (s *Server) watch(e *entry) {
	t := time.NewTicker(detectInterval)
	defer t.Stop()
	s.observe(e)
	lastUsage := time.Now()
	for {
		select {
		case <-t.C:
			if !s.alive(e) {
				return
			}
			s.observe(e)
			if time.Since(lastUsage) >= usagePollEvery {
				lastUsage = time.Now()
				s.pollUsage(e)
			}
		case <-e.p.Done():
			if s.alive(e) {
				info := e.info()
				select {
				case <-s.quit: // stopping the server: keep the run to offer resuming
				default:
					if run, ok := s.runs.forget(info.ID); ok {
						s.agentEnded(e, info, run)
					}
				}
				log.Printf("pane %s exited with code %d", info.ID, info.ExitCode)
				s.launchFailed(e, info)
				// A check's output is read before the end is announced: a
				// client that sees it may close the terminal at once.
				s.autopilotExited(info)
				s.broadcast(proto.EventPaneExited, info)
			}
			return
		case <-s.quit:
			return
		}
	}
}

// observe samples the pane and broadcasts pane.updated when what clients
// show for it changed.
func (s *Server) observe(e *entry) {
	e.evalMu.Lock()
	defer e.evalMu.Unlock()
	s.evaluate(e, func(t *detect.Tracker) {})
}

// shown is the part of PaneInfo that pane.updated exists to report.
type shown struct {
	agent, state, message, session string
	title, name, branch            string
	tokens                         proto.Tokens
	failed                         bool
	monitor                        proto.PaneMonitor
	alert                          string
	subagents                      string
	ssh                            string
	// The size goes out so a client drawing the pane at a size of its
	// own (the Mac app's letterbox) hears that another changed it.
	cols, rows int
	listening  string
	jobs       string
	dir        string
}

func shownOf(info proto.PaneInfo) shown {
	sh := shown{title: info.Title, name: info.Name, branch: info.Branch, alert: info.Alert, ssh: info.SSH,
		cols: info.Cols, rows: info.Rows, listening: fmt.Sprint(info.Listening), dir: info.Dir}
	if info.Monitor != nil {
		sh.monitor = *info.Monitor
	}
	if a := info.Agent; a != nil {
		sh.agent, sh.state, sh.message, sh.session, sh.failed = a.Name, a.State, a.Message, a.SessionID, a.Failed
		if a.Tokens != nil {
			sh.tokens = *a.Tokens
		}
		sa := subagents{list: a.Subagents}
		sh.subagents = sa.key()
		sh.jobs = jobsKey(a.Jobs)
	}
	return sh
}

// evaluate applies fn to the tracker, re-observes the pane and broadcasts
// pane.updated if anything shown changed. The caller holds e.evalMu.
func (s *Server) evaluate(e *entry, fn func(*detect.Tracker)) {
	e.mu.Lock()
	before, had := e.sent, e.sentOnce
	e.mu.Unlock()
	if !had {
		before = shownOf(e.info())
	}
	proc, perr := e.p.Foreground()
	output := false
	if v := e.p.Version(); v != e.screenVersion {
		// The first look, when the pane starts or a reload adopts it, is
		// not output: there is nothing earlier to compare with.
		output = e.screenVersion != ^uint64(0)
		e.screen, e.screenVersion = e.p.PlainLines(), v
	}
	dir := liveDir(e.p, proc, perr)
	e.mu.Lock()
	if perr == nil { // a look that failed says nothing about what is in front
		e.login, e.loginOK = remote.ParseLogin(proc.Args)
	}
	e.liveDir = dir
	prevState := e.tracker.Status().State
	fn(e.tracker)
	at := time.Now()
	if output || e.lastActive.IsZero() {
		e.lastActive = at // what makes a machine busy, monitored or not
	}
	e.monitor.step(at, output, e.watchers > 0)
	e.tracker.Observe(detect.Observation{
		Now:        at,
		Process:    proc,
		ProcessErr: perr,
		Screen:     e.screen,
		Title:      e.p.Title(),
		Watched:    e.watchers > 0,
		Program:    s.heldBack(e, programReport(e.p), at),
	})
	// Going back to work after a question was answered is the same turn.
	st := e.tracker.Status()
	if st.State == proto.AgentWorking && prevState != proto.AgentWorking && prevState != proto.AgentBlocked {
		e.turns++
	}
	e.mu.Unlock()
	if prevState == proto.AgentWorking && st.Agent != "" && st.State != proto.AgentWorking {
		s.jobsAtTurnEnd(e, st.Agent)
	}

	info := e.info()
	if s.alive(e) {
		s.runs.note(info, e.dir, info.Created)
	}
	now := shownOf(info)
	e.mu.Lock()
	e.sent, e.sentOnce = now, true
	e.mu.Unlock()
	if now == before || !s.alive(e) {
		return
	}
	if a := info.Agent; a != nil && a.State != prevState {
		log.Printf("pane %s agent %s: %s -> %s (%s)", info.ID, a.Name, prevState, a.State, a.Reason)
		if finishedTurn(prevState, a.State) {
			s.autopilotFinished(info)
		}
		s.notifyAgent(info, prevState)
		s.hookAgent(info, prevState)
		s.mail.wake() // a turn that ended may free an agent for its mail
	}
	s.broadcast(proto.EventPaneUpdated, info)
}

// processDir is detect.ProcessDir, replaced in tests to stand for a build
// that cannot ask.
var processDir = detect.ProcessDir

// liveDir is the folder the program in front of p is in: asked of the
// system, which needs nothing of the shell's configuration, else what the
// program last reported (OSC 7) — a macOS build without cgo cannot ask.
// The program in front, not the shell under it, so an agent started after
// a cd shows the folder it runs in.
func liveDir(p *pane.Pane, proc detect.Process, perr error) string {
	if perr == nil {
		if d, err := processDir(proc.PID); err == nil {
			return d
		}
	}
	return p.ReportedDir()
}

// finishedTurn says whether a change of an agent's state is a turn it
// finished: any change into done. Not only from working — a program that
// reports its own state is done when it says so, which can be straight
// from waiting on the person or from idle, between two looks — and the
// TUI, which runs no check against a server that does, took any change
// into done for a finish. Not from no state at all: a pane adopted after
// a reload comes back done without having finished anything.
func finishedTurn(prev, now string) bool {
	return now == proto.AgentDone && prev != proto.AgentDone && prev != ""
}

// refreshEvents are agent events after which the project's git state has
// likely changed.
var refreshEvents = map[string]bool{"PostToolUse": true, "PostToolUseFailure": true, "Stop": true}

func (s *Server) report(e *entry, rp proto.AgentReportParams) {
	if rp.Event == "StatusLine" {
		s.statusLine(e, rp)
		// Antigravity CLI has no hooks to name its conversation; its
		// title command does, and that is the only place it is said.
		if rp.Agent == "antigravity" && rp.SessionID != "" {
			e.evalMu.Lock()
			s.evaluate(e, func(t *detect.Tracker) {
				t.Hook(detect.HookEvent{Agent: rp.Agent, Event: rp.Event, SessionID: rp.SessionID}, time.Now())
			})
			e.evalMu.Unlock()
		}
		return
	}
	e.evalMu.Lock()
	defer e.evalMu.Unlock()
	s.updateUsage(e, rp.TranscriptPath)
	found := s.subagentTasks(e, rp)
	s.evaluate(e, func(t *detect.Tracker) {
		now := time.Now()
		t.Hook(detect.HookEvent{
			Agent: rp.Agent, Event: rp.Event, NotificationType: rp.NotificationType,
			Message: rp.Message, SessionID: rp.SessionID,
		}, now)
		e.subagents.step(rp, now)
		e.subagents.describe(found)
	})
	if refreshEvents[rp.Event] && e.project != nil {
		s.projects.request(e.project)
	}
	if rp.Event == "PostToolUse" && rp.Tool == "Artifact" && rp.Agent == "claude" && rp.SessionID != "" {
		id, session := e.p.ID(), rp.SessionID
		goSafe("artifact published", func() { _ = s.artifactPublished(id, session) })
	}
}

// updateUsage re-reads the session transcript's new lines. The caller holds
// e.evalMu.
func (s *Server) updateUsage(e *entry, path string) {
	if path == "" {
		return
	}
	if e.transcript == nil || e.transcript.Path() != path {
		e.transcript = usage.NewTranscript(path) // a new session (e.g. /clear)
	}
	tok, err := e.transcript.Update()
	if err != nil && tok.Output == 0 {
		return
	}
	pt := proto.Tokens(tok)
	e.mu.Lock()
	if e.tokens != nil && e.tokens.ContextSize > 0 {
		pt.ContextSize = e.tokens.ContextSize // from the status line
	}
	e.tokens = &pt
	e.mu.Unlock()
}

// personTyped notes that somebody typed into the pane, which keeps mail
// out of it for a while: it would land in the middle of their line.
func (s *Server) personTyped(e *entry) {
	e.mu.Lock()
	e.typed = time.Now()
	e.mu.Unlock()
}

func (s *Server) userInput(e *entry) {
	e.evalMu.Lock()
	defer e.evalMu.Unlock()
	e.mu.Lock()
	e.lastInput = time.Now()
	e.mu.Unlock()
	s.evaluate(e, func(t *detect.Tracker) { t.UserInput() })
}

// reshown tells clients what they are shown of the pane changed outside
// a look at its program: its size after a resize, the ports it listens
// on. Its callers only call it on a change, so it is said every time
// rather than compared with what was last sent: a pane's first look can
// run between the change and this, record the change as sent, and leave
// clients that had the pane from pane.created never told.
func (s *Server) reshown(e *entry) {
	e.evalMu.Lock()
	defer e.evalMu.Unlock()
	info := e.info()
	e.mu.Lock()
	e.sent, e.sentOnce = shownOf(info), true
	e.mu.Unlock()
	if s.alive(e) {
		s.broadcast(proto.EventPaneUpdated, info)
	}
}

func (s *Server) markSeen(e *entry) {
	e.evalMu.Lock()
	defer e.evalMu.Unlock()
	s.evaluate(e, func(t *detect.Tracker) {
		t.MarkSeen(time.Now())
		e.monitor.alert = ""
	})
}

func (s *Server) rename(e *entry, name string) {
	e.evalMu.Lock()
	defer e.evalMu.Unlock()
	name = gitx.Printable(name) // see info
	s.evaluate(e, func(*detect.Tracker) { e.p.Rename(name) })
}

func (s *Server) setWatchers(e *entry, delta int) {
	e.evalMu.Lock()
	defer e.evalMu.Unlock()
	e.mu.Lock()
	e.watchers += delta
	watched := e.watchers > 0
	e.mu.Unlock()
	if watched {
		s.evaluate(e, func(t *detect.Tracker) {
			t.MarkSeen(time.Now())
			e.monitor.alert = "" // looked at now
		})
	}
}

// projectHasPanes reports whether running panes work in the project.
func (s *Server) projectHasPanes(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, e := range s.panes {
		if e.project != nil && e.project.id == id {
			return true
		}
	}
	return false
}

// panesIn reports whether any pane works inside dir; a finished reviewer
// does not count, since it is closed with the worktree (reviewers.go).
func (s *Server) panesIn(dir string) bool {
	s.mu.Lock()
	var in []*entry
	for _, e := range s.panes {
		if within(e.dir, dir) {
			in = append(in, e)
		}
	}
	s.mu.Unlock()
	for _, e := range in {
		if !idleReviewer(e) {
			return true
		}
	}
	return false
}

// stillRunning refuses to remove dir while panes run in it, naming them
// and how to close them: "panes are still running" alone left somebody to
// work out that the agent they had finished with was one of them.
func (s *Server) stillRunning(dir string) *proto.Error {
	s.mu.Lock()
	var all []*entry
	for _, e := range s.panes {
		if within(e.dir, dir) {
			all = append(all, e)
		}
	}
	s.mu.Unlock()
	var in []*entry
	for _, e := range all {
		if !idleReviewer(e) { // closed with the worktree instead
			in = append(in, e)
		}
	}
	if len(in) == 0 {
		return nil
	}
	var names, ids []string
	for _, e := range in {
		info := e.p.Info()
		ids = append(ids, info.ID)
		if info.Name != "" && info.Name != info.ID {
			names = append(names, info.ID+" ("+info.Name+")")
		} else {
			names = append(names, info.ID)
		}
	}
	slices.Sort(ids)
	slices.Sort(names)
	verb, them := "is", "it"
	if len(in) > 1 {
		verb, them = "are", "them"
	}
	return proto.Errorf(proto.ErrBadRequest, "%s %s still running in %s; close %s first: x on its row, or conch close %s",
		strings.Join(names, ", "), verb, dir, them, strings.Join(ids, " "))
}

// agentsSeen is the last agent.status answer: which agents this machine
// has. Finding out runs a login shell and each agent's --version, which is
// too slow to do for every task, so a task that names no agent uses what a
// client last asked — the TUI does when it connects, and again whenever
// its agent menu or Check conch is opened.
type agentsSeen struct {
	mu        sync.Mutex
	at        time.Time
	installed map[string]bool // what a look found
	// failed are agents whose pane ended at once with "command not
	// found" since the last look. A hint, not a look: it steers a task
	// that names no agent, and never refuses one that names it — a test,
	// or anything else starting the same agent twice, would otherwise be
	// refused by a race with the first one's exit.
	failed map[string]bool
}

// agentsSeenFor is how long an answer is trusted for choosing a default:
// an agent installed since is found the next time anyone asks.
const agentsSeenFor = time.Hour

func (a *agentsSeen) note(agents []proto.AgentAvailability) {
	installed := make(map[string]bool, len(agents))
	for _, av := range agents {
		installed[av.Name] = av.Installed
	}
	a.mu.Lock()
	a.at, a.installed, a.failed = time.Now(), installed, nil
	a.mu.Unlock()
}

// missing reports whether name was last found not installed, recently
// enough to go by.
func (a *agentsSeen) missing(name string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	installed, known := a.installed[name]
	return known && !installed && time.Since(a.at) <= agentsSeenFor
}

// noteOne records what one look at one agent found, keeping the rest.
func (a *agentsSeen) noteOne(name string, installed bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.installed == nil {
		a.installed = map[string]bool{}
	}
	a.installed[name] = installed
	delete(a.failed, name)
	a.at = time.Now()
}

// noteFailed records an agent whose launch failed (launchFailed).
func (a *agentsSeen) noteFailed(name string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.failed == nil {
		a.failed = map[string]bool{}
	}
	a.failed[name] = true
}

// notInstalled refuses to start an agent this machine does not have,
// saying how to get it — where starting it anyway made a pane that died
// at once with "command not found", which said nothing to anybody who
// had asked for a task from a shell. It goes by the last look, and when
// that says missing it looks again, at that agent alone: an agent
// installed from a shell a minute ago must not be refused for the rest
// of the hour.
func (s *Server) notInstalled(ad adapter.Adapter) *proto.Error {
	if !s.agentsSeen.missing(ad.Name()) {
		return nil
	}
	if ad.Detect(context.Background(), config.DefaultShell()).Installed {
		s.agentsSeen.noteOne(ad.Name(), true)
		return nil
	}
	s.agentsSeen.noteOne(ad.Name(), false)
	label := ad.Label()
	if label == "" {
		label = ad.Name()
	}
	how := "conch agent install " + ad.Name() + ", or c in conch"
	if strings.TrimSpace(ad.InstallScript()) == "" {
		how = "install it yourself and conch will find it on your PATH"
	}
	return proto.Errorf(proto.ErrBadRequest, "%s is not installed here: %s", label, how)
}

// launchFailed notes an agent whose pane ended at once with the shell's
// "command not found" (127): most likely not installed, so the next task
// naming no agent looks for the others (defaultAgent), and that look is
// what then refuses this one by name.
func (s *Server) launchFailed(e *entry, info proto.PaneInfo) {
	if e.launched == "" || info.ExitCode != 127 || time.Since(info.Created) > launchFailWithin {
		return
	}
	s.agentsSeen.noteFailed(e.launched)
}

// launchFailWithin is how soon an exit counts as the launch failing: an
// agent that ran for a while and then ended is not a missing one.
const launchFailWithin = 30 * time.Second

// findAgents looks for every agent conch knows on this machine — a login
// shell and a --version each, side by side — and keeps the answer.
func (s *Server) findAgents() []proto.AgentAvailability {
	ads := s.registry() // one list throughout: an agent added meanwhile is the next look's
	avs := make([]adapter.Availability, len(ads))
	lists := make([]bool, len(ads)) // an ACP agent that lists its sessions
	var wg sync.WaitGroup
	for i, ad := range ads {
		wg.Add(1)
		goSafe("agent check", func() { // each check starts a login shell; run them together
			defer wg.Done()
			avs[i] = ad.Detect(context.Background(), config.DefaultShell())
			// An ACP agent is asked what it can do, which is the only
			// way to know whether its sessions can be listed.
			if aa, ok := adapter.AsACP(ad); ok && avs[i].Installed {
				if init, ok := s.acpCapabilitiesWithin(aa, acpGrace()); ok {
					lists[i] = init.CanList()
				}
			}
		})
	}
	wg.Wait()
	var out []proto.AgentAvailability
	var opens map[string]string
	if cfg, err := config.Load(); err == nil {
		opens = cfg.Agents.OpensAs
	}
	for i, ad := range ads {
		av := proto.AgentAvailability{Name: ad.Name(), Label: ad.Label(),
			Installed: avs[i].Installed, Path: avs[i].Path, Version: avs[i].Version, Tier: ad.Tier(),
			NoInstaller: strings.TrimSpace(ad.InstallScript()) == "", Sessions: sessions.Reads(ad.Name()), SwitchTo: switchTo(ad)}
		if aa, ok := adapter.AsACP(ad); ok {
			av.Protocol, av.Sessions = proto.ProtocolACP, lists[i]
			av.ACP, av.Removable = acpSpecOf(aa.Spec()), aa.Own()
		}
		// Whether it can open as a Chat session, and whether it does here
		// (#428). A client too old to read these opens a terminal, as
		// before.
		av.Chat, av.NoChat = adapter.ChatBackend(ad)
		av.OpensAs = "terminal"
		if av.Chat != "" && opens[av.Name] == "chat" {
			av.OpensAs = "chat"
		}
		if av.Installed && av.Name == "antigravity" {
			av.Auth = antigravityAuth(runtime.GOOS, adapter.AntigravityKeyEnv(s.configDir))
		}
		out = append(out, av)
	}
	s.agentsSeen.note(out)
	return out
}

// defaultAgent is the agent a task names none for: the first conch knows
// (Claude Code), unless this machine was last seen without it and with
// another — one conch supports before one somebody described in a
// manifest. A task from a shell, the MCP tools or one agent for another
// gets the answer the TUI's c and t give, rather than Claude Code started
// where only Codex is installed. Knowing nothing, it is Claude Code, as
// it always was.
func (s *Server) defaultAgent() string {
	first := s.registry()[0].Name()
	for looked := false; ; looked = true {
		s.agentsSeen.mu.Lock()
		installed, at, failed := s.agentsSeen.installed, s.agentsSeen.at, s.agentsSeen.failed[first]
		s.agentsSeen.mu.Unlock()
		fresh := installed != nil && time.Since(at) <= agentsSeenFor
		switch {
		case failed && !looked:
			// It just failed to start: look before choosing again.
			s.findAgents()
			continue
		case !fresh || installed[first]:
			return first
		}
		for _, supported := range []bool{true, false} {
			for _, ad := range s.registry()[1:] {
				if installed[ad.Name()] && (ad.Tier() != proto.TierRunsHere) == supported {
					return ad.Name()
				}
			}
		}
		// Claude Code is known missing and no other is known installed.
		// When that is all anybody learnt — from a launch that failed, with
		// nobody having looked for the rest — looking once is worth it: the
		// answer is otherwise a refusal while another agent may be right
		// there. A full look that found none is the answer already.
		if looked || len(installed) >= len(s.registry()) {
			return first // none at all: the refusal says how to install it
		}
		s.findAgents()
	}
}

func (s *Server) projectRegistered(p *project) bool {
	_, perr := s.projects.get(p.id)
	return perr == nil
}

// programReport is what the pane's program last said about itself through
// the Program Status Protocol, for the tracker to prefer over its screen
// rules. Nothing to say leaves it nil.
func programReport(p *pane.Pane) *detect.ProgramReport {
	rec, ok := p.ProgramStatus()
	if !ok {
		return nil
	}
	return &detect.ProgramReport{State: rec.State, Kind: rec.Kind, App: rec.App, Msg: rec.Msg, At: rec.At}
}

// antigravityAuth says how Antigravity CLI is signed in. A variable, so
// the tests never ask this machine's Keychain.
var antigravityAuth = accounts.AntigravityAuth
