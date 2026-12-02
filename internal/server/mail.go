package server

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Amitgb14/conch/internal/proto"
)

// Mail between agents (mail.v1, docs/plans/agent-mailbox.md). The server
// keeps each message in mail.json and types it into its recipient only
// when the recipient's turn has ended: never while it works, never over a
// question it asks the person, never while the person is typing in its
// pane. Everything held for one agent goes in one prompt, so five
// messages cost one turn. A reply ends the sender's wait (mail.get), and
// reaches a sender that stopped waiting as mail of its own.
//
// One goroutine delivers, so nothing is typed twice; it wakes when an
// agent's state changes (evaluate) and on a tick, which catches what no
// state change announces: a person who stopped typing, a task's worker
// starting.

const (
	mailTick = 2 * time.Second
	// mailHeldMax is how much may wait for one recipient: a looping agent
	// cannot bury another.
	mailHeldMax = 20
	// mailHourMax is how much one sender may send in an hour.
	mailHourMax = 60
	// mailWaitMax bounds how long a sender may say it waits.
	mailWaitMax = 24 * time.Hour
	// mailTypedQuiet is how long after the person last typed into a pane
	// mail stays out of it: it would land in the middle of their line.
	mailTypedQuiet = 10 * time.Second
	// mailReplyGrace gives a waiting sender time to collect a reply
	// before it is typed into it as well.
	mailReplyGrace = 5 * time.Second
	// mailKeep is how long a finished message is kept.
	mailKeep = 7 * 24 * time.Hour
	// mailStoreMax bounds the file.
	mailStoreMax = 2000
)

type mailBook struct {
	file string
	kick chan struct{}
	// deliverMu makes delivery one at a time: the loop and a person's
	// Deliver now never type into the same agent at once.
	deliverMu sync.Mutex

	mu   sync.Mutex
	next int
	mail []proto.Mail
	// sent is each sender's sends in the last hour, for mailHourMax. Not
	// saved: a restart forgives.
	sent map[string][]time.Time
	// ended is when a recipient's answering turn ("pane@turn") was first
	// seen over, so its saved conversation gets a moment to be written
	// before the screen is read instead. Not saved.
	ended map[string]time.Time
}

type mailFile struct {
	Next int          `json:"next"`
	Mail []proto.Mail `json:"mail"`
}

func loadMail(configDir string) *mailBook {
	b := &mailBook{file: filepath.Join(configDir, "mail.json"), kick: make(chan struct{}, 1), next: 1, sent: map[string][]time.Time{}, ended: map[string]time.Time{}}
	raw, err := os.ReadFile(b.file)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			log.Printf("mail: %v", err)
		}
		return b
	}
	var f mailFile
	if err := json.Unmarshal(raw, &f); err != nil {
		// A file nobody can read keeps nothing; it is moved aside rather
		// than overwritten, so what was in it can still be looked at.
		log.Printf("mail: %s: %v; moved to %s.bad", b.file, err, b.file)
		_ = os.Rename(b.file, b.file+".bad")
		return b
	}
	now := time.Now()
	for _, m := range f.Mail {
		if m.ID == "" || m.State == "" {
			continue
		}
		if m.State == proto.MailHeld && m.Unconfirmed {
			// The server stopped between typing it and saying so. Typed
			// again it could arrive twice, so it counts as delivered,
			// marked as not known to have arrived.
			m.State, m.Delivered = proto.MailDelivered, now
			m.Why = "the server stopped while typing it in; it may not have arrived"
		}
		b.mail = append(b.mail, m)
		if n := mailNumber(m.ID); n >= b.next {
			b.next = n + 1
		}
	}
	if f.Next > b.next {
		b.next = f.Next
	}
	b.compactLocked(now)
	return b
}

// mailNumber is the n of "mN", 0 for anything else.
func mailNumber(id string) int {
	n, err := strconv.Atoi(strings.TrimPrefix(id, "m"))
	if err != nil || !strings.HasPrefix(id, "m") {
		return 0
	}
	return n
}

// lastMoved is the last time anything happened to m.
func lastMoved(m proto.Mail) time.Time {
	t := m.Sent
	if m.Delivered.After(t) {
		t = m.Delivered
	}
	for _, r := range m.Replies {
		if r.At.After(t) {
			t = r.At
		}
	}
	return t
}

// compactLocked drops finished messages older than mailKeep, and the
// oldest finished ones past mailStoreMax. Open ones are always kept.
func (b *mailBook) compactLocked(now time.Time) {
	kept := b.mail[:0]
	for _, m := range b.mail {
		if m.Open() || now.Sub(lastMoved(m)) < mailKeep {
			kept = append(kept, m)
		}
	}
	b.mail = kept
	for over := len(b.mail) - mailStoreMax; over > 0; {
		i := slices.IndexFunc(b.mail, func(m proto.Mail) bool { return !m.Open() })
		if i < 0 {
			break
		}
		b.mail = append(b.mail[:i], b.mail[i+1:]...)
		over--
	}
}

func (b *mailBook) saveLocked() {
	raw, _ := json.MarshalIndent(mailFile{Next: b.next, Mail: b.mail}, "", "  ")
	tmp := b.file + ".tmp"
	if err := os.WriteFile(tmp, append(raw, '\n'), 0o600); err != nil {
		log.Printf("mail: save: %v", err)
		return
	}
	if err := os.Rename(tmp, b.file); err != nil {
		log.Printf("mail: save: %v", err)
	}
}

func (b *mailBook) wake() {
	if b == nil {
		return
	}
	select {
	case b.kick <- struct{}{}:
	default:
	}
}

// findLocked is the index of message id, or -1.
func (b *mailBook) findLocked(id string) int {
	return slices.IndexFunc(b.mail, func(m proto.Mail) bool { return m.ID == id })
}

func (b *mailBook) get(id string) (proto.Mail, *proto.Error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	i := b.findLocked(strings.TrimSpace(id))
	if i < 0 {
		return proto.Mail{}, proto.Errorf(proto.ErrNotFound, "no message %q", id)
	}
	return b.mail[i], nil
}

// change applies fn to message id under the lock, saves, and tells every
// client. fn's error leaves the message as it was.
func (s *Server) mailChange(id string, fn func(m *proto.Mail) *proto.Error) (proto.Mail, *proto.Error) {
	b := s.mail
	b.mu.Lock()
	i := b.findLocked(strings.TrimSpace(id))
	if i < 0 {
		b.mu.Unlock()
		return proto.Mail{}, proto.Errorf(proto.ErrNotFound, "no message %q", id)
	}
	m := b.mail[i]
	if perr := fn(&m); perr != nil {
		b.mu.Unlock()
		return proto.Mail{}, perr
	}
	b.mail[i] = m
	b.saveLocked()
	b.mu.Unlock()
	s.broadcast(proto.EventMailChanged, m)
	return m, nil
}

// mailText is a message as it is kept: valid UTF-8, trimmed, within the
// limit. What is typed is cleaned again on the way in (promptText).
func mailText(text, what string) (string, *proto.Error) {
	text = strings.TrimSpace(strings.ToValidUTF8(text, "\uFFFD"))
	if strings.TrimSpace(promptText(text)) == "" {
		return "", proto.Errorf(proto.ErrBadRequest, "%s is empty", what)
	}
	if len(text) > proto.MailMaxText {
		return "", proto.Errorf(proto.ErrBadRequest, "%s is %d KB; the most is %d KB: write it to a file and send its path", what, (len(text)+1023)/1024, proto.MailMaxText/1024)
	}
	return text, nil
}

// mailSender is who a connection sends as: the agent in its pane, else
// the person. A script in a terminal pane is the person too: nothing
// there could take a reply.
func (s *Server) mailSender(c *client) (pane string, info proto.PaneInfo) {
	if c == nil {
		return "", info
	}
	id := c.paneID()
	if id == "" {
		return "", info
	}
	e, perr := s.get(id)
	if perr != nil {
		return "", info
	}
	info = e.info()
	if info.State != proto.PaneRunning || info.Agent == nil {
		return "", proto.PaneInfo{}
	}
	return id, info
}

// mailLabel names a pane for a reader: "api (codex · task api, p7)", or
// "p7 (codex)" when nobody named it.
func (s *Server) mailLabel(info proto.PaneInfo) string {
	var what []string
	if info.Agent != nil {
		what = append(what, info.Agent.Name)
	}
	if _, t, ok := s.runOfWorker(info); ok {
		what = append(what, "task "+t.ID)
	}
	kind := strings.Join(what, " · ")
	// A name somebody gave it; the one it has by default is its program.
	if info.CustomName && info.Name != "" && info.Name != info.ID {
		if kind != "" {
			kind += ", "
		}
		return info.Name + " (" + kind + info.ID + ")"
	}
	if kind == "" {
		return info.ID
	}
	return info.ID + " (" + kind + ")"
}

// runOfWorker is the run and task whose worker info is.
func (s *Server) runOfWorker(info proto.PaneInfo) (proto.Run, proto.RunTask, bool) {
	if s.graph == nil || info.ID == "" {
		return proto.Run{}, proto.RunTask{}, false
	}
	for _, r := range s.graph.list().Runs {
		for _, t := range r.Tasks {
			if isWorker(t, info) {
				return r, t, true
			}
		}
	}
	return proto.Run{}, proto.RunTask{}, false
}

// runOf is the run info works in: as a task's worker, or as the run's
// coordinator.
func (s *Server) runOf(info proto.PaneInfo) (proto.Run, bool) {
	if r, _, ok := s.runOfWorker(info); ok {
		return r, true
	}
	if s.graph == nil || info.ID == "" {
		return proto.Run{}, false
	}
	for _, r := range s.graph.list().Runs {
		if r.Coordinator == info.ID {
			return r, true
		}
	}
	return proto.Run{}, false
}

// sameRun says whether from and pane work in one run, as its coordinator
// or a task's worker: a run's agents may always mail each other, which is
// the one way mail reaches past what an agent could prompt.
func (s *Server) sameRun(from proto.PaneInfo, pane string) bool {
	r, ok := s.runOf(from)
	if !ok {
		return false
	}
	e, perr := s.get(pane)
	if perr != nil {
		return false
	}
	other, ok := s.runOf(e.info())
	return ok && other.ID == r.ID
}

// mailTarget is a recipient: a pane, a run's task, or the person.
type mailTarget struct {
	pane      string
	created   time.Time
	run, task string
	person    bool
	label     string
}

// mailResolve turns an address into a recipient, for a sender in from
// (empty: the person).
func (s *Server) mailResolve(to string, from proto.PaneInfo) (mailTarget, *proto.Error) {
	to = strings.TrimSpace(to)
	switch {
	case to == "":
		return mailTarget{}, proto.Errorf(proto.ErrBadRequest, "say who the message is for: a pane, its name, @task, coordinator or you")
	case to == proto.MailYou:
		return mailTarget{person: true, label: "you"}, nil
	case to == "coordinator", strings.HasPrefix(to, "@"):
		if from.ID == "" {
			return mailTarget{}, proto.Errorf(proto.ErrBadRequest, "%s means a run's; only an agent in a run can send to it", to)
		}
		r, ok := s.runOf(from)
		if !ok {
			return mailTarget{}, proto.Errorf(proto.ErrBadRequest, "%s works in no run, so %s means nothing; give a pane", from.ID, to)
		}
		if to == "coordinator" {
			if r.Coordinator == "" {
				return mailTarget{}, proto.Errorf(proto.ErrBadRequest, "run %s was made by the person, not an agent: send to you", r.Name)
			}
			return s.mailPane(r.Coordinator)
		}
		t := r.Task(strings.TrimPrefix(to, "@"))
		if t == nil {
			return mailTarget{}, proto.Errorf(proto.ErrNotFound, "run %s has no task %s", r.Name, strings.TrimPrefix(to, "@"))
		}
		target := mailTarget{run: r.ID, task: t.ID, label: "task " + t.ID}
		if t.Pane != "" {
			if e, perr := s.get(t.Pane); perr == nil && isWorker(*t, e.info()) && e.info().State == proto.PaneRunning {
				target.pane, target.created = t.Pane, e.info().Created
			}
		}
		if target.pane == "" && (t.Status == proto.RunDone || t.Status == proto.RunFailed) {
			return mailTarget{}, proto.Errorf(proto.ErrBadRequest, "task %s has %s and its worker is gone", t.ID, t.Status)
		}
		return target, nil
	case proto.IsPaneID(to):
		return s.mailPane(to)
	}
	var found []string
	for _, info := range s.list() {
		if info.Name == to && info.State == proto.PaneRunning {
			found = append(found, info.ID)
		}
	}
	switch len(found) {
	case 0:
		return mailTarget{}, proto.Errorf(proto.ErrNotFound, "no running pane is named %q", to)
	case 1:
		return s.mailPane(found[0])
	}
	sort.Strings(found)
	return mailTarget{}, proto.Errorf(proto.ErrBadRequest, "%d panes are named %q (%s); give an id", len(found), to, strings.Join(found, ", "))
}

func (s *Server) mailPane(id string) (mailTarget, *proto.Error) {
	e, perr := s.get(id)
	if perr != nil {
		return mailTarget{}, perr
	}
	info := e.info()
	switch {
	case info.State != proto.PaneRunning:
		return mailTarget{}, proto.Errorf(proto.ErrBadRequest, "pane %s has ended", id)
	case info.Agent == nil:
		return mailTarget{}, proto.Errorf(proto.ErrBadRequest, "pane %s is not running an agent", id)
	}
	return mailTarget{pane: id, created: info.Created, label: s.mailLabel(info)}, nil
}

// waitsOn says whether from is, through open messages it waits on the
// replies to, waiting on to — directly or along a chain.
func waitsOn(mail []proto.Mail, from, to string, now time.Time) (proto.Mail, bool) {
	seen := map[string]bool{}
	var walk func(p string) (proto.Mail, bool)
	walk = func(p string) (proto.Mail, bool) {
		if seen[p] {
			return proto.Mail{}, false
		}
		seen[p] = true
		for _, m := range mail {
			if m.From != p || m.Pane == "" || !m.Open() || !m.WaitUntil.After(now) {
				continue
			}
			if m.Pane == to {
				return m, true
			}
			if hit, ok := walk(m.Pane); ok {
				return hit, true
			}
		}
		return proto.Mail{}, false
	}
	return walk(from)
}

func (s *Server) mailSend(c *client, p proto.MailSendParams) (proto.Mail, *proto.Error) {
	text, perr := mailText(p.Text, "the message")
	if perr != nil {
		return proto.Mail{}, perr
	}
	if p.WaitSecs < 0 {
		return proto.Mail{}, proto.Errorf(proto.ErrBadRequest, "a wait cannot be negative")
	}
	wait := time.Duration(p.WaitSecs) * time.Second
	if wait > mailWaitMax {
		return proto.Mail{}, proto.Errorf(proto.ErrBadRequest, "wait at most %s for a reply", mailWaitMax)
	}
	fromPane, from := s.mailSender(c)
	target, perr := s.mailResolve(p.To, from)
	if perr != nil {
		return proto.Mail{}, perr
	}
	if fromPane != "" && target.pane == fromPane {
		return proto.Mail{}, proto.Errorf(proto.ErrBadRequest, "that is %s itself", fromPane)
	}
	if caller, ok := s.scopedCaller(c); ok && target.pane != "" && !s.sameRun(from, target.pane) {
		if perr := s.paneInScope(caller, proto.MethodMailSend, target.pane); perr != nil {
			return proto.Mail{}, perr
		}
	}
	now := time.Now()
	m := proto.Mail{
		From: fromPane, FromLabel: "you", To: strings.TrimSpace(p.To),
		Pane: target.pane, PaneCreated: target.created, Run: target.run, Task: target.task,
		Text: text, Sent: now, State: proto.MailHeld,
	}
	if fromPane != "" {
		m.FromLabel, m.FromCreated = s.mailLabel(from), from.Created
	}
	if wait > 0 {
		m.WaitUntil = now.Add(wait)
	}
	switch {
	case target.person:
		m.State, m.Delivered = proto.MailDelivered, now
	case target.pane == "":
		m.Why = "task " + target.task + " has no worker yet"
	default:
		m.Why = "waiting for " + target.label + " to finish its turn"
	}

	b := s.mail
	b.mu.Lock()
	held := 0
	for _, o := range b.mail {
		if o.State == proto.MailHeld && o.Pane == m.Pane && o.Run == m.Run && o.Task == m.Task && !target.person {
			held++
		}
	}
	if held >= mailHeldMax {
		b.mu.Unlock()
		return proto.Mail{}, proto.Errorf(proto.ErrBadRequest, "%s has %d messages waiting already; wait for some to go", target.label, held)
	}
	sender := fromPane
	if sender == "" {
		sender = "you"
	}
	recent := b.sent[sender][:0]
	for _, t := range b.sent[sender] {
		if now.Sub(t) < time.Hour {
			recent = append(recent, t)
		}
	}
	b.sent[sender] = recent
	if fromPane != "" && len(recent) >= mailHourMax {
		b.mu.Unlock()
		return proto.Mail{}, proto.Errorf(proto.ErrBadRequest, "%s has sent %d messages in the last hour, the most it may", fromPane, mailHourMax)
	}
	if wait > 0 && fromPane != "" && target.pane != "" {
		if hit, loop := waitsOn(b.mail, target.pane, fromPane, now); loop {
			b.mu.Unlock()
			return proto.Mail{}, proto.Errorf(proto.ErrBadRequest, "%s is waiting on a reply to %s, which leads back to you; reply to it instead of waiting on it", target.label, hit.ID)
		}
	}
	m.ID = "m" + strconv.Itoa(b.next)
	b.next++
	b.sent[sender] = append(b.sent[sender], now)
	b.mail = append(b.mail, m)
	b.compactLocked(now)
	b.saveLocked()
	b.mu.Unlock()
	log.Printf("mail: %s from %s to %s", m.ID, m.FromLabel, target.label)
	s.broadcast(proto.EventMailChanged, m)
	b.wake()
	return m, nil
}

// mailIsRecipient says whether the caller may answer m: the pane it was
// given to (the same pane, not one that took its id after a restart), or
// the person.
func (s *Server) mailIsRecipient(c *client, m proto.Mail) *proto.Error {
	fromPane, info := s.mailSender(c)
	if fromPane == "" {
		return nil // the person may answer anything, as themselves
	}
	if m.Pane == "" || fromPane != m.Pane {
		return proto.Errorf(proto.ErrOutOfScope, "%s was not sent to %s; only its recipient or the person may answer it", m.ID, fromPane)
	}
	if !m.PaneCreated.IsZero() && !info.Created.Equal(m.PaneCreated) {
		return proto.Errorf(proto.ErrOutOfScope, "%s was sent to the pane that had the id %s before; this one is new", m.ID, fromPane)
	}
	return nil
}

func (s *Server) mailReply(c *client, p proto.MailReplyParams) (proto.Mail, *proto.Error) {
	text, perr := mailText(p.Text, "the reply")
	if perr != nil {
		return proto.Mail{}, perr
	}
	m, perr := s.mail.get(p.ID)
	if perr != nil {
		return m, perr
	}
	if perr := s.mailIsRecipient(c, m); perr != nil {
		return proto.Mail{}, perr
	}
	fromPane, info := s.mailSender(c)
	label := "you"
	if fromPane != "" {
		label = s.mailLabel(info)
	}
	out, perr := s.mailChange(p.ID, func(m *proto.Mail) *proto.Error {
		switch m.State {
		case proto.MailCancelled:
			return proto.Errorf(proto.ErrBadRequest, "%s was cancelled", m.ID)
		case proto.MailUndeliverable:
			return proto.Errorf(proto.ErrBadRequest, "%s was never delivered: %s", m.ID, m.Why)
		}
		if m.State == proto.MailHeld {
			// The person answering a message before its agent saw it:
			// it no longer needs typing in.
			m.Delivered = time.Now()
		}
		m.Replies = append(m.Replies, proto.MailReply{From: fromPane, FromLabel: label, Text: text, At: time.Now()})
		m.State, m.Why = proto.MailReplied, ""
		return nil
	})
	if perr == nil {
		s.mail.wake()
	}
	return out, perr
}

// mailGet returns a message. With take, the sender says it has the reply,
// so the reply is not typed into it as well.
func (s *Server) mailGet(c *client, ref proto.MailRef) (proto.Mail, *proto.Error) {
	m, perr := s.mail.get(ref.ID)
	if perr != nil || !ref.Take || m.State != proto.MailReplied || m.ReplyTaken {
		return m, perr
	}
	if fromPane, _ := s.mailSender(c); fromPane != "" && fromPane != m.From {
		return m, nil // somebody else reading it takes nothing
	}
	return s.mailChange(m.ID, func(m *proto.Mail) *proto.Error {
		m.ReplyTaken = true
		return nil
	})
}

// mailList lists messages: an agent sees its own, sent or received; the
// person sees all, or one pane's.
func (s *Server) mailList(c *client, p proto.MailListParams) proto.MailList {
	pane := strings.TrimSpace(p.Pane)
	if own, _ := s.mailSender(c); own != "" {
		pane = own
	}
	now := time.Now()
	b := s.mail
	b.mu.Lock()
	defer b.mu.Unlock()
	out := []proto.Mail{}
	for _, m := range b.mail {
		if pane != "" && m.From != pane && m.Pane != pane {
			continue
		}
		if !p.All && !m.Open() && now.Sub(lastMoved(m)) > 24*time.Hour {
			continue
		}
		out = append(out, m)
	}
	return proto.MailList{Mail: out}
}

func (s *Server) mailCancel(c *client, ref proto.MailRef) (proto.Mail, *proto.Error) {
	fromPane, _ := s.mailSender(c)
	return s.mailChange(ref.ID, func(m *proto.Mail) *proto.Error {
		if fromPane != "" && m.From != fromPane {
			return proto.Errorf(proto.ErrOutOfScope, "%s was not sent by %s; only its sender or the person may cancel it", m.ID, fromPane)
		}
		if m.State != proto.MailHeld {
			return proto.Errorf(proto.ErrBadRequest, "%s is %s; only a message still held can be cancelled", m.ID, m.State)
		}
		by := "the person"
		if fromPane != "" {
			by = "its sender"
		}
		m.State, m.Why = proto.MailCancelled, "cancelled by "+by
		return nil
	})
}

// mailDeliverNow is the person's Deliver now: typed in while the agent
// works, as a message the person types would be. Never over a question.
func (s *Server) mailDeliverNow(c *client, ref proto.MailRef) (proto.Mail, *proto.Error) {
	if caller, ok := s.scopedCaller(c); ok {
		return proto.Mail{}, outOfScope(caller, "deliver mail ahead of its turn: only the person may")
	}
	m, perr := s.mail.get(ref.ID)
	if perr != nil {
		return m, perr
	}
	if m.State != proto.MailHeld {
		return m, proto.Errorf(proto.ErrBadRequest, "%s is %s, not held", m.ID, m.State)
	}
	if m.Pane == "" {
		return m, proto.Errorf(proto.ErrBadRequest, "%s waits for task %s to have a worker; there is nobody to type it into yet", m.ID, m.Task)
	}
	s.mail.deliverMu.Lock()
	defer s.mail.deliverMu.Unlock()
	if why := s.mailDeliver(m.Pane, m.PaneCreated, true, time.Now()); why != "" {
		return proto.Mail{}, proto.Errorf(proto.ErrBadRequest, "%s was not delivered: %s", m.ID, why)
	}
	return s.mail.get(m.ID)
}

// runMail delivers what can go, whenever an agent's state changes and on
// a tick, until the server stops.
func (s *Server) runMail(quit <-chan struct{}) {
	t := time.NewTicker(mailTick)
	defer t.Stop()
	for {
		s.deliverMail(time.Now())
		select {
		case <-quit:
			return
		case <-t.C:
		case <-s.mail.kick:
		}
	}
}

// deliverMail looks at every recipient with something waiting: a held
// message, or a reply its sender has not collected.
func (s *Server) deliverMail(now time.Time) {
	b := s.mail
	b.deliverMu.Lock()
	defer b.deliverMu.Unlock()
	s.mailBindTasks(now)
	s.mailCollectAnswers(now)
	type rcpt struct {
		pane    string
		created time.Time
	}
	var todo []rcpt
	seen := map[string]bool{}
	b.mu.Lock()
	for _, m := range b.mail {
		var r rcpt
		switch {
		case m.State == proto.MailHeld && m.Pane != "":
			r = rcpt{m.Pane, m.PaneCreated}
		case replyOwed(m, now):
			r = rcpt{m.From, m.FromCreated}
		default:
			continue
		}
		key := r.pane + "@" + r.created.String()
		if !seen[key] {
			seen[key] = true
			todo = append(todo, r)
		}
	}
	b.mu.Unlock()
	for _, r := range todo {
		s.mailDeliver(r.pane, r.created, false, now)
	}
}

// replyOwed says whether m's reply should be typed into its sender: an
// agent sent it, somebody replied, and the sender has not collected the
// reply — after a grace, since a waiting sender collects it itself.
func replyOwed(m proto.Mail, now time.Time) bool {
	if m.State != proto.MailReplied || m.From == "" || m.ReplyTaken || m.ReplyDelivered || len(m.Replies) == 0 {
		return false
	}
	last := m.Replies[len(m.Replies)-1].At
	return now.Sub(last) >= mailReplyGrace
}

// mailBindTasks gives a message for a run's task to the task's worker once
// it has one, and gives up on one whose task will never have one.
func (s *Server) mailBindTasks(now time.Time) {
	b := s.mail
	b.mu.Lock()
	var pending []proto.Mail
	for _, m := range b.mail {
		if m.State == proto.MailHeld && m.Pane == "" && m.Run != "" {
			pending = append(pending, m)
		}
	}
	b.mu.Unlock()
	for _, m := range pending {
		r, perr := s.graph.get(m.Run)
		var pane, why string
		var created time.Time
		switch {
		case perr != nil:
			why = "its run was removed"
		case r.Task(m.Task) == nil:
			why = "task " + m.Task + " was removed from its run"
		default:
			t := *r.Task(m.Task)
			if t.Pane != "" {
				if e, perr := s.get(t.Pane); perr == nil && isWorker(t, e.info()) && e.info().State == proto.PaneRunning {
					pane, created = t.Pane, e.info().Created
				}
			}
			if pane == "" && (t.Status == proto.RunDone || t.Status == proto.RunFailed) {
				why = "task " + t.ID + " has " + t.Status + " and its worker is gone"
			}
		}
		if pane == "" && why == "" {
			continue
		}
		_, _ = s.mailChange(m.ID, func(m *proto.Mail) *proto.Error {
			if m.State != proto.MailHeld || m.Pane != "" {
				return proto.Errorf(proto.ErrBadRequest, "moved on")
			}
			if why != "" {
				m.State, m.Why = proto.MailUndeliverable, why
			} else {
				m.Pane, m.PaneCreated, m.Why = pane, created, "waiting for its worker to finish its turn"
			}
			return nil
		})
	}
}

// mailFree says why pane cannot take mail now, "" when it can. gone is
// set when it never will.
func (s *Server) mailFree(pane string, created time.Time, force bool, now time.Time) (why string, gone bool) {
	e, perr := s.get(pane)
	if perr != nil {
		return "pane " + pane + " has closed", true
	}
	info := e.info()
	switch {
	case info.State != proto.PaneRunning:
		return "pane " + pane + " has ended", true
	case !created.IsZero() && !info.Created.Equal(created):
		return "pane " + pane + " ended; a new pane has its id", true
	case info.Agent == nil:
		return "no agent is running in " + pane + " now", false
	case info.Agent.State == proto.AgentBlocked:
		return info.Agent.Name + " is waiting on a question of its own", false
	}
	if _, ok := s.switcher.get(pane); ok {
		return "it is being switched to another agent", false
	}
	if _, ok := s.mover.get(pane); ok {
		return "it is moving to another account", false
	}
	if force {
		return "", false
	}
	switch info.Agent.State {
	case proto.AgentWorking:
		return info.Agent.Name + " is working", false
	case proto.AgentDone, proto.AgentIdle:
	default:
		return "conch cannot tell whether " + info.Agent.Name + " is free; deliver it by hand", false
	}
	e.mu.Lock()
	typed := e.typed
	e.mu.Unlock()
	if !typed.IsZero() && now.Sub(typed) < mailTypedQuiet {
		return "the person is typing there", false
	}
	return "", false
}

// mailDeliver types what is waiting for one pane, in one prompt: held
// messages, and replies owed to it as a sender. It says why nothing went,
// "" when it did. The caller holds deliverMu.
func (s *Server) mailDeliver(pane string, created time.Time, force bool, now time.Time) string {
	b := s.mail
	why, gone := s.mailFree(pane, created, force, now)
	if why != "" {
		s.mailHold(pane, created, why, gone)
		return why
	}
	b.mu.Lock()
	var ids []string
	var parts []string
	size := 0
	for i := range b.mail {
		m := &b.mail[i]
		var part string
		switch {
		case m.State == proto.MailHeld && m.Pane == pane && m.PaneCreated.Equal(created):
			part = mailPrompt(*m, now)
		case m.From == pane && m.FromCreated.Equal(created) && replyOwed(*m, now):
			part = mailReplyPrompt(*m)
		default:
			continue
		}
		// One message always goes; more only while the prompt stays
		// within twice a message's limit. The rest waits a turn.
		if len(ids) > 0 && size+len(part) > 2*proto.MailMaxText {
			break
		}
		size += len(part)
		ids = append(ids, m.ID)
		parts = append(parts, part)
		m.Unconfirmed = true // written before typing: a crash now does not type it twice
	}
	if len(ids) == 0 {
		b.mu.Unlock()
		return ""
	}
	b.saveLocked()
	b.mu.Unlock()

	// What it last said before this, so its answer to this is told from it.
	before := s.mailAnswerHash(pane)
	res, perr := s.promptAgent(proto.AgentPromptParams{ID: pane, Text: strings.Join(parts, "\n\n")})

	b.mu.Lock()
	var changed []proto.Mail
	for _, id := range ids {
		i := b.findLocked(id)
		if i < 0 {
			continue
		}
		m := &b.mail[i]
		m.Unconfirmed = false
		owed := m.From == pane && m.State == proto.MailReplied
		switch {
		case perr == nil && owed:
			m.ReplyDelivered = true
		case perr == nil:
			m.State, m.Why, m.Delivered = proto.MailDelivered, "", now
			// The turn that answers it: its answer comes back when it ends.
			m.Turn, m.AnswerBefore = res.Turn, before
		case perr.Code == proto.ErrAgentBlocked:
			m.Why = "the agent asked a question as it was being typed in"
		default:
			m.Why = perr.Message
		}
		changed = append(changed, *m)
	}
	b.saveLocked()
	b.mu.Unlock()
	for _, m := range changed {
		s.broadcast(proto.EventMailChanged, m)
	}
	if perr != nil {
		log.Printf("mail: to %s: %s", pane, perr.Message)
		return perr.Message
	}
	log.Printf("mail: delivered %s to %s", strings.Join(ids, ", "), pane)
	return ""
}

// mailHold records why mail for pane waits, or that it never will go.
func (s *Server) mailHold(pane string, created time.Time, why string, gone bool) {
	b := s.mail
	b.mu.Lock()
	var changed []proto.Mail
	for i := range b.mail {
		m := &b.mail[i]
		switch {
		case m.State == proto.MailHeld && m.Pane == pane && m.PaneCreated.Equal(created):
			if gone && m.Run != "" {
				// A task's message waits for the task's next worker.
				m.Pane, m.PaneCreated, m.Why = "", time.Time{}, "task "+m.Task+" has no worker now"
			} else if gone {
				m.State, m.Why = proto.MailUndeliverable, why
			} else if m.Why != why {
				m.Why = why
			} else {
				continue
			}
		case gone && m.From == pane && m.FromCreated.Equal(created) && replyOwed(*m, time.Now()):
			// Its sender is gone: the reply stays readable in the list.
			m.ReplyDelivered, m.Why = true, "its sender ended before the reply could be typed in"
		default:
			continue
		}
		changed = append(changed, *m)
	}
	if len(changed) > 0 {
		b.saveLocked()
	}
	b.mu.Unlock()
	for _, m := range changed {
		s.broadcast(proto.EventMailChanged, m)
	}
}

// mailPrompt is a message as its recipient is given it. The first line
// starts with ✉, so it is never taken for a slash command or a shell
// escape, and says who sent it and how to answer.
func mailPrompt(m proto.Mail, now time.Time) string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "✉ %s from %s", m.ID, m.FromLabel)
	if m.WaitUntil.After(now) {
		fmt.Fprintf(&sb, ", who is waiting for your reply (%s left)", m.WaitUntil.Sub(now).Round(time.Minute))
	}
	sb.WriteString(":\n")
	sb.WriteString(m.Text)
	if m.From == "" {
		sb.WriteString("\n(Your answer goes back to the person, in conch's Mail.)")
	} else {
		fmt.Fprintf(&sb, "\n(Your answer goes back to %s when this turn ends; to reply sooner: conch mail reply %s \"…\", or the mail_reply tool. Then carry on with what you were doing.)", mailShort(m.FromLabel), m.ID)
	}
	return sb.String()
}

// mailReplyPrompt is a reply as its sender is given it, when the sender
// was no longer waiting for it.
func mailReplyPrompt(m proto.Mail) string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "✉ Reply to your %s (to %s): ", m.ID, m.To)
	for i, r := range m.Replies {
		if i > 0 {
			sb.WriteString("\n")
		}
		if len(m.Replies) > 1 {
			fmt.Fprintf(&sb, "\nfrom %s: ", r.FromLabel)
		} else {
			fmt.Fprintf(&sb, "from %s:\n", r.FromLabel)
		}
		sb.WriteString(r.Text)
	}
	if q := []rune(m.Text); len(q) > 0 {
		asked := string(q)
		if len(q) > 200 {
			asked = string(q[:200]) + "…"
		}
		fmt.Fprintf(&sb, "\n(You asked: %s)", asked)
	}
	return sb.String()
}

// mailShort is "api" of "api (codex · task api, p7)".
func mailShort(label string) string {
	if i := strings.Index(label, " ("); i > 0 && strings.HasSuffix(label, ")") {
		return label[:i]
	}
	return label
}

// mailAnswerWait is how long after a turn ends its saved conversation is
// waited for before the screen is read for the answer instead.
const mailAnswerWait = 6 * time.Second

// mailScreenLines is how much of a screen stands in for an answer conch
// cannot read from the agent's saved conversation.
const mailScreenLines = 40

// mailAnswerHash is a hash of the last answer a pane's agent saved, ""
// when there is none to read.
func (s *Server) mailAnswerHash(pane string) string {
	rep, perr := s.agentReply(proto.PaneRef{ID: pane})
	if perr != nil || rep.Text == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(rep.Text))
	return hex.EncodeToString(sum[:8])
}

// mailCollectAnswers takes each delivered message's answer once the turn
// it went in for has ended, unless its recipient replied already: what it
// said that turn, from its saved conversation, else the end of its
// screen. So a message always gets its answer back, without anybody
// having to wait for it or the agent having to know about mail.
func (s *Server) mailCollectAnswers(now time.Time) {
	b := s.mail
	type turn struct {
		pane   string
		n      int
		before string
	}
	waiting := map[turn][]string{}
	b.mu.Lock()
	for _, m := range b.mail {
		if m.State == proto.MailDelivered && m.Turn > 0 && m.Pane != "" && len(m.Replies) == 0 {
			t := turn{m.Pane, m.Turn, m.AnswerBefore}
			waiting[t] = append(waiting[t], m.ID)
		}
	}
	b.mu.Unlock()
	for t, ids := range waiting {
		reply, why, done := s.mailAnswer(t.pane, t.n, t.before, now)
		if !done {
			continue
		}
		for _, id := range ids {
			_, _ = s.mailChange(id, func(m *proto.Mail) *proto.Error {
				if m.State != proto.MailDelivered || len(m.Replies) > 0 {
					return proto.Errorf(proto.ErrBadRequest, "moved on")
				}
				m.Turn = 0
				if reply == nil {
					m.Why = why
					return nil
				}
				m.Replies = append(m.Replies, *reply)
				m.State, m.Why = proto.MailReplied, ""
				return nil
			})
		}
		if reply != nil {
			log.Printf("mail: %s answered %s", t.pane, strings.Join(ids, ", "))
		}
	}
}

// mailAnswer is the answer of pane's agent to the turn n, once that turn
// is over: done false while it is not, and a reason in place of a reply
// when there is no answer to take.
func (s *Server) mailAnswer(pane string, n int, before string, now time.Time) (*proto.MailReply, string, bool) {
	e, perr := s.get(pane)
	if perr != nil {
		return nil, "its pane closed before it answered", true
	}
	info := e.info()
	a := info.Agent
	switch {
	case info.State != proto.PaneRunning:
		return nil, "its pane ended before it answered", true
	case a == nil:
		return nil, "", false // its agent is not in front just now
	case a.Turn < n:
		return nil, "", false // the message has not been taken up yet
	case a.Turn > n:
		return nil, "it went on to other work before conch read its answer; read it in its pane", true
	case a.State != proto.AgentDone && a.State != proto.AgentIdle:
		return nil, "", false // working, or asking the person something
	}
	key := fmt.Sprintf("%s@%d", pane, n)
	b := s.mail
	b.mu.Lock()
	first, seen := b.ended[key]
	if !seen {
		first = now
		b.ended[key] = now
	}
	b.mu.Unlock()
	label := s.mailLabel(info)
	if rep, perr := s.agentReply(proto.PaneRef{ID: pane}); perr == nil && rep.Text != "" {
		sum := sha256.Sum256([]byte(rep.Text))
		if hex.EncodeToString(sum[:8]) != before {
			s.mailForgetEnded(key)
			return &proto.MailReply{From: pane, FromLabel: label, Text: rep.Text, At: now, Answer: true}, "", true
		}
	}
	// Nothing new saved yet: a moment for the conversation to be written,
	// then what the screen shows.
	if now.Sub(first) < mailAnswerWait {
		return nil, "", false
	}
	s.mailForgetEnded(key)
	if text := screenTail(e.p.PlainLines(), mailScreenLines); text != "" {
		return &proto.MailReply{From: pane, FromLabel: label, Text: text, At: now, Answer: true, Screen: true}, "", true
	}
	return nil, "its turn ended, but conch could not read its answer; read it in its pane", true
}

func (s *Server) mailForgetEnded(key string) {
	s.mail.mu.Lock()
	delete(s.mail.ended, key)
	s.mail.mu.Unlock()
}

// screenTail is the last n lines of a screen with anything on them, as
// one text.
func screenTail(lines []string, n int) string {
	var kept []string
	for i := len(lines) - 1; i >= 0 && len(kept) < n; i-- {
		if l := strings.TrimRight(lines[i], " "); strings.TrimSpace(l) != "" {
			kept = append(kept, l)
		}
	}
	slices.Reverse(kept)
	text := strings.Join(kept, "\n")
	if len(text) > proto.MailMaxText {
		text = strings.ToValidUTF8(text[len(text)-proto.MailMaxText:], "")
	}
	return text
}
