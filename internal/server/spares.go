package server

import (
	"errors"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"sync"

	"github.com/BurntSushi/toml"

	"github.com/Amitgb14/conch/internal/config"
	"github.com/Amitgb14/conch/internal/gitx"
	"github.com/Amitgb14/conch/internal/proto"
)

// Warm spares: a terminal, or an agent, kept started where the last one
// was opened, so the next one there is on screen at once. Opening a pane
// costs conch a few milliseconds; what is felt is the program's own
// start-up — a zsh reading its configuration (~0.1–0.5 s with Oh My Zsh),
// an agent loading itself (seconds) — and only starting it before it is
// asked for takes that away. [shell] warm and [agents] warm ask for them;
// none are kept otherwise.
//
// A spare is a pane started as pane.create would, then kept back: not
// listed, not announced, not watched, not parked — nobody can see it or
// reach it. A plain create of the same kind in the same folder takes it
// (adoptSpare): it is resized to the size asked for and registered, and
// the next spare is started behind it. Anything more particular — a
// prompt, a command, a chat, another account, variables — starts a pane
// of its own, since a spare was started without them. There is one spare
// of each kind; asking in another folder moves it there.
//
// An agent reports through its hooks from the moment it starts, before
// anybody has taken it, and what it says then (its session above all) is
// what conch needs afterwards: the reports are kept with the spare and
// given to the pane once it is taken, in order.

// spareKey is what a spare must match: its kind ("" for a terminal, else
// the agent) and its folder, resolved.
type spareKey struct {
	agent     string
	dir       string
	noProject bool
}

type spare struct {
	key   spareKey
	e     *entry
	theme []string // a terminal's theme variables when it was started
	taken chan struct{}
	// reports held until the pane is taken (holdReport); drained says
	// they have all been given to it, and the next go to it directly.
	reports []proto.AgentReportParams
	drained bool
	adopted bool // taken: what it reports is no longer capped
}

// spareReportsMax is the most reports kept for a spare nobody takes: an
// idle agent reports little, but nothing keeps it from more.
const spareReportsMax = 64

type spareSet struct {
	mu      sync.Mutex
	kept    map[string]*spare // by kind
	byID    map[string]*spare // kept, or taken and still draining reports
	filling map[string]bool   // kinds being started
	closed  bool
}

func newSpareSet() *spareSet {
	return &spareSet{kept: map[string]*spare{}, byID: map[string]*spare{}, filling: map[string]bool{}}
}

// spareKeyFor says which spare a create could take, and whether it is
// plain enough to take one: nothing asked of it but a kind, a folder that
// exists, a size and a name.
func spareKeyFor(cp proto.PaneCreateParams) (spareKey, bool) {
	rest := cp
	rest.Agent, rest.Cwd, rest.NoProject, rest.Cols, rest.Rows, rest.Name = "", "", false, 0, 0, ""
	if len(rest.Env) == 0 {
		rest.Env = nil
	}
	if len(rest.Command) == 0 {
		rest.Command = nil
	}
	if !reflect.DeepEqual(rest, proto.PaneCreateParams{}) {
		return spareKey{}, false
	}
	dir := cp.Cwd
	if dir == "" {
		dir, _ = os.UserHomeDir()
	}
	if st, err := os.Stat(dir); err != nil || !st.IsDir() {
		return spareKey{}, false
	}
	if r, err := filepath.EvalSymlinks(dir); err == nil {
		dir = r
	}
	return spareKey{agent: cp.Agent, dir: dir, noProject: cp.NoProject}, true
}

// warmKinds reads which spares are wanted: none when config.toml cannot
// be read, since a spare is a program nobody asked to run.
func (s *Server) warmKinds() (shell bool, agents []string) {
	var cfg config.Config
	if _, err := toml.DecodeFile(filepath.Join(s.configDir, "config.toml"), &cfg); err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			log.Printf("warm spares: config.toml: %v", err)
		}
		return false, nil
	}
	return cfg.Shell.Warm, cfg.Agents.Warm
}

func wanted(kind string, shell bool, agents []string) bool {
	if kind == "" {
		return shell
	}
	return slices.Contains(agents, kind)
}

// adoptSpare gives cp the spare it matches, registered as a new pane.
func (s *Server) adoptSpare(cp proto.PaneCreateParams) (proto.PaneInfo, bool) {
	key, ok := spareKeyFor(cp)
	if !ok {
		return proto.PaneInfo{}, false
	}
	shell, agents := s.warmKinds()
	sp := s.spares.take(key)
	if sp == nil {
		return proto.PaneInfo{}, false
	}
	if why := s.spareStale(sp, shell, agents); why != "" {
		log.Printf("warm spare %s not used: %s", sp.e.p.ID(), why)
		s.spares.forget(sp)
		s.closeSpare(sp)
		return proto.PaneInfo{}, false
	}
	e := sp.e
	if cp.Name != "" {
		e.p.Rename(gitx.Printable(cp.Name))
	}
	if now := e.p.Info(); cp.Cols > 0 && cp.Rows > 0 && (cp.Cols != now.Cols || cp.Rows != now.Rows) {
		_ = e.p.Resize(cp.Cols, cp.Rows)
	}
	close(sp.taken)
	s.register(e)
	// What the agent reported while it waited, in order; a report that
	// comes meanwhile waits behind them.
	for {
		rs := s.spares.drain(sp)
		if rs == nil {
			break
		}
		for _, rp := range rs {
			s.report(e, rp)
		}
	}
	log.Printf("pane %s created from a warm spare: %s in %s", e.p.ID(), spareKind(key.agent), key.dir)
	return e.info(), true
}

// spareStale says why a spare must not be taken after all: no longer
// wanted, its program gone, or started with what a pane started now would
// not be — another account, another terminal theme.
func (s *Server) spareStale(sp *spare, shell bool, agents []string) string {
	select {
	case <-sp.e.p.Done():
		return "its program ended"
	default:
	}
	if !wanted(sp.key.agent, shell, agents) {
		return "no longer asked for"
	}
	if sp.key.agent != "" {
		acct, perr := s.chooseAccount(sp.key.agent, "", sp.key.dir)
		if perr != nil {
			return perr.Message
		}
		sp.e.mu.Lock()
		was := sp.e.account
		sp.e.mu.Unlock()
		if acct.Account != was {
			return "another account is chosen now"
		}
		return ""
	}
	if !slices.Equal(sp.theme, s.shellThemeEnv("")) {
		return "the terminal theme changed"
	}
	return ""
}

func spareKind(agent string) string {
	if agent == "" {
		return "terminal"
	}
	return agent
}

// refillSpare starts the spare behind a pane just made from cp, when its
// kind is kept warm: in its folder, at its size. In the background, so
// the create that asked is answered first.
func (s *Server) refillSpare(cp proto.PaneCreateParams) {
	key, ok := spareKeyFor(cp)
	if !ok {
		return
	}
	goSafe("warm spare", func() { s.fillSpare(key, cp.Cwd, cp.Cols, cp.Rows) })
}

func (s *Server) fillSpare(key spareKey, cwd string, cols, rows int) {
	shell, agents := s.warmKinds()
	for _, sp := range s.spares.unwanted(func(kind string) bool { return wanted(kind, shell, agents) }) {
		s.closeSpare(sp)
	}
	if !wanted(key.agent, shell, agents) {
		return
	}
	old, ok := s.spares.startFill(key)
	if old != nil {
		s.closeSpare(old) // kept for another folder: it moves here
	}
	if !ok {
		return // there already, or being started
	}
	defer s.spares.endFill(key.agent)
	cp := proto.PaneCreateParams{Agent: key.agent, Cwd: cwd, NoProject: key.noProject, Cols: cols, Rows: rows}
	var theme []string
	if key.agent == "" {
		theme = s.shellThemeEnv("")
	}
	e, _, _, perr := s.launch(cp, nil)
	if perr != nil {
		log.Printf("warm spare %s in %s: %s", spareKind(key.agent), key.dir, perr.Message)
		return
	}
	sp := &spare{key: key, e: e, theme: theme, taken: make(chan struct{})}
	if !s.spares.keep(sp) {
		s.closeSpare(sp) // the server is stopping
		return
	}
	log.Printf("pane %s kept as a warm spare: %s in %s", e.p.ID(), spareKind(key.agent), key.dir)
	goSafe("warm spare "+e.p.ID(), func() {
		select {
		case <-e.p.Done():
			if s.spares.forget(sp) {
				log.Printf("warm spare %s ended before it was used", e.p.ID())
				s.tokens.dropPane(e.p.ID())
			}
		case <-sp.taken:
		}
	})
}

// closeSpare ends a spare's program; nobody ever saw it.
func (s *Server) closeSpare(sp *spare) {
	id := sp.e.p.ID()
	go func() {
		sp.e.p.Close()
		s.tokens.dropPane(id)
	}()
}

// closeSpares ends every spare and keeps no more: the server is stopping.
func (s *Server) closeSpares() {
	for _, sp := range s.spares.closeAll(true) {
		s.closeSpare(sp)
	}
}

// dropSpares ends every spare before a reload: a spare is not carried
// across, nobody having seen it. Spares are kept again afterwards — by the
// new server, or by this one if the reload fails.
func (s *Server) dropSpares() {
	for _, sp := range s.spares.closeAll(false) {
		s.closeSpare(sp)
	}
}

// holdReport keeps a report from a spare nobody has taken, or one taken
// whose earlier reports are still being given to it. False: not a spare's.
func (s *Server) holdReport(rp proto.AgentReportParams) bool {
	return s.spares.hold(rp)
}

// take removes the spare matching key, for adoption; nil if there is none.
func (ss *spareSet) take(key spareKey) *spare {
	ss.mu.Lock()
	defer ss.mu.Unlock()
	sp := ss.kept[key.agent]
	if sp == nil || sp.key != key {
		return nil
	}
	delete(ss.kept, key.agent)
	sp.adopted = true
	return sp // still in byID until its reports are drained
}

// drain hands over the reports held for a taken spare; nil when there are
// none left, after which reports go to the pane itself.
func (ss *spareSet) drain(sp *spare) []proto.AgentReportParams {
	ss.mu.Lock()
	defer ss.mu.Unlock()
	rs := sp.reports
	sp.reports = nil
	if len(rs) == 0 {
		sp.drained = true
		delete(ss.byID, sp.e.p.ID())
		return nil
	}
	return rs
}

func (ss *spareSet) hold(rp proto.AgentReportParams) bool {
	ss.mu.Lock()
	defer ss.mu.Unlock()
	sp := ss.byID[rp.ID]
	if sp == nil || sp.drained {
		return false
	}
	if sp.adopted || len(sp.reports) < spareReportsMax {
		sp.reports = append(sp.reports, rp)
	}
	return true
}

// forget drops a spare that is not going to be used; false if it had been
// taken or dropped already.
func (ss *spareSet) forget(sp *spare) bool {
	ss.mu.Lock()
	defer ss.mu.Unlock()
	id := sp.e.p.ID()
	if ss.byID[id] != sp {
		return false
	}
	delete(ss.byID, id)
	if ss.kept[sp.key.agent] == sp {
		delete(ss.kept, sp.key.agent)
	}
	return true
}

// startFill claims the starting of key's spare. It says no when one is
// kept there already or being started, and hands back a spare of the same
// kind kept for another folder, to be closed.
func (ss *spareSet) startFill(key spareKey) (old *spare, ok bool) {
	ss.mu.Lock()
	defer ss.mu.Unlock()
	if ss.closed || ss.filling[key.agent] {
		return nil, false
	}
	if sp := ss.kept[key.agent]; sp != nil {
		if sp.key == key {
			return nil, false
		}
		delete(ss.kept, key.agent)
		delete(ss.byID, sp.e.p.ID())
		old = sp
	}
	ss.filling[key.agent] = true
	return old, true
}

func (ss *spareSet) endFill(kind string) {
	ss.mu.Lock()
	delete(ss.filling, kind)
	ss.mu.Unlock()
}

// keep puts a started spare where a create can take it; false once the
// set is closed.
func (ss *spareSet) keep(sp *spare) bool {
	ss.mu.Lock()
	defer ss.mu.Unlock()
	if ss.closed {
		return false
	}
	ss.kept[sp.key.agent] = sp
	ss.byID[sp.e.p.ID()] = sp
	return true
}

// unwanted removes the spares of kinds no longer asked for.
func (ss *spareSet) unwanted(want func(kind string) bool) []*spare {
	ss.mu.Lock()
	defer ss.mu.Unlock()
	var out []*spare
	for kind, sp := range ss.kept {
		if !want(kind) {
			delete(ss.kept, kind)
			delete(ss.byID, sp.e.p.ID())
			out = append(out, sp)
		}
	}
	return out
}

func (ss *spareSet) closeAll(forGood bool) []*spare {
	ss.mu.Lock()
	defer ss.mu.Unlock()
	ss.closed = ss.closed || forGood
	var out []*spare
	for _, sp := range ss.kept {
		out = append(out, sp)
	}
	ss.kept = map[string]*spare{}
	ss.byID = map[string]*spare{}
	return out
}

// ids lists the kept spares' panes, for tests and the log.
func (ss *spareSet) ids() []string {
	ss.mu.Lock()
	defer ss.mu.Unlock()
	var out []string
	for _, sp := range ss.kept {
		out = append(out, sp.e.p.ID())
	}
	slices.Sort(out)
	return out
}
