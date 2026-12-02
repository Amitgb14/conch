package server

import (
	"context"
	"fmt"
	"log"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/Amitgb14/conch/internal/accounts"
	"github.com/Amitgb14/conch/internal/adapter"
	"github.com/Amitgb14/conch/internal/chat"
	"github.com/Amitgb14/conch/internal/gitx"
	"github.com/Amitgb14/conch/internal/proto"
	"github.com/Amitgb14/conch/internal/sessions"
)

// Switching a running agent's conversation to another agent, in the same
// pane (CapAgentSwitch, #352). It is the account move's way (accountmove.go)
// with a translation in the middle: never mid-turn, waiting for the turn
// to end and for background commands; then the conversation is written as
// a session of the target's own (sessions.ClaudeWriter, CodexWriter,
// GeminiWriter, QwenWriter) — tried in a scratch home and read back
// first — the target started in the pane's place resuming it, and sent
// "continue". Where conch writes no
// sessions for the target, or the trial reads back wrong, the target gets
// the Markdown handoff for its first message instead, and the result says
// why. The source session is only read, so switching back always works.
//
// Unlike a move, the pane stays: the new program takes the same id
// (start, takeOver), so every client keeps it in its tab and row.

// switchesDir is where the records of what each switch wrote are kept,
// for agent.switch.undo.
func (s *Server) switchesDir() string { return filepath.Join(s.configDir, "switches") }

// pendingSwitch is a switch waiting for its moment.
type pendingSwitch struct {
	params proto.AgentSwitchParams
	from   string
	// jobsFrom is when the agent was first seen done with its turn but
	// with background commands running.
	jobsFrom time.Time
}

// switcher holds the switches waiting for a turn to end, or for
// background commands.
type switcher struct {
	tick, jobWait time.Duration

	mu      sync.Mutex
	pending map[string]*pendingSwitch
	// busy is the panes a switch is being made in now: reading,
	// writing and restarting take seconds, and a second switch in that
	// time — another client, a retry, the countdown — started an agent
	// of its own and left the first one running with no pane.
	busy map[string]bool
}

func newSwitcher() *switcher {
	return &switcher{tick: moveTick, jobWait: moveJobWait, pending: map[string]*pendingSwitch{}, busy: map[string]bool{}}
}

// claim marks a switch under way in pane, or says one is already.
func (w *switcher) claim(pane string) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.busy[pane] {
		return false
	}
	w.busy[pane] = true
	return true
}

func (w *switcher) release(pane string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	delete(w.busy, pane)
}

func (w *switcher) set(p proto.AgentSwitchParams, from string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.pending[p.ID] = &pendingSwitch{params: p, from: from}
}

// restore takes back a switch that was waiting when the server reloaded.
func (w *switcher) restore(p proto.AgentSwitchParams) { w.set(p, "") }

func (w *switcher) get(id string) (pendingSwitch, bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	sw, ok := w.pending[id]
	if !ok {
		return pendingSwitch{}, false
	}
	return *sw, true
}

func (w *switcher) forget(id string) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	_, ok := w.pending[id]
	delete(w.pending, id)
	return ok
}

// waitedForJobs says how long the switch has waited on background
// commands, starting the clock at the first ask.
func (w *switcher) waitedForJobs(id string, now time.Time) time.Duration {
	w.mu.Lock()
	defer w.mu.Unlock()
	sw, ok := w.pending[id]
	if !ok {
		return 0
	}
	if sw.jobsFrom.IsZero() {
		sw.jobsFrom = now
	}
	return now.Sub(sw.jobsFrom)
}

func (w *switcher) all() []pendingSwitch {
	w.mu.Lock()
	defer w.mu.Unlock()
	out := make([]pendingSwitch, 0, len(w.pending))
	for _, sw := range w.pending {
		out = append(out, *sw)
	}
	return out
}

// paneAgent is the agent running in a pane, or the one it was started to
// run before it is seen.
func paneAgent(e *entry, info proto.PaneInfo) string {
	if info.Agent != nil && info.Agent.Name != "" {
		return info.Agent.Name
	}
	return e.launched
}

// midTurn is why the agent cannot be switched now, or "". A Chat
// session's chat says so the moment its turn ends; its hooks say it
// seconds later.
func (s *Server) midTurn(info proto.PaneInfo) string {
	if info.Chat {
		if r := s.chats.room(info.ID, false); r != nil {
			r.mu.Lock()
			st, sent := r.state.State, r.sent
			r.mu.Unlock()
			switch {
			case st == proto.ChatBlocked:
				return "it is waiting on a question: answer it first"
			case st == proto.ChatWorking || sent:
				return "it is working"
			}
			return ""
		}
	}
	return midTurn(info)
}

// midTurn is why the agent cannot be switched now, or "", by its hooks.
func midTurn(info proto.PaneInfo) string {
	if info.Agent == nil {
		return ""
	}
	switch info.Agent.State {
	case proto.AgentWorking:
		return "it is working"
	case proto.AgentBlocked:
		return "it is waiting on a question: answer it first"
	}
	return ""
}

// switchPlan is what a switch would carry, read from the session now.
type switchPlan struct {
	session  sessions.Session
	conv     sessions.Conversation // whole, for the handoff
	fit      sessions.Conversation // fitted to the target's context
	crossing sessions.Crossing
	native   bool
	why      string // why not native
}

// accountEnv is env with the variables that start agent on account.
func (s *Server) accountEnv(env sessions.Env, agent, account string) sessions.Env {
	ch := accounts.Choice{Account: account}
	if account != "" {
		a, ok := s.accountBook().Get(agent, account)
		if !ok {
			return env
		}
		ch.Dir, ch.KeyEnv = a.Dir, a.KeyEnv
	}
	over := map[string]string{}
	for _, kv := range ch.Env(agent) {
		k, v, _ := strings.Cut(kv, "=")
		over[k] = v
	}
	if len(over) == 0 {
		return env
	}
	base := env.Getenv
	env.Getenv = func(k string) string {
		if v, ok := over[k]; ok {
			return v
		}
		if base == nil {
			return ""
		}
		return base(k)
	}
	return env
}

// paneSession is the saved session of the agent running in a pane: the
// one its hooks named, found in the account it runs on.
func (s *Server) paneSession(e *entry, info proto.PaneInfo, agent string) (sessions.Session, *proto.Error) {
	id := ""
	if info.Agent != nil {
		id = info.Agent.SessionID
	}
	// A Chat session's host names its conversation itself.
	if id == "" && info.Chat {
		if r := s.chats.room(info.ID, false); r != nil {
			r.mu.Lock()
			id = r.state.Session
			r.mu.Unlock()
		}
	}
	env := s.accountEnv(s.sessionEnv(), agent, e.accountName())
	e.evalMu.Lock()
	tr := e.transcript
	e.evalMu.Unlock()
	switch {
	case agent == "claude" && tr != nil:
		sid := strings.TrimSuffix(filepath.Base(tr.Path()), ".jsonl")
		return sessions.Session{Agent: agent, ID: sid, Path: tr.Path(), Dir: e.dir, Branch: info.Branch, Title: info.Title}, nil
	case agent == "codex" && id != "":
		if path := sessions.CodexRollout(env, id); path != "" {
			return sessions.Session{Agent: agent, ID: id, Path: path, Dir: e.dir, Branch: info.Branch, Title: info.Title}, nil
		}
	}
	if id != "" {
		for _, f := range sessions.List(env, []string{e.dir}, 0) {
			if f.Agent == agent && f.ID == id {
				return f, nil
			}
		}
	}
	return sessions.Session{}, proto.Errorf(proto.ErrBadRequest,
		"conch has not seen %s's conversation in %s yet: try again after its next reply", sessions.AgentName(agent), info.ID)
}

// planSwitch reads the pane's conversation and says how it would cross.
func (s *Server) planSwitch(e *entry, info proto.PaneInfo, from string, p proto.AgentSwitchParams) (switchPlan, *proto.Error) {
	var pl switchPlan
	sess, perr := s.paneSession(e, info, from)
	if perr != nil {
		return pl, perr
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	conv, err := sessions.ReadConversation(ctx, s.sessionEnv(), sess)
	if err != nil {
		return pl, proto.Errorf(proto.ErrBadRequest, "reading %s's conversation: %v", sessions.AgentName(from), err)
	}
	if !conv.HasMessages() {
		return pl, proto.Errorf(proto.ErrBadRequest, "nothing has been said in %s yet: there is no conversation to switch", info.ID)
	}
	if conv.Session.Title == "" {
		conv.Session.Title = info.Title
	}
	pl.session, pl.conv = sess, conv
	pl.fit, pl.crossing = sessions.Measure(conv, sessions.SwitchBudget)
	switch {
	case p.Handoff:
		pl.why = "a handoff was asked for"
	case sessions.WriterFor(p.To, sessions.Env{}) == nil:
		pl.why = fmt.Sprintf("conch does not write %s's sessions", sessions.AgentName(p.To))
	default:
		pl.native = true
	}
	return pl, nil
}

// switchTo is how a conversation would be switched to ad: as a session of
// its own, as the handoff document, or not at all — what planSwitch and
// switchAgent decide, said ahead for a client's menu.
func switchTo(ad adapter.Adapter) string {
	switch {
	case sessions.WriterFor(ad.Name(), sessions.Env{}) != nil:
		return proto.SwitchNative
	case !canPrompt(ad):
		return proto.SwitchNever
	}
	return proto.SwitchHandoff
}

func canPrompt(ad adapter.Adapter) bool {
	cp, ok := ad.(interface{ CanPrompt() bool })
	return !ok || cp.CanPrompt()
}

func crossingOf(c sessions.Crossing) *proto.SwitchCrossing {
	return &proto.SwitchCrossing{Messages: c.Messages, Commands: c.Commands, Notes: c.Notes, Shortened: c.Shortened,
		Fits: c.Fits, Bytes: c.Bytes, Plan: c.Plan, Left: c.Left}
}

// switchAgent is agent.switch.
func (s *Server) switchAgent(p proto.AgentSwitchParams) (proto.AgentSwitchResult, *proto.Error) {
	e, perr := s.get(p.ID)
	if perr != nil {
		return proto.AgentSwitchResult{}, perr
	}
	s.observe(e)
	info := e.info()
	from := paneAgent(e, info)
	res := proto.AgentSwitchResult{Pane: info, From: from, To: p.To}
	switch {
	case info.State != proto.PaneRunning:
		return res, proto.Errorf(proto.ErrBadRequest, "%s has exited: resume its session instead", p.ID)
	case info.Parked != nil:
		return res, proto.Errorf(proto.ErrBadRequest, "%s is parked: open it or send it a message to wake it first", p.ID)
	case from == "":
		return res, proto.Errorf(proto.ErrBadRequest, "%s is not running an agent", p.ID)
	case p.To == "":
		return res, proto.Errorf(proto.ErrBadRequest, "agent.switch needs the agent to switch to")
	case p.To == from:
		return res, proto.Errorf(proto.ErrBadRequest, "%s is running %s already", p.ID, sessions.AgentName(from))
	}
	ad, ok := s.registry().Get(p.To)
	if !ok {
		return res, proto.Errorf(proto.ErrBadRequest, "conch can't launch %q", p.To)
	}
	if perr := s.notInstalled(ad); perr != nil {
		return res, perr
	}
	// A Chat session stays one: the agent it goes to has to be one conch
	// speaks to, or the pane would become a terminal under the person.
	if info.Chat {
		if b, why := adapter.ChatBackend(ad); b == "" {
			return res, proto.Errorf(proto.ErrBadRequest, "%s: switch it in a terminal session instead", why)
		}
	}
	pl, perr := s.planSwitch(e, info, from, p)
	if perr != nil {
		return res, perr
	}
	res.FromSession, res.Crossing = pl.session.ID, crossingOf(pl.crossing)
	res.Crossed, res.Why = proto.SwitchNative, pl.why
	if !pl.native {
		res.Crossed = proto.SwitchHandoff
		if cp, ok := ad.(interface{ CanPrompt() bool }); ok && !cp.CanPrompt() {
			// The handoff is a first message, which this agent cannot be
			// given: refused rather than started with nothing.
			return res, proto.Errorf(proto.ErrBadRequest,
				"%s cannot be given a first message, so a conversation cannot be handed to it", ad.Label())
		}
	}
	if p.Preview {
		res.Preview = true
		return res, nil
	}
	// A switch asked for by hand takes the place of one offered at a plan
	// limit, so the offer's countdown cannot make a second.
	if p.Reason != "limit" {
		if _, offered := s.mover.takeOffer(p.ID); offered {
			s.mover.hold(p.ID)
		}
	}
	var waits []string
	if why := s.midTurn(info); why != "" {
		if p.Now {
			return res, proto.Errorf(proto.ErrBadRequest, "%s is mid-turn (%s): switch it when its turn ends, or leave out -now to wait for that", p.ID, why)
		}
		waits = append(waits, "the turn to end")
	}
	if jobs := jobCommands(info); len(jobs) > 0 && !p.Now {
		waits = append(waits, fmt.Sprintf("%d background command(s), up to %v: %s", len(jobs), s.switcher.jobWait, strings.Join(jobs, "; ")))
	}
	if len(waits) > 0 {
		if info.Chat {
			s.chats.holdQueue(p.ID, true)
		}
		s.switcher.set(p, from)
		log.Printf("switch: %s will switch from %s to %s once it has %s", p.ID, from, p.To, strings.Join(waits, " and "))
		s.broadcast(proto.EventAgentSwitching, proto.AgentSwitching{Pane: p.ID, From: from, To: p.To, Waits: waits})
		res.Pending, res.Waits = true, waits
		return res, nil
	}
	s.switcher.forget(p.ID)
	return s.makeSwitch(e, p)
}

// makeSwitch switches the pane now: read, written, restarted.
func (s *Server) makeSwitch(e *entry, p proto.AgentSwitchParams) (proto.AgentSwitchResult, *proto.Error) {
	info := e.info()
	from := paneAgent(e, info)
	res := proto.AgentSwitchResult{Pane: info, From: from, To: p.To}
	if !s.switcher.claim(p.ID) {
		return res, proto.Errorf(proto.ErrBadRequest, "%s is being switched already: wait for that switch to finish", p.ID)
	}
	defer s.switcher.release(p.ID)
	// A switch that finished just before this one claimed the pane put a
	// new agent in it: this one was asked about the agent that is gone.
	if cur, perr := s.get(p.ID); perr != nil || cur != e {
		return res, proto.Errorf(proto.ErrBadRequest, "%s was switched while this switch waited: look at what runs there now and switch again if you still want to", p.ID)
	}
	if why := s.midTurn(info); why != "" {
		return res, proto.Errorf(proto.ErrBadRequest, "%s is mid-turn (%s)", p.ID, why)
	}
	ad, ok := s.registry().Get(p.To)
	if !ok {
		return res, proto.Errorf(proto.ErrBadRequest, "conch can't launch %q", p.To)
	}
	pl, perr := s.planSwitch(e, info, from, p)
	if perr != nil {
		return res, perr
	}
	res.FromSession, res.Crossing, res.Why = pl.session.ID, crossingOf(pl.crossing), pl.why
	acct, perr := s.chooseAccount(p.To, "", e.dir)
	if perr != nil {
		return res, perr
	}

	var args, prompt string
	var record *sessions.SwitchRecord
	// Going back to the agent the conversation came from: as it was —
	// its model and effort, which the switch away kept.
	var back *proto.SwitchOrigin
	if was := info.SwitchedFrom; was != nil && was.Agent == p.To {
		back = was
	}
	stamp := time.Now().UTC().Format("20060102T150405.000000000Z")
	stamp = strings.ReplaceAll(stamp, ".", "-")
	if pl.native {
		env := s.accountEnv(s.sessionEnv(), p.To, acct.Account)
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		wr, via, err := sessions.SwitchWrite(ctx, pl.conv, pl.fit, p.To, env, e.dir)
		cancel()
		res.Via = via
		if err != nil {
			pl.native, res.Why = false, err.Error()
			log.Printf("switch: %s: writing %s's session: %v; handing the document over instead", p.ID, sessions.AgentName(p.To), err)
		} else {
			rec := sessions.Record(stamp, p.ID, pl.conv, wr)
			if err := rec.Save(s.switchesDir()); err != nil {
				log.Printf("switch: %s: keeping the record of what was written: %v", p.ID, err)
			} else {
				res.Record = stamp
			}
			record = &rec
			args, res.Session = ad.ResumeArgs(wr.ID), wr.ID
			if back != nil && back.Args != "" {
				args = strings.TrimSpace(args + " " + back.Args)
			}
		}
	}
	if !pl.native {
		if cp, ok := ad.(interface{ CanPrompt() bool }); ok && !cp.CanPrompt() {
			return res, proto.Errorf(proto.ErrBadRequest,
				"%s cannot be given a first message, so a conversation cannot be handed to it (%s)", ad.Label(), res.Why)
		}
		path, err := writeHandoff(e.dir, pl.session, sessions.Handoff(pl.conv))
		if err != nil {
			return res, proto.Errorf(proto.ErrInternal, "write the conversation: %v", err)
		}
		res.Document = path
		prompt = handoffPrompt(from, "", filepath.Join(handoffDir, filepath.Base(path)))
	}
	res.Crossed = proto.SwitchNative
	if !pl.native {
		res.Crossed = proto.SwitchHandoff
	}

	// The pane is shown by the same name after it: one the person gave
	// it, or the task title its agent gave it, kept as given so the new
	// agent's own title does not take its place. Only a pane known by its
	// agent's name alone takes the new agent's.
	name, keep := "", info.DisplayName()
	if info.CustomName || info.Name != from {
		name = info.Name
	}
	if !info.CustomName && keep == from {
		keep = ""
	}
	cp := proto.PaneCreateParams{Agent: p.To, Account: accounts.Label(acct.Account), AgentArgs: args, Prompt: prompt,
		Cwd: e.dir, Name: name, Cols: info.Cols, Rows: info.Rows, NoProject: info.ProjectID == ""}
	if info.Chat {
		// The same pane, still a chat: the new agent behind conch chat,
		// resuming what was written for it (or given the handoff as its
		// first message), its chat starting with everything said so far.
		cp.Chat, cp.AgentArgs = true, ""
		if pl.native {
			cp.ChatResume = res.Session
		}
		if back != nil {
			// The model the chat last ran wins over the flag it was
			// started with: it may have been changed since (/model).
			if cp.ChatModel = back.Model; cp.ChatModel == "" {
				cp.AgentArgs = back.Args
			}
		}
		if r := s.chats.room(p.ID, false); r != nil {
			r.mu.Lock()
			cp.ChatPermission = r.state.Permission
			key := r.key
			r.mu.Unlock()
			how := "the conversation carried over"
			if !pl.native {
				how = "handed over as a summary, its first message"
			}
			note := proto.ChatItem{ID: "switch-" + stamp, Kind: proto.ChatKindNote, Time: time.Now(),
				Text: "Switched from " + sessions.AgentName(from) + " to " + sessions.AgentName(p.To) + " · " + how,
				Meta: map[string]string{"switch": "true", "from": from, "to": p.To, "crossed": string(res.Crossed)}}
			if key != "" {
				s.chats.mu.Lock()
				s.chats.seeds[p.ID] = forkSeed{from: chat.Path(s.chats.dir, key), turn: math.MaxInt, agent: from, note: &note, sameTree: true}
				s.chats.mu.Unlock()
			}
		}
	}
	e.mu.Lock()
	launchedWith := e.agentArgs
	e.mu.Unlock()
	origin := &proto.SwitchOrigin{Agent: from, Session: pl.session.ID, At: time.Now(), Crossing: res.Crossing,
		Args: adapter.ModelArgs(launchedWith)}
	if r := s.chats.room(p.ID, false); info.Chat && r != nil {
		r.mu.Lock()
		origin.Model = r.state.Model
		r.mu.Unlock()
	}
	// Back to the agent it came from, by the round trip's own way: a
	// switch made after that one is a new trip, not a way back.
	if was := info.SwitchedFrom; was != nil && !was.Back && was.Agent == p.To {
		origin.Back = true
	}
	nw, perr := s.start(cp, e,
		func(ne *entry) {
			ne.switchedFrom = origin
			if keep != "" {
				ne.p.Rename(gitx.Printable(keep))
			}
		})
	if perr != nil {
		s.chats.mu.Lock()
		delete(s.chats.seeds, p.ID)
		s.chats.mu.Unlock()
		s.chats.holdQueue(p.ID, false)
		// The old agent runs on, untouched; what was written for the new
		// one goes.
		if record != nil {
			_, _, _ = record.Undo()
			sessions.RemoveSwitchRecord(s.switchesDir(), res.Record)
		}
		return res, perr
	}
	res.Pane = nw
	if p.Reason == "limit" {
		res.Reason = p.Reason
	}
	reason := p.Reason
	if reason == "" {
		reason = "hand"
	}
	log.Printf("switch: %s switched from %s to %s (%s, %s%s)", p.ID, from, p.To, reason, res.Crossed, map[bool]string{true: ": " + res.Why, false: ""}[res.Why != ""])
	s.broadcast(proto.EventAgentSwitched, res)
	// A message queued for the agent switched to carries the conversation
	// on: decided now, before it is sent and answered.
	queued := false
	if r := s.chats.room(p.ID, false); info.Chat && r != nil {
		r.mu.Lock()
		queued = len(r.queue) > 0
		r.mu.Unlock()
	}
	if pl.native && !p.NoContinue && !queued {
		if info.Chat {
			goSafe("continue after a chat's switch", func() { s.continueChatWhenReady(p.ID, p.To) })
		} else {
			s.continueLater(p.ID, "continue after a switch")
		}
	}
	return res, nil
}

// takeOver puts ne in old's place: the same id, old's clients' views moved
// to it, and old's program ended.
func (s *Server) takeOver(old, ne *entry, token string) proto.PaneInfo {
	id := old.p.ID()
	old.mu.Lock()
	lineage, team := append([]string(nil), old.lineage...), old.team
	old.mu.Unlock()
	ne.mu.Lock()
	ne.lineage, ne.team = lineage, team
	ne.mu.Unlock()

	s.mu.Lock()
	clients := make([]*client, 0, len(s.clients))
	for c := range s.clients {
		clients = append(clients, c)
	}
	s.mu.Unlock()
	// Each goes on watching it the way it was: frames, or the program's
	// own output, which a terminal like Conch.app's draws and frames are
	// not (sent frames, it froze on the old program).
	var watching, rawWatching []*client
	for _, c := range clients {
		c.mu.Lock()
		sub, ok := c.subs[id]
		c.mu.Unlock()
		if ok {
			if sub.raw {
				rawWatching = append(rawWatching, c)
			} else {
				watching = append(watching, c)
			}
			s.unsubscribe(c, id)
		}
	}
	s.mu.Lock()
	s.panes[id] = ne
	s.mu.Unlock()
	s.sshFiles.drop(id)
	s.tokens.dropPaneExcept(id, token, "")
	old.p.Close()
	for _, c := range watching {
		s.subscribe(c, ne)
	}
	for _, c := range rawWatching {
		_, _ = s.streamRaw(c, ne, true) // refused only if already subscribed, which unsubscribe ruled out
	}
	info := ne.info()
	s.broadcast(proto.EventPaneUpdated, info)
	goSafe("pane watch "+id, func() { s.watch(ne) })
	return info
}

// cancelSwitch is agent.switch.cancel.
func (s *Server) cancelSwitch(p proto.AgentSwitchCancelParams) *proto.Error {
	if _, perr := s.get(p.ID); perr != nil {
		return perr
	}
	// An offer made at a plan limit is called off the same way, and the
	// agent is not offered one again until it has worked.
	if _, offered := s.mover.offerOf(p.ID); offered {
		s.withdrawOffer(p.ID, "called off")
		s.mover.hold(p.ID)
		s.switcher.forget(p.ID)
		s.chats.holdQueue(p.ID, false)
		return nil
	}
	if !s.switcher.forget(p.ID) {
		return proto.Errorf(proto.ErrBadRequest, "%s has no switch waiting", p.ID)
	}
	s.chats.holdQueue(p.ID, false)
	log.Printf("switch: %s stays as it is (switch called off)", p.ID)
	return nil
}

// undoSwitch is agent.switch.undo.
func (s *Server) undoSwitch(p proto.AgentSwitchUndoParams) (proto.AgentSwitchUndoResult, *proto.Error) {
	if p.Record == "" {
		return proto.AgentSwitchUndoResult{}, proto.Errorf(proto.ErrBadRequest, "agent.switch.undo needs the record a switch named")
	}
	rec, err := sessions.LoadSwitchRecord(s.switchesDir(), p.Record)
	if err != nil {
		if os.IsNotExist(err) {
			return proto.AgentSwitchUndoResult{}, proto.Errorf(proto.ErrNotFound, "no switch %s", p.Record)
		}
		return proto.AgentSwitchUndoResult{}, proto.Errorf(proto.ErrInternal, "%v", err)
	}
	// A session the new agent has not written to yet still hashes as it
	// was written, so the hash alone would let undo delete the
	// conversation an agent is running on.
	if id := s.runningSwitched(rec); id != "" {
		return proto.AgentSwitchUndoResult{}, proto.Errorf(proto.ErrBadRequest,
			"%s is still running the session switch %s wrote; end it or switch it first", id, p.Record)
	}
	removed, kept, err := rec.Undo()
	res := proto.AgentSwitchUndoResult{Removed: removed, Kept: kept}
	if err != nil {
		return res, proto.Errorf(proto.ErrInternal, "%v", err)
	}
	if len(kept) == 0 {
		sessions.RemoveSwitchRecord(s.switchesDir(), p.Record)
	}
	log.Printf("switch: undid %s: %d file(s) removed, %d kept", p.Record, len(removed), len(kept))
	return res, nil
}

// runningSwitched is the running pane whose agent is on the session rec
// wrote, or "": one that reports that session, or the agent the switch
// started there, which has reported none yet.
func (s *Server) runningSwitched(rec sessions.SwitchRecord) string {
	s.mu.Lock()
	entries := make([]*entry, 0, len(s.panes))
	for _, e := range s.panes {
		entries = append(entries, e)
	}
	s.mu.Unlock()
	for _, e := range entries {
		info := e.info()
		if info.State != proto.PaneRunning || paneAgent(e, info) != rec.To {
			continue
		}
		sid := ""
		if info.Agent != nil {
			sid = info.Agent.SessionID
		}
		if sid != "" && sid == rec.ToID {
			return info.ID
		}
		if sf := info.SwitchedFrom; sid == "" && sf != nil && sf.Agent == rec.From && sf.Session == rec.FromID && (rec.Pane == "" || rec.Pane == info.ID) {
			return info.ID
		}
	}
	return ""
}

// watchSwitches makes the waiting switches whose moment has come.
func (s *Server) watchSwitches() {
	t := time.NewTicker(s.switcher.tick)
	defer t.Stop()
	for {
		select {
		case <-s.quit:
			return
		case <-t.C:
		}
		s.lookForSwitches(time.Now())
	}
}

func (s *Server) lookForSwitches(now time.Time) {
	for _, sw := range s.switcher.all() {
		p := sw.params
		e, perr := s.get(p.ID)
		if perr != nil {
			s.switcher.forget(p.ID)
			continue
		}
		s.observe(e)
		info := e.info()
		if info.State != proto.PaneRunning || paneAgent(e, info) == "" || paneAgent(e, info) == p.To {
			s.switcher.forget(p.ID)
			s.chats.holdQueue(p.ID, false)
			s.broadcast(proto.EventAgentSwitched, proto.AgentSwitchResult{Pane: info, From: sw.from, To: p.To,
				Error: "the agent is no longer running there"})
			continue
		}
		if s.midTurn(info) != "" {
			continue
		}
		if jobs := jobCommands(info); len(jobs) > 0 && s.switcher.waitedForJobs(p.ID, now) < s.switcher.jobWait {
			continue
		}
		s.switcher.forget(p.ID)
		p.Now = true // waited enough: what still runs stops with it
		if _, perr := s.makeSwitch(e, p); perr != nil {
			s.chats.holdQueue(p.ID, false) // the chat carries on with the agent it has
			log.Printf("switch: %s to %s: %s", p.ID, p.To, perr.Message)
			s.broadcast(proto.EventAgentSwitched, proto.AgentSwitchResult{Pane: info, From: paneAgent(e, info), To: p.To, Error: perr.Message})
		}
	}
}

// continueChatWhenReady sends "continue" in a chat once the agent it was
// switched to is attached and at rest: the chat's own message, so it is
// in the conversation as every other is.
func (s *Server) continueChatWhenReady(id, to string) {
	deadline := time.Now().Add(time.Minute)
	for time.Now().Before(deadline) {
		select {
		case <-s.quit:
			return
		case <-time.After(500 * time.Millisecond):
		}
		r := s.chats.room(id, false)
		if r == nil {
			continue
		}
		r.mu.Lock()
		st := r.state
		r.mu.Unlock()
		if st.Attached && st.Agent == to && st.State == proto.ChatIdle {
			r.mu.Lock()
			queued := len(r.queue) > 0 || r.sent
			r.mu.Unlock()
			if queued {
				// A message waited for the switch: it carries on, not
				// "continue".
				return
			}
			if _, perr := s.chatSend(proto.ChatSendParams{ID: id, Text: "continue", By: "conch"}); perr != nil {
				log.Printf("switch: %s switched, but continue was not sent: %s", id, perr.Message)
			}
			return
		}
	}
	log.Printf("switch: %s switched, but its chat was not ready for continue within a minute", id)
}
