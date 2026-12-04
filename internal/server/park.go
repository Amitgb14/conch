package server

import (
	"errors"
	"io/fs"
	"log"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/BurntSushi/toml"

	"github.com/Amitgb14/conch/internal/accounts"
	"github.com/Amitgb14/conch/internal/adapter"
	"github.com/Amitgb14/conch/internal/config"
	"github.com/Amitgb14/conch/internal/proto"
)

// Parking an idle agent (CapAgentPark). An agent sitting idle still holds
// what it took to run — 150 to 350 MB for a Claude Code, measured on a
// real Mac with two dozen of them — and most agents in a day's tree are
// idle. With [agents] park on, one idle for park_after minutes has its
// program replaced, in the same pane (start, takeOver), by a placeholder
// that shows its last screen and holds next to nothing; the pane keeps
// its id, row, tab, name and team, so everything that addresses it still
// does. It comes back the way a switch does, resuming its own
// conversation in the same pane, when somebody opens the pane or sends it
// anything, and what was sent meanwhile waits for it to be ready.
//
// Only an agent that can be brought back exactly is parked: one whose
// session id is known and whose agent resumes by id. An agent waiting on
// a question, running background commands or subagents, or listening on
// a port is doing something a restart would end, and is left alone.

// parkTick is how often agents are looked at for parking, and parkMinute
// what park_after counts in: a minute, but for tests.
var (
	parkTick   = 30 * time.Second
	parkMinute = time.Minute
)

// wakeLookDelay is how long a pane must stay open before opening it wakes
// its agent: the TUI previews each row the cursor crosses, and walking
// down the tree is not asking for every agent on the way.
var wakeLookDelay = time.Second

// wakeReadyWait is how long a woken agent has to be ready for what was
// sent while it woke; wakePoll how often it is looked at meanwhile.
var (
	wakeReadyWait = 2 * time.Minute
	wakePoll      = 500 * time.Millisecond
)

// parkedScreenEnv carries the last screen to the placeholder.
const parkedScreenEnv = "CONCH_PARKED_SCREEN"

// parkedNote is the line under the last screen.
const parkedNote = "parked to save memory: open or type here to resume it"

// parkedModesOff turns off what the agent asked of the terminal and a
// sleep has no use for: mouse reports (every encoding), focus events and
// bracketed paste. A client drawing the raw stream (Conch.app's Ghostty)
// keeps the modes the agent set until something says otherwise, and went
// on sending each move of the pointer, which the placeholder's tty echoed
// as ^[[<35;12;34M across its screen.
const parkedModesOff = `\033[?1000l\033[?1002l\033[?1003l\033[?1005l\033[?1006l\033[?1015l\033[?1004l\033[?2004l`

// parkedCommand is the placeholder: the last screen, the note, and a
// sleep that takes about a megabyte. It is /bin/sh, not the person's
// shell, so nothing of theirs runs and the screen is printed as it was.
// Its tty echoes nothing, so whatever does reach it stays off the screen.
func parkedCommand() []string {
	script := `stty -echo 2>/dev/null; printf '` + parkedModesOff + `\033[?25l%s\n\n\033[2m— ` + parkedNote + ` —\033[0m' "$` + parkedScreenEnv + `"; unset ` + parkedScreenEnv + `; exec sleep 2147483647`
	return []string{"/bin/sh", "-c", script}
}

// parkedScreen is the part of the last screen the placeholder has room
// for under its note.
func parkedScreen(lines []string, rows int) string {
	lines = lastScreen(lines)
	if keep := max(rows-3, 0); len(lines) > keep {
		lines = lines[len(lines)-keep:]
	}
	return strings.Join(lines, "\n")
}

// held is something sent to a parked or waking agent, kept until it is
// ready: a message for agent.prompt, or what was typed.
type held struct {
	prompt string
	text   string
	paste  bool
	keys   []string
}

func (h held) empty() bool { return h.prompt == "" && h.text == "" && len(h.keys) == 0 }

// parker is the agents waking and what waits for them, by pane id. Its
// times are the variables above as the server started, which is when a
// test sets them.
type parker struct {
	tick, minute, look, ready, poll time.Duration

	mu     sync.Mutex
	waking map[string]*wakeQueue
}

type wakeQueue struct {
	items   []held
	prompts int // messages queued so far, which name their turns
}

func newParker() *parker {
	return &parker{tick: parkTick, minute: parkMinute, look: wakeLookDelay, ready: wakeReadyWait, poll: wakePoll,
		waking: map[string]*wakeQueue{}}
}

// parkIdle reads [agents] park and park_after: 0 when parking is off, or
// when config.toml cannot be read — parking on a guess ends programs.
func (s *Server) parkIdle() time.Duration {
	var cfg config.Config
	if _, err := toml.DecodeFile(filepath.Join(s.configDir, "config.toml"), &cfg); err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			log.Printf("park: config.toml: %v", err)
		}
		return 0
	}
	return time.Duration(cfg.Agents.ParkMinutes()) * s.parker.minute
}

// watchParking parks the agents idle long enough, while parking is on.
func (s *Server) watchParking() {
	t := time.NewTicker(s.parker.tick)
	defer t.Stop()
	for {
		select {
		case <-s.quit:
			return
		case <-t.C:
		}
		if idle := s.parkIdle(); idle > 0 {
			s.lookForParking(time.Now(), idle)
		}
	}
}

func (s *Server) lookForParking(now time.Time, idle time.Duration) {
	s.mu.Lock()
	entries := make([]*entry, 0, len(s.panes))
	for _, e := range s.panes {
		entries = append(entries, e)
	}
	s.mu.Unlock()
	for _, e := range entries {
		if why := s.unparkable(e, now, idle); why != "" {
			continue
		}
		if perr := s.park(e); perr != nil {
			log.Printf("park: %s: %s", e.p.ID(), perr.Message)
		}
	}
}

// unparkable says why e's agent is not to be parked now, or "".
func (s *Server) unparkable(e *entry, now time.Time, idle time.Duration) string {
	info := e.info()
	a := info.Agent
	switch {
	case info.Parked != nil:
		return "parked already"
	case info.Chat:
		// Its program is conch chat, which a plain resume would not
		// bring back.
		return "a chat session"
	case info.State != proto.PaneRunning || a == nil:
		return "no agent running"
	case a.State != proto.AgentIdle && a.State != proto.AgentDone:
		return "not idle"
	case a.Background > 0 || len(a.Jobs) > 0:
		return "background commands running"
	case len(a.Subagents) > 0:
		return "subagents running"
	case len(info.Listening) > 0:
		return "listening on a port"
	case proto.IsTriager(info):
		return "a triage"
	case a.SessionID == "" || !adapter.SessionIDOK(a.SessionID):
		return "no session to resume"
	}
	ad, ok := s.registry().Get(a.Name)
	if !ok || !strings.Contains(ad.ResumeArgs(a.SessionID), a.SessionID) {
		return "cannot be resumed by its session"
	}
	if _, ok := s.switcher.get(info.ID); ok {
		return "a switch is waiting"
	}
	if _, ok := s.mover.get(info.ID); ok {
		return "a move is waiting"
	}
	s.parker.mu.Lock()
	_, waking := s.parker.waking[info.ID]
	s.parker.mu.Unlock()
	if waking {
		return "waking"
	}
	e.mu.Lock()
	last := e.lastInput
	e.mu.Unlock()
	if a.Since.After(last) {
		last = a.Since
	}
	if now.Sub(last) < idle {
		return "not idle long enough"
	}
	return ""
}

// park puts the placeholder in e's place.
func (s *Server) park(e *entry) *proto.Error {
	info := e.info()
	a := info.Agent
	if a == nil {
		return proto.Errorf(proto.ErrBadRequest, "%s is not running an agent", info.ID)
	}
	e.mu.Lock()
	rec := &proto.ParkedAgent{Agent: a.Name, Session: a.SessionID, Account: e.account, State: a.State, Since: time.Now(), Title: info.Title,
		Args: adapter.ModelArgs(e.agentArgs)}
	movedFrom, switchedFrom := e.movedFrom, e.switchedFrom
	e.mu.Unlock()
	_, perr := s.start(proto.PaneCreateParams{Command: parkedCommand(),
		Env: []string{parkedScreenEnv + "=" + parkedScreen(e.p.PlainLines(), info.Rows)},
		Cwd: e.dir, Name: info.Name, Cols: info.Cols, Rows: info.Rows, NoProject: info.ProjectID == ""}, e,
		func(ne *entry) {
			ne.parked, ne.account, ne.movedFrom, ne.switchedFrom = rec, e.account, movedFrom, switchedFrom
			ne.created = info.Created
			if info.CustomName {
				ne.p.Rename(info.Name)
			}
		})
	if perr != nil {
		return perr
	}
	log.Printf("park: %s parked %s (session %s), idle since %s", info.ID, a.Name, a.SessionID, a.Since.Format(time.RFC3339))
	return nil
}

// parkAgain puts an agent that was parked when the previous server went
// back in a pane of its own, parked: a reboot is no reason to start
// agents nobody was using. Its last screen went with that server.
func (s *Server) parkAgain(r agentRun) (proto.PaneInfo, *proto.Error) {
	ad, ok := s.registry().Get(r.Agent)
	if !ok {
		return proto.PaneInfo{}, proto.Errorf(proto.ErrBadRequest, "conch can't launch %q", r.Agent)
	}
	if !adapter.SessionIDOK(r.Session) || r.Session == "" || !strings.Contains(ad.ResumeArgs(r.Session), r.Session) {
		return proto.PaneInfo{}, proto.Errorf(proto.ErrBadRequest, "%q is not a session %s resumes", r.Session, r.Agent)
	}
	rec := &proto.ParkedAgent{Agent: r.Agent, Session: r.Session, Account: r.Account, Since: r.Seen}
	info, perr := s.start(proto.PaneCreateParams{Command: parkedCommand(), Env: []string{parkedScreenEnv + "="},
		Cwd: r.Dir, Name: r.Agent, Cols: autoResumeCols, Rows: autoResumeRows}, nil,
		func(ne *entry) {
			ne.parked, ne.account, ne.team = rec, r.Account, r.Team
			if r.Name != "" && r.Name != r.Agent && !proto.IsPaneID(r.Name) {
				ne.p.Rename(r.Name)
			}
		})
	if perr != nil {
		return info, perr
	}
	if e, gerr := s.get(info.ID); gerr == nil {
		info = e.info()
		s.runs.note(info, e.dir, info.Created)
	}
	log.Printf("park: %s holds %s (session %s), parked before the restart", info.ID, r.Agent, r.Session)
	return info, nil
}

// parkedOf is the agent e is parked with, or nil.
func (e *entry) parkedOf() *proto.ParkedAgent {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.parked
}

// hold keeps h for pane e when its agent is parked or waking, waking it
// if it is parked, and says whether it did — false leaves h to be sent
// as ever. turn is the turn that will answer a message held. An empty h
// only wakes.
func (s *Server) hold(e *entry, h held) (ok bool, turn int, perr *proto.Error) {
	id := e.p.ID()
	s.parker.mu.Lock()
	defer s.parker.mu.Unlock()
	// The pane as it is now: a wake that ran meanwhile put a new entry
	// in the place of the one the caller found.
	if cur, perr := s.get(id); perr == nil {
		e = cur
	}
	q, waking := s.parker.waking[id]
	if !waking {
		if e.parkedOf() == nil || !s.alive(e) {
			return false, 0, nil
		}
		if perr := s.wake(e); perr != nil {
			return true, 0, perr
		}
		q = &wakeQueue{}
		s.parker.waking[id] = q
		goSafe("deliver to "+id, func() { s.deliverWhenReady(id) })
	}
	if h.empty() {
		return true, 0, nil
	}
	q.items = append(q.items, h)
	if h.prompt != "" {
		q.prompts++
	}
	return true, q.prompts, nil
}

// wake resumes a parked agent's conversation in its pane. The caller
// holds s.parker.mu, so one pane is woken once.
func (s *Server) wake(e *entry) *proto.Error {
	pk := e.parkedOf()
	ad, ok := s.registry().Get(pk.Agent)
	if !ok {
		return proto.Errorf(proto.ErrBadRequest, "%s is parked, and conch can no longer launch %q to resume it", e.p.ID(), pk.Agent)
	}
	info := e.info()
	e.mu.Lock()
	movedFrom, switchedFrom := e.movedFrom, e.switchedFrom
	e.mu.Unlock()
	_, perr := s.start(proto.PaneCreateParams{Agent: pk.Agent, Account: accounts.Label(pk.Account), AgentArgs: strings.TrimSpace(pk.Args + " " + ad.ResumeArgs(pk.Session)),
		Cwd: e.dir, Name: info.Name, Cols: info.Cols, Rows: info.Rows, NoProject: info.ProjectID == ""}, e,
		func(ne *entry) {
			ne.movedFrom, ne.switchedFrom = movedFrom, switchedFrom
			ne.created = info.Created
			if info.CustomName {
				ne.p.Rename(info.Name)
			}
		})
	if perr != nil {
		return perr
	}
	log.Printf("park: %s woke %s (session %s) after %s parked", info.ID, pk.Agent, pk.Session, time.Since(pk.Since).Round(time.Second))
	return nil
}

// openedParked wakes e's agent, if it is parked, once c has had it open
// for wakeLookDelay.
func (s *Server) openedParked(c *client, e *entry) {
	if e.parkedOf() == nil {
		return
	}
	id := e.p.ID()
	goSafe("wake "+id+" on look", func() { s.wakeOnLook(c, id) })
}

// wakeOnLook wakes pane id's agent if client c still has it open after
// wakeLookDelay.
func (s *Server) wakeOnLook(c *client, id string) {
	select {
	case <-s.quit:
		return
	case <-time.After(s.parker.look):
	}
	c.mu.Lock()
	_, open := c.subs[id]
	c.mu.Unlock()
	if !open {
		return
	}
	e, perr := s.get(id)
	if perr != nil {
		return
	}
	if _, _, perr := s.hold(e, held{}); perr != nil {
		log.Printf("park: waking %s: %s", id, perr.Message)
	}
}

// deliverWhenReady sends what was held for pane id, in order, once its
// woken agent is ready for it.
func (s *Server) deliverWhenReady(id string) {
	ready := false
	for deadline := time.Now().Add(s.parker.ready); time.Now().Before(deadline); {
		select {
		case <-s.quit:
			return
		case <-time.After(s.parker.poll):
		}
		e, perr := s.get(id)
		if perr != nil {
			break
		}
		s.observe(e)
		if a := e.info().Agent; a != nil && (a.State == proto.AgentIdle || a.State == proto.AgentDone) {
			ready = true
			break
		}
	}
	if !ready {
		log.Printf("park: %s was not ready within %v of waking", id, s.parker.ready)
	}
	for {
		s.parker.mu.Lock()
		q := s.parker.waking[id]
		if q == nil || len(q.items) == 0 {
			delete(s.parker.waking, id)
			s.parker.mu.Unlock()
			return
		}
		h := q.items[0]
		q.items = q.items[1:]
		s.parker.mu.Unlock()
		s.deliver(id, h, ready)
	}
}

// deliver sends one thing held. What was typed goes only into an agent
// that became ready: keys typed into one still starting, or stopped on
// a question, could answer something nobody read.
func (s *Server) deliver(id string, h held, ready bool) {
	e, perr := s.get(id)
	if perr != nil {
		return
	}
	switch {
	case h.prompt != "":
		if _, perr := s.promptNow(proto.AgentPromptParams{ID: id, Text: h.prompt}); perr != nil {
			log.Printf("park: %s woke, but the message held for it was not sent: %s", id, perr.Message)
		}
	case !ready:
		log.Printf("park: %s: dropped what was typed while it woke", id)
	case h.text != "":
		_ = e.p.SendText(h.text, h.paste)
		s.userInput(e)
	case len(h.keys) > 0:
		_ = e.p.SendKeys(h.keys)
		s.userInput(e)
	}
}
