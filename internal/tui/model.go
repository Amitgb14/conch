// Package tui is conch's Bubble Tea client: a tree of machines, projects,
// branches and agents beside the selected pane, branch changes or project.
package tui

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/Amitgb14/conch/internal/client"
	"github.com/Amitgb14/conch/internal/cloud"
	"github.com/Amitgb14/conch/internal/config"
	"github.com/Amitgb14/conch/internal/doctor"
	"github.com/Amitgb14/conch/internal/keymap"
	"github.com/Amitgb14/conch/internal/proto"
	"github.com/Amitgb14/conch/internal/remote"
)

type focusArea int

const (
	focusSidebar focusArea = iota
	focusMain
)

const (
	defaultSidebarWidth = 36
	minSidebarWidth     = 24
	maxSidebarWidth     = 70
	doubleClickWindow   = 400 * time.Millisecond
	spinInterval        = 120 * time.Millisecond
)

// Model is the root Bubble Tea model.
type Model struct {
	// library is the MCP servers and skills conch keeps for the agents on
	// this computer, as last read, and libraryErr why it could not be.
	library    *proto.AgentLibraryResult
	libraryErr string
	// skill is what each machine last said about conch's own skill for its
	// agents, keyed by machine: read when its page is opened, since it asks
	// that machine's server.
	skill map[string]*skillPlan
	// accounts is each machine's agent accounts, for Settings (accounts.go).
	accounts map[string]*accountsState
	// prompts are messages sent to an agent from the tree and not yet
	// answered, keyed by machine and pane: what watchPrompt reports on.
	prompts map[string]*promptWatch
	cfg     config.Config
	// binds is what a key after the prefix does, the defaults with
	// [keys.bind] laid over them, and bindWarn is what was wrong with that
	// table — said once when the TUI starts, since a key that silently
	// does nothing is the hardest kind of configuration to debug.
	binds    keymap.Map
	bindWarn []string

	width, height int

	machines []*machine // local first

	// Sidebar tree.
	rows      []row
	cursor    string // selected row id
	scroll    int    // first visible row
	expanded  map[string]bool
	showAll   map[string]bool
	filter    string
	filtering bool // typing into the filter

	focus       focusArea
	zoom        bool
	prefixArmed bool
	repeatUntil time.Time // resize keys repeat without the prefix until then
	// Split numbers (ctrl+b q) show until numbersUntil; numbersGen matches
	// the timer that hides them.
	numbersUntil time.Time
	numbersGen   int
	sidebarW     int
	dragging     bool
	lastClickID  string
	lastClickAt  time.Time
	lastClickN   int // clicks in a row on the same spot: 2 a word, 3 a line

	// The pane shown in the main area.
	viewMachine string
	viewing     string
	frame       *proto.Frame

	changes *changesView // the focused leaf's, when it shows a branch
	// changesCache keeps the branches whose changes were read, newest last
	// in changesSeen, so going back to one shows at once.
	changesCache map[string]*changesView
	// ciWhy is why each project is thought to use each CI service
	// (integration.detect), by machine|project then service, for the
	// branch view's card; a project asked about has an entry (cicard.go).
	ciWhy map[string]map[string]string
	// previews is each shown branch's deploy previews, by
	// machine|project|branch (previews.go).
	previews map[string]previewsEntry
	// idleChecked is when the idle watch last looked at the sandboxes, and
	// boxesAsked when the providers were last asked what they have.
	idleChecked time.Time
	boxesAsked  time.Time
	usageAsked  time.Time
	// sandboxRan is what each sandbox was running when it stopped, to
	// offer back when it starts again (sandboxran.go).
	sandboxRan map[string][]ranPane
	// folders are the groups of your own in the tree, by section key
	// (folders.go). Empty for anybody who never made one.
	folders     map[string][]savedFolder
	changesSeen []string
	overlay     overlay // menu or dialog on top, if any

	// Tabs and splits in the main area.
	tabs      []*tab
	activeTab int
	seenTab   *tab // the active tab when the view last synced
	lastTab   *tab // the tab active before it (ctrl+b l)
	// preview shows the tree selection when its group has no tab to show
	// (see scope.go); previewing means it is on screen instead of a tab.
	preview    *tab
	previewing bool
	keepTab    bool            // the next syncView keeps the tab just chosen
	pickedFor  string          // the cursor row the tab was last picked for
	scopeTab   map[string]*tab // the tab last used per group
	// spaces are the workspaces picked beside conch at the sidebar's top
	// (spaces.go): nil until a second is made. activeSpace is the one on
	// screen, whose tabs are m.tabs.
	spaces      []*space
	activeSpace int
	leafSeq     int
	frames      map[string]*proto.Frame // latest frame per visible pane (paneKey)
	subscribed  map[string]bool
	barDrag     *splitBar // a split boundary being dragged
	tabDrag     bool      // a tab is being dragged along the bar
	leafDrag    int       // a split being dragged by its title, to swap
	leafDrop    int       // the split under the pointer while it is dragged
	tabDrop     int       // the tab under it instead, to move the split there (-1: none)
	treeSig     string    // the layout the tree was last grouped by, when grouped by tab
	rowDrag     string    // a tree row being carried to a tab's section (its id)
	rowDrop     string    // the tab section under it, while it is held
	swapMark    [2]int    // the two splits that just swapped, marked briefly
	swapUntil   time.Time
	hoverRow    string // the tree row under the pointer, with [ui] hover
	hoverTab    int    // the tab under it, as an index into m.tabs; -1 none
	// hoverLink is the link in a pane under the pointer, drawn as the
	// clickable thing it is (linkclick.go).
	hoverLink hoverLink
	// merged is the branches merged from here, with how many commits each
	// had then that the base lacked (harvest.go, receiveHarvest).
	merged map[string]int
	// linkClick is an alt or ctrl press on a link, which opens it only if
	// it turns out to be a click: not a drag, not a double click.
	linkClick *linkClick
	linkQuiet time.Time // until when presses belong to a double click
	linkSeq   int
	// pointer is the shape the terminal was last asked for, so it is
	// asked only when it changes (pointer.go).
	pointer string
	// hostStatusOn is whether to tell the terminal conch is running on
	// what its agents are doing, and hostSaid the last thing said, so it
	// is said only when it changes (hoststatus.go).
	hostStatusOn bool
	// appWindow is set in the window `conch app` opened (appwindow.go):
	// conch then titles it, and titleSaid is the title it last wrote.
	appWindow bool
	titleSaid string
	// headerRows is the rows conch's own window gives its header (0 or
	// appHeaderRows), taken off height so nothing else has to know.
	headerRows  int
	hostSaid    string
	scrollDrag  int // a leaf whose scrollbar is being dragged
	scrollTop   int // the track's first screen row, and its height
	scrollH     int
	pendingShow string // row to put on screen once the tree has it
	// launchDir is where conch was started, until the first list of local
	// projects places the tree by it (launch.go); noProjectOffer is the
	// repositories you said not to offer as projects again.
	launchDir      string
	noProjectOffer []string
	// guide is the getting-started steps done (guide.go); guideSawLocal
	// whether this TUI has had the local machine's panes yet, since an
	// agent in the first list is one that outlived the TUI before it.
	guide         map[string]bool
	guideSawLocal bool

	offset     int           // lines the viewed pane is scrolled back
	asked      *scrollAsk    // the scroll last asked of the server, until a frame shows it
	lastWheel  time.Time     // when the wheel last scrolled a pane (wheelStep)
	scrollMode bool          // keys move a cursor over the pane's history
	curX, curY int           // that cursor, in view cells
	sel        *selection    // text selected in the viewed pane, or in a leaf's page
	search     scrollSearch  // searching in scroll mode (scrollsearch.go)
	click      *pendingClick // a press held back from a mouse-using program or a page
	selEdge    int           // lines a held drag past the pane's edge scrolls per tick
	selTicking bool          // a selScrollMsg is scheduled

	changesPolling bool         // a changesPollMsg is scheduled
	statePath      string       // where fold state is saved; "" disables saving
	uiSync         *uiSync      // what it and ui.json last agreed on, so another TUI's changes are merged (uisync.go)
	cfgWatch       *configWatch // config.toml as last seen, so a change made elsewhere is taken in (configwatch.go)

	branchSigs map[string]sigSeen // when each branch last changed (see verify.go)
	warning    string             // shown once when the TUI starts (see Warn)

	doctor        func() []doctor.Check // conch doctor's checks, handed in by Doctor (health.go)
	health        []doctor.Check        // what they last found
	healthRunning bool

	flash      string
	flashIsErr bool
	flashUntil time.Time
	flashTimer bool // a flashExpiredMsg is on its way
	// working is a job that takes minutes and has nothing else on screen
	// to show it — making a sandbox and installing conch in it — with the
	// step it is on. Unlike a flash it stays until the job is done, since a
	// message that fades after four seconds leaves you wondering whether
	// anything is happening at all.
	working string

	spin    int
	ticking bool

	brain *brainState // summaries and command bar history

	snoozeUntil time.Time              // alerts are silenced until then
	limitSeen   map[string]int         // plan limit alerts raised, per window (limitalerts.go)
	savedSSH    []string               // ssh hosts the user chose to keep in the tree (ssh.go)
	sshInfo     map[string]sshHostInfo // saved hosts' names and options (sshhosts.go)
	// catalogStamp is machines.json's modification time and size when last
	// read, to notice machines added or removed with conch machine.
	catalogStamp string
	// cloudState is what Conch Cloud last said of each of the account's
	// machines, by machine id (cloud.go); nil while not signed in.
	cloudState map[string]cloud.Machine
	// catalog is machines.json as last read, disabled machines and all:
	// what the commands look a machine name up in (paneRef).
	catalog []remote.Machine

	upd     *updateState // newer builds and the update in progress
	restart bool         // quit to exec the new build

	sessions     map[string]*sessionsData  // saved agent sessions per project (sessionsKey)
	sessionsView *sessionsView             // the focused leaf's, when it lists sessions
	queueView    *queueView                // the focused leaf's, when it is the review queue
	filesView    *filesView                // the focused leaf's, when it is a file explorer
	queueSeen    map[string]string         // review queue rows dismissed, by what they said when dismissed
	verifyRuns   map[string]verifyRun      // a branch's last run of its project's check, by machine|project|branch
	verifyFixes  map[string]int            // failed checks sent back on their own since the last pass, by the same key
	autoMerges   map[string]*autoMergeWait // green pull requests waiting to merge (auto_merge), by the same key
	// viewSigs is the layout last published to each machine, so what is
	// on screen is sent when it changes and not once a redraw
	// (view_share.go).
	viewSigs    map[string]string
	reviewSigs  map[string]string // what each branch looked like when its reviewer was last started (reviewer.go)
	actionPanes map[string]string // a custom action's terminal, kept when it exits: machine|pane -> action name
	// pendingMoves is moves waiting, by machine, for the sandbox made for
	// them to connect (move.go).
	pendingMoves map[string]*worktreeMove
	// What the file explorer was last told to show, kept across restarts
	// (files.go, state.go). Dotfiles are shown unless somebody pressed
	// `.`, which is why this one is written the negative way round.
	filesHideDot     bool
	filesShowIgnored bool
	prevView         viewRef         // where the focused split was before the last jump, for ctrl+b b
	configWeb        *configWebState // the settings page in the browser, once opened (configweb.go)
	// bannerGone is the switch banners put away with ×, by bannerKey.
	bannerGone map[string]bool
	// menuFrom is the menu whose item is running, while it runs: the
	// menu is already off the screen by then, and a submenu goes back
	// to it with esc.
	menuFrom *menu
}

type (
	flashMsg string
	errMsg   struct{ err error }
	tickMsg  struct{}
	// createdMsg reports a new pane on a machine, to be selected.
	createdMsg struct {
		machine string
		info    proto.PaneInfo
		note    string // shown in the status bar, e.g. local files copied
	}
)

// New builds the TUI around a connected local client. Saved remote
// machines connect in the background once the program starts.
func New(local *client.Client, cfg config.Config) Model {
	reloadUserThemes()
	applyTheme(cfg.UI.Theme, cfg.UI.Accent)
	path := uiStatePath()
	st := loadUIState(path)
	m := Model{
		cfg:        cfg,
		expanded:   st.Expanded,
		showAll:    st.ShowAll,
		sidebarW:   defaultSidebarWidth,
		statePath:  path,
		frames:     map[string]*proto.Frame{},
		subscribed: map[string]bool{},
		brain:      newBrainState(),
		sessions:   map[string]*sessionsData{},
		upd:        newUpdateState(),
		limitSeen:  st.LimitAlerts,
		queueSeen:  st.QueueDismissed,
		savedSSH:   cleanSavedSSH(st.SavedSSH),
		sandboxRan: st.SandboxRan,
		folders:    st.Folders,

		noProjectOffer: st.NoProjectOffer,
		guide:          st.Guide,

		filesHideDot:     st.FilesHideDot,
		filesShowIgnored: st.FilesShowIgnored,

		hostStatusOn: hostStatusWorks(),
		appWindow:    inAppWindow(),
	}
	m.binds, m.bindWarn = resolveBinds(cfg)
	// A key that silently does nothing is the hardest configuration to
	// debug, so what was wrong with [keys.bind] is on screen at once —
	// and in conch doctor, which does not fade.
	m.warning = strings.Join(m.bindWarn, " · ")
	m.sshInfo = cleanSSHInfo(m.savedSSH, st.SSHHosts)
	m.folders = migrateSSHGroups(m.folders, st.SSHGroups, m.savedSSH, m.sshInfo)
	m.restoreTabs(st.Tabs, st.ActiveTab)
	m.restoreSpaces(st.FirstSpace, st.Spaces, st.ActiveSpace)
	// After the workspaces, which are shared too: a base without them
	// would bring back one another TUI closed in the meantime.
	m.uiSync = newUISync(path, m.sharedNow())
	if path != "" {
		m.cfgWatch = newConfigWatch() // a TUI that saves its state watches its settings too
	}
	if st.SidebarWidth > 0 {
		m.sidebarW = st.SidebarWidth
	}
	lm := newMachine(localMachine, localMachine, "")
	lm.attach(local)
	if missing := local.OlderBuild(); len(missing) > 0 {
		lm.warning = "server is from an older build · click the version to reload it"
	}
	m.machines = append(m.machines, lm)
	m.catalogStamp = catalogStamp()
	saved, _ := remote.Machines()
	m.catalog = saved
	for _, sm := range saved {
		if sm.Enabled {
			m.machines = append(m.machines, machineFrom(sm))
		}
	}
	return m
}

// Init starts every machine's connection work.
// Warn puts a message on screen as soon as the TUI starts — settings that
// could not be read, say. It is shown like any other error, and fades.
func (m Model) Warn(text string) Model {
	switch {
	case text == "":
	case m.warning == "": // the keys may have left a warning of their own
		m.warning = text
	default:
		m.warning = text + " · " + m.warning
	}
	return m
}

func (m Model) Init() tea.Cmd {
	var cmds []tea.Cmd
	for _, mach := range m.machines {
		if mach.c != nil {
			cmds = append(cmds, mach.listen()...)
		} else {
			cmds = append(cmds, mach.connect(false))
		}
	}
	cmds = append(cmds, catalogTick(), cloudTick(), m.askCloud())
	if m.uiSync != nil && m.statePath != "" {
		cmds = append(cmds, uiSyncTick(m.statePath, m.uiSync))
	}
	if m.cfgWatch != nil && m.statePath != "" { // tests clear statePath: no watching there
		cmds = append(cmds, configWatchTick(m.cfgWatch))
	}
	if m.warning != "" {
		cmds = append(cmds, func() tea.Msg { return errMsg{errString(m.warning)} })
	}
	if cmd := m.healthAfter(healthDelay); cmd != nil {
		cmds = append(cmds, cmd)
	}
	if m.upd != nil {
		cmds = append(cmds, updateTick())
		if m.cfg.Update.CheckReleases {
			cmds = append(cmds, func() tea.Msg { return updateTickMsg{} })
		}
	}
	return tea.Batch(cmds...)
}

// callOn runs a request on a machine in the background; done builds the
// message sent on success, errors become errMsg.
func (m Model) callOn(mid, method string, params, out any, done func() tea.Msg) tea.Cmd {
	mach := m.machine(mid)
	if mach == nil || mach.c == nil {
		return func() tea.Msg { return errMsg{errString(m.offlineText(mid))} }
	}
	c := mach.c
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if err := c.Call(ctx, method, params, out); err != nil {
			return errMsg{err}
		}
		if done == nil {
			return nil
		}
		return done()
	}
}

func (m Model) offlineText(mid string) string {
	if mach := m.machine(mid); mach != nil {
		return mach.label + " is " + mach.state.String()
	}
	return "unknown machine " + mid
}

// Update handles messages.
func (m Model) update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		m.headerRows = 0
		if m.appWindow && m.height >= appHeaderMinHeight {
			// conch's own window gives its top rows to the header — the
			// band and a row of space under it — and everything else lays
			// out in the rest (appwindow.go).
			m.headerRows = appHeaderRows
			m.height -= appHeaderRows
		}
		m.sidebarW = clamp(m.sidebarW, minSidebarWidth, min(maxSidebarWidth, max(m.width/2, minSidebarWidth)))
		return m, m.rebuild()

	case machineEventMsg:
		mach := m.machine(msg.machine)
		if mach == nil || msg.gen != mach.gen {
			return m, nil // from a connection that has since been replaced
		}
		cmds := make([]tea.Cmd, 0, len(msg.msgs)+2)
		for _, ev := range msg.msgs {
			cmds = append(cmds, m.handleEvent(mach, ev))
		}
		return m, tea.Batch(append(cmds, mach.waitEvent(), m.startTicking())...)

	case machineClosedMsg:
		m.rememberRunning(msg.machine)
		mach := m.machine(msg.machine)
		if mach == nil || msg.gen != mach.gen {
			return m, nil
		}
		mach.lost(msg.err)
		for key := range m.subscribed {
			if strings.HasPrefix(key, mach.id+"|") {
				delete(m.subscribed, key) // the server forgot them with the connection
				delete(m.frames, key)
			}
		}
		if m.viewMachine == mach.id {
			// Focus stays on the pane: keys typed now are held for it, not
			// taken as tree commands.
			m.viewing, m.frame = "", nil
			m.scrollMode, m.sel = false, nil
		}
		id, gen := mach.id, mach.gen
		retry := tea.Tick(retryLost, func(time.Time) tea.Msg { return machineRetryMsg{machine: id, gen: gen} })
		return m, tea.Batch(m.rebuild(), retry)

	case searchResultMsg:
		m.showSearchResult(msg)
		return m, nil

	case reloadedMsg:
		if mach := m.machine(msg.machine); mach != nil {
			mach.close()
			mach.warning = ""
			m.setFlash("server on "+mach.label+" reloaded · panes kept", false)
			return m, tea.Batch(mach.connect(false), m.rebuild())
		}
		return m, nil

	case machineRetryMsg:
		if mach := m.machine(msg.machine); mach != nil && msg.gen == mach.gen && mach.c == nil {
			return m, mach.connect(false)
		}
		return m, nil

	case machineConnectedMsg:
		mach := m.machine(msg.machine)
		if mach == nil || msg.gen != mach.gen {
			if msg.c != nil {
				msg.c.Close()
			}
			return m, nil
		}
		cmd := mach.connected(msg) // attaches first, so the auto update sees the server
		if mach.fresh {
			mach.fresh = false
			m.forgetPanesOf(mach) // its panes are gone, whatever their IDs now say
		}
		cmd = tea.Batch(cmd, m.autoUpdateMachine(msg.machine), m.pushAutopilot(msg.machine))
		for key, d := range m.sessions {
			if strings.HasPrefix(key, mach.id+"|") {
				d.at = time.Time{} // a new server may have found interrupted runs
			}
		}
		return m, tea.Batch(cmd, m.rebuild())

	case callerMsg:
		if mach := m.machine(msg.machine); mach != nil && msg.gen == mach.gen {
			mach.ownPane = msg.pane
			// Whatever is already on screen: if this pane is in it, take
			// it out before it resizes us to nothing.
			if cmd := m.dropOwnPane(msg.machine, msg.pane); cmd != nil {
				return m, cmd
			}
		}
		return m, nil

	case panesMsg:
		var settled tea.Cmd
		if mach := m.machine(msg.machine); mach != nil && msg.gen == mach.gen {
			// A rename missed as an event is caught here, before the old
			// names are gone — on this connection only: the panes held
			// from one before may be another server's, ids handed out again.
			renamed := false
			for _, p := range msg.panes {
				if i := mach.paneIndex(p.ID); i >= 0 && mach.settled == msg.gen && m.followRename(mach.id, mach.panes[i], p) {
					renamed = true
				}
			}
			if renamed {
				settled = m.saveState()
			}
			mach.setPanes(msg.panes)
			for _, p := range msg.panes {
				m.adoptCheck(mach.id, p)
			}
			// The one moment a folder may look for its panes by name: the
			// ids it wrote down are from whatever server was there before
			// this connection (folders.go).
			if mach.settled != msg.gen {
				mach.settled = msg.gen
				if m.settleFolders(mach.id, msg.panes) {
					settled = m.saveState()
				}
			}
			m.forgetGonePanes(mach)
			m.flushHeld(mach)
			first := mach.id == localMachine && !m.guideSawLocal
			if mach.id == localMachine {
				m.guideSawLocal = true
			}
			settled = tea.Batch(settled, m.guideAgents(mach, first))
			if cmd := m.offerRestore(mach.id); cmd != nil {
				return m, tea.Batch(cmd, settled, m.rebuild())
			}
		}
		return m, tea.Batch(settled, m.rebuild(), m.startTicking())

	case issuesMsg:
		return m, m.receiveIssues(msg)

	case projectIntegrationsMsg:
		return m, m.receiveProjectIntegrations(msg)

	case reviewsMsg:
		m.receiveReviews(msg)
		return m, nil

	case scheduleMsg:
		if mach := m.machine(msg.machine); mach != nil && msg.gen == mach.gen {
			mach.schedule = msg.list.Items
		}
		return m, nil

	case limitsMsg:
		if mach := m.machine(msg.machine); mach != nil && msg.gen == mach.gen {
			var cmds []tea.Cmd
			for _, l := range msg.limits {
				mach.setLimits(l)
				cmds = append(cmds, m.alertLimits(mach, l))
			}
			return m, tea.Batch(cmds...)
		}
		return m, nil

	case healthStartMsg:
		return m, m.checkHealth()

	case linkOpenMsg:
		return m, m.openClickedLink(msg)

	case healthMsg:
		m.gotHealth(msg)
		return m, nil

	case agentStatusMsg:
		if mach := m.machine(msg.machine); mach != nil && msg.gen == mach.gen {
			mach.available = map[string]proto.AgentAvailability{}
			mach.agentList = msg.agents
			for _, a := range msg.agents {
				mach.available[a.Name] = a
			}
			// A menu of this machine's agents on screen is now out of
			// date: it says what is installed, which is what changed.
			if mu, ok := m.overlay.(*menu); ok && mu.agentsOf == mach.id {
				fresh := newAgentMenu(m, mach)
				fresh.x, fresh.y, fresh.back = mu.x, mu.y, mu.back
				fresh.sel = min(mu.sel, max(len(fresh.items)-1, 0))
				m.overlay = fresh
			}
			if mu, ok := m.overlay.(*menu); ok && mu.switchOf != "" && strings.HasPrefix(mu.switchOf, mach.id+"|") {
				_, pane, _ := strings.Cut(mu.switchOf, "|")
				if fresh := newSwitchMenu(m, mach.id, pane, mu.x-4, mu.y-1, mu.back); fresh != nil {
					fresh.sel = min(mu.sel, max(len(fresh.items)-1, 0))
					m.overlay = fresh
				}
			}
		}
		return m, nil

	case projectsMsg:
		if mach := m.machine(msg.machine); mach != nil && msg.gen == mach.gen {
			mach.projects = msg.projects
			if msg.machine == localMachine {
				m.placeLaunch(msg.projects)
			}
			if cmd := m.resumeMove(msg.machine); cmd != nil {
				return m, tea.Batch(cmd, m.rebuild())
			}
		}
		return m, m.rebuild()

	case spaceProjectMsg:
		return m, m.receiveSpaceProject(msg)

	case launchProjectMsg:
		return m, m.receiveLaunchProject(msg.info)

	case actionStartedMsg:
		return m, m.receiveActionStarted(msg)

	case endedMsg:
		if mach := m.machine(msg.machine); mach != nil && msg.gen == mach.gen {
			mach.ended = msg.ended
			return m, m.rebuild()
		}
		return m, nil

	case endedResumedMsg:
		// The server's gone event may have put it there already.
		m.replacePane(msg.machine, msg.pane, msg.info.ID)
		return m.Update(createdMsg{machine: msg.machine, info: msg.info})

	case createdMsg:
		msg.info = printablePane(msg.info)
		if mach := m.machine(msg.machine); mach != nil && mach.paneIndex(msg.info.ID) < 0 {
			mach.panes = append(mach.panes, msg.info)
		}
		m.joinSpace(msg.machine, msg.info.ProjectID, msg.info.ID)
		m.revealPane(msg.machine, msg.info)
		m.arrived()
		m.focus = focusMain
		if msg.note != "" {
			m.setFlash(msg.note, false)
		}
		return m, tea.Batch(m.rebuild(), m.saveState())

	case compareMsg:
		if v, ok := m.overlay.(*compareView); ok {
			v.receive(msg)
		}
		return m, nil

	case testStartedMsg:
		return m, m.receiveTestStarted(msg)

	case verifyStartedMsg:
		m.receiveVerifyStarted(msg)
		return m, nil

	case attemptsDoneMsg:
		return m, m.receiveAttempts(msg)

	case askInstallMsg:
		mach := m.machine(msg.machine)
		if mach == nil {
			return m, nil
		}
		mid, agent := msg.machine, msg.agent
		label := agentLabel(agent)
		if a, ok := mach.available[agent]; ok {
			if a.Label != "" {
				label = a.Label
			}
			// Nothing to offer: a manifest that named no install script.
			if a.NoInstaller {
				m.setFlash(fmt.Sprintf("%s isn't installed on %s, and conch has no installer for it — install it yourself and conch will find it", label, mach.label), true)
				return m, nil
			}
		}
		m.overlay = newConfirm(fmt.Sprintf("%s isn't installed on %s. Install it now with the official installer? It runs in a pane you can watch; afterwards start it with c and log in.",
			label, mach.label), func(m *Model) tea.Cmd { return m.installAgent(mid, agent) })
		return m, nil

	case installStartedMsg:
		mach := m.machine(msg.machine)
		if mach == nil {
			return m, nil
		}
		mach.installers[msg.info.ID] = msg.agent
		msg.info = printablePane(msg.info)
		if mach.paneIndex(msg.info.ID) < 0 {
			mach.panes = append(mach.panes, msg.info)
		}
		m.joinSpace(msg.machine, msg.info.ProjectID, msg.info.ID)
		m.revealPane(msg.machine, msg.info)
		var done tea.Cmd
		if p := mach.pane(msg.info.ID); p != nil && p.State == proto.PaneExited {
			done = m.installerDone(mach, *p) // it finished before we heard it started
		}
		return m, tea.Batch(m.rebuild(), done)

	case sandboxDoneMsg:
		return m, m.sandboxDone(msg)

	case userSyncMsg:
		return m, m.receiveUserSync(msg)

	case promptSentMsg:
		return m, m.receivePromptSent(msg)
	case skillMsg:
		return m, m.receiveSkill(msg)
	case accountsMsg:
		return m, m.receiveAccounts(msg)
	case libraryMsg:
		return m, m.receiveLibrary(msg)
	case acpCheckMsg:
		return m, m.receiveACPCheck(msg)
	case acpAddedMsg:
		return m, m.receiveACPAdded(msg)

	case libraryApplyMsg:
		return m, m.receiveLibraryApply(msg)

	case stepMsg:
		// A long job said what it is doing; keep listening for the next.
		m.setWorking(msg.step)
		return m, tea.Batch(nextStep(msg.ch), m.startTicking())

	case machineAddedMsg:
		m.setWorking("")
		mach := machineFrom(msg.m)
		into := m.spaceFor(msg.space)
		had := false
		for i, existing := range m.machines {
			if existing.id == mach.id {
				had = into > 0 && m.hasMachine(0, existing)
				existing.close()
				m.machines = append(m.machines[:i], m.machines[i+1:]...)
				break
			}
		}
		m.machines = append(m.machines, mach)
		m.joinMachineTo(into, mach.id, had)
		m.expanded[machineID(mach.id)] = true
		m.cursor = machineID(mach.id)
		m.setFlash("added "+mach.label, false)
		if msg.note != "" {
			m.setFlash("added "+mach.label+" · "+msg.note, strings.HasPrefix(msg.note, "key login not set up"))
		}
		if msg.move != nil {
			m.awaitMove(mach, msg.move)
		}
		return m, tea.Batch(mach.connect(false), m.rebuild(), m.saveState())

	case previewDoneMsg:
		return m, m.receivePreview(msg)

	case snapshotDoneMsg:
		return m, m.receiveSnapshot(msg)

	case sandboxListMsg:
		return m, m.receiveSandboxList(msg)

	case restoreDoneMsg:
		return m, m.receiveRestore(msg)

	case sandboxUsageMsg:
		return m, m.receiveUsage(msg)

	case usageShownMsg:
		return m, m.receiveUsageShown(msg)

	case pushRejectedMsg:
		return m, m.receivePushRejected(msg)

	case rebaseConflictMsg:
		return m, m.receiveRebaseConflict(msg)

	case changesMsg, diffMsg:
		var cmds []tea.Cmd
		for _, t := range m.openTabs() {
			for _, l := range t.root.leaves() {
				cv := l.changes
				if cv == nil {
					continue
				}
				cmds = append(cmds, m.detectCI(cv), m.askPreviews(cv))
				if !cv.receive(msg) {
					continue
				}
				// The branch changed under a visible view: refresh the tree's
				// counts too, and an open diff.
				if c := m.clientOf(cv.machine); c != nil {
					c.Notify(proto.MethodProjectRefresh, proto.ProjectRef{ID: cv.projectID})
				}
				cmds = append(cmds, cv.liveDiff(&m))
			}
		}
		return m, tea.Batch(cmds...)

	case ciDetectMsg:
		m.receiveCIDetect(msg)
		return m, nil

	case previewsMsg:
		m.receivePreviews(msg)
		return m, nil

	case changesPollMsg:
		m.changesPolling = false
		var cmds []tea.Cmd
		for _, l := range m.tab().root.leaves() {
			if l.changes == nil {
				continue
			}
			if l.changes.data != nil {
				cmds = append(cmds, l.changes.poll(&m))
			}
			// An open diff re-reads itself too: a line rewritten in place
			// leaves the file list identical, so nothing else would notice.
			cmds = append(cmds, l.changes.liveDiff(&m))
		}
		return m, tea.Batch(append(cmds, m.pollChanges())...)

	case errMsg:
		m.setWorking("")
		m.showError(msg.err)
		if m.dropAwaiting() { // a tab or split opened for a pane that never came
			return m, tea.Batch(m.focusLeaf(m.tab().focus), m.saveState())
		}
		return m, nil

	case summaryMsg:
		m.receiveSummary(msg)
		return m, nil

	case sessionsMsg:
		return m, m.receiveSessions(msg)

	case filesListMsg, filesReadMsg:
		return m, m.filesReceive(msg)

	case transcriptMsg:
		if v, ok := m.overlay.(*transcriptView); ok {
			v.receive(msg)
		}
		return m, nil

	case sessionsRetryMsg:
		return m, m.loadSessions(msg.machine, msg.project, true)

	case catalogTickMsg:
		return m, tea.Batch(catalogTick(), m.syncCatalog())

	case cloudTickMsg:
		return m, tea.Batch(cloudTick(), m.askCloud())

	case cloudMachinesMsg:
		return m, m.cloudMachines(msg)

	case cloudOpDoneMsg:
		return m, m.cloudOpDone(msg)

	case numbersDoneMsg:
		if msg.gen == m.numbersGen {
			m.numbersUntil = time.Time{}
		}
		return m, nil

	case dropStepMsg:
		return m, m.dropStep(msg)

	case copyStepMsg:
		return m, m.copyStep(msg)

	case moveDescribedMsg:
		return m, m.receiveMoveDescribed(msg)

	case moveClonedMsg:
		return m, m.receiveMoveCloned(msg)

	case projectDescribedMsg:
		return m, m.receiveProjectDescribed(msg)

	case projectMainDoneMsg:
		return m, m.receiveProjectMainDone(msg)

	case moveSandboxFailedMsg:
		m.receiveMoveSandboxFailed(msg)
		return m, nil

	case moveStepMsg:
		return m, m.receiveMoveStep(msg)

	case moveDoneMsg:
		return m, m.receiveMoveDone(msg)

	case broadcastDoneMsg:
		m.receiveBroadcast(msg)
		return m, nil

	case sessionSearchTickMsg:
		return m, m.searchSessions(msg)

	case sessionSearchMsg:
		m.receiveSessionSearch(msg)
		return m, nil

	case sessionsStaleMsg:
		mid, pid, _ := strings.Cut(msg.key, "|")
		return m, m.loadSessions(mid, pid, true)

	case flashMsg:
		m.setFlash(string(msg), false)
		return m, nil

	case switchPreviewMsg:
		return m, m.openSwitchCard(msg)

	case switchMadeMsg:
		return m, m.switchMade(msg)

	case switchTickMsg:
		if c, ok := m.overlay.(*switchCard); ok {
			return m, c.tick(&m, msg.gen)
		}
		return m, nil

	case limitPreviewMsg:
		m.limitPreviewed(msg)
		return m, nil

	case limitTickMsg:
		if c, ok := m.overlay.(*limitCard); ok {
			return m, c.tick(msg.gen)
		}
		return m, nil

	case harvestDoneMsg:
		return m, m.receiveHarvest(msg)

	case autoMergeDoneMsg:
		return m, m.autoMergeDone(msg)

	case gitPanelMsg:
		return m, m.receiveGitPanel(msg)

	case gitPromptMsg:
		m.receiveGitPrompt(msg)
		return m, nil

	case discardPlanMsg:
		m.confirmDiscard(msg)
		return m, nil

	case cleanupListMsg:
		m.receiveCleanupList(msg)
		return m, nil

	case cleanupDoneMsg:
		m.receiveCleanup(msg)
		return m, nil

	case uiPollMsg:
		return m, tea.Batch(m.takeUIPoll(msg), uiSyncTick(m.statePath, m.uiSync))

	case configPollMsg:
		return m, tea.Batch(m.takeConfigPoll(msg), configWatchTick(m.cfgWatch))

	case configWebStarted:
		return m, m.takeConfigWeb(msg)

	case configSavedMsg:
		return m, m.takeSavedConfig(msg.cfg)

	case uiMergedMsg:
		return m, m.takeUIMerged(msg)

	case monitorSampleMsg, monitorTickMsg:
		return m, m.receiveMonitor(msg)

	case tickMsg:
		m.ticking = false
		m.spin++
		now := time.Now()
		var idle tea.Cmd
		if now.Sub(m.idleChecked) >= idleCheckEvery {
			m.idleChecked = now
			idle = m.watchIdleSandboxes(now)
		}
		return m, tea.Batch(m.startTicking(), idle, m.pollSandboxes(now))

	case tea.MouseMsg:
		if m.headerRows > 0 {
			// Everything below the header knows the screen as starting
			// under it.
			if msg.Y == 0 {
				return m, m.headerMouse(msg)
			}
			if msg.Y < m.headerRows {
				// The space under the band is nothing to click, but a
				// press there still closes an open menu, as anywhere.
				if msg.Action == tea.MouseActionPress {
					m.overlay = nil
				}
				return m, nil
			}
			msg.Y -= m.headerRows
		}
		return m.handleMouse(msg)

	case selScrollMsg:
		return m, m.selAutoScroll()

	case tea.KeyMsg:
		return m.handleKey(msg)
	}

	if m.overlay != nil {
		_, cmd := m.overlay.update(&m, msg)
		return m, cmd
	}
	return m, nil
}

func (m *Model) handleEvent(mach *machine, msg proto.Message) tea.Cmd {
	switch msg.Event {
	case proto.EventPaneFrame:
		var f proto.Frame
		if !decodeInto(msg, &f) || !m.subscribed[paneKey(mach.id, f.ID)] {
			return nil
		}
		m.frames[paneKey(mach.id, f.ID)] = &f
		if mach.id == m.viewMachine && f.ID == m.viewing {
			inStep := f.Offset == m.offset // not one still catching up with a scroll
			m.frame = &f
			m.settleOffset(&f)
			if inStep {
				m.rememberSel()
			}
		}
		return nil

	case proto.EventPaneCreated:
		var info proto.PaneInfo
		if decodeInto(msg, &info) && mach.paneIndex(info.ID) < 0 {
			info = printablePane(info)
			mach.panes = append(mach.panes, info)
			m.adoptCheck(mach.id, info)
			return m.rebuild()
		}

	case proto.EventPaneUpdated, proto.EventPaneExited:
		var info proto.PaneInfo
		if !decodeInto(msg, &info) {
			return nil
		}
		i := mach.paneIndex(info.ID)
		if i < 0 {
			return nil
		}
		info = printablePane(info)
		old := mach.panes[i]
		mach.panes[i] = info
		var renamed tea.Cmd
		if mach.settled == mach.gen && m.followRename(mach.id, old, info) {
			renamed = m.saveState()
		}
		if old.SSH != info.SSH || (old.State != info.State && old.SSH != "") {
			renamed = tea.Batch(renamed, m.sshLoginChanged(mach.id, info))
		}
		if info.Agent != nil {
			mach.agents[info.ID] = true
			if info.ProjectID != "" {
				renamed = tea.Batch(renamed, m.guideNote(guideTask))
			}
		}
		if info.State != proto.PaneRunning && m.isViewing(mach.id, info.ID) && m.focus == focusMain {
			m.focus = focusSidebar
		}
		// A finished agent gets its branch checked, when the project has a
		// command for it.
		var checked tea.Cmd
		if wasDone, isDone := agentDone(old), agentDone(info); isDone && !wasDone {
			checked = m.verifyOnDone(mach.id, info)
		}
		var installed tea.Cmd
		if msg.Event == proto.EventPaneExited {
			wasCheck := m.verifyExited(mach.id, info)
			if wasCheck {
				checked = tea.Batch(checked, m.autoFix(mach.id, info), m.reviewAfterCheck(mach.id, info))
			}
			wasAction := m.actionExited(mach.id, info)
			installed = m.installerDone(mach, info)
			// A check's terminal is its report, and a check that failed
			// keeps one: its output is what you go and read, which is
			// what the flash has just said. A check that passed has
			// nothing to read — the verdict is kept and said, and the
			// row carries it — so it closes like any other pane, or
			// every branch ever checked leaves a dead terminal behind
			// for as long as conch is up. An action's terminal is kept
			// whatever it came to, unless its action said not to.
			keptCheck := wasCheck && info.ExitCode != 0
			// An agent that ended without being closed is kept on its
			// last screen, for resuming where it is (ended.go): the
			// server said so just before it said the pane exited.
			keptEnded := m.endedFor(mach.id, info.ID) != nil
			if installed == nil && !launchFailed(info) && !keptCheck && !wasAction && !keptEnded {
				// Exited on its own (a shell's exit, an agent's /exit or
				// ctrl+c): close it, as tmux does. Only a pane that failed
				// right away stays, so its error can be read.
				c, id := mach.c, info.ID
				installed = func() tea.Msg {
					if c != nil {
						_ = callCtx(c, proto.MethodPaneClose, proto.PaneRef{ID: id}, nil)
					}
					return nil
				}
			}
		}
		// An agent finishing, or a check passing, may be all a green pull
		// request waited for.
		var merged tea.Cmd
		if agentState(old) != agentState(info) || msg.Event == proto.EventPaneExited {
			merged = m.autoMergeRetry(mach.id)
		}
		return tea.Batch(m.rebuild(), renamed, m.notifyAttention(mach, old, info), m.notifyMonitor(mach, old, info), installed, checked,
			m.observeAgent(mach, old, info), m.watchPrompt(mach, info, msg.Event == proto.EventPaneExited), merged)

	case proto.EventPaneEnded, proto.EventPaneEndedGone:
		return m.endedEvent(mach, msg)

	case proto.EventPaneClosed:
		var ref proto.PaneRef
		if decodeInto(msg, &ref) {
			if i := mach.paneIndex(ref.ID); i >= 0 {
				mach.panes = append(mach.panes[:i], mach.panes[i+1:]...)
				delete(mach.sizes, ref.ID)
				delete(mach.agents, ref.ID)
				delete(m.subscribed, paneKey(mach.id, ref.ID))
				delete(m.frames, paneKey(mach.id, ref.ID))
				delete(m.actionPanes, paneKey(mach.id, ref.ID))
				if m.isViewing(mach.id, ref.ID) && m.focus == focusMain {
					m.focus = focusSidebar
				}
				m.verifyClosed(mach.id, ref.ID)
				m.dropPane(mach.id, ref.ID)
				return tea.Batch(m.rebuild(), m.saveState())
			}
		}

	case proto.EventAutopilotNote:
		var n proto.AutopilotNote
		if !decodeInto(msg, &n) {
			return nil
		}
		return m.autopilotNote(mach.id, n)

	case proto.EventViewShow:
		var p proto.ViewShowParams
		if !decodeInto(msg, &p) {
			return nil
		}
		return m.showPanes(mach.id, p)

	case proto.EventProjectUpdated:
		var info proto.ProjectInfo
		if !decodeInto(msg, &info) {
			return nil
		}
		found := false
		var was proto.ProjectInfo
		for i := range mach.projects {
			if mach.projects[i].ID == info.ID {
				was, mach.projects[i], found = mach.projects[i], info, true
			}
		}
		if !found {
			mach.projects = append(mach.projects, info)
		}
		cmds := []tea.Cmd{m.rebuild(), m.recheckSettled(time.Now()), m.filesProjectUpdated(mach.id, info.ID)}
		// A pull request whose checks have just turned red can go back to
		// its agent by itself (verifyfix.go). Only for a project conch
		// already had: one arriving for the first time brings whatever
		// state it is in, which conch did not watch happen.
		if found {
			cmds = append(cmds, m.autoFixCI(mach.id, was, info), m.autoMergeCI(mach.id, was, info))
		}
		for _, l := range m.tab().root.leaves() {
			cv := l.changes
			if cv == nil || cv.machine != mach.id || cv.projectID != info.ID {
				continue
			}
			if cv.data == nil {
				cmds = append(cmds, cv.reload(m))
				continue
			}
			// Something is already on screen, and the worktree watcher may
			// have asked for this same read: poll, which skips one in flight.
			cmds = append(cmds, cv.poll(m))
		}
		return tea.Batch(cmds...)

	case proto.EventWorktreeChanged:
		var wc proto.WorktreeChanged
		if !decodeInto(msg, &wc) {
			return nil
		}
		var cmds []tea.Cmd
		for _, l := range m.tab().root.leaves() {
			cv := l.changes
			if cv == nil || cv.machine != mach.id || cv.projectID != wc.ProjectID {
				continue
			}
			if cv.data == nil || cv.data.Worktree != wc.Worktree {
				continue // another branch's worktree, or nothing read yet
			}
			cv.touch(wc.Paths) // the list says which files these are
			cmds = append(cmds, cv.poll(m))
			// The open file is re-read only when it is one of the ones that
			// changed — or when the list was too long to carry.
			if wc.More || slices.Contains(wc.Paths, cv.diffFile) {
				cmds = append(cmds, cv.liveDiff(m))
			}
		}
		cmds = append(cmds, m.filesEvent(mach.id, wc))
		return tea.Batch(cmds...)

	case proto.EventReviewChanged:
		var list proto.ReviewList
		if decodeInto(msg, &list) {
			mach.setReviews(list)
		}
		// A thread resolved may be all a green pull request waited for.
		return m.autoMergeRetry(mach.id)

	case proto.EventScheduleChanged:
		var list proto.ScheduleList
		if decodeInto(msg, &list) {
			mach.schedule = list.Items
		}
		return nil

	case proto.EventRunChanged:
		var r proto.Run
		if decodeInto(msg, &r) {
			m.runChanged(mach, r)
		}
		return nil

	case proto.EventAgentSwitching, proto.EventAgentSwitched:
		return m.switchEvent(mach, msg)

	case proto.EventAgentSwitchOffered:
		var o proto.AgentSwitchOffer
		if decodeInto(msg, &o) {
			return m.switchOffered(mach, o)
		}
		return nil

	case proto.EventAgentLimits:
		var l proto.PlanLimits
		if decodeInto(msg, &l) {
			mach.setLimits(l)
			return m.alertLimits(mach, l)
		}
		return nil

	case proto.EventProjectRemoved:
		var ref proto.ProjectRef
		if decodeInto(msg, &ref) {
			for i := range mach.projects {
				if mach.projects[i].ID == ref.ID {
					mach.projects = append(mach.projects[:i], mach.projects[i+1:]...)
					break
				}
			}
			return m.rebuild()
		}
	}
	return nil
}

func (m Model) isViewing(mid, paneID string) bool {
	return m.viewMachine == mid && m.viewing == paneID
}

// attentionBody says why an agent needs the user.
func attentionBody(info proto.PaneInfo) string {
	// What it left running, which "finished" alone would hide.
	bg := backgroundSummary(info.Agent)
	sep := ", "
	var body string
	switch {
	case info.Agent.State == proto.AgentBlocked && info.Agent.Message != "":
		body, sep = info.Agent.Message, " · " // the agent's own sentence
	case info.Agent.State == proto.AgentBlocked:
		body = info.DisplayName() + " is waiting for you"
	case info.Agent.Failed:
		body = info.DisplayName() + " stopped: " + info.Agent.Message
	default:
		body = info.DisplayName() + " finished"
	}
	if bg != "" {
		body += sep + bg
	}
	return body
}

func (m Model) notifyAttention(mach *machine, old, info proto.PaneInfo) tea.Cmd {
	if m.isViewing(mach.id, info.ID) || !info.Agent.NeedsAttention() ||
		(old.Agent != nil && old.Agent.State == info.Agent.State) {
		return nil
	}
	if (info.Agent.State == proto.AgentBlocked && !m.cfg.Notify.Waiting) ||
		(info.Agent.State == proto.AgentDone && !m.cfg.Notify.Done) {
		return nil
	}
	body := attentionBody(info) + m.forWhom(mach.id, info)
	title := "conch · " + info.Agent.Name
	if mach.id != localMachine {
		title += " on " + mach.label
	}
	if m.silenced(time.Now()) {
		return nil // the sidebar still shows it as waiting
	}
	return notify(m.cfg.Notify, title, body)
}

// rebuild recomputes the tree after data or expansion changed, keeps the
// cursor on the same node (or its nearest surviving neighbour) and syncs
// the main area with it.
func (m *Model) rebuild() tea.Cmd {
	prevIndex := indexOfRow(m.rows, m.cursor)
	in := treeInput{expanded: m.expanded, showAll: m.showAll, filter: m.filter, now: time.Now()}
	for _, mach := range m.machines {
		if !m.showsMachine(mach) {
			continue
		}
		tm := treeMachine{id: mach.id, label: mach.label, panes: mach.panes, projects: mach.projects,
			agents: mach.agents, sessions: m.hasSessions(mach.id)}
		tm.projects, tm.panes = m.shown(mach)
		tm.panes, tm.agents = m.withEnded(mach, tm.projects, tm.panes, tm.agents)
		if provider, _, ok := remote.ParseSandboxTarget(mach.target); ok {
			tm.sandbox = provider
		}
		if mach.id == localMachine { // ssh sessions start on this computer
			tm.savedSSH, tm.sshInfo = m.shownHosts(), m.sshInfo
		}
		in.machines = append(in.machines, tm)
	}
	if treeGroups(m.cfg.UI.TreeGroups) == "tabs" {
		in.tabs = m.treeTabs()
	}
	in.folders = m.shownFolders()
	m.treeSig = m.layoutSig()
	m.rows = buildTree(in)
	if indexOfRow(m.rows, m.cursor) < 0 && len(m.rows) > 0 {
		// A terminal's ssh Files row goes when ssh ends: the cursor goes to
		// the terminal, where that just happened, not whatever is next.
		if term, ok := strings.CutSuffix(m.cursor, "/files"); ok && strings.HasPrefix(term, "pane:") && indexOfRow(m.rows, term) >= 0 {
			m.cursor = term
		} else {
			m.cursor = m.rows[clamp(prevIndex, 0, len(m.rows)-1)].id
		}
	}
	m.keepCursorVisible()
	// Session counts in the tree; each list reloads at most every sessionsTTL.
	var loads []tea.Cmd
	for _, mach := range m.machines {
		for _, proj := range mach.projects {
			loads = append(loads, m.loadSessions(mach.id, proj.ID, false))
		}
	}
	if m.pendingShow != "" {
		if i := indexOfRow(m.rows, m.pendingShow); i >= 0 {
			m.pendingShow = ""
			return tea.Batch(append(loads, m.show(m.rows[i]))...)
		}
	}
	return tea.Batch(append(loads, m.syncView())...)
}

func (m *Model) selectedRow() (row, bool) {
	i := indexOfRow(m.rows, m.cursor)
	if i < 0 {
		return row{}, false
	}
	return m.rows[i], true
}

// activeRow is what the user is working in: while typing in the main area,
// what its focused split shows; otherwise the tree's cursor. They differ
// after clicking a tab, which leaves the cursor where it was.
func (m *Model) activeRow() row {
	r, _ := m.selectedRow()
	if m.focus != focusMain {
		return r
	}
	if v := m.tab().focused().view; !v.empty() {
		r = row{id: v.Row, kind: v.Kind, machine: v.Machine, projectID: v.ProjectID, branch: v.Branch, paneID: v.PaneID}
	}
	return r
}

// revealPane expands the pane's ancestors and selects it.
func (m *Model) revealPane(mid string, p proto.PaneInfo) {
	m.expanded[machineID(mid)] = true
	if p.ProjectID != "" {
		m.expanded[projectNodeID(mid, p.ProjectID)] = true
		m.expanded[sectionID(mid, p.ProjectID, "agents")] = true
		m.expanded[sectionID(mid, p.ProjectID, "terminals")] = true
	}
	m.cursor = paneNodeID(mid, p.ID)
	m.pendingShow = m.cursor // shown once the next rebuild has its row
}

func (m *Model) moveCursor(delta int) tea.Cmd {
	i := indexOfRow(m.rows, m.cursor)
	if len(m.rows) == 0 {
		return nil
	}
	i = clamp(i+delta, 0, len(m.rows)-1)
	m.cursor = m.rows[i].id
	m.keepCursorVisible()
	return m.syncView()
}

// toggle expands or collapses a row; open forces a direction (nil toggles).
func (m *Model) toggle(r row, open *bool) tea.Cmd {
	if r.kind == kindMore {
		m.showAll[scoped(r.machine, r.projectID)] = true
		return tea.Batch(m.rebuild(), m.saveState())
	}
	if !r.expandable() {
		return nil
	}
	next := !m.isOpen(r)
	if open != nil {
		next = *open
	}
	m.expanded[r.id] = next
	return tea.Batch(m.rebuild(), m.saveState())
}

// isOpen reports whether a row's children are shown.
func (m Model) isOpen(r row) bool {
	i := indexOfRow(m.rows, r.id)
	return i >= 0 && i+1 < len(m.rows) && m.rows[i+1].depth > r.depth
}

func (m *Model) sidebarRowsVisible() int {
	_, h := m.sidebarInner()
	return max(h-1, 1) // first line is the header / filter
}

func (m *Model) keepCursorVisible() {
	i := indexOfRow(m.rows, m.cursor)
	visible := m.sidebarRowsVisible()
	if i < m.scroll {
		m.scroll = i
	}
	if i >= m.scroll+visible {
		m.scroll = i - visible + 1
	}
	m.scroll = clamp(m.scroll, 0, max(len(m.rows)-visible, 0))
}

// allPanes lists every pane on every machine.
func (m Model) allPanes() []scopedPane {
	var out []scopedPane
	for _, mach := range m.machines {
		for _, p := range mach.panes {
			out = append(out, scopedPane{machine: mach.id, PaneInfo: p})
		}
	}
	return out
}

// shownPanesAll is every pane the workspace on screen shows, on every
// machine: what its waiting counter counts and ! goes through, so neither
// points at an agent its tree does not list.
func (m Model) shownPanesAll() []scopedPane {
	if m.cur() == nil {
		return m.allPanes()
	}
	var out []scopedPane
	for _, mach := range m.machines {
		_, panes := m.shown(mach)
		for _, p := range panes {
			out = append(out, scopedPane{machine: mach.id, PaneInfo: p})
		}
	}
	return out
}

func (m *Model) jumpToAttention() tea.Cmd {
	mid, id := nextAttention(m.shownPanesAll(), scoped(m.viewMachine, m.viewing))
	if id == "" {
		if _, elsewhere := nextAttention(m.allPanes(), ""); elsewhere != "" {
			m.setFlash("no agents need you in this workspace; some do in another", false)
			return nil
		}
		m.setFlash("no agents need you", false)
		return nil
	}
	if p := m.pane(mid, id); p != nil {
		m.filter = ""
		m.revealPane(mid, *p)
		// A helper waiting is waiting on somebody's behalf: say whose, so
		// the jump lands somewhere that makes sense.
		if who := m.forWhom(mid, *p); who != "" {
			m.setFlash(p.DisplayName()+who, false)
		}
	}
	return m.rebuild()
}

// clientOf is a machine's client, nil while it is disconnected.
func (m Model) clientOf(mid string) *client.Client {
	if mach := m.machine(mid); mach != nil {
		return mach.c
	}
	return nil
}

// viewClient is the client of the machine whose pane is shown.
func (m Model) viewClient() *client.Client {
	if mach := m.machine(m.viewMachine); mach != nil {
		return mach.c
	}
	return nil
}

// scrollPane moves the viewed pane's history view by delta lines (positive
// is back in time) and asks the server to render it.
func (m *Model) scrollPane(delta int) {
	c := m.viewClient()
	if m.frame == nil || m.viewing == "" || c == nil {
		return
	}
	next := clamp(m.offset+delta, 0, m.frame.History)
	if next == m.offset {
		return
	}
	if m.sel != nil && m.sel.leaf == 0 {
		// The selection stays on the text it was made on: everything it
		// covers moves down the screen as we scroll back. A selection still
		// being made keeps its head where the mouse or the cursor is, so
		// dragging up through the top of the screen keeps selecting.
		shift := next - m.offset
		m.sel.ay += shift
		if !m.sel.keyboard && !m.sel.dragging {
			m.sel.by += shift
		}
		m.sel.shiftRows(shift)
	}
	m.offset = next
	m.asked = &scrollAsk{offset: next, top: m.frame.History - next, at: time.Now()}
	c.Notify(proto.MethodPaneScroll, proto.PaneScrollParams{ID: m.viewing, Offset: next})
}

// scrollAsk is a scroll this client asked the server for. Every wheel
// notch asks for one, and frames rendered for the notches before it are
// still on their way: taking their offset as the view's own pulled it back
// a notch or two each time one landed, so the next notch started from
// there and a quick scroll stuttered, stalled, even stepped backwards.
type scrollAsk struct {
	offset int       // the offset asked for
	top    int       // History-offset when asked, which anchoring keeps as output arrives
	at     time.Time // a frame that never matches is believed after scrollSettle
}

// scrollSettle is how long a scroll asked for outranks the frames that
// arrive: long enough for any frame already on its way, short enough that
// one the server clamped or moved is taken soon after.
const scrollSettle = 500 * time.Millisecond

// settleOffset takes the viewed pane's offset from its frame f — the
// server keeps it anchored as output arrives — unless f predates the
// scroll last asked for, which the offset stays at.
func (m *Model) settleOffset(f *proto.Frame) {
	if a := m.asked; a != nil {
		if f.Offset != a.offset && f.History-f.Offset != a.top && time.Since(a.at) < scrollSettle {
			return // one rendered before the server had the scroll
		}
		m.asked = nil
	}
	m.offset = f.Offset
}

// setFlash shows a message in the status bar for a few seconds (errors a
// little longer).
func (m *Model) setFlash(s string, isErr bool) {
	m.flash, m.flashIsErr = s, isErr
	d := flashFor
	if isErr {
		d = 2 * flashFor
	}
	m.flashUntil = time.Now().Add(d)
}

const flashFor = 4 * time.Second

// setWorking says what a long job is doing now; "" is done.
func (m *Model) setWorking(step string) {
	m.working = step
}

type swapMarkExpiredMsg struct{}

type flashExpiredMsg struct{}

// Update handles a message, then schedules clearing the status bar message
// when one is showing.
func (m Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	if _, ok := msg.(swapMarkExpiredMsg); ok {
		m.swapMark, m.swapUntil = [2]int{}, time.Time{}
		return m, nil
	}
	if _, ok := msg.(flashExpiredMsg); ok {
		m.flashTimer = false
		if m.flash != "" && !time.Now().Before(m.flashUntil) {
			m.flash = ""
		}
	}
	if m.upd != nil {
		if cmd, ok := m.handleUpdate(msg); ok {
			return m, cmd
		}
	}
	next, cmd := m.update(msg)
	nm := next.(Model)
	if nm.focus == focusMain && nm.previewing && nm.overlay == nil {
		nm.promote() // typing into the preview keeps it as a tab
	}
	if nm.flash != "" && !nm.flashTimer {
		nm.flashTimer = true
		wait := max(time.Until(nm.flashUntil), 100*time.Millisecond)
		cmd = tea.Batch(cmd, tea.Tick(wait, func(time.Time) tea.Msg { return flashExpiredMsg{} }))
	}
	// Grouped by tab, the tabs are the tree's groups, so a tab opened,
	// closed, renamed, split or carried elsewhere leaves the tree behind.
	// One check here rather than a call in every path that moves a tab:
	// rebuild ends in syncView, so it cannot be hooked from there.
	if sig := nm.layoutSig(); sig != nm.treeSig {
		nm.treeSig = sig
		cmd = tea.Batch(cmd, nm.rebuild())
	}
	// And one place to tell the terminal what conch is doing, for the same
	// reason: every path that changes an agent's state ends up here, and
	// the report is written only when what it says has changed.
	nm.reportToHost()
	nm.titleWindow()
	// Each machine is told what of the layout is its own, on the same
	// terms: only when it has changed (view_share.go).
	nm.publishView()
	return nm, cmd
}

func (m Model) machine(id string) *machine {
	for _, mach := range m.machines {
		if mach.id == id {
			return mach
		}
	}
	return nil
}

func (m Model) pane(mid, id string) *proto.PaneInfo {
	if mach := m.machine(mid); mach != nil {
		return mach.pane(id)
	}
	return nil
}

func (m Model) project(mid, id string) *proto.ProjectInfo {
	if mach := m.machine(mid); mach != nil {
		for i := range mach.projects {
			if mach.projects[i].ID == id {
				return &mach.projects[i]
			}
		}
	}
	return nil
}

// branchPR returns the pull request of a branch, if known.
func (m Model) branchPR(mid, projectID, branch string) *proto.PRInfo {
	if proj := m.project(mid, projectID); proj != nil {
		for _, b := range proj.Branches {
			if b.Name == branch {
				return b.PR
			}
		}
	}
	return nil
}

// startTicking schedules a spinner frame while any agent is working.
func (m *Model) startTicking() tea.Cmd {
	if m.ticking {
		return nil
	}
	if m.working != "" {
		m.ticking = true
		return tea.Tick(spinInterval, func(time.Time) tea.Msg { return tickMsg{} })
	}
	if b, ok := m.overlay.(*askBar); ok && b.thinking() {
		m.ticking = true
		return tea.Tick(spinInterval, func(time.Time) tea.Msg { return tickMsg{} })
	}
	for _, sp := range m.allPanes() {
		if sp.Agent != nil && sp.Agent.State == proto.AgentWorking {
			m.ticking = true
			return tea.Tick(spinInterval, func(time.Time) tea.Msg { return tickMsg{} })
		}
	}
	return nil
}

// place describes where a new pane for the selected row should run.
type place struct {
	machine   string
	projectID string
	dir       string // "" when branch must first be checked out, or the machine's home
	branch    string
	loose     bool // a machine-level place, outside every project
}

func (m Model) contextPlace() place {
	r, _ := m.selectedRow()
	return m.placeOf(r)
}

// placeOf is where a command started from this row would run. A menu acts
// on the row it was opened on, which is not always the selected one.
func (m Model) placeOf(r row) place {
	mid := r.machine
	if mid == "" {
		mid = localMachine
	}
	switch r.kind {
	case kindPane:
		if p := m.pane(mid, r.paneID); p != nil {
			return place{machine: mid, projectID: p.ProjectID, dir: p.Cwd, branch: p.Branch, loose: p.ProjectID == ""}
		}
	case kindBranch:
		proj := m.project(mid, r.projectID)
		if proj == nil {
			break
		}
		for _, wt := range proj.Worktrees {
			if wt.Branch == r.branch {
				return place{machine: mid, projectID: proj.ID, dir: wt.Path, branch: r.branch}
			}
		}
		return place{machine: mid, projectID: proj.ID, branch: r.branch}
	case kindFiles:
		// The checkout being browsed, so an agent started from here works in it.
		if root, branch, _ := m.filesCheckout(mid, r.projectID, r.branch); root != "" {
			return place{machine: mid, projectID: r.projectID, dir: root, branch: branch}
		}
	case kindProject, kindBranches, kindWorktrees, kindAgents, kindTerminals, kindSSH, kindMore, kindSessions, kindTab:
		if proj := m.project(mid, r.projectID); proj != nil {
			return place{machine: mid, projectID: proj.ID, dir: proj.Path}
		}
	}
	// The machine itself (or its own Agents and Terminals): the home folder,
	// outside every project, not the folder conch was started in.
	pl := place{machine: mid, loose: true}
	if mid == localMachine {
		pl.dir, _ = os.UserHomeDir()
	} else if mach := m.machine(mid); mach != nil {
		pl.dir = mach.server.Home
	}
	return pl
}

// openHere starts a shell or agent at the selected place, checking the
// branch out into a worktree first when needed.
func (m Model) openHere(withAgent bool) tea.Cmd {
	agent := ""
	if withAgent {
		agent = m.defaultAgent()
	}
	return m.openAgent(agent)
}

// defaultAgent is the agent c and t start: the one Settings names, else
// Claude Code — unless the machine is known not to have it and has
// another, which is what somebody who installed only Codex expects rather
// than being asked to install Claude Code first.
func (m Model) defaultAgent() string {
	if a := m.cfg.Agents.Default; a != "" {
		return a
	}
	mach := m.machine(m.contextPlace().machine)
	if mach == nil || !mach.missingAgent("claude") {
		return "claude"
	}
	// One conch supports before one it only runs.
	for _, tier := range []bool{true, false} {
		for _, a := range mach.agentList {
			if a.Installed && (a.Tier != proto.TierRunsHere) == tier {
				return a.Name
			}
		}
	}
	return "claude" // none at all: asking to install it is the answer
}

// openAgent starts agent (or a shell when "") at the selected place.
func (m Model) openAgent(agent string) tea.Cmd {
	pl := m.contextPlace()
	mach := m.machine(pl.machine)
	if mach == nil || mach.c == nil {
		return func() tea.Msg { return errMsg{errString(m.offlineText(pl.machine))} }
	}
	if agent != "" && mach.missingAgent(agent) {
		return func() tea.Msg { return askInstallMsg{machine: pl.machine, agent: agent} }
	}
	cols, rows := m.paneArea()
	c := mach.c
	shellTheme := m.cfg.Shell.OMZTheme
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		dir, note := pl.dir, ""
		if dir == "" && pl.branch != "" {
			var wt proto.WorktreeResult
			err := c.Call(ctx, proto.MethodWorktreeAdd, proto.WorktreeAddParams{ProjectID: pl.projectID, Branch: pl.branch}, &wt)
			if err != nil {
				return errMsg{err}
			}
			dir = wt.Path
			if len(wt.Copied) > 0 {
				note = "worktree created with local files: " + strings.Join(wt.Copied, ", ")
			}
		}
		// No command: the server starts its machine's login shell.
		params := proto.PaneCreateParams{Cwd: dir, Cols: cols, Rows: rows, NoProject: pl.loose}
		if agent != "" {
			params.Agent = agent
		} else {
			params.ShellTheme = shellTheme
		}
		var info proto.PaneInfo
		if err := c.Call(ctx, proto.MethodPaneCreate, params, &info); err != nil {
			return errMsg{err}
		}
		return createdMsg{machine: pl.machine, info: info, note: note}
	}
}

type (
	askInstallMsg struct {
		machine, agent string
	}
	installStartedMsg struct {
		machine, agent string
		info           proto.PaneInfo
	}
)

// agentLabels name agents for people; servers send labels too, these cover
// messages about agents a machine hasn't described.
var agentLabels = map[string]string{
	"claude": "Claude Code", "codex": "Codex", "gemini": "Gemini CLI", "opencode": "OpenCode", "devin": "Devin",
	"copilot": "Copilot CLI", "cline": "Cline", "qwen": "Qwen Code", "goose": "Goose",
	// The ones conch ships a manifest for. An agent somebody adds
	// themselves is named by its manifest, which the server sends with
	// the agent list; this map is for the places that have only a name.
	"aider": "Aider", "amp": "Amp", "cursor": "Cursor CLI", "grok": "Grok", "kilo": "Kilo Code", "pi": "Pi",
	"kiro": "Kiro CLI", "droid": "Droid", "kimi": "Kimi Code", "crush": "Crush", "antigravity": "Antigravity CLI",
	"auggie": "Auggie", "vibe": "Mistral Vibe", "continue": "Continue CLI",
}

func agentLabel(agent string) string {
	if l, ok := agentLabels[agent]; ok {
		return l
	}
	return agent
}

// installerDone reports the outcome when an installer pane exits.
// launchWindow is how soon after starting a failing exit counts as a launch
// failure (a missing command, a bad flag) rather than the user quitting.
const launchWindow = 10 * time.Second

// launchFailed reports whether an exited pane failed as it started. A
// shell's exit carries the status of its last command, so a non-zero code
// later on is not a failure to show.
func launchFailed(info proto.PaneInfo) bool {
	return info.ExitCode != 0 && time.Since(info.Created) < launchWindow
}

func (m *Model) installerDone(mach *machine, info proto.PaneInfo) tea.Cmd {
	agent, ok := mach.installers[info.ID]
	if !ok {
		return nil
	}
	delete(mach.installers, info.ID)
	if info.ExitCode == 0 {
		m.setFlash(fmt.Sprintf("%s installed on %s · press c to start it and log in", agentLabel(agent), mach.label), false)
	} else {
		m.setFlash(fmt.Sprintf("installing %s on %s failed (exit %d) · the pane shows why", agentLabel(agent), mach.label, info.ExitCode), true)
	}
	return mach.checkAgents()
}

// installAgent runs an agent's installer on a machine, in a pane.
func (m Model) installAgent(mid, agent string) tea.Cmd {
	cols, rows := m.paneArea()
	var info proto.PaneInfo
	return m.callOn(mid, proto.MethodAgentInstall, proto.AgentInstallParams{Agent: agent, Cols: cols, Rows: rows}, &info,
		func() tea.Msg { return installStartedMsg{machine: mid, agent: agent, info: info} })
}

// tildify shortens a path on machine mid with ~ for its home.
func (m Model) tildify(mid, p string) string {
	home := ""
	local := mid == localMachine || mid == ""
	if local {
		home, _ = os.UserHomeDir()
	} else if mach := m.machine(mid); mach != nil {
		home = mach.server.Home
	}
	if home == "" {
		return p
	}
	homes := []string{home}
	if local { // the server records real paths; HOME may name a symlink
		if real, err := filepath.EvalSymlinks(home); err == nil && real != home {
			homes = append(homes, real)
		}
	}
	for _, h := range homes {
		switch {
		case p == h:
			return "~"
		case strings.HasPrefix(p, h+"/"):
			return "~" + p[len(h):]
		}
	}
	return p
}

func clamp(v, lo, hi int) int {
	if hi < lo {
		return lo
	}
	return max(lo, min(v, hi))
}
