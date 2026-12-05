package server

import (
	"encoding/json"
	"fmt"
	"log"
	"os"

	"github.com/Amitgb14/conch/internal/detect"
	"github.com/Amitgb14/conch/internal/proto"
)

// Scoping keeps an agent that drives conch from inside a pane to its own
// work: the panes it started (and theirs), and the project it is in. It is
// a guard against a confused model closing the wrong session, not a
// sandbox: a program set on escaping can leave the pane's process tree.
//
// Which pane a connection comes from is asked of the kernel — the peer's
// process and its parents — never taken from what the caller says, so
// unsetting CONCH_PANE_ID changes nothing. Only a caller in a pane running
// an agent is scoped: a terminal pane, the TUI and anything outside conch
// act as the person they belong to.

// maxAncestors bounds the walk up from a caller to its pane.
const maxAncestors = 64

// callerPane finds the pane a process runs in: the pane whose program is
// the process or one of its ancestors. "" for a process in no pane.
func (s *Server) callerPane(pid int) string {
	id, _ := s.callerPaneWalk(pid)
	return id
}

// logCaller says whether to write down what every connection was placed
// in. Off by default: the person's own shell and the TUI are in no pane
// and say so on every call, and an agent's hooks connect once an event,
// so this would be most of the log. It is on for one reason — finding
// out why an agent that should be scoped is not.
//
// It cannot be done the other way round, by logging only the surprising
// case: the server has no way to tell a person's shell from an agent
// whose process tree was reparented. Both are a pid whose ancestors
// include no pane, and both then act as the person. That is the shape
// of this boundary, and the walk below is all there is to it.
var logCaller = os.Getenv("CONCH_LOG_CALLER") == "1"

// callerPaneWalk is callerPane with the ancestry it climbed, for the log.
func (s *Server) callerPaneWalk(pid int) (string, []int) {
	if pid <= 0 {
		return "", nil
	}
	byPID := map[int]string{}
	for _, info := range s.list() {
		if info.State == proto.PaneRunning && info.PID > 0 {
			byPID[info.PID] = info.ID
		}
	}
	var walked []int
	for i := 0; i < maxAncestors && pid > 1; i++ {
		walked = append(walked, pid)
		if id, ok := byPID[pid]; ok {
			return id, walked
		}
		parent, err := detect.ParentPID(pid)
		if err != nil || parent == pid {
			return "", walked
		}
		pid = parent
	}
	return "", walked
}

// noteCaller writes down where a connection was placed, with
// CONCH_LOG_CALLER=1.
func (s *Server) noteCaller(pid int) {
	if !logCaller {
		return
	}
	id, walked := s.callerPaneWalk(pid)
	where := "no pane"
	if id != "" {
		where = "pane " + id
	}
	log.Printf("caller: pid %d is in %s (walked %v)", pid, where, walked)
}

// scopeKind says what a method acts on, for the check.
type scopeKind int

const (
	scopePane    scopeKind = iota + 1 // params.id is a pane
	scopePanes                        // params.ids are panes
	scopeProject                      // params.project_id is a project
	scopeProjID                       // params.id is a project
	scopeServer                       // the whole server
	scopeHome                         // the person's own setup in their home
	scopePerson                       // the person's alone, whatever the target
)

// scoped lists the methods that change something an agent could get wrong:
// typing into, closing or renaming a pane, marking its work seen (which
// hides it from the person), reporting its state, and a project's branches
// and worktrees. Reading and creating are left open: a reviewer has to
// read, and what an agent starts is its own.
var scoped = map[string]scopeKind{
	proto.MethodPaneClose: scopePane, proto.MethodPaneSendText: scopePane, proto.MethodPaneSendKeys: scopePane,
	proto.MethodPaneSendMouse: scopePane, proto.MethodPaneResize: scopePane, proto.MethodPaneRename: scopePane, proto.MethodPaneTeam: scopePane,
	proto.MethodPaneMarkSeen: scopePane, proto.MethodPaneMonitor: scopePane, proto.MethodAgentReport: scopePane,
	proto.MethodAgentPrompt: scopePane,
	// Moving an agent to another account restarts it: changing that pane.
	proto.MethodAgentMove: scopePane, proto.MethodAgentMoveCancel: scopePane,
	// So does switching it to another agent; undoing a switch removes
	// session files in the person's own agents' folders.
	proto.MethodAgentSwitch: scopePane, proto.MethodAgentSwitchCancel: scopePane, proto.MethodAgentSwitchUndo: scopeHome,
	proto.MethodAgentInterrupt: scopePane, proto.MethodAgentAttach: scopePane,
	// A Chat session's messages, answers and settings are its pane's;
	// reading it (chat.subscribe, chat.output, the queue's list) is left
	// open as reading a screen is. The host's own channel is further held
	// to the pane's own program by the methods themselves.
	proto.MethodChatSend: scopePane, proto.MethodChatAnswer: scopePane, proto.MethodChatInterrupt: scopePane, proto.MethodChatSet: scopePane,
	proto.MethodChatQueueEdit: scopePane, proto.MethodChatQueueMove: scopePane, proto.MethodChatQueueDrop: scopePane, proto.MethodChatQueueResume: scopePane,
	proto.MethodChatHostAttach: scopePane, proto.MethodChatHostEvent: scopePane,
	proto.MethodChatRestore: scopePane, proto.MethodChatRewind: scopePane, proto.MethodChatFork: scopePane, proto.MethodChatAsk: scopePane,
	// Ending what an agent left running is changing that pane.
	proto.MethodAgentBackgroundStop: scopePane,
	// An agent's hook asks for its own pane, and only its own.
	proto.MethodAgentPermission: scopePane,
	proto.MethodAgentBroadcast:  scopePanes,
	// Asking for a pane to be put in front of the person is asking about
	// that pane: an agent may arrange what it could already type into,
	// and nothing else. Reading the layout (view.get) is left open, as
	// reading always is.
	proto.MethodViewShow: scopePanes,

	proto.MethodProjectRemove:  scopeProjID,
	proto.MethodProjectGitInit: scopeProjID,
	proto.MethodWorktreeRemove: scopeProject, proto.MethodWorktreeCleanup: scopeProject, proto.MethodBranchPrune: scopeProject,
	proto.MethodBranchCommit: scopeProject, proto.MethodBranchStage: scopeProject, proto.MethodBranchReview: scopeProject, proto.MethodBranchPush: scopeProject, proto.MethodBranchPR: scopeProject,
	proto.MethodBranchMerge: scopeProject, proto.MethodBranchPRMerge: scopeProject, proto.MethodBranchDiscard: scopeProject, proto.MethodBranchGit: scopeProject,
	// Running CI again spends the project's Actions minutes.
	proto.MethodCIRerun: scopeProject, proto.MethodBranchCIRerun: scopeProject, proto.MethodBranchRebaseUndo: scopeProject, proto.MethodBranchResolving: scopeProject,
	// Writing a file into the project, and answering for the person
	// whether a repository's word about their keys is taken.
	proto.MethodIntegrationTeam: scopeProject,
	// Building a deploy again spends the project's build minutes, as a
	// CI re-run does. Releasing one to production changes what everybody
	// using it is shown: never an agent's, not even for its own project.
	proto.MethodBranchRedeploy: scopeProject,
	proto.MethodBranchPromote:  scopePerson,
	// An ended agent may be anybody's: what it was scoped to ended with it.
	proto.MethodPaneEndedDismiss: scopePerson,
	proto.MethodPaneEndedResume:  scopePerson,

	proto.MethodServerStop: scopeServer, proto.MethodServerReload: scopeServer, proto.MethodServerColors: scopeServer,
	// The cloud agent decides what every agent's environment is given.
	proto.MethodCloudAgentRegister: scopeServer,

	proto.MethodAgentSkill: scopeHome,
	// Downloading into the person's library is theirs to do.
	proto.MethodLibraryFetch: scopeHome,
	// Which ignored files — secrets among them — are copied into every new
	// worktree: the person's call, even in the agent's own project.
	proto.MethodProjectFiles: scopeHome,
	// A command run in every new worktree: an agent that could set it
	// could have anything run outside its own pane.
	proto.MethodProjectSetup: scopeHome,
	// What runs later runs with nobody watching: the person's to arrange.
	proto.MethodScheduleAdd: scopeHome, proto.MethodScheduleRemove: scopeHome,
	// Which projects belong together is the person's arrangement.
	proto.MethodGroupSave: scopeHome, proto.MethodGroupRemove: scopeHome, proto.MethodGroupTaskRemove: scopeHome, proto.MethodGroupTaskMerge: scopeHome,
	// A reviewing agent comments on its project's branches and hands them
	// over, as the person would.
	proto.MethodReviewSet: scopeProject, proto.MethodReviewSend: scopeProject, proto.MethodReviewReply: scopeProject,
	// What merges and what goes back to an agent with nobody watching is
	// the person's to decide — and a check's verdict lifts or sets a hold
	// on a merge, so an agent does not get to report its own.
	proto.MethodAutopilotSet: scopeHome, proto.MethodAutopilotCheck: scopeHome,
	// Whose subscription pays for what: the person's to arrange. Starting
	// an agent on an account stays open, as choosing the agent does.
	proto.MethodAccountAdd: scopeHome, proto.MethodAccountRemove: scopeHome,
	proto.MethodAccountPin: scopeHome, proto.MethodAccountFailover: scopeHome,
	// Who else may reach conch, and how far: the person's to hand out.
	proto.MethodTokenCreate: scopeHome, proto.MethodTokenList: scopeHome, proto.MethodTokenRevoke: scopeHome,
	// An ACP agent is a command the server itself runs — to check it, and
	// again at every agent list — outside any pane and so as the person:
	// an agent that could add one could have anything run as them.
	proto.MethodAgentACPCheck: scopeHome, proto.MethodAgentACPAdd: scopeHome, proto.MethodAgentACPRemove: scopeHome,
	// A ticket is changed with the person's key, as their own pull
	// request is: an agent may for its own project's tracker.
	proto.MethodTicketUpdate: scopeProject,
}

// writesHome lists methods that only sometimes change the person's setup:
// listing the library or planning a sync is reading, and left open; the
// same method setting, importing, applying or undoing is theirs.
var writesHome = map[string]func(ref scopeRef) bool{
	proto.MethodAgentLibrary: func(r scopeRef) bool { return len(r.Set) > 0 && string(r.Set) != "null" || r.Import != "" },
	proto.MethodLibraryApply: func(r scopeRef) bool { return r.Apply || r.Undo },
	proto.MethodAgentSync:    func(r scopeRef) bool { return r.Apply || r.Undo },
}

// scopeRef is every field scoped methods name their target by.
type scopeRef struct {
	ID  string   `json:"id"`
	IDs []string `json:"ids"`
	// Panes is view.show's list, named panes rather than ids because it
	// is a request about what to put on screen.
	Panes     []string `json:"panes"`
	PaneID    string   `json:"pane_id"`
	ProjectID string   `json:"project_id"`
	// SSH is the pane whose ssh host an fs method reaches (fs.ssh.v1).
	SSH string `json:"ssh"`
	// Shells is agent.broadcast typing into terminals too.
	Shells bool `json:"shells"`
	// What says whether a writesHome method writes.
	Set    json.RawMessage `json:"set"`
	Import string          `json:"import"`
	Apply  bool            `json:"apply"`
	Undo   bool            `json:"undo"`
}

// inScope refuses a scoped method from an agent's pane when its target is
// not the agent's to change. A target that doesn't exist is let through,
// for the method's own not-found.
func (s *Server) inScope(c *client, msg proto.Message) *proto.Error {
	if fsMethods[msg.Method] {
		return s.sshInScope(c, msg)
	}
	kind := scoped[msg.Method]
	if msg.Method == proto.MethodSessionShare {
		kind = scopePane // only when handing to a running pane; see below
	}
	if _, ok := writesHome[msg.Method]; ok {
		kind = scopeHome // only when it writes; see below
	}
	if kind == 0 {
		return nil
	}
	caller, ok := s.scopedCaller(c)
	if !ok {
		return nil
	}
	var ref scopeRef
	// Refused, not handed on for the method's own error: the method's
	// decoding ignores fields it has no use for, so a field of the wrong
	// type beside a good target ({"id":"p1","undo":"yes"}) fails here
	// and still runs there — past this check, on a pane not the agent's.
	if perr := decodeScopeRef(msg, &ref); perr != nil {
		return perr
	}
	if writes, ok := writesHome[msg.Method]; ok && !writes(ref) {
		return nil
	}
	switch kind {
	case scopeServer:
		return outOfScope(caller, "%s the server: it runs every pane, not only this agent's", verb(msg.Method))
	case scopeHome:
		return outOfScope(caller, "%s: that is the person's own setup", verb(msg.Method))
	case scopePerson:
		return outOfScope(caller, "%s: only the person may, from conch's own window", verb(msg.Method))
	case scopeProjID:
		return s.projectInScope(caller, msg.Method, ref.ID)
	case scopeProject:
		return s.projectInScope(caller, msg.Method, ref.ProjectID)
	case scopePanes:
		for _, id := range append(append([]string{}, ref.IDs...), ref.Panes...) {
			if perr := s.paneInScope(caller, msg.Method, id); perr != nil {
				return perr
			}
		}
		// Without shells, a broadcast types only into agents itself.
		if msg.Method == proto.MethodAgentBroadcast && ref.Shells {
			for _, id := range ref.IDs {
				if perr := s.typingInScope(caller, msg.Method, id); perr != nil {
					return perr
				}
			}
		}
		return nil
	}
	id := ref.ID
	if msg.Method == proto.MethodSessionShare {
		if ref.PaneID == "" {
			return nil // a new pane: created, not changed
		}
		id = ref.PaneID
	}
	if perr := s.paneInScope(caller, msg.Method, id); perr != nil {
		return perr
	}
	if typesInto[msg.Method] {
		return s.typingInScope(caller, msg.Method, id)
	}
	return nil
}

// typesInto is the methods that put input into a pane as a person at its
// keyboard would. agent.prompt, session.share and a broadcast without
// shells type only into an agent already, whoever asks.
var typesInto = map[string]bool{
	proto.MethodPaneSendText: true, proto.MethodPaneSendKeys: true, proto.MethodPaneSendMouse: true,
}

// typingInScope is the launch rule's other half (launchrule.go): an agent
// may start a plain shell, and type into agents, but not into a shell —
// its own or the person's — since what is typed there runs as a command,
// and `claude --dangerously-skip-permissions` typed into a shell it
// started is the very launch the rule refuses. What runs in the pane is
// looked at now rather than taken from the last tick, so a shell an agent
// has just left is a shell, and one that has just started an agent in
// front is that agent. [agents] unrestricted_launch lifts this with the
// rest of the rule.
func (s *Server) typingInScope(caller scopeCaller, method, id string) *proto.Error {
	e, perr := s.get(id)
	if perr != nil {
		return nil // the method's own not-found
	}
	e.evalMu.Lock()
	if s.alive(e) {
		s.evaluate(e, func(*detect.Tracker) {})
	}
	info := e.info()
	e.evalMu.Unlock()
	if info.State != proto.PaneRunning || info.Agent != nil || unrestrictedLaunch() {
		return nil
	}
	return outOfScope(caller, "%s %s: it runs no agent, and what is typed into a shell runs as a command — an agent may start a shell, and type only into agents ([agents] unrestricted_launch in config.toml allows it)", verb(method), id)
}

// scopeCaller is an agent a connection is scoped to: one in a pane here,
// or one on another machine that the connection acts for (remote), which
// has no pane or project here, only what it started.
type scopeCaller struct {
	id, label, agent, project string
	remote                    bool
}

// scopedCaller is who the connection is held to, if anyone: the agent it
// acts for, else the agent running in its pane now.
func (s *Server) scopedCaller(c *client) (scopeCaller, bool) {
	if c == nil { // the server calling itself
		return scopeCaller{}, false
	}
	c.mu.Lock()
	actFor := c.actFor
	c.mu.Unlock()
	if actFor.ID != "" {
		label := actFor.Label
		if label == "" {
			label = actFor.ID
		}
		return scopeCaller{id: actFor.ID, label: label, agent: actFor.Agent, remote: true}, true
	}
	pane, byToken := c.paneOf()
	if pane == "" {
		return scopeCaller{}, false
	}
	e, perr := s.get(pane)
	if perr != nil {
		// Placed by its pane's token, a connection whose pane has since
		// closed is held to what that pane was: the token said it is an
		// agent's, and nothing has said it is the person's since.
		return scopeCaller{id: pane, label: pane}, byToken
	}
	info := e.info()
	if info.State != proto.PaneRunning && byToken {
		return scopeCaller{id: info.ID, label: info.ID, project: info.ProjectID}, true
	}
	if info.State != proto.PaneRunning || info.Agent == nil {
		return scopeCaller{}, false
	}
	return scopeCaller{id: info.ID, label: info.ID, agent: info.Agent.Name, project: info.ProjectID}, true
}

// paneOf is the pane the connection comes from, and whether its token
// said so rather than the walk.
func (c *client) paneOf() (string, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.pane, c.paneToken
}

// paneID is the pane the connection comes from, "" from outside them.
func (c *client) paneID() string {
	id, _ := c.paneOf()
	return id
}

// startedBy reports whether caller started e, or started what started it.
func startedBy(e *entry, caller scopeCaller) bool {
	for _, by := range e.creators() {
		if by == caller.id {
			return true
		}
	}
	return false
}

func (s *Server) paneInScope(caller scopeCaller, method, id string) *proto.Error {
	e, perr := s.get(id)
	if perr != nil || (!caller.remote && id == caller.id) {
		return nil
	}
	if caller.project != "" && e.info().ProjectID == caller.project {
		return nil
	}
	if startedBy(e, caller) {
		return nil
	}
	if caller.remote {
		return outOfScope(caller, "%s %s: it did not start it", verb(method), id)
	}
	return outOfScope(caller, "%s %s: it did not start it, and it is in another project", verb(method), id)
}

// projectInScope: a project is the agent's when it works in it — for an
// agent on another machine, when it started a pane there.
func (s *Server) projectInScope(caller scopeCaller, method, id string) *proto.Error {
	if id == "" || id == caller.project {
		return nil
	}
	if _, perr := s.projects.get(id); perr != nil {
		return nil
	}
	if caller.remote {
		s.mu.Lock()
		entries := make([]*entry, 0, len(s.panes))
		for _, e := range s.panes {
			entries = append(entries, e)
		}
		s.mu.Unlock()
		for _, e := range entries {
			if startedBy(e, caller) && e.info().ProjectID == id {
				return nil
			}
		}
		return outOfScope(caller, "%s in project %s: it started nothing there", verb(method), id)
	}
	where := "no project"
	if caller.project != "" {
		where = "project " + caller.project
	}
	return outOfScope(caller, "%s in project %s: it works in %s", verb(method), id, where)
}

func outOfScope(caller scopeCaller, format string, args ...any) *proto.Error {
	who := "the agent"
	if caller.agent != "" {
		who = "the " + caller.agent + " agent"
	}
	what := fmt.Sprintf(format, args...)
	// Logged because it is the only record that the boundary did
	// anything: a refusal is rare, and its absence from a log is worth
	// as much as its presence when somebody asks why an agent reached
	// something (see callerPane's note on attribution).
	log.Printf("scope: refused %s in %s: %s", who, caller.label, what)
	return proto.Errorf(proto.ErrOutOfScope, "%s in %s may not %s; do it from the TUI or a terminal pane",
		who, caller.label, what)
}

// verb says what a method does, for a refusal.
func verb(method string) string {
	if v, ok := verbs[method]; ok {
		return v
	}
	return "use " + method + " on"
}

var verbs = map[string]string{
	// Only with ssh: the host another pane is logged in to (sshInScope).
	proto.MethodFSList: "list files over the ssh login of", proto.MethodFSRead: "read files over the ssh login of",
	proto.MethodFSMkdir: "make folders over the ssh login of", proto.MethodFSUpload: "copy files over the ssh login of",
	proto.MethodFSDownload: "copy files over the ssh login of", proto.MethodPaneCreate: "run a command over the ssh login of",
	proto.MethodPaneClose: "close", proto.MethodPaneSendText: "type into", proto.MethodPaneSendKeys: "send keys to",
	proto.MethodPaneSendMouse: "click in", proto.MethodPaneResize: "resize", proto.MethodPaneRename: "rename", proto.MethodPaneTeam: "put in a team",
	proto.MethodPaneMarkSeen: "mark as seen", proto.MethodPaneMonitor: "set monitoring on",
	proto.MethodAgentReport: "report the state of", proto.MethodAgentPrompt: "prompt", proto.MethodAgentMove: "move to another account", proto.MethodAgentMoveCancel: "call off the move of", proto.MethodAgentSwitch: "switch to another agent", proto.MethodAgentSwitchCancel: "call off the switch of", proto.MethodAgentSwitchUndo: "undo a switch", proto.MethodAgentBackgroundStop: "stop a background job of", proto.MethodAgentInterrupt: "stop", proto.MethodAgentAttach: "attach files to",
	proto.MethodChatSend: "send a message to", proto.MethodChatAnswer: "answer for", proto.MethodChatInterrupt: "stop", proto.MethodChatSet: "change the settings of",
	proto.MethodChatQueueEdit: "change the queue of", proto.MethodChatQueueMove: "change the queue of", proto.MethodChatQueueDrop: "change the queue of", proto.MethodChatQueueResume: "resume the queue of",
	proto.MethodChatHostAttach: "speak for", proto.MethodChatHostEvent: "speak for",
	proto.MethodChatRestore: "restore the files of", proto.MethodChatRewind: "rewind", proto.MethodChatFork: "fork", proto.MethodChatAsk: "ask another agent in",
	proto.MethodAgentBroadcast: "send a message to", proto.MethodMailSend: "send mail to", proto.MethodViewShow: "put on screen", proto.MethodSessionShare: "hand a session to",
	proto.MethodAgentPermission:  "answer a permission request for",
	proto.MethodPaneEndedDismiss: "dismiss an ended agent", proto.MethodPaneEndedResume: "resume an ended agent",
	proto.MethodServerStop: "stop", proto.MethodServerReload: "reload", proto.MethodServerColors: "set the colours of",
	proto.MethodCloudAgentRegister: "register a cloud agent with",
	proto.MethodProjectGitInit:     "make a git repository of",
	proto.MethodProjectRemove:      "remove a project", proto.MethodWorktreeRemove: "remove a worktree",
	proto.MethodWorktreeCleanup: "clean up worktrees", proto.MethodBranchPrune: "delete old branches of", proto.MethodBranchCommit: "commit", proto.MethodBranchStage: "stage changes on", proto.MethodBranchReview: "review the pull request of",
	proto.MethodBranchPush: "push", proto.MethodBranchPR: "open a pull request",
	proto.MethodBranchMerge: "merge", proto.MethodBranchPRMerge: "merge a pull request", proto.MethodBranchDiscard: "discard a branch",
	proto.MethodBranchGit:        "run git",
	proto.MethodCIRerun:          "re-run the CI of",
	proto.MethodBranchCIRerun:    "re-run the CI of",
	proto.MethodBranchRebaseUndo: "undo the rebase of",
	proto.MethodBranchResolving:  "say who resolves",
	proto.MethodIntegrationTeam:  "change which integrations it uses",
	proto.MethodBranchRedeploy:   "redeploy a branch of",
	proto.MethodBranchPromote:    "release a deploy to production",
	proto.MethodTicketUpdate:     "change a ticket",
	proto.MethodAgentSkill:       "install or remove the agents' conch skill",
	proto.MethodProjectFiles:     "change which local files a project copies into its worktrees",
	proto.MethodProjectSetup:     "change the command a project runs in its new worktrees",
	proto.MethodScheduleAdd:      "schedule a message or a task", proto.MethodScheduleRemove: "remove something scheduled",
	proto.MethodGroupSave: "change a project group", proto.MethodGroupRemove: "remove a project group", proto.MethodGroupTaskRemove: "remove a task across a group", proto.MethodGroupTaskMerge: "merge a task's pull requests",
	proto.MethodAgentLibrary: "change the library of MCP servers and skills", proto.MethodLibraryApply: "apply the library to the agents",
	proto.MethodLibraryFetch: "download a skill into the library",
	proto.MethodAgentSync:    "sync one agent's setup to the others",
	proto.MethodReviewSet:    "comment on a branch", proto.MethodReviewSend: "send review comments", proto.MethodReviewReply: "reply to review comments in",
	proto.MethodAutopilotSet: "change what merges and what is sent back on its own", proto.MethodAutopilotCheck: "report a check's result",
	proto.MethodAccountAdd: "add an agent account", proto.MethodAccountRemove: "remove an agent account",
	proto.MethodAccountPin: "pin a folder to an agent account", proto.MethodAccountFailover: "change when agents move to another account",
	proto.MethodTokenCreate: "make an access token", proto.MethodTokenList: "list the access tokens", proto.MethodTokenRevoke: "revoke an access token",
	proto.MethodAgentACPCheck: "run a command to check it as an ACP agent", proto.MethodAgentACPAdd: "add an ACP agent", proto.MethodAgentACPRemove: "remove an ACP agent",
}

// madeBy records that the connection's pane started pane id: it and the
// panes that started it may then act on the new one. Panes started from
// outside any pane have no creator.
func (s *Server) madeBy(c *client, id string) {
	c.mu.Lock()
	actFor, pane := c.actFor.ID, c.pane
	c.mu.Unlock()
	var lineage []string
	switch {
	case id == "":
		return
	case actFor != "": // an agent on another machine
		lineage = []string{actFor}
	case pane == "" || id == pane:
		return
	default:
		lineage = []string{pane}
		if by, perr := s.get(pane); perr == nil {
			lineage = append(lineage, by.creators()...)
		}
	}
	e, perr := s.get(id)
	if perr != nil {
		return
	}
	e.mu.Lock()
	if e.lineage == nil {
		e.lineage = lineage
	}
	e.mu.Unlock()
}

// creators is the pane that started e, then the one that started that,
// and so on.
func (e *entry) creators() []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]string(nil), e.lineage...)
}

// made records the connection's pane as the creator of a pane just
// started, and answers with the pane as it now is.
//
//	return s.made(c)(s.create(cp))
func (s *Server) made(c *client) func(proto.PaneInfo, *proto.Error) (proto.PaneInfo, *proto.Error) {
	return func(info proto.PaneInfo, perr *proto.Error) (proto.PaneInfo, *proto.Error) {
		if perr != nil {
			return info, perr
		}
		s.madeBy(c, info.ID)
		return s.infoOf(info), nil
	}
}

// infoOf is info refreshed from its pane, when the pane is still there.
func (s *Server) infoOf(info proto.PaneInfo) proto.PaneInfo {
	if e, perr := s.get(info.ID); perr == nil {
		return e.info()
	}
	return info
}

// callerInfo answers pane.caller: the connection's pane, and the name its
// agent goes by on other machines.
func (s *Server) callerInfo(c *client) proto.CallerInfo {
	pane := c.paneID()
	if pane == "" {
		return proto.CallerInfo{}
	}
	e, perr := s.get(pane)
	if perr != nil {
		return proto.CallerInfo{}
	}
	info := e.info()
	ci := proto.CallerInfo{Pane: info.ID}
	if info.State == proto.PaneRunning && info.Agent != nil {
		host, _ := os.Hostname()
		ci.Agent, ci.Scoped = info.Agent.Name, true
		ci.ID = fmt.Sprintf("%s/%s@%d", host, info.ID, info.Created.Unix())
		ci.Label = info.ID + " on " + host
	}
	return ci
}

// actFor holds the connection to an agent on another machine. Only a
// connection from outside this machine's panes may ask — one from inside
// is already its own pane — and only once.
func (s *Server) actFor(c *client, p proto.ActForParams) *proto.Error {
	if p.ID == "" {
		return proto.Errorf(proto.ErrBadRequest, "scope.act_for needs the caller's id")
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.pane != "" {
		return proto.Errorf(proto.ErrBadRequest, "this connection comes from pane %s here, and is scoped as that", c.pane)
	}
	if c.actFor.ID != "" && c.actFor.ID != p.ID {
		return proto.Errorf(proto.ErrBadRequest, "this connection already acts for %s", c.actFor.ID)
	}
	c.actFor = p
	return nil
}

// fsMethods reach the files of this machine, which an agent here can read
// anyway, or with ssh set those of a host another pane is logged in to;
// pane.create with ssh runs a command there.
var fsMethods = map[string]bool{
	proto.MethodFSList: true, proto.MethodFSRead: true, proto.MethodFSMkdir: true,
	proto.MethodFSUpload: true, proto.MethodFSDownload: true, proto.MethodPaneCreate: true,
}

// sshInScope holds an agent to the hosts its own panes are logged in to:
// another pane's ssh login is that person's way onto that host, not the
// agent's.
func (s *Server) sshInScope(c *client, msg proto.Message) *proto.Error {
	caller, ok := s.scopedCaller(c)
	if !ok {
		return nil
	}
	var ref scopeRef
	if perr := decodeScopeRef(msg, &ref); perr != nil {
		return perr // as inScope: what fails here would still run there
	}
	if ref.SSH == "" {
		return nil
	}
	return s.paneInScope(caller, msg.Method, ref.SSH)
}

// decodeScopeRef reads a scoped caller's target, refusing params it
// cannot read rather than letting them through unchecked.
func decodeScopeRef(msg proto.Message, ref *scopeRef) *proto.Error {
	if len(msg.Params) == 0 {
		return nil
	}
	if err := json.Unmarshal(msg.Params, ref); err != nil {
		return proto.Errorf(proto.ErrBadRequest, "%s: params conch cannot check this agent's scope against: %v", msg.Method, err)
	}
	return nil
}
