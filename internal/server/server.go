// Package server is the conch daemon: it owns panes and serves the protocol
// on a unix socket so clients can come and go without killing agents.
package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/Amitgb14/conch/internal/adapter"
	"github.com/Amitgb14/conch/internal/buildinfo"
	"github.com/Amitgb14/conch/internal/config"
	"github.com/Amitgb14/conch/internal/detect"
	"github.com/Amitgb14/conch/internal/gitx"
	"github.com/Amitgb14/conch/internal/pane"
	"github.com/Amitgb14/conch/internal/proto"
	"github.com/Amitgb14/conch/internal/sysstat"
	"github.com/Amitgb14/conch/internal/usage"
)

// frameInterval caps how often frames are pushed per subscription.
const frameInterval = 33 * time.Millisecond

// Server owns all panes on this machine.
type Server struct {
	// notifyWG counts notifications being sent through notify
	// integrations, so a test can wait for them.
	notifyWG sync.WaitGroup
	// usage is what the agents here saved, read as it is asked for
	// (usage.history.v1) and kept, so asking again reads only what is new.
	usage *usage.History
	// system reads the whole machine for system.stats (system.go).
	system *sysstat.Sampler
	// sizes says whose size a pane shown by several clients takes (size.go).
	sizes paneSizes
	// published is each pane's artifacts as last announced (artifacts.go).
	published published
	// agentsSeen is which agents this machine was last found to have,
	// for a task that names none (agents.go, defaultAgent).
	agentsSeen agentsSeen
	// acp is what agents run over the Agent Client Protocol said they
	// can do, and the sessions they listed (acpsessions.go).
	acp acpAgents
	// colors are the terminal's, for programs that ask (colors.go).
	colors termColors

	sockPath  string
	sockID    os.FileInfo // the socket file this server bound; see noteSocket
	configDir string
	// hooks runs the person's actions on events (hooks.go).
	hooks   *hooks
	started time.Time // kept across reloads, for uptime
	loaded  time.Time // this program's start

	// adapters and manifests are read through registry() and
	// agentManifests(): an agent added from Settings replaces them while
	// the server runs (agentacp.go). exe is the conch they launch with.
	agentsMu  sync.RWMutex
	exe       string
	adapters  adapter.Registry
	manifests map[string]*detect.Manifest
	projects  *projectManager
	// procSeen is when each process ps could not date was first seen,
	// for counting an agent's background jobs (background.go).
	// lastPorts is what the last look found listening, by pid.
	bgMu      sync.Mutex
	procSeen  map[int]time.Time
	lastPorts map[int][]int
	groups    *groupBook
	// secrets are MCP servers' tokens read from the Keychain (secrets.go).
	secrets secretCache
	// cloud is the cloud agent beside this server, on a Conch Cloud
	// machine (cloud.go).
	cloud     cloudAgent
	ports     *portBook  // the ports each worktree is given
	clones    *cloneBook // what each worktree saved by being cloned
	schedules *scheduleBook
	reviews   *reviewBook
	autopilot *autopilot
	intake    *intakeBook
	triage    *triageBook
	graph     *graphBook // runs of tasks that depend on one another (graph.go)
	mail      *mailBook  // messages held for agents until they are free (mail.go)

	rulesMu  sync.Mutex // whether permission rules are in use, read now and then
	rulesAt  time.Time
	rulesOn  bool
	runs     *runLog // agents running in panes, for resuming after a restart
	uploads  *uploads
	packs    *packs      // worktrees packed for another machine
	sshFiles *sshFiles   // the hosts terminals are logged in to (sshfiles.go)
	files    fileStates  // git status of checkouts being browsed
	lineIdx  lineIndexes // where the lines of big files being read start

	// mover holds the agent moves scheduled between accounts
	// (accountmove.go).
	mover *mover
	// switcher holds the switches to another agent waiting for their
	// moment (switch.go).
	switcher *switcher
	parker   *parker
	spares   *spareSet

	limitsMu sync.Mutex
	limits   map[string]proto.PlanLimits // by agent and account (limitKey)

	// accountsMu holds accounts.json still while it is changed (accounts.go).
	accountsMu sync.Mutex

	mu      sync.Mutex
	ln      net.Listener
	panes   map[string]*entry
	order   []string
	nextID  int
	clients map[*client]struct{}

	watcher *worktreeWatcher // nil when the machine gives no watches
	views   *viewBook        // what each TUI says it is showing (view.go)
	chats   *chatHub         // Chat sessions' journals, queues and hosts (chat.go)
	stars   *starBook        // the sessions somebody means to come back to (star.go)
	tokens  *tokenBook       // access tokens, the panes' own among them (tokens.go)

	quit     chan struct{}
	quitOnce sync.Once
	// ran is closed when Run returns: its panes closed, its socket gone.
	ran     chan struct{}
	ranOnce sync.Once
	running atomic.Bool // Run was called
}

type client struct {
	// conn is written only by the outbox's writer (outbox.go): everything
	// else sends.
	conn *proto.Conn
	out  *outbox
	// pane is the pane the connection comes from, as the kernel says; ""
	// from outside the panes. See scope.go.
	pane string
	// root says the connection is root's, as the kernel says: the cloud
	// agent's, on a cloud machine, where nothing in a pane is (cloud.go).
	root bool
	// actFor is the agent on another machine the connection is held to
	// (scope.act_for), guarded by mu.
	actFor proto.ActForParams
	// token is the id of the token the connection presented (auth.token),
	// grant the token itself when the person made it, and paneToken that
	// pane was set from a pane's own token rather than by the walk; all
	// guarded by mu, as is pane once a token can set it (tokens.go).
	token     string
	grant     *tokenRec
	paneToken bool

	// pid is the process at the other end, as the kernel says (0 when it
	// cannot): only for the log, to say who holds a pane's size.
	pid int

	mu   sync.Mutex
	subs map[string]*subscription // by pane ID
}

// who names a client in the log: its process, and the pane it is in.
func (c *client) who() string {
	if c == nil {
		return "nobody"
	}
	s := fmt.Sprintf("pid %d", c.pid)
	if c.pane != "" {
		s += " in " + c.pane
	}
	return s
}

// New creates a server that will listen on sockPath and keep integration
// files and agent manifest overrides under configDir.
func New(sockPath, configDir string) *Server {
	if abs, err := filepath.Abs(sockPath); err == nil {
		sockPath = abs // panes and hooks may run in other directories
	}
	// One clock reading for both: two made the second a few nanoseconds
	// later, and every server that had never reloaded said "reloaded …
	// ago" from the moment it started (R63).
	now := time.Now()
	s := &Server{
		mover:     newMover(),
		switcher:  newSwitcher(),
		parker:    newParker(),
		spares:    newSpareSet(),
		usage:     usage.NewHistory(),
		system:    sysstat.New(systemSource()),
		sockPath:  sockPath,
		configDir: configDir,
		chats:     newChatHub(configDir),
		started:   now,
		loaded:    now,
		panes:     map[string]*entry{},
		clients:   map[*client]struct{}{},
		quit:      make(chan struct{}),
		ran:       make(chan struct{}),
	}
	s.projects = newProjectManager(s, configDir)
	s.groups = loadGroups(s, configDir)
	s.ports = loadPortBook(configDir)
	s.clones = loadCloneBook(configDir)
	s.views = newViewBook()
	s.stars = loadStars(configDir)
	s.tokens = loadTokens(configDir)
	s.schedules = loadSchedule(configDir)
	s.intake = loadIntake(configDir)
	s.triage = loadTriage(configDir)
	s.graph = loadGraph(configDir)
	s.mail = loadMail(configDir)
	s.reviews = loadReviews(configDir)
	s.autopilot = loadAutopilot(configDir)
	s.hooks = loadHooks(configDir, sockPath)
	s.hooks.note = s.autopilotNote
	if os.Getenv(reloadStateEnv) == "" {
		s.autopilot.freshStart()
	}
	s.watcher = newWorktreeWatcher(
		func(c proto.WorktreeChanged) {
			s.files.drop(c.Worktree)
			s.broadcast(proto.EventWorktreeChanged, c)
		},
		func(id string) { s.projects.requestID(id) })
	s.uploads = newUploads(configDir)
	s.uploads.filesOn = s.filesOn
	s.packs = newPacks(configDir)
	s.sshFiles = newSSHFiles()
	// A reload keeps the panes, so their runs are not interrupted. Read
	// only: Run writes it back once the socket is this server's.
	s.runs = readRunLog(configDir, os.Getenv(reloadStateEnv) != "")
	return s
}

// ErrAlreadyRunning is returned when another server owns the socket.
var ErrAlreadyRunning = errors.New("conch server is already running")

// Run listens and serves until Stop is called or the process is signalled.
func (s *Server) Run() error {
	s.running.Store(true)
	dropMallocStackLogging()
	defer s.ranOnce.Do(func() { close(s.ran) })
	// sockaddr_un.sun_path is 104 bytes on macOS (108 on Linux), NUL included.
	if len(s.sockPath) > 103 {
		return fmt.Errorf("socket path is %d bytes, over the 103-byte unix socket limit: %s (set CONCH_SOCKET to a shorter path)",
			len(s.sockPath), s.sockPath)
	}
	if err := os.MkdirAll(filepath.Dir(s.sockPath), 0o700); err != nil {
		return err
	}
	reloaded, err := takeReloadState()
	if err != nil {
		return fmt.Errorf("reload state: %w", err)
	}
	if reloaded == nil {
		if c, err := net.Dial("unix", s.sockPath); err == nil {
			c.Close()
			return ErrAlreadyRunning
		}
	}
	// The run log and the autopilot's checks are this server's now; until
	// here they were the live one's.
	s.runs.settle()
	s.autopilot.settleFresh()

	exe, err := buildinfo.Executable()
	if err != nil {
		return err
	}
	// A manifest that cannot be read is logged where somebody will see it
	// and skipped; one bad file must not cost the agents around it, nor
	// the server.
	adapter.ManifestProblem = func(err error) { log.Printf("agent manifest ignored: %v", err) }
	if err := s.loadAgents(exe); err != nil {
		return err
	}

	// Loading runs git per project; don't make clients wait for it.
	loaded := s.projects.startLoading()
	if !s.projects.background(func() {
		s.projects.load()
		loaded()
		s.projects.run()
	}) {
		loaded()
	}
	s.noteLive(true) // its locks are what a recovered panic checks (survive.go)
	defer s.noteLive(false)
	s.keep("uploads", func() { s.uploads.run(s.quit) })
	s.keep("packs", func() { s.packs.run(s.quit) })
	s.keep("ssh files", func() { s.sshFiles.run(s.quit) })
	s.keep("worktree watch", func() { s.watcher.run(s.quit) })
	s.keep("schedule", func() { s.runSchedule(s.quit) })
	s.keep("autopilot", func() { s.runAutopilot(s.quit) })
	s.keep("intake", func() { s.runIntake(s.quit) })
	s.keep("runs", func() { s.runGraph(s.quit) })
	s.keep("mail", func() { s.runMail(s.quit) })
	s.keep("listening ports", func() { s.runListening(s.quit) })
	s.keep("shell theme", func() { s.runShellTheme(s.quit) })
	s.keep("account moves", s.watchMoves)
	s.keep("agent switches", s.watchSwitches)
	s.keep("parking", s.watchParking)

	var ln net.Listener
	if reloaded != nil {
		lf := os.NewFile(uintptr(reloaded.ListenerFD), "listener")
		ln, err = net.FileListener(lf)
		lf.Close()
		if err != nil {
			return fmt.Errorf("reload: listener: %w", err)
		}
		s.noteSocket(ln)
		s.adopt(reloaded)
		// The panes adopted keep their tokens; any other's pane is gone.
		s.tokens.keepPanes(func(id string) bool { _, perr := s.get(id); return perr == nil })
	} else {
		// Nothing survives a restart, so no pane token does either.
		s.tokens.keepPanes(func(string) bool { return false })
		_ = os.Remove(s.sockPath) // stale socket from a crashed server
		if ln, err = net.Listen("unix", s.sockPath); err != nil {
			return err
		}
		if err := os.Chmod(s.sockPath, 0o600); err != nil {
			ln.Close() // still unlinks the file it just made
			return err
		}
		s.noteSocket(ln)
	}
	s.mu.Lock()
	s.ln = ln
	s.mu.Unlock()
	log.Printf("conch server %s listening on %s (pid %d)", proto.Version, s.sockPath, os.Getpid())
	goSafe("auto resume", s.autoResume)

	sigs := make(chan os.Signal, 1)
	signal.Notify(sigs, syscall.SIGINT, syscall.SIGTERM)
	// Survive the launching terminal closing by catching SIGHUP and doing
	// nothing with it — not by ignoring it, which every program started
	// in a pane would inherit through exec: closing a pane then sent a
	// hangup nobody heard, waited two seconds and killed the program
	// outright. A caught signal is back to its default in a new program.
	hup := make(chan os.Signal, 1)
	signal.Notify(hup, syscall.SIGHUP)
	go func() {
		defer signal.Stop(hup)
		for {
			select {
			case <-hup:
			case <-s.quit:
				return
			}
		}
	}()
	go func() {
		select {
		case sig := <-sigs:
			log.Printf("received %s, shutting down", sig)
			s.Stop()
		case <-s.quit:
		}
	}()

	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				select {
				case <-s.quit:
				default:
					log.Printf("accept: %v", err)
					s.Stop()
				}
				return
			}
			goSafe("connection", func() { s.serve(conn) })
		}
	}()

	<-s.quit
	s.shutdown()
	// git still at work in a checkout is waited for, briefly: whoever
	// stopped the server may be about to remove the folder.
	if !s.projects.settle(settleTimeout) {
		log.Printf("project git work still running after %s; stopping anyway", settleTimeout)
	}
	return nil
}

// settleTimeout bounds how long a stopping server waits for git: long
// enough for a call already running to reach its own limit, since running
// git is never killed (see projectManager.background).
const settleTimeout = gitTimeout + 5*time.Second

// noteSocket takes charge of unlinking the socket file. A Go unix listener
// deletes the path when it closes, whatever is there by then — so a server
// that stopped after a newer one had bound the same path deleted the new
// server's socket and left conch unreachable, with panes still running.
// Remember which file is ours and unlink only that.
func (s *Server) noteSocket(ln net.Listener) {
	if ul, ok := ln.(*net.UnixListener); ok {
		ul.SetUnlinkOnClose(false)
	}
	if st, err := os.Stat(s.sockPath); err == nil {
		s.sockID = st
	}
}

// unlinkSocket removes the socket file while it is still the one this server
// bound. Called with s.mu held.
func (s *Server) unlinkSocket() {
	if s.sockID == nil {
		return
	}
	st, err := os.Stat(s.sockPath)
	if err != nil || !os.SameFile(st, s.sockID) {
		return // already gone, or another server's socket now
	}
	_ = os.Remove(s.sockPath)
}

// Stop begins shutdown; Run returns once panes are closed. The watches go
// at once rather than with the run loop: a server that never ran one — a
// test's, or one that failed to start — would otherwise leave its streams,
// and on macOS a CoreFoundation thread each, behind for good.
func (s *Server) Stop() {
	s.quitOnce.Do(func() { close(s.quit) })
	s.hooks.stopAll()
	s.watcher.stop()
	s.system.Stop()
}

// StopAndWait stops the server and waits until Run has returned — every
// pane's program ended, not merely asked to. Stop alone returns at once,
// and a test that ended its process then left a pane's program running
// for ever: a shell loop that ignores its dead terminal, found burning a
// core days later. A server that never ran is not waited for.
func (s *Server) StopAndWait() {
	s.Stop()
	if !s.running.Load() {
		return
	}
	select {
	case <-s.ran:
	case <-time.After(30 * time.Second):
	}
}

func (s *Server) shutdown() {
	s.closeSpares()
	s.mu.Lock()
	if s.ln != nil {
		// Stop serving before closing panes (which can take seconds), so a
		// replacement server can start meanwhile.
		s.ln.Close()
		s.unlinkSocket()
	}
	entries := make([]*entry, 0, len(s.panes))
	for _, e := range s.panes {
		entries = append(entries, e)
	}
	clients := make([]*client, 0, len(s.clients))
	for c := range s.clients {
		clients = append(clients, c)
	}
	s.mu.Unlock()

	var wg sync.WaitGroup
	for _, e := range entries {
		wg.Add(1)
		go func() { defer wg.Done(); e.p.Close() }()
	}
	wg.Wait()
	// What was said before stopping — pane.exited for every pane just
	// closed — goes out first, as it did when writes were made in place.
	for _, c := range clients {
		wg.Add(1)
		go func() { defer wg.Done(); c.flush(replyWait); c.close() }()
	}
	wg.Wait()
	log.Printf("server stopped")
}

func (s *Server) serve(nc net.Conn) {
	pid := peerPID(nc)
	s.noteCaller(pid) // CONCH_LOG_CALLER=1; see scope.go
	c := &client{conn: proto.NewConn(nc), subs: map[string]*subscription{}, pane: s.callerPane(pid), root: peerUID(nc) == 0, pid: pid}
	c.startOutbox(nc)
	s.mu.Lock()
	s.clients[c] = struct{}{}
	s.mu.Unlock()

	defer func() {
		s.mu.Lock()
		delete(s.clients, c)
		s.mu.Unlock()
		s.views.forget(c) // a layout nobody is looking at is not an answer
		s.chats.forget(c)
		s.cloud.forget(c)
		s.unsubscribeAll(c) // each pane it showed goes back to whoever else does
		s.handBack(s.sizes.forget(c))
		s.uploads.dropClient(c)
		c.close()
	}()

	for {
		msg, err := c.conn.Read()
		if err != nil {
			if !errors.Is(err, io.EOF) && !errors.Is(err, net.ErrClosed) {
				log.Printf("client read: %v", err)
			}
			return
		}
		if msg.Method == "" {
			continue
		}
		// Requests that run git or start processes can take a while; run
		// them aside so keystrokes on this connection are never held up.
		if slowMethods[msg.Method] && msg.ID != "" {
			go s.handleAside(c, msg)
			continue
		}
		ok := true
		recovering(c, msg, func() { ok = s.handle(c, msg) })
		if !ok {
			return
		}
	}
}

var slowMethods = map[string]bool{
	proto.MethodProjectAdd: true, proto.MethodProjectChanges: true, proto.MethodProjectDiff: true, proto.MethodProjectLog: true,
	proto.MethodWorktreeAdd: true, proto.MethodWorktreeRemove: true, proto.MethodTaskCreate: true, proto.MethodGroupTask: true,
	proto.MethodPaneCreate: true, proto.MethodPaneClose: true,
	proto.MethodAgentStatus: true, proto.MethodAgentInstall: true, proto.MethodAgentACPCheck: true, proto.MethodAgentACPAdd: true,
	proto.MethodProjectCreate: true, proto.MethodFSList: true, proto.MethodFSMkdir: true, proto.MethodFSRead: true, proto.MethodFSWrite: true, proto.MethodFSFind: true,
	proto.MethodShellThemes: true, proto.MethodAgentSetup: true, proto.MethodAgentSync: true, proto.MethodAgentLibrary: true, proto.MethodLibraryFetch: true, proto.MethodLibraryApply: true, proto.MethodWorktreeFiles: true,
	proto.MethodProjectFiles: true, proto.MethodProjectSetup: true, proto.MethodSessionList: true, proto.MethodSessionResume: true, proto.MethodSessionDelete: true,
	proto.MethodSessionSearch: true, proto.MethodSessionShare: true, proto.MethodSessionExport: true, proto.MethodFSUpload: true,
	proto.MethodBranchCommit: true, proto.MethodBranchStage: true, proto.MethodBranchPush: true, proto.MethodBranchPR: true,
	proto.MethodBranchMerge: true, proto.MethodBranchPRMerge: true, proto.MethodBranchDiscard: true, proto.MethodBranchGit: true, proto.MethodBranchCILog: true, proto.MethodCIStats: true, proto.MethodCIRerun: true, proto.MethodBranchCIRerun: true, proto.MethodIntegrationDetect: true, proto.MethodBranchRebased: true, proto.MethodBranchRebaseUndo: true, proto.MethodBranchResolving: true, proto.MethodAgentReply: true, proto.MethodAgentChat: true, proto.MethodArtifactList: true, proto.MethodAgentBackgroundStop: true, proto.MethodScheduleAdd: true, proto.MethodProjectIssues: true, proto.MethodReviewSend: true, proto.MethodAgentInterrupt: true, proto.MethodAgentAttach: true, proto.MethodIntegrationTeam: true, proto.MethodBranchPreviews: true, proto.MethodBranchDeployLog: true, proto.MethodBranchRedeploy: true, proto.MethodBranchPromote: true,
	proto.MethodProjectTickets: true, proto.MethodTicketGet: true, proto.MethodTicketUpdate: true, proto.MethodTicketCheck: true, proto.MethodTicketOverview: true,
	proto.MethodWorktreeStale: true, proto.MethodWorktreeCleanup: true, proto.MethodBranchStale: true, proto.MethodBranchPrune: true, proto.MethodProjectResolve: true, proto.MethodProjectGitInit: true,
	proto.MethodWorktreeDescribe: true, proto.MethodWorktreeHave: true, proto.MethodWorktreePack: true,
	proto.MethodWorktreePackRead: true, proto.MethodWorktreeUnpack: true, proto.MethodProjectClone: true, proto.MethodProjectBundle: true, proto.MethodProjectUnbundle: true,
	proto.MethodFSDownload: true, proto.MethodFSDownloadRead: true,
	proto.MethodSystemStats: true, // ps, vm_stat
	proto.MethodServerHeap:  true, // a garbage collection and two files
	proto.MethodFSSearch:    true, proto.MethodFSReplace: true, proto.MethodFSRename: true, proto.MethodFSCopy: true,
	proto.MethodFSDelete: true, proto.MethodFSLines: true, proto.MethodFSWriteRange: true,
	proto.MethodRunStart:    true, // starts agents on worktrees of their own
	proto.MethodMailDeliver: true, // types into an agent, with its pause before Enter
}

// repanic makes a recovered panic panic again in a test, so a test meets
// the bug rather than an error reply that hides it (survive.go).
var repanic = func() *atomic.Bool {
	var b atomic.Bool
	b.Store(testing.Testing())
	return &b
}()

// handleAside is handle for a request run on a goroutine of its own.
func (s *Server) handleAside(c *client, msg proto.Message) {
	recovering(c, msg, func() { s.handle(c, msg) })
}

// recovering runs one request. A panic in it would end the whole server —
// every pane with it — for one bad request, so it becomes an error reply
// and a log line with the stack instead, unless it left one of the
// server's own locks held (recovered, survive.go): carrying on past that
// would trade a crash for a hang.
func recovering(c *client, msg proto.Message, handle func()) {
	defer func() {
		r := recover()
		if r == nil {
			return
		}
		recovered(msg.Method, r)
		if msg.ID == "" { // a notification: nobody waits for an answer
			return
		}
		c.send(proto.Message{ID: msg.ID, Error: proto.Errorf(proto.ErrInternal, "%s failed inside the server: %v", msg.Method, r)})
	}()
	handle()
}

// handle dispatches one request and writes the reply. It reports false
// when the connection is broken.
func (s *Server) handle(c *client, msg proto.Message) bool {
	result, perr := s.dispatch(c, msg)
	if msg.ID == "" { // notification: no reply
		if perr != nil {
			log.Printf("%s: %v", msg.Method, perr)
		}
		return true
	}
	resp := proto.Message{ID: msg.ID}
	if perr != nil {
		resp.Error = perr
	} else {
		resp.Result = proto.Marshal(result)
		if resp.Result == nil {
			resp.Result = json.RawMessage("{}")
		}
	}
	if !c.send(resp) {
		return false
	}
	if msg.Method == proto.MethodHello && perr == nil {
		// Offers made before it came (an app started again, a server
		// reloaded under it), after the answer to its hello.
		for _, o := range s.mover.allOffers() {
			c.send(proto.Message{Event: proto.EventAgentSwitchOffered, Data: proto.Marshal(o)})
		}
	}
	if msg.Method == proto.MethodServerStop && perr == nil { // refused (scope.go), it stays up
		c.flush(replyWait)   // the answer is out before the server goes
		s.runs.markStopped() // asked to stop: the next server offers its agents, it doesn't restart them
		s.Stop()
	}
	if msg.Method == proto.MethodServerReload && perr == nil {
		if r, ok := result.(proto.ServerReloadResult); ok {
			c.flush(replyWait)
			goSafe("reload", func() { s.reload(r.Binary) })
		}
	}
	return true
}

func decode[T any](msg proto.Message) (T, *proto.Error) {
	var v T
	if len(msg.Params) == 0 {
		return v, nil
	}
	if err := json.Unmarshal(msg.Params, &v); err != nil {
		return v, proto.Errorf(proto.ErrBadRequest, "invalid params for %s: %v", msg.Method, err)
	}
	return v, nil
}

// withPane decodes params naming a pane and looks the pane up.
func withPane[T any](s *Server, msg proto.Message, id func(T) string) (T, *entry, *proto.Error) {
	params, perr := decode[T](msg)
	if perr != nil {
		return params, nil, perr
	}
	e, perr := s.get(id(params))
	return params, e, perr
}

func (s *Server) dispatch(c *client, msg proto.Message) (any, *proto.Error) {
	if perr := s.tokenAllows(c, msg); perr != nil {
		return nil, perr
	}
	if perr := s.inScope(c, msg); perr != nil {
		return nil, perr
	}
	if strings.HasPrefix(msg.Method, "chat.") {
		if r, perr, ok := s.chatDispatch(c, msg); ok {
			return r, perr
		}
	}
	switch msg.Method {
	case proto.MethodHello:
		hp, perr := decode[proto.HelloParams](msg)
		if perr != nil {
			return nil, perr
		}
		if hp.Protocol != 0 && hp.Protocol != proto.ProtocolVersion {
			return nil, proto.Errorf(proto.ErrBadRequest,
				"protocol mismatch: client %d, server %d", hp.Protocol, proto.ProtocolVersion)
		}
		host, _ := os.Hostname()
		home, _ := os.UserHomeDir()
		return proto.HelloResult{
			Version:      proto.Version,
			Protocol:     proto.ProtocolVersion,
			Capabilities: s.capabilities(),
			PID:          os.Getpid(),
			Started:      s.started,
			LoadedAt:     s.loaded,
			Build:        buildinfo.Build(),
			BuildID:      buildinfo.ID(),
			Platform:     buildinfo.Platform(),
			Hostname:     host,
			Home:         home,
		}, nil

	case proto.MethodPing:
		return map[string]string{"type": "pong"}, nil

	case proto.MethodPaneCaller:
		return s.callerInfo(c), nil

	case proto.MethodCloudAgentRegister:
		rp, perr := decode[proto.CloudAgentRegisterParams](msg)
		if perr != nil {
			return nil, perr
		}
		if perr := s.cloud.register(c, rp); perr != nil {
			return nil, perr
		}
		return proto.CloudAgentRegisterResult{Capabilities: s.capabilities()}, nil

	case proto.MethodAuthToken:
		ap, perr := decode[proto.AuthTokenParams](msg)
		if perr != nil {
			return nil, perr
		}
		return s.authenticate(c, ap)

	case proto.MethodTokenCreate:
		tp, perr := decode[proto.TokenCreateParams](msg)
		if perr != nil {
			return nil, perr
		}
		projects, perr := s.resolveTokenProjects(tp.Projects)
		if perr != nil {
			return nil, perr
		}
		res, perr := s.tokens.create(tp, projects)
		if perr == nil {
			log.Printf("token %q (%s) made, id %s", res.Info.Name, res.Info.Level, res.Info.ID)
		}
		return res, perr

	case proto.MethodTokenList:
		return proto.TokenListResult{Tokens: s.tokens.list()}, nil

	case proto.MethodTokenRevoke:
		rp, perr := decode[proto.TokenRevokeParams](msg)
		if perr != nil {
			return nil, perr
		}
		info, perr := s.tokens.revoke(rp.Name)
		if perr == nil {
			log.Printf("token %q (%s) revoked", info.Name, info.ID)
		}
		return info, perr

	case proto.MethodActFor:
		ap, perr := decode[proto.ActForParams](msg)
		if perr != nil {
			return nil, perr
		}
		return nil, s.actFor(c, ap)

	case proto.MethodServerStop:
		return nil, nil // Stop runs after the reply is written.

	case proto.MethodServerReload:
		rp, perr := decode[proto.ServerReloadParams](msg)
		if perr != nil {
			return nil, perr
		}
		bin, perr := reloadBinary(rp.Binary)
		if perr != nil {
			return nil, perr
		}
		return proto.ServerReloadResult{Binary: bin}, nil // the reload runs after the reply

	case proto.MethodPaneList:
		return proto.PaneList{Panes: s.list()}, nil

	case proto.MethodPaneCreate:
		cp, perr := decode[proto.PaneCreateParams](msg)
		if perr != nil {
			return nil, perr
		}
		if cp, perr = s.launchAllowed(c, cp); perr != nil {
			return nil, perr
		}
		return s.made(c)(s.createAsked(cp))

	case proto.MethodPaneClose:
		ref, perr := decode[proto.PaneRef](msg)
		if perr != nil {
			return nil, perr
		}
		return nil, s.close(ref.ID)

	case proto.MethodPaneResize:
		rp, e, perr := withPane(s, msg, func(p proto.PaneResizeParams) string { return p.ID })
		if perr != nil {
			return nil, perr
		}
		if rp.Cols <= 0 || rp.Rows <= 0 {
			return nil, proto.Errorf(proto.ErrBadRequest, "pane: size must be positive")
		}
		// Kept either way; applied unless another client has the pane's
		// attention (size.go). Not an error: the client's size is waiting.
		// Logged when it waits, and when it changes the pane: which client
		// holds a pane's size is otherwise invisible, and a pane drawn at
		// one size while the program writes for another is garbled.
		applied, holder := s.sizes.askedBy(c, e.p.ID(), rp.Cols, rp.Rows)
		if info := e.p.Info(); !applied {
			log.Printf("pane %s: %s asks %dx%d, waits: %s holds it at %dx%d", e.p.ID(), c.who(), rp.Cols, rp.Rows, holder.who(), info.Cols, info.Rows)
		} else if info.Cols != rp.Cols || info.Rows != rp.Rows {
			log.Printf("pane %s: %dx%d -> %dx%d for %s", e.p.ID(), info.Cols, info.Rows, rp.Cols, rp.Rows, c.who())
		}
		if applied {
			if err := e.p.Resize(rp.Cols, rp.Rows); err != nil {
				return nil, proto.Errorf(proto.ErrBadRequest, "%v", err)
			}
			s.reshown(e)
		}
		return nil, nil

	case proto.MethodPaneSendText:
		tp, e, perr := withPane(s, msg, func(p proto.PaneSendTextParams) string { return p.ID })
		if perr != nil {
			return nil, perr
		}
		// Typed into a parked agent: it wakes, and the typing waits for
		// it (park.go). A terminal's own answers are for whatever runs.
		if !tp.Reply {
			if ok, _, perr := s.hold(e, held{text: tp.Text, paste: tp.Paste}); ok {
				return nil, perr
			}
		}
		// A terminal's answer to a parked agent has nobody to read it: the
		// placeholder is a sleep, and its pty would only fill.
		if tp.Reply && e.parkedOf() != nil {
			return nil, nil
		}
		if err := e.p.SendText(tp.Text, tp.Paste); err != nil {
			return nil, proto.Errorf(proto.ErrBadRequest, "%v", err)
		}
		if tp.Reply {
			return nil, nil // a terminal's answer, not the person
		}
		s.typedBy(c, e)
		s.userInput(e)
		s.personTyped(e)
		return nil, nil

	case proto.MethodPaneSendKeys:
		kp, e, perr := withPane(s, msg, func(p proto.PaneSendKeysParams) string { return p.ID })
		if perr != nil {
			return nil, perr
		}
		if ok, _, perr := s.hold(e, held{keys: kp.Keys}); ok {
			return nil, perr
		}
		if err := e.p.SendKeys(kp.Keys); err != nil {
			return nil, proto.Errorf(proto.ErrBadRequest, "%v", err)
		}
		s.typedBy(c, e)
		s.userInput(e)
		s.personTyped(e)
		return nil, nil

	case proto.MethodPaneRead:
		_, e, perr := withPane(s, msg, func(p proto.PaneRef) string { return p.ID })
		if perr != nil {
			return nil, perr
		}
		return proto.PaneReadResult{Lines: e.p.PlainLines()}, nil

	case proto.MethodPaneSearch:
		sp, e, perr := withPane(s, msg, func(p proto.PaneSearchParams) string { return p.ID })
		if perr != nil {
			return nil, perr
		}
		return e.p.Search(sp.Query, sp.Line, sp.Col, sp.Backward), nil

	case proto.MethodPaneMonitor:
		mp, e, perr := withPane(s, msg, func(p proto.PaneMonitorParams) string { return p.ID })
		if perr != nil {
			return nil, perr
		}
		if mp.Silence < 0 {
			return nil, proto.Errorf(proto.ErrBadRequest, "silence must be a number of seconds, not %d", mp.Silence)
		}
		s.setMonitor(e, mp.PaneMonitor)
		return e.info(), nil

	case proto.MethodPaneSubscribe:
		_, e, perr := withPane(s, msg, func(p proto.PaneRef) string { return p.ID })
		if perr != nil {
			return nil, perr
		}
		s.subscribe(c, e)
		s.openedParked(c, e)
		return nil, nil

	case proto.MethodPaneRaw:
		rp, e, perr := withPane(s, msg, func(p proto.PaneRawParams) string { return p.ID })
		if perr != nil {
			return nil, perr
		}
		start, err := s.subscribeRaw(c, e, rp.ScreenFirst)
		if err != nil {
			return nil, err
		}
		s.openedParked(c, e)
		return start, nil

	case proto.MethodPaneRawResync:
		ref, perr := decode[proto.PaneRef](msg)
		if perr != nil {
			return nil, perr
		}
		c.mu.Lock()
		sub := c.subs[ref.ID]
		c.mu.Unlock()
		if sub == nil || !sub.raw {
			return nil, proto.Errorf(proto.ErrBadRequest, "pane %s is not streamed raw on this connection", ref.ID)
		}
		sub.resync.Store(true)
		select {
		case sub.kick <- struct{}{}:
		default:
		}
		return nil, nil

	case proto.MethodPaneUnsubscribe:
		ref, perr := decode[proto.PaneRef](msg)
		if perr != nil {
			return nil, perr
		}
		s.unsubscribe(c, ref.ID)
		return nil, nil

	case proto.MethodPaneMarkSeen:
		_, e, perr := withPane(s, msg, func(p proto.PaneRef) string { return p.ID })
		if perr != nil {
			return nil, perr
		}
		s.markSeen(e)
		return nil, nil

	case proto.MethodAgentReport:
		rp, perr := decode[proto.AgentReportParams](msg)
		if perr != nil {
			return nil, perr
		}
		// A warm spare's, kept until it is taken (spares.go).
		if s.holdReport(rp) {
			return nil, nil
		}
		e, perr := s.get(rp.ID)
		if perr != nil {
			return nil, perr
		}
		s.report(e, rp)
		return nil, nil

	case proto.MethodPaneRedraw:
		_, e, perr := withPane(s, msg, func(p proto.PaneRef) string { return p.ID })
		if perr != nil {
			return nil, perr
		}
		if err := e.p.Repaint(); err != nil {
			return nil, &proto.Error{Code: proto.ErrInternal, Message: err.Error()}
		}
		return e.info(), nil

	case proto.MethodPaneRename:
		rp, e, perr := withPane(s, msg, func(p proto.PaneRenameParams) string { return p.ID })
		if perr != nil {
			return nil, perr
		}
		s.rename(e, rp.Name)
		return e.info(), nil

	case proto.MethodPaneTeam:
		tp, e, perr := withPane(s, msg, func(p proto.PaneTeamParams) string { return p.ID })
		if perr != nil {
			return nil, perr
		}
		team := strings.TrimSpace(gitx.Printable(tp.Team))
		if len(team) > 64 {
			return nil, proto.Errorf(proto.ErrBadRequest, "a team's name is 64 characters at most")
		}
		s.setTeam(e, team)
		return e.info(), nil

	case proto.MethodPaneScroll:
		sp, e, perr := withPane(s, msg, func(p proto.PaneScrollParams) string { return p.ID })
		if perr != nil {
			return nil, perr
		}
		s.scroll(c, e, sp.Offset)
		return nil, nil

	case proto.MethodPaneSendMouse:
		mp, e, perr := withPane(s, msg, func(p proto.PaneSendMouseParams) string { return p.ID })
		if perr != nil {
			return nil, perr
		}
		// A click on a parked agent wakes it; the click itself is for a
		// screen that is about to go.
		if mp.Action != proto.MouseMotion {
			if ok, _, perr := s.hold(e, held{}); ok {
				return nil, perr
			}
		}
		if err := e.p.SendMouse(mp); err != nil {
			return nil, proto.Errorf(proto.ErrBadRequest, "%v", err)
		}
		if mp.Action != proto.MouseMotion {
			s.typedBy(c, e)
		}
		return nil, nil

	case proto.MethodProjectList:
		return proto.ProjectList{Projects: s.projects.list()}, nil

	case proto.MethodGroupList:
		return s.groups.list(), nil

	case proto.MethodGroupSave:
		gp, perr := decode[proto.GroupSaveParams](msg)
		if perr != nil {
			return nil, perr
		}
		return s.groups.save(gp)

	case proto.MethodGroupTask:
		tp, perr := decode[proto.GroupTaskParams](msg)
		if perr != nil {
			return nil, perr
		}
		res, perr := s.groups.task(tp)
		for _, p := range res.Panes {
			s.madeBy(c, p.ID)
		}
		return res, perr

	case proto.MethodGroupTaskRemove:
		ref, perr := decode[proto.GroupTaskRef](msg)
		if perr != nil {
			return nil, perr
		}
		return nil, s.groups.removeTask(ref)

	case proto.MethodGroupTaskMerge:
		mp, perr := decode[proto.GroupTaskMergeParams](msg)
		if perr != nil {
			return nil, perr
		}
		return s.groups.armMerge(mp)

	case proto.MethodGroupRemove:
		ref, perr := decode[proto.GroupRef](msg)
		if perr != nil {
			return nil, perr
		}
		return nil, s.groups.remove(ref.Name)

	case proto.MethodProjectAdd:
		ap, perr := decode[proto.ProjectAddParams](msg)
		if perr != nil {
			return nil, perr
		}
		p, err := s.projects.add(ap.Path, true)
		if err != nil {
			return nil, proto.Errorf(proto.ErrBadRequest, "%v", err)
		}
		return p.snapshot(), nil

	case proto.MethodProjectCreate:
		cp, perr := decode[proto.ProjectCreateParams](msg)
		if perr != nil {
			return nil, perr
		}
		return s.createProject(cp)

	case proto.MethodShellThemes:
		return s.shellThemes(), nil

	case proto.MethodFSList:
		lp, perr := decode[proto.FSListParams](msg)
		if perr != nil {
			return nil, perr
		}
		if lp.SSH != "" && lp.Root != "" {
			return nil, proto.Errorf(proto.ErrBadRequest, "a checkout is on this machine, not on a pane's ssh host")
		}
		if lp.Root != "" {
			return s.listCheckout(lp)
		}
		if lp.Files || lp.SSH != "" {
			return s.listFiles(lp)
		}
		return s.listDir(lp)

	case proto.MethodViewState:
		vp, perr := decode[proto.ViewState](msg)
		if perr != nil {
			return nil, perr
		}
		s.viewState(c, vp)
		return nil, nil

	case proto.MethodViewGet:
		return s.viewGet(), nil

	case proto.MethodServerColors:
		cp, perr := decode[proto.ColorsParams](msg)
		if perr != nil {
			return nil, perr
		}
		return s.setColors(cp)

	case proto.MethodViewShow:
		sp, perr := decode[proto.ViewShowParams](msg)
		if perr != nil {
			return nil, perr
		}
		return s.viewShow(sp)

	case proto.MethodFSFind:
		fp, perr := decode[proto.FSFindParams](msg)
		if perr != nil {
			return nil, perr
		}
		return s.findFiles(fp)

	case proto.MethodFSRead:
		rp, perr := decode[proto.FSReadParams](msg)
		if perr != nil {
			return nil, perr
		}
		return s.readFile(rp)

	case proto.MethodFSWrite:
		wp, perr := decode[proto.FSWriteParams](msg)
		if perr != nil {
			return nil, perr
		}
		return s.writeFile(c, wp)

	case proto.MethodFSMkdir:
		mp, perr := decode[proto.FSMkdirParams](msg)
		if perr != nil {
			return nil, perr
		}
		if mp.Root != "" {
			return s.mkdirIn(c, mp)
		}
		return s.mkdir(mp)

	case proto.MethodFSSearch:
		sp, perr := decode[proto.FSSearchParams](msg)
		if perr != nil {
			return nil, perr
		}
		return s.searchFiles(sp)

	case proto.MethodFSReplace:
		rp, perr := decode[proto.FSReplaceParams](msg)
		if perr != nil {
			return nil, perr
		}
		return s.replaceFiles(c, rp)

	case proto.MethodFSRename, proto.MethodFSCopy, proto.MethodFSDelete:
		pp, perr := decode[proto.FSPathParams](msg)
		if perr != nil {
			return nil, perr
		}
		switch msg.Method {
		case proto.MethodFSRename:
			return s.renamePath(c, pp)
		case proto.MethodFSCopy:
			return s.copyPath(c, pp)
		}
		return s.deletePath(c, pp)

	case proto.MethodFSLines:
		lp, perr := decode[proto.FSLinesParams](msg)
		if perr != nil {
			return nil, perr
		}
		return s.readLines(lp)

	case proto.MethodFSWriteRange:
		wp, perr := decode[proto.FSWriteRangeParams](msg)
		if perr != nil {
			return nil, perr
		}
		return s.writeRange(c, wp)

	case proto.MethodFSUpload:
		up, perr := decode[proto.FSUploadParams](msg)
		if perr != nil {
			return nil, perr
		}
		return s.uploads.chunk(c, up)

	case proto.MethodFSDownload:
		dp, perr := decode[proto.FSDownloadParams](msg)
		if perr != nil {
			return nil, perr
		}
		return s.download(dp)

	case proto.MethodFSDownloadRead:
		rp, perr := decode[proto.FSDownloadReadParams](msg)
		if perr != nil {
			return nil, perr
		}
		chunk, perr := s.packs.read(proto.WorktreePackReadParams{ID: rp.ID, Offset: rp.Offset})
		return proto.FSDownloadChunk{Data: chunk.Data, EOF: chunk.EOF}, perr

	case proto.MethodProjectRemove:
		ref, perr := decode[proto.ProjectRemoveParams](msg)
		if perr != nil {
			return nil, perr
		}
		return s.removeProject(ref)

	case proto.MethodProjectGitInit:
		ref, perr := decode[proto.ProjectRef](msg)
		if perr != nil {
			return nil, perr
		}
		return s.gitInit(ref.ID)

	case proto.MethodProjectRefresh:
		ref, perr := decode[proto.ProjectRef](msg)
		if perr != nil {
			return nil, perr
		}
		p, perr := s.projects.get(ref.ID)
		if perr != nil {
			return nil, perr
		}
		s.projects.request(p)
		s.projects.requestPRs(p)
		return nil, nil

	case proto.MethodProjectChanges:
		cp, perr := decode[proto.ChangesParams](msg)
		if perr != nil {
			return nil, perr
		}
		return s.projects.changes(cp)

	case proto.MethodAutopilotActivity:
		ap, perr := decode[proto.AutopilotActivityParams](msg)
		if perr != nil {
			return nil, perr
		}
		return s.autopilotActivity(ap), nil

	case proto.MethodCIStats:
		sp, perr := decode[proto.CIStatsParams](msg)
		if perr != nil {
			return nil, perr
		}
		return s.projects.ciStats(sp)

	case proto.MethodCIRerun:
		rp, perr := decode[proto.CIRerunParams](msg)
		if perr != nil {
			return nil, perr
		}
		return s.projects.ciRerun(rp)

	case proto.MethodBranchRebased:
		rp, perr := decode[proto.BranchRebasedParams](msg)
		if perr != nil {
			return nil, perr
		}
		return s.projects.branchRebased(rp)

	case proto.MethodBranchRebaseUndo:
		up, perr := decode[proto.BranchRebaseUndoParams](msg)
		if perr != nil {
			return nil, perr
		}
		return s.projects.undoRebase(up)

	case proto.MethodBranchResolving:
		rp, perr := decode[proto.BranchResolvingParams](msg)
		if perr != nil {
			return nil, perr
		}
		return s.branchResolving(rp)

	case proto.MethodProjectLog:
		lp, perr := decode[proto.LogParams](msg)
		if perr != nil {
			return nil, perr
		}
		return s.projects.log(lp)

	case proto.MethodProjectCommit:
		cp, perr := decode[proto.CommitParams](msg)
		if perr != nil {
			return nil, perr
		}
		return s.projects.commitDetail(cp)

	case proto.MethodBranchReview:
		rp, perr := decode[proto.BranchReviewParams](msg)
		if perr != nil {
			return nil, perr
		}
		return s.projects.reviewBranch(rp, s.callerIsReviewer(c))

	case proto.MethodProjectDiff:
		dp, perr := decode[proto.DiffParams](msg)
		if perr != nil {
			return nil, perr
		}
		return s.projects.diff(dp)

	case proto.MethodWorktreeAdd:
		wp, perr := decode[proto.WorktreeAddParams](msg)
		if perr != nil {
			return nil, perr
		}
		p, perr := s.projects.get(wp.ProjectID)
		if perr != nil {
			return nil, perr
		}
		path, copied, perr := s.projects.addWorktree(p, wp.Branch, wp.Base)
		if perr != nil {
			return nil, perr
		}
		return proto.WorktreeResult{Path: path, Copied: copied, Setup: s.startSetup(p, path, wp.Branch)}, nil

	case proto.MethodWorktreeDescribe:
		rp, perr := decode[proto.WorktreeRef](msg)
		if perr != nil {
			return nil, perr
		}
		return s.describeWorktree(rp)

	case proto.MethodWorktreeHave:
		hp, perr := decode[proto.WorktreeHaveParams](msg)
		if perr != nil {
			return nil, perr
		}
		return s.haveCommits(hp)

	case proto.MethodWorktreePack:
		pp, perr := decode[proto.WorktreePackParams](msg)
		if perr != nil {
			return nil, perr
		}
		return s.packWorktree(pp)

	case proto.MethodWorktreePackRead:
		rp, perr := decode[proto.WorktreePackReadParams](msg)
		if perr != nil {
			return nil, perr
		}
		return s.packs.read(rp)

	case proto.MethodWorktreeUnpack:
		up, perr := decode[proto.WorktreeUnpackParams](msg)
		if perr != nil {
			return nil, perr
		}
		return s.unpackWorktree(up)

	case proto.MethodProjectClone:
		cp, perr := decode[proto.ProjectCloneParams](msg)
		if perr != nil {
			return nil, perr
		}
		return s.cloneProject(cp)

	case proto.MethodProjectBundle:
		bp, perr := decode[proto.ProjectRef](msg)
		if perr != nil {
			return nil, perr
		}
		return s.bundleProject(bp)

	case proto.MethodProjectUnbundle:
		up, perr := decode[proto.ProjectUnbundleParams](msg)
		if perr != nil {
			return nil, perr
		}
		return s.unbundleProject(up)

	case proto.MethodWorktreeRemove:
		wp, perr := decode[proto.WorktreeRemoveParams](msg)
		if perr != nil {
			return nil, perr
		}
		return nil, s.projects.removeWorktree(wp)

	case proto.MethodTaskCreate:
		tp, perr := decode[proto.TaskCreateParams](msg)
		if perr != nil {
			return nil, perr
		}
		return s.made(c)(s.createTask(tp))

	case proto.MethodAgentStatus:
		return proto.AgentStatusResult{Agents: s.findAgents()}, nil

	case proto.MethodAgentACPCheck:
		cp, perr := decode[proto.AgentACPSpec](msg)
		if perr != nil {
			return nil, perr
		}
		return s.checkACP(cp)

	case proto.MethodAgentACPAdd:
		ap, perr := decode[proto.AgentACPAddParams](msg)
		if perr != nil {
			return nil, perr
		}
		return s.addACP(ap)

	case proto.MethodAgentACPRemove:
		rp, perr := decode[proto.AgentACPRemoveParams](msg)
		if perr != nil {
			return nil, perr
		}
		return nil, s.removeACP(rp)

	case proto.MethodAgentInstall:
		ip, perr := decode[proto.AgentInstallParams](msg)
		if perr != nil {
			return nil, perr
		}
		ad, ok := s.registry().Get(ip.Agent)
		if !ok {
			return nil, proto.Errorf(proto.ErrBadRequest, "conch can't install %q", ip.Agent)
		}
		// An agent described by a manifest that named no install script.
		// Running the empty script would start a pane, exit 0 and look
		// like a successful install of nothing.
		if strings.TrimSpace(ad.InstallScript()) == "" {
			name := ad.Label()
			if name == "" {
				name = ad.Name()
			}
			return nil, proto.Errorf(proto.ErrBadRequest,
				"conch has no installer for %s — install it yourself and conch will find it on your PATH", name)
		}
		home, _ := os.UserHomeDir()
		return s.made(c)(s.create(proto.PaneCreateParams{
			Name:    "install " + ip.Agent,
			Command: []string{config.DefaultShell(), "-lc", ad.InstallScript()},
			Cwd:     home,
			Cols:    ip.Cols,
			Rows:    ip.Rows,
		}))

	case proto.MethodAgentExplain:
		_, e, perr := withPane(s, msg, func(p proto.PaneRef) string { return p.ID })
		if perr != nil {
			return nil, perr
		}
		s.observe(e) // explain the current screen, not the last tick's
		return e.explainAll(), nil

	case proto.MethodAgentLimits:
		return s.listedLimits(), nil

	case proto.MethodAccountList:
		return s.listAccounts(), nil

	case proto.MethodAccountAdd:
		ap, perr := decode[proto.AccountAddParams](msg)
		if perr != nil {
			return nil, perr
		}
		return s.addAccount(ap)

	case proto.MethodAccountRemove:
		ar, perr := decode[proto.AccountRef](msg)
		if perr != nil {
			return nil, perr
		}
		return nil, s.removeAccount(ar)

	case proto.MethodAccountPin:
		pp, perr := decode[proto.AccountPinParams](msg)
		if perr != nil {
			return nil, perr
		}
		return nil, s.pinAccount(pp)

	case proto.MethodAccountFailover:
		fp, perr := decode[proto.AccountFailoverParams](msg)
		if perr != nil {
			return nil, perr
		}
		return nil, s.setFailover(fp)

	case proto.MethodUsageHistory:
		var others []usage.Root
		for _, a := range s.accountBook().Accounts {
			others = append(others, usage.Root{Agent: a.Agent, Dir: a.Dir, Name: a.Name})
		}
		// Older clients send nothing: one entry per agent, as before.
		var hp proto.UsageHistoryParams
		if len(msg.Params) > 0 {
			if err := json.Unmarshal(msg.Params, &hp); err != nil {
				return nil, proto.Errorf(proto.ErrBadRequest, "usage.history: %v", err)
			}
		}
		if hp.ByAccount {
			return s.usage.ByAccount(os.Getenv("HOME"), os.Getenv, time.Now(), time.Local, others...), nil
		}
		return s.usage.Summary(os.Getenv("HOME"), os.Getenv, time.Now(), others...), nil

	case proto.MethodServerHeap:
		h, err := s.heapSnapshot(filepath.Join(s.configDir, "debug"), time.Now())
		if err != nil {
			return nil, &proto.Error{Code: proto.ErrInternal, Message: err.Error()}
		}
		return h, nil

	case proto.MethodSystemStats:
		sp, perr := decode[proto.SystemStatsParams](msg)
		if perr != nil {
			return nil, perr
		}
		return s.systemStats(sp), nil

	case proto.MethodSessionList:
		lp, perr := decode[proto.SessionListParams](msg)
		if perr != nil {
			return nil, perr
		}
		lp.Dir = realDir(lp.Dir)
		return s.listSessions(lp)

	case proto.MethodSessionStar:
		sp, perr := decode[proto.SessionStarParams](msg)
		if perr != nil {
			return nil, perr
		}
		return s.starSession(sp)

	case proto.MethodSessionResume:
		rp, perr := decode[proto.SessionRef](msg)
		if perr != nil {
			return nil, perr
		}
		rp.Dir = realDir(rp.Dir)
		return s.made(c)(s.resumeSession(rp))

	case proto.MethodPaneEndedList:
		return s.listEnded(), nil

	case proto.MethodPaneEndedDismiss:
		rp, perr := decode[proto.EndedRef](msg)
		if perr != nil {
			return nil, perr
		}
		return nil, s.dismissEnded(rp)

	case proto.MethodPaneEndedResume:
		rp, perr := decode[proto.EndedResumeParams](msg)
		if perr != nil {
			return nil, perr
		}
		return s.resumeEnded(c, rp)

	case proto.MethodSessionDelete:
		rp, perr := decode[proto.SessionRef](msg)
		if perr != nil {
			return nil, perr
		}
		rp.Dir = realDir(rp.Dir)
		return nil, s.deleteSession(rp)

	case proto.MethodAgentBroadcast:
		bp, perr := decode[proto.AgentBroadcastParams](msg)
		if perr != nil {
			return nil, perr
		}
		return s.broadcastMessage(bp)

	case proto.MethodAgentMove:
		mp, perr := decode[proto.AgentMoveParams](msg)
		if perr != nil {
			return nil, perr
		}
		return s.moveAgent(mp)

	case proto.MethodAgentSwitch:
		sp, perr := decode[proto.AgentSwitchParams](msg)
		if perr != nil {
			return nil, perr
		}
		return s.switchAgent(sp)

	case proto.MethodAgentSwitchCancel:
		cp, perr := decode[proto.AgentSwitchCancelParams](msg)
		if perr != nil {
			return nil, perr
		}
		return nil, s.cancelSwitch(cp)

	case proto.MethodAgentSwitchUndo:
		up, perr := decode[proto.AgentSwitchUndoParams](msg)
		if perr != nil {
			return nil, perr
		}
		return s.undoSwitch(up)

	case proto.MethodAgentMoveCancel:
		cp, perr := decode[proto.AgentMoveCancelParams](msg)
		if perr != nil {
			return nil, perr
		}
		return nil, s.cancelMove(cp)

	case proto.MethodAccountSuggest:
		sp, perr := decode[proto.AccountSuggestParams](msg)
		if perr != nil {
			return nil, perr
		}
		return s.suggestAccount(sp)

	case proto.MethodAgentPrompt:
		pp, perr := decode[proto.AgentPromptParams](msg)
		if perr != nil {
			return nil, perr
		}
		return s.promptAgent(pp)

	case proto.MethodSessionSearch:
		sp, perr := decode[proto.SessionSearchParams](msg)
		if perr != nil {
			return nil, perr
		}
		sp.Dir = realDir(sp.Dir)
		return s.searchSessions(sp)

	case proto.MethodSessionShare:
		sp, perr := decode[proto.SessionShareParams](msg)
		if perr != nil {
			return nil, perr
		}
		sp.Dir = realDir(sp.Dir)
		res, perr := s.shareSession(sp)
		if perr == nil && sp.PaneID == "" {
			s.madeBy(c, res.Pane.ID)
			res.Pane = s.infoOf(res.Pane)
		}
		return res, perr

	case proto.MethodSessionExport:
		rp, perr := decode[proto.SessionRef](msg)
		if perr != nil {
			return nil, perr
		}
		rp.Dir = realDir(rp.Dir)
		return s.exportSession(rp)

	case proto.MethodSessionDismiss:
		rp, perr := decode[proto.SessionRef](msg)
		if perr != nil {
			return nil, perr
		}
		rp.Dir = realDir(rp.Dir)
		s.runs.resolve(rp.Agent, rp.ID, rp.Dir)
		return nil, nil

	case proto.MethodAgentSetup:
		ap, perr := decode[proto.AgentSetupParams](msg)
		if perr != nil {
			return nil, perr
		}
		return s.agentSetup(ap)

	case proto.MethodAgentSkill:
		kp, perr := decode[proto.AgentSkillParams](msg)
		if perr != nil {
			return nil, perr
		}
		return s.agentSkill(kp)

	case proto.MethodAgentSync:
		sp, perr := decode[proto.AgentSyncParams](msg)
		if perr != nil {
			return nil, perr
		}
		return s.agentSync(sp)

	case proto.MethodAgentLibrary:
		lp, perr := decode[proto.AgentLibraryParams](msg)
		if perr != nil {
			return nil, perr
		}
		return s.agentLibrary(lp)

	case proto.MethodLibraryFetch:
		fp, perr := decode[proto.LibraryFetchParams](msg)
		if perr != nil {
			return nil, perr
		}
		return s.libraryFetch(fp)

	case proto.MethodLibraryApply:
		ap, perr := decode[proto.LibraryApplyParams](msg)
		if perr != nil {
			return nil, perr
		}
		return s.libraryApply(ap)

	case proto.MethodProjectFiles:
		fp, perr := decode[proto.ProjectFilesParams](msg)
		if perr != nil {
			return nil, perr
		}
		return s.projects.setLocalFiles(fp)

	case proto.MethodProjectSetup:
		sp, perr := decode[proto.ProjectSetupParams](msg)
		if perr != nil {
			return nil, perr
		}
		return s.projects.setSetup(sp)

	case proto.MethodBranchCommit:
		cp, perr := decode[proto.BranchCommitParams](msg)
		if perr != nil {
			return nil, perr
		}
		return s.projects.commitBranch(cp)

	case proto.MethodBranchStage:
		sp, perr := decode[proto.BranchStageParams](msg)
		if perr != nil {
			return nil, perr
		}
		return s.projects.stageBranch(sp)

	case proto.MethodBranchPush:
		pp, perr := decode[proto.BranchPushParams](msg)
		if perr != nil {
			return nil, perr
		}
		res, perr := s.projects.pushBranch(pp)
		if perr != nil {
			return nil, perr
		}
		return res, nil

	case proto.MethodBranchPR:
		pp, perr := decode[proto.BranchPRParams](msg)
		if perr != nil {
			return nil, perr
		}
		return s.projects.openPR(pp)

	case proto.MethodBranchPRMerge:
		mp, perr := decode[proto.BranchPRMergeParams](msg)
		if perr != nil {
			return nil, perr
		}
		return s.projects.mergePR(mp)

	case proto.MethodBranchMerge:
		mp, perr := decode[proto.BranchMergeParams](msg)
		if perr != nil {
			return nil, perr
		}
		res, perr := s.projects.mergeBranch(mp)
		if perr == nil {
			s.reviewDropped(mp.ProjectID, mp.Branch)
		}
		return res, perr

	case proto.MethodBranchDiscard:
		dp, perr := decode[proto.BranchDiscardParams](msg)
		if perr != nil {
			return nil, perr
		}
		res, perr := s.projects.discardBranch(dp)
		if perr == nil && !dp.DryRun {
			s.reviewDropped(dp.ProjectID, dp.Branch)
		}
		return res, perr

	case proto.MethodAgentPermission:
		ask, perr := decode[proto.PermissionAsk](msg)
		if perr != nil {
			return nil, perr
		}
		return s.decidePermission(ask)

	case proto.MethodRunCreate:
		rp, perr := decode[proto.RunCreateParams](msg)
		if perr != nil {
			return nil, perr
		}
		return s.runCreate(c, rp)
	case proto.MethodRunAdd:
		ap, perr := decode[proto.RunAddParams](msg)
		if perr != nil {
			return nil, perr
		}
		return s.runAdd(c, ap)
	case proto.MethodRunList:
		return s.graph.list(), nil
	case proto.MethodRunGet:
		rp, perr := decode[proto.RunRef](msg)
		if perr != nil {
			return nil, perr
		}
		return s.graph.get(rp.Run)
	case proto.MethodRunStart:
		sp, perr := decode[proto.RunStartParams](msg)
		if perr != nil {
			return nil, perr
		}
		return s.runStart(c, sp)
	case proto.MethodMailSend:
		mp, perr := decode[proto.MailSendParams](msg)
		if perr != nil {
			return nil, perr
		}
		return s.mailSend(c, mp)
	case proto.MethodMailReply:
		rp, perr := decode[proto.MailReplyParams](msg)
		if perr != nil {
			return nil, perr
		}
		return s.mailReply(c, rp)
	case proto.MethodMailList:
		lp, perr := decode[proto.MailListParams](msg)
		if perr != nil {
			return nil, perr
		}
		return s.mailList(c, lp), nil
	case proto.MethodMailGet:
		ref, perr := decode[proto.MailRef](msg)
		if perr != nil {
			return nil, perr
		}
		return s.mailGet(c, ref)
	case proto.MethodMailCancel:
		ref, perr := decode[proto.MailRef](msg)
		if perr != nil {
			return nil, perr
		}
		return s.mailCancel(c, ref)
	case proto.MethodMailDeliver:
		ref, perr := decode[proto.MailRef](msg)
		if perr != nil {
			return nil, perr
		}
		return s.mailDeliverNow(c, ref)
	case proto.MethodRunReport:
		rp, perr := decode[proto.RunReportParams](msg)
		if perr != nil {
			return nil, perr
		}
		return s.runReport(c, rp)
	case proto.MethodRunAsk:
		ap, perr := decode[proto.RunAskParams](msg)
		if perr != nil {
			return nil, perr
		}
		return s.runAsk(c, ap)
	case proto.MethodRunAnswer:
		ap, perr := decode[proto.RunAnswerParams](msg)
		if perr != nil {
			return nil, perr
		}
		return s.runAnswer(c, ap)
	case proto.MethodRunApprove:
		ap, perr := decode[proto.RunApproveParams](msg)
		if perr != nil {
			return nil, perr
		}
		return s.runApprove(c, ap)
	case proto.MethodRunRemove:
		rp, perr := decode[proto.RunRef](msg)
		if perr != nil {
			return nil, perr
		}
		return nil, s.runRemove(c, rp)

	case proto.MethodProjectTickets:
		tp, perr := decode[proto.TicketsParams](msg)
		if perr != nil {
			return nil, perr
		}
		return s.tickets(tp)
	case proto.MethodTicketOverview:
		op, perr := decode[proto.TicketOverviewParams](msg)
		if perr != nil {
			return nil, perr
		}
		return s.ticketOverview(op)
	case proto.MethodTicketCheck:
		cp, perr := decode[proto.TicketCheckParams](msg)
		if perr != nil {
			return nil, perr
		}
		return s.ticketCheck(cp)
	case proto.MethodTicketGet:
		gp, perr := decode[proto.TicketGetParams](msg)
		if perr != nil {
			return nil, perr
		}
		return s.ticketGet(gp)
	case proto.MethodTicketUpdate:
		up, perr := decode[proto.TicketUpdateParams](msg)
		if perr != nil {
			return nil, perr
		}
		return s.ticketUpdate(up)
	case proto.MethodProjectIssues:
		ip, perr := decode[proto.IssuesParams](msg)
		if perr != nil {
			return nil, perr
		}
		return s.projects.issues(ip)

	case proto.MethodScheduleAdd:
		it, perr := decode[proto.ScheduledItem](msg)
		if perr != nil {
			return nil, perr
		}
		return s.scheduleAdd(it)

	case proto.MethodScheduleList:
		return s.schedules.list(), nil

	case proto.MethodScheduleRemove:
		ref, perr := decode[proto.ScheduledItem](msg)
		if perr != nil {
			return nil, perr
		}
		return nil, s.scheduleRemove(ref.ID)

	case proto.MethodReviewList:
		ref, perr := decode[proto.ReviewRef](msg)
		if perr != nil {
			return nil, perr
		}
		return s.reviews.list(ref), nil

	case proto.MethodReviewSet:
		rc, perr := decode[proto.ReviewComment](msg)
		if perr != nil {
			return nil, perr
		}
		return s.reviewSet(c, rc)

	case proto.MethodAutopilotGet:
		return s.autopilotState(), nil

	case proto.MethodAutopilotSet:
		pol, perr := decode[proto.AutopilotPolicy](msg)
		if perr != nil {
			return nil, perr
		}
		s.autopilot.set(pol)
		s.autopilotMerges()
		if len(pol.Intake) > 0 || len(pol.Triage) > 0 {
			goSafe("backlog", s.backlogOnce) // a label just named is looked at now, not in five minutes
		}
		return s.autopilotState(), nil

	case proto.MethodAutopilotCheck:
		ck, perr := decode[proto.AutopilotCheck](msg)
		if perr != nil {
			return nil, perr
		}
		return s.autopilotCheck(ck)

	case proto.MethodReviewReply:
		rp, perr := decode[proto.ReviewReplyParams](msg)
		if perr != nil {
			return nil, perr
		}
		return s.reviewReply(c, rp)

	case proto.MethodReviewSend:
		sp, perr := decode[proto.ReviewSendParams](msg)
		if perr != nil {
			return nil, perr
		}
		return s.reviewSend(c, sp)

	case proto.MethodAgentReply:
		rp, perr := decode[proto.PaneRef](msg)
		if perr != nil {
			return nil, perr
		}
		return s.agentReply(rp)

	case proto.MethodAgentInterrupt:
		ip, e, perr := withPane(s, msg, func(p proto.AgentInterruptParams) string { return p.ID })
		if perr != nil {
			return nil, perr
		}
		s.typedBy(c, e)
		return s.interruptAgent(ip)

	case proto.MethodAgentAttach:
		ap, perr := decode[proto.AgentAttachParams](msg)
		if perr != nil {
			return nil, perr
		}
		return s.attachFolder(ap)

	case proto.MethodAgentChat:
		rp, perr := decode[proto.AgentChatParams](msg)
		if perr != nil {
			return nil, perr
		}
		return s.agentChat(rp)

	case proto.MethodArtifactList:
		ap, perr := decode[proto.ArtifactListParams](msg)
		if perr != nil {
			return nil, perr
		}
		return s.artifactList(ap)

	case proto.MethodAgentBackgroundStop:
		bp, perr := decode[proto.AgentBackgroundStopParams](msg)
		if perr != nil {
			return nil, perr
		}
		return nil, s.stopJob(bp)

	case proto.MethodBranchCILog:
		lp, perr := decode[proto.BranchCILogParams](msg)
		if perr != nil {
			return nil, perr
		}
		lg, perr := s.projects.ciLog(lp)
		if perr == nil {
			lg.Prompt = proto.CIFailurePrompt(lg)
		}
		return lg, perr

	case proto.MethodIntegrationDetect:
		dp, perr := decode[proto.IntegrationDetectParams](msg)
		if perr != nil {
			return nil, perr
		}
		return s.projects.integrationsOf(dp.ProjectID)

	case proto.MethodIntegrationTeam:
		tp, perr := decode[proto.IntegrationTeamParams](msg)
		if perr != nil {
			return nil, perr
		}
		return s.projects.integrationTeam(tp)

	case proto.MethodBranchCIRerun:
		lp, perr := decode[proto.BranchCILogParams](msg)
		if perr != nil {
			return nil, perr
		}
		return s.projects.branchCIRerun(lp)

	case proto.MethodBranchPreviews:
		lp, perr := decode[proto.BranchCILogParams](msg)
		if perr != nil {
			return nil, perr
		}
		return s.projects.branchPreviews(lp)

	case proto.MethodBranchDeployLog:
		dp, perr := decode[proto.BranchDeployParams](msg)
		if perr != nil {
			return nil, perr
		}
		return s.projects.branchDeployLog(dp)

	case proto.MethodBranchRedeploy:
		dp, perr := decode[proto.BranchDeployParams](msg)
		if perr != nil {
			return nil, perr
		}
		return s.projects.branchRedeploy(dp)

	case proto.MethodBranchPromote:
		dp, perr := decode[proto.BranchDeployParams](msg)
		if perr != nil {
			return nil, perr
		}
		return s.projects.branchPromote(dp)

	case proto.MethodBranchGit:
		gp, perr := decode[proto.BranchGitParams](msg)
		if perr != nil {
			return nil, perr
		}
		return s.projects.branchGit(gp)

	case proto.MethodProjectResolve:
		ap, perr := decode[proto.ProjectAddParams](msg)
		if perr != nil {
			return nil, perr
		}
		return s.projects.resolve(ap.Path)

	case proto.MethodWorktreeStale:
		ref, perr := decode[proto.ProjectRef](msg)
		if perr != nil {
			return nil, perr
		}
		return s.projects.staleWorktrees(ref.ID)

	case proto.MethodWorktreeCleanup:
		cp, perr := decode[proto.WorktreeCleanupParams](msg)
		if perr != nil {
			return nil, perr
		}
		return s.projects.cleanupWorktrees(cp)

	case proto.MethodBranchStale:
		sp, perr := decode[proto.BranchStaleParams](msg)
		if perr != nil {
			return nil, perr
		}
		return s.projects.staleBranches(sp)

	case proto.MethodBranchPrune:
		bp, perr := decode[proto.BranchPruneParams](msg)
		if perr != nil {
			return nil, perr
		}
		return s.projects.pruneBranches(bp)

	case proto.MethodWorktreeFiles:
		wp, perr := decode[proto.WorktreeFilesParams](msg)
		if perr != nil {
			return nil, perr
		}
		return s.projects.copyFiles(wp)
	}
	return nil, proto.Errorf(proto.ErrUnknown, "unknown method %q", msg.Method)
}

func (s *Server) list() []proto.PaneInfo {
	s.mu.Lock()
	entries := make([]*entry, 0, len(s.order))
	for _, id := range s.order {
		entries = append(entries, s.panes[id])
	}
	s.mu.Unlock()
	infos := make([]proto.PaneInfo, 0, len(entries))
	for _, e := range entries {
		infos = append(infos, e.info())
	}
	return infos
}

func (s *Server) get(id string) (*entry, *proto.Error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	e, ok := s.panes[id]
	if !ok {
		return nil, proto.Errorf(proto.ErrNotFound, "no pane %q", id)
	}
	return e, nil
}

func (s *Server) create(cp proto.PaneCreateParams) (proto.PaneInfo, *proto.Error) {
	return s.start(cp, nil, nil)
}

// createAsked is create for a pane somebody asked for (pane.create): a
// warm spare of the same kind in the same folder, when one is kept
// (spares.go), is already running and so on screen at once. The server's
// own panes — a task's, a review's, a resume — are started as they always
// were, and leave the spare where it is.
func (s *Server) createAsked(cp proto.PaneCreateParams) (proto.PaneInfo, *proto.Error) {
	if info, ok := s.adoptSpare(cp); ok {
		s.refillSpare(cp)
		return info, nil
	}
	info, perr := s.start(cp, nil, nil)
	if perr == nil {
		s.refillSpare(cp)
	}
	return info, perr
}

// start starts a pane's program: a new pane, or with old set a new program
// in old's place — same id, so the pane stays where every client shows
// it — which takes over old's clients' views and leaves old's program to
// end (switch.go). prep, when set, is given the new entry before anybody
// can see it.
func (s *Server) start(cp proto.PaneCreateParams, old *entry, prep func(*entry)) (proto.PaneInfo, *proto.Error) {
	e, token, cp, perr := s.launch(cp, old)
	if perr != nil {
		return proto.PaneInfo{}, perr
	}
	if prep != nil {
		prep(e)
	}
	id := e.p.ID()
	if old != nil {
		info := s.takeOver(old, e, token)
		log.Printf("pane %s restarted: %v in %s", id, cp.Command, cp.Cwd)
		return info, nil
	}
	info := s.register(e)
	log.Printf("pane %s created: %v in %s", id, cp.Command, cp.Cwd)
	return info, nil
}

// register makes a started pane everybody's: listed, announced and watched.
func (s *Server) register(e *entry) proto.PaneInfo {
	id := e.p.ID()
	s.mu.Lock()
	s.panes[id] = e
	s.order = append(s.order, id)
	s.mu.Unlock()
	// Colours set while it was starting reach it too (setColors walks
	// only the panes it found).
	e.p.SetColors(s.colors.get())
	info := e.info()
	s.broadcast(proto.EventPaneCreated, info)
	goSafe("pane watch "+id, func() { s.watch(e) })
	return info
}

// launch starts a pane's program and makes its entry, which nobody can see
// yet: start registers it, a warm spare keeps it back (spares.go). It
// says the pane's token and the parameters as filled in.
func (s *Server) launch(cp proto.PaneCreateParams, old *entry) (*entry, string, proto.PaneCreateParams, *proto.Error) {
	fail := func(perr *proto.Error) (*entry, string, proto.PaneCreateParams, *proto.Error) {
		return nil, "", cp, perr
	}
	cp.Name = gitx.Printable(cp.Name) // drawn by every client (entry.info)
	if cp.SSH != "" {
		if perr := s.overSSH(&cp); perr != nil {
			return fail(perr)
		}
	}
	if cp.Agent != "" {
		if _, known := s.agentManifests()[cp.Agent]; !known {
			return fail(proto.Errorf(proto.ErrBadRequest, "unknown agent %q", cp.Agent))
		}
	}
	if len(cp.Command) == 0 && cp.Agent != "" {
		ad, ok := s.registry().Get(cp.Agent)
		if !ok {
			return fail(proto.Errorf(proto.ErrBadRequest, "agent %q cannot be launched by conch", cp.Agent))
		}
		if perr := s.notInstalled(ad); perr != nil {
			return fail(perr)
		}
		// Write what the agent is launched with, every time: the folder can
		// go between one launch and the next, and Claude started with a
		// --settings file that is no longer there fails outright.
		if pr, ok := ad.(adapter.Preparer); ok {
			if err := pr.Ensure(); err != nil {
				return fail(proto.Errorf(proto.ErrInternal, "%v", err))
			}
		}
		// A first message for an agent whose manifest never said how to
		// pass one would be dropped on the floor and the agent started
		// as if nobody had asked for anything. Refused instead, with the
		// one thing that would fix it: this is the tier's whole promise,
		// which is about what conch will not pretend to have done.
		if strings.TrimSpace(cp.Prompt) != "" {
			if pr, ok := ad.(interface{ CanPrompt() bool }); ok && !pr.CanPrompt() {
				return fail(proto.Errorf(proto.ErrBadRequest,
					"%s cannot be given a first message: conch runs it from a manifest, which does not say how to pass one. "+
						"Start it and type, or add a prompt line to %s.toml", ad.Label(), ad.Name()))
			}
		}
		if cp.Chat {
			perm, plan, model := s.chatDefaults(ad.Name(), cp.ChatPermission, cp.ChatModel)
			if cp.ChatResume != "" {
				// A conversation going on keeps its own model, out of plan mode.
				plan, model = false, cp.ChatModel
			}
			cmd, err := adapter.ChatCommand(ad, config.DefaultShell(), adapter.ChatLaunch{Args: cp.AgentArgs, Prompt: cp.Prompt,
				Resume: cp.ChatResume, Permission: perm, Plan: plan, Fork: cp.ChatFork, ForkAt: cp.ChatForkAt,
				Model: model})
			if err != nil {
				return fail(proto.Errorf(proto.ErrBadRequest, "%v", err))
			}
			cp.Command = cmd
		} else {
			args := cp.AgentArgs
			if p := ad.PromptArgs(cp.Prompt); p != "" {
				args = strings.TrimSpace(args + " " + p)
			}
			cp.Command = ad.Command(config.DefaultShell(), args)
		}
		cp.Env = append(cp.Env, ad.Env()...)
		if cp.Name == "" {
			cp.Name = cp.Agent
		}
	}
	if len(cp.Command) == 0 {
		// No command: this machine's login shell. Clients can't know which
		// shell a remote machine uses.
		cp.Command = []string{config.DefaultShell(), "-l"}
		cp.Env = append(cp.Env, s.shellThemeEnv(cp.ShellTheme)...)
	}
	if cp.Cwd == "" {
		cp.Cwd, _ = os.UserHomeDir()
	}
	if st, err := os.Stat(cp.Cwd); err != nil || !st.IsDir() {
		return fail(proto.Errorf(proto.ErrBadRequest, "directory %q does not exist", cp.Cwd))
	}
	dir, err := filepath.EvalSymlinks(cp.Cwd)
	if err != nil {
		dir = cp.Cwd
	}
	// The account is chosen by the resolved folder, as pins are kept, and
	// before anything starts, so an account that cannot be had leaves
	// nothing behind.
	acct, perr := s.chooseAccount(cp.Agent, cp.Account, dir)
	if perr != nil {
		return fail(perr)
	}
	cp.Env = append(acct.Env(cp.Agent), cp.Env...)
	var proj *project
	if !cp.NoProject {
		proj = s.projects.ensure(dir)
	}
	if proj != nil {
		if wt, ok := proj.worktreeFor(dir); ok {
			base := s.ports.assign(wt.Path)
			cp.Env = append(cp.Env, portEnv(base)...)
			if base != wt.Port {
				s.projects.request(proj) // so the checkout's row can say which ports it has
			}
		}
	}

	var id string
	if old != nil {
		id = old.p.ID()
	} else {
		s.mu.Lock()
		s.nextID++
		id = "p" + strconv.Itoa(s.nextID)
		s.mu.Unlock()
	}

	// The pane's own token (tokens.go) — set even where the server's own
	// environment carried one, which is somebody else's — and the
	// library's tokens, then a cloud machine's secrets for an agent, so
	// anything the caller set wins.
	token := s.tokens.issuePane(id)
	env := append([]string{"CONCH_SOCKET=" + s.sockPath, proto.TokenEnv + "=" + token}, s.secretEnv()...)
	if cp.Agent != "" {
		env = append(env, s.cloud.env()...)
	}
	env = append(env, cp.Env...)
	fg, bg := s.colors.get()
	p, err := pane.Start(pane.Options{
		ID: id, Name: cp.Name, Command: cp.Command, Cwd: cp.Cwd,
		BaseEnv: adapter.SanitizeEnv(os.Environ()), Env: env,
		Cols: cp.Cols, Rows: cp.Rows, Foreground: fg, Background: bg,
	})
	if err != nil {
		if old != nil {
			s.tokens.dropPaneExcept(id, "", token)
		} else {
			s.tokens.dropPane(id)
		}
		return fail(proto.Errorf(proto.ErrBadRequest, "start %q: %v", cp.Command[0], err))
	}
	e := newEntry(p, dir, detect.NewTracker(s.agentManifests(), cp.Agent), proj)
	e.launched = cp.Agent
	e.agentArgs = cp.AgentArgs
	if cp.Chat && cp.Agent != "" {
		e.chat = true
		s.chats.room(id, true)
	}
	e.account = acct.Account
	return e, token, cp, nil
}

// createTask starts an agent on its own branch and worktree.
func (s *Server) createTask(tp proto.TaskCreateParams) (proto.PaneInfo, *proto.Error) {
	info, _, perr := s.startTask(tp)
	return info, perr
}

// startTask is createTask saying the branch the task is on, which it may
// have named itself: a task waiting for this one starts from it.
func (s *Server) startTask(tp proto.TaskCreateParams) (proto.PaneInfo, string, *proto.Error) {
	info, branch, perr := s.startTaskOnce(tp)
	if perr != nil {
		s.hookTaskFailed(tp, perr.Message)
	}
	return info, branch, perr
}

// startTaskOnce is startTask without saying a failure.
func (s *Server) startTaskOnce(tp proto.TaskCreateParams) (proto.PaneInfo, string, *proto.Error) {
	tp.Ticket = strings.TrimSpace(tp.Ticket)
	if strings.TrimSpace(tp.Prompt) == "" && tp.Issue <= 0 && tp.Ticket == "" {
		return proto.PaneInfo{}, "", proto.Errorf(proto.ErrBadRequest, "a task needs a prompt")
	}
	if tp.Issue > 0 && tp.Ticket != "" {
		return proto.PaneInfo{}, "", proto.Errorf(proto.ErrBadRequest, "a task works on a GitHub issue or a ticket, not both")
	}
	p, perr := s.projects.get(tp.ProjectID)
	if perr != nil {
		return proto.PaneInfo{}, "", perr
	}
	if tp.Issue > 0 {
		if perr := s.issueTask(p, &tp); perr != nil {
			return proto.PaneInfo{}, "", perr
		}
	}
	if tp.Ticket != "" {
		if perr := s.ticketTask(p, &tp); perr != nil {
			return proto.PaneInfo{}, "", perr
		}
	}
	if tp.Agent == "" {
		tp.Agent = s.defaultAgent()
	}
	if tp.Branch == "" {
		tp.Branch = gitx.BranchFromPrompt(p.snapshot().Name, tp.Prompt)
	}
	// Checked before the worktree is made, so a refused name — or an agent
	// this machine does not have — leaves nothing.
	tp.Name = strings.TrimSpace(tp.Name)
	if perr := s.nameFree(tp.Name); perr != nil {
		return proto.PaneInfo{}, "", perr
	}
	if ad, ok := s.registry().Get(tp.Agent); ok {
		if perr := s.notInstalled(ad); perr != nil {
			return proto.PaneInfo{}, "", perr
		}
	}
	if _, perr := s.chooseAccount(tp.Agent, tp.Account, ""); perr != nil {
		return proto.PaneInfo{}, "", perr
	}
	path, _, perr := s.projects.addWorktree(p, tp.Branch, tp.Base)
	if perr != nil {
		return proto.PaneInfo{}, "", perr
	}
	s.startSetup(p, path, tp.Branch)
	info, perr := s.create(proto.PaneCreateParams{
		Agent:     tp.Agent,
		Account:   tp.Account,
		Prompt:    tp.Prompt + s.shipNote(p.id),
		Chat:      tp.Chat,
		ChatModel: tp.ChatModel,
		Cwd:       path,
		Cols:      tp.Cols,
		Rows:      tp.Rows,
	})
	if perr != nil || tp.Name == "" {
		return info, tp.Branch, perr
	}
	e, perr := s.get(info.ID)
	if perr != nil { // it ended already
		return info, tp.Branch, nil
	}
	s.rename(e, tp.Name)
	return e.info(), tp.Branch, nil
}

// nameFree checks that a task's pane can take name: not the shape of a
// pane ID, and held by no running pane, so the name picks out this one.
func (s *Server) nameFree(name string) *proto.Error {
	if name == "" {
		return nil
	}
	if proto.IsPaneID(name) {
		return proto.Errorf(proto.ErrBadRequest, "%q is shaped like a pane ID; choose another name", name)
	}
	for _, info := range s.list() {
		if info.State == proto.PaneRunning && info.Name == name {
			return proto.Errorf(proto.ErrBadRequest, "pane %s is already named %q", info.ID, name)
		}
	}
	return nil
}

func (s *Server) close(id string) *proto.Error {
	s.mu.Lock()
	e, ok := s.panes[id]
	if ok {
		delete(s.panes, id)
		s.sshFiles.drop(id)
		for i, oid := range s.order {
			if oid == id {
				s.order = append(s.order[:i], s.order[i+1:]...)
				break
			}
		}
	}
	clients := make([]*client, 0, len(s.clients))
	for c := range s.clients {
		clients = append(clients, c)
	}
	s.mu.Unlock()
	if !ok {
		return proto.Errorf(proto.ErrNotFound, "no pane %q", id)
	}
	s.tokens.dropPane(id) // its token ends with it
	s.chats.drop(id)
	for _, c := range clients {
		s.unsubscribe(c, id)
	}
	s.runs.forget(id)
	e.p.Close()
	s.autopilotClosed(id)
	log.Printf("pane %s closed", id)
	s.sizes.drop(id)
	s.published.forget(id)
	s.broadcast(proto.EventPaneClosed, proto.PaneRef{ID: id})
	return nil
}

// typedBy gives a pane to the client the person just typed into it
// through, at that client's size if it asked for one (size.go).
func (s *Server) typedBy(c *client, e *entry) {
	if size, ok := s.sizes.input(c, e.p.ID()); ok {
		if cols, rows := e.p.Info().Cols, e.p.Info().Rows; cols != size[0] || rows != size[1] {
			log.Printf("pane %s: %dx%d -> %dx%d, typed into through %s", e.p.ID(), cols, rows, size[0], size[1], c.who())
			_ = e.p.Resize(size[0], size[1])
			s.reshown(e)
		}
	}
}

// alive reports whether the pane is still registered (not closed).
func (s *Server) alive(e *entry) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.panes[e.p.ID()] == e
}

// capabilities is what this server can actually do. Watching worktrees is
// the machine's to give: without it clients must keep polling, so it is not
// claimed.
// A machine with no Keychain does not claim to keep tokens in one, and only
// a server with a cloud agent beside it claims cloud.agent.v1.
func (s *Server) capabilities() []string {
	keychain := keychainHas()
	cloud := s.cloud.registered()
	if s.watcher != nil && keychain && cloud {
		return proto.Capabilities
	}
	return slices.DeleteFunc(slices.Clone(proto.Capabilities), func(c string) bool {
		return c == proto.CapWorktreeWatch && s.watcher == nil || c == proto.CapLibraryKeychain && !keychain ||
			c == proto.CapCloudAgent && !cloud
	})
}

func (s *Server) broadcast(event string, data any) {
	msg := proto.Message{Event: event, Data: proto.Marshal(data)}
	s.mu.Lock()
	clients := make([]*client, 0, len(s.clients))
	for c := range s.clients {
		clients = append(clients, c)
	}
	s.mu.Unlock()
	for _, c := range clients {
		c.send(msg) // queued: a client that stopped reading holds up nobody
	}
}

// subscribe streams frames of the pane to the client until unsubscribed. It
// sends one frame immediately, then at most one per frameInterval while the
// screen keeps changing. The interval is counted from the last frame sent,
// not from the change: a keystroke after a quiet spell goes out at once
// instead of waiting a whole interval, which every echo used to.
func (s *Server) subscribe(c *client, e *entry) {
	p := e.p
	c.mu.Lock()
	if _, ok := c.subs[p.ID()]; ok {
		c.mu.Unlock()
		return
	}
	sub := &subscription{stop: make(chan struct{}), kick: make(chan struct{}, 1)}
	c.subs[p.ID()] = sub
	c.mu.Unlock()
	s.setWatchers(e, +1)

	goSafe("pane frames", func() {
		for {
			changed := p.Changed() // grab before rendering so no change is missed
			frame := p.FrameAt(sub.anchoredOffset(p.History()))
			sub.settle(frame)
			if !c.sendWait(proto.Message{Event: proto.EventPaneFrame, Data: proto.Marshal(frame)}) {
				return
			}
			sent := time.Now()
			select {
			case <-changed:
			case <-sub.kick:
				continue // scrolling should feel immediate
			case <-sub.stop:
				return
			}
			if wait := frameInterval - time.Since(sent); wait > 0 {
				select {
				case <-time.After(wait):
				case <-sub.stop:
					return
				}
			}
		}
	})
}

// subscription is one client's live view of a pane.
type subscription struct {
	stop chan struct{}
	kick chan struct{} // re-render now
	raw  bool          // the program's own output (pane.raw), not frames
	// resync asks a raw stream for a fresh replay (pane.raw.resync).
	resync atomic.Bool

	mu      sync.Mutex
	offset  int // lines scrolled back into history
	history int // history length when offset was last applied
}

// anchoredOffset keeps a scrolled-back view on the same text while new
// output pushes more lines into history.
func (sub *subscription) anchoredOffset(history int) int {
	sub.mu.Lock()
	defer sub.mu.Unlock()
	if sub.offset > 0 && history > sub.history {
		sub.offset += history - sub.history
	}
	sub.history = history
	return sub.offset
}

func (sub *subscription) settle(f proto.Frame) {
	sub.mu.Lock()
	sub.offset = f.Offset // clamped by the pane
	sub.mu.Unlock()
}

func (s *Server) scroll(c *client, e *entry, offset int) {
	c.mu.Lock()
	sub := c.subs[e.p.ID()]
	c.mu.Unlock()
	if sub == nil {
		return
	}
	sub.mu.Lock()
	sub.offset, sub.history = max(offset, 0), e.p.History()
	sub.mu.Unlock()
	select {
	case sub.kick <- struct{}{}:
	default:
	}
}

func (s *Server) unsubscribe(c *client, id string) {
	c.mu.Lock()
	sub, ok := c.subs[id]
	if ok {
		close(sub.stop)
		delete(c.subs, id)
	}
	c.mu.Unlock()
	if !ok {
		return
	}
	s.mu.Lock()
	e := s.panes[id]
	s.mu.Unlock()
	if e != nil {
		s.setWatchers(e, -1)
	}
	// A client no longer showing a pane no longer decides its size: a
	// phone put away gives the pane back to the laptop showing it.
	if hb, ok := s.sizes.release(c, id); ok {
		s.handBack([]handBack{hb})
	}
}

// handBack resizes each pane to the size of the client it went back to.
func (s *Server) handBack(back []handBack) {
	for _, hb := range back {
		e, perr := s.get(hb.pane)
		if perr != nil {
			continue
		}
		if info := e.p.Info(); info.Cols == hb.size[0] && info.Rows == hb.size[1] {
			continue
		}
		log.Printf("pane %s: %dx%d -> %dx%d, handed back", hb.pane, e.p.Info().Cols, e.p.Info().Rows, hb.size[0], hb.size[1])
		if err := e.p.Resize(hb.size[0], hb.size[1]); err == nil {
			s.reshown(e)
		}
	}
}

func (s *Server) unsubscribeAll(c *client) {
	c.mu.Lock()
	ids := make([]string, 0, len(c.subs))
	for id := range c.subs {
		ids = append(ids, id)
	}
	c.mu.Unlock()
	for _, id := range ids {
		s.unsubscribe(c, id)
	}
}
