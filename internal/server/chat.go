package server

import (
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Amitgb14/conch/internal/chat"
	"github.com/Amitgb14/conch/internal/config"
	"github.com/Amitgb14/conch/internal/proto"
)

// Agent Chat's server half (chat.v1). A Chat session is a pane whose
// program is `conch chat` — the host — which runs the agent and reports
// what it does here. The server owns what more than one client has to
// agree on: the journal, sent to every subscriber; the queue of messages
// waiting for the agent, kept in a file so it outlives the app and a
// reload; and answers, compared and set on an item's version so the
// first one wins on every device. Which message goes when — sent, queued
// or steered — is decided here and nowhere else.
//
// Nothing is carried through a reload: the pty is, so the host lives on,
// reconnects and attaches again, and the journal and the queue are
// files.

type chatHub struct {
	dir string
	// seeds are forks waiting for their host: the chat they were forked
	// from and through which turn, by the new pane (chatrewind.go).
	seeds map[string]forkSeed

	mu    sync.Mutex
	rooms map[string]*chatRoom // by pane
	// index is what each chat was, by journal (chatsearch.go), read from
	// its file when first wanted.
	index map[string]chatIndexEntry
}

type chatRoom struct {
	pane string

	mu   sync.Mutex
	key  string // agent and session: the journal's name
	j    *chat.Journal
	host *client
	// hosted is set once a host has attached in this server's life: one
	// attaching after it is a host started again.
	hosted bool
	state  proto.ChatState
	queue  []proto.ChatQueued
	subs   map[*client]bool
	// sentAt is the turn the host was at when a message was last handed
	// to it, until it reports the turn that message began: the room is
	// busy meanwhile, so a second message is not sent on top.
	sentAt int
	sent   bool
	// dir is where the journal and the queue are kept; queueN numbers
	// queued messages.
	dir    string
	queueN int
	// term is set for a Terminal session's room: read from its transcript
	// (chatterm.go), with no host.
	term *termRoom
	// cwd is the agent's folder: where checkpoints are made (chatrewind.go).
	cwd string
	// hold keeps the queue while a switch to another agent waits for the
	// turn to end: its next message is for the agent switched to.
	hold bool
}

func newChatHub(configDir string) *chatHub {
	return &chatHub{dir: filepath.Join(configDir, "chats"), rooms: map[string]*chatRoom{}, seeds: map[string]forkSeed{}}
}

// room is pane's chat, made when make is set.
func (h *chatHub) room(pane string, make bool) *chatRoom {
	h.mu.Lock()
	defer h.mu.Unlock()
	r := h.rooms[pane]
	if r == nil && make {
		r = &chatRoom{pane: pane, subs: map[*client]bool{}, state: proto.ChatState{State: proto.ChatStarting}}
		h.rooms[pane] = r
	}
	return r
}

// drop forgets a pane's chat when the pane closes. The journal stays on
// disk: the conversation can be continued in another pane.
func (h *chatHub) drop(pane string) {
	h.mu.Lock()
	r := h.rooms[pane]
	delete(h.rooms, pane)
	h.mu.Unlock()
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.term != nil {
		close(r.term.stop)
		r.term = nil
	}
	if r.j != nil {
		r.j.Close()
		r.j = nil
	}
}

// forget is a client gone: no longer subscribed, and no longer the host.
func (h *chatHub) forget(c *client) {
	h.mu.Lock()
	rooms := make([]*chatRoom, 0, len(h.rooms))
	for _, r := range h.rooms {
		rooms = append(rooms, r)
	}
	h.mu.Unlock()
	for _, r := range rooms {
		r.mu.Lock()
		delete(r.subs, c)
		if r.host == c {
			r.host = nil
			r.state.Attached = false
			r.broadcastLocked(nil, true, false)
		}
		r.mu.Unlock()
	}
}

// ---- the room ----

func (r *chatRoom) epochSeq() (string, int64) {
	if r.j == nil {
		return "", 0
	}
	return r.j.Epoch(), r.j.Seq()
}

// broadcastLocked tells every subscriber what changed.
func (r *chatRoom) broadcastLocked(items []proto.ChatItem, state, queue bool) {
	if len(r.subs) == 0 {
		return
	}
	epoch, seq := r.epochSeq()
	b := proto.ChatBatch{ID: r.pane, Epoch: epoch, Seq: seq, Items: items}
	if b.Items == nil {
		b.Items = []proto.ChatItem{}
	}
	if state {
		st := r.state
		b.State = &st
	}
	if queue {
		b.Queue, b.QueueSet = slices.Clone(r.queue), true
	}
	msg := proto.Message{Event: proto.EventChatBatch, Data: proto.Marshal(b)}
	for c := range r.subs {
		c.send(msg)
	}
}

// lastAnswer is the newest thing the agent said in the chat's journal.
func (r *chatRoom) lastAnswer() (proto.AgentReply, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.j == nil {
		return proto.AgentReply{}, false
	}
	items, _ := r.j.Since("", 0)
	for i := len(items) - 1; i >= 0; i-- {
		if it := items[i]; it.Kind == proto.ChatKindAssistant && !it.Partial && strings.TrimSpace(it.Text) != "" {
			return proto.AgentReply{Agent: r.state.Agent, Text: it.Text, Time: it.Time}, true
		}
	}
	return proto.AgentReply{}, false
}

// resetLocked sends every subscriber the whole chat.
func (r *chatRoom) resetLocked() {
	if len(r.subs) == 0 || r.j == nil {
		return
	}
	items, _ := r.j.Since("", 0)
	msg := proto.Message{Event: proto.EventChatBatch, Data: proto.Marshal(proto.ChatBatch{ID: r.pane, Epoch: r.j.Epoch(), Seq: r.j.Seq(), Reset: true, Items: items})}
	for c := range r.subs {
		c.send(msg)
	}
}

// commandLocked tells the host to do something.
func (r *chatRoom) commandLocked(cmd proto.ChatHostCommand) bool {
	if r.host == nil {
		return false
	}
	cmd.ID = r.pane
	return r.host.send(proto.Message{Event: proto.EventChatHostCommand, Data: proto.Marshal(cmd)})
}

func (r *chatRoom) busyLocked() bool {
	switch r.state.State {
	case proto.ChatWorking, proto.ChatBlocked, proto.ChatStarting:
		return true
	}
	return r.sent
}

// sendLocked hands a message to the host as a turn of its own.
func (r *chatRoom) sendLocked(text string, files []string, context string) bool {
	if r.host == nil {
		return false
	}
	// The files as they are before the turn, for it to be undone.
	r.checkpointLocked(r.state.Turn + 1)
	if !r.commandLocked(proto.ChatHostCommand{Op: proto.ChatCmdSend, Text: text, Files: files, Context: context}) {
		return false
	}
	r.sent, r.sentAt = true, r.state.Turn
	return true
}

// drainLocked sends the queue's first message once the agent is free and
// the queue is not paused.
func (r *chatRoom) drainLocked() {
	if len(r.queue) == 0 || r.state.Paused || r.busyLocked() || r.host == nil || r.hold {
		return
	}
	next := r.queue[0]
	if !r.sendLocked(next.Text, next.Files, next.Context) {
		return
	}
	r.queue = r.queue[1:]
	r.saveQueueLocked()
	r.broadcastLocked(nil, false, true)
}

func (r *chatRoom) queuePath() string {
	return strings.TrimSuffix(chat.Path(r.dir, r.key), ".jsonl") + ".queue.json"
}

type savedQueue struct {
	Queue     []proto.ChatQueued `json:"queue"`
	Paused    bool               `json:"paused,omitempty"`
	PausedWhy string             `json:"paused_why,omitempty"`
}

func (r *chatRoom) saveQueueLocked() {
	if r.key == "" {
		return
	}
	path := r.queuePath()
	b, _ := json.Marshal(savedQueue{Queue: r.queue, Paused: r.state.Paused, PausedWhy: r.state.PausedWhy})
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		log.Printf("chat %s: saving the queue: %v", r.pane, err)
		return
	}
	if err := os.Rename(tmp, path); err != nil {
		log.Printf("chat %s: saving the queue: %v", r.pane, err)
	}
}

func (r *chatRoom) pauseLocked(why string) {
	if len(r.queue) == 0 || r.state.Paused {
		return
	}
	r.state.Paused, r.state.PausedWhy = true, why
	r.saveQueueLocked()
}

// ---- the methods ----

func (s *Server) chatRoomFor(id string) (*chatRoom, *proto.Error) {
	if _, perr := s.get(id); perr != nil {
		return nil, perr
	}
	r := s.chats.room(id, false)
	if r == nil || r.term != nil {
		if _, ok := s.termPane(id); ok {
			return nil, proto.Errorf(proto.ErrBadRequest, "%s", termWhy)
		}
		return nil, proto.Errorf(proto.ErrBadRequest, "%s is not a Chat session", id)
	}
	return r, nil
}

// termPane is pane id when it is a Terminal session: an agent in its own
// interface, whose chat is read from its transcript.
func (s *Server) termPane(id string) (*entry, bool) {
	e, perr := s.get(id)
	if perr != nil {
		return nil, false
	}
	e.mu.Lock()
	chat := e.chat
	e.mu.Unlock()
	if chat || e.info().Agent == nil {
		return nil, false
	}
	return e, true
}

// chatHostAttach is a host saying which chat it is: only the pane's own
// program may, so nothing else can speak for the agent.
// attachJournal is the journal a host's attach is kept in: the one it
// names, when that is this agent's — a chat whose agent took a session of
// its own making (/clear), attaching again after a reload — else its
// session's.
func attachJournal(p proto.ChatHostAttachParams) string {
	key := p.State.Agent + "-" + p.State.Session
	if p.State.Session == "" {
		return key
	}
	if j := p.Journal; strings.HasPrefix(j, p.State.Agent+"-") && len(j) > len(p.State.Agent)+1 &&
		!strings.ContainsAny(j, "/\\") && !strings.Contains(j, "..") {
		return j
	}
	return key
}

func (s *Server) chatHostAttach(c *client, p proto.ChatHostAttachParams) (proto.ChatHostAttachResult, *proto.Error) {
	e, perr := s.get(p.ID)
	if perr != nil {
		return proto.ChatHostAttachResult{}, perr
	}
	if c.paneID() != p.ID {
		return proto.ChatHostAttachResult{}, proto.Errorf(proto.ErrOutOfScope, "only the program in %s may speak for its chat", p.ID)
	}
	e.mu.Lock()
	e.chat = true
	e.mu.Unlock()
	name := e.info().DisplayName() // before the room's lock: e's is taken first elsewhere
	r := s.chats.room(p.ID, true)
	title := ""
	defer func() { s.titleChat(p.ID, title) }() // after the room's lock, as in chatHostEvent
	// Its mode, for the run log: a crash brings the chat back in it.
	defer s.runs.chatMode(p.ID, p.State.Permission)
	r.mu.Lock()
	defer r.mu.Unlock()
	key := attachJournal(p)
	switched, seeded, queueKept := false, false, false
	if p.State.Session != "" && key != r.key {
		switched = true
		if r.j != nil {
			r.j.Close()
			r.j = nil
		}
		j, err := chat.Open(chat.Path(s.chats.dir, key))
		if err != nil {
			return proto.ChatHostAttachResult{}, proto.Errorf(proto.ErrInternal, "opening the chat's journal: %v", err)
		}
		r.j, r.key, r.dir = j, key, s.chats.dir
		if items, _ := j.Since("", 0); len(items) == 0 {
			// A fork starts with the chat it came from, through its turn;
			// a conversation continued from its terminal with what the
			// agent saved (chatterm.go), since its protocol may not
			// replay it.
			if s.chats.plant(p.ID, j) {
				seeded = true
			} else {
				s.importTranscript(j, e, p.State.Agent, p.State.Session)
			}
		}
		var q savedQueue
		if b, err := os.ReadFile(r.queuePath()); err == nil && json.Unmarshal(b, &q) == nil {
			queueKept = true
			r.queue = q.Queue
			r.state.Paused, r.state.PausedWhy = q.Paused, q.PausedWhy
		} else if seeded {
			// Switched to another agent: the queue held for it is its own
			// now, kept under the new conversation.
			r.saveQueueLocked()
		}
		// The agent the switch waited for is here: what was held is its.
		r.hold = false
	}
	opened := r.j != nil && r.key == key && p.State.Session != "" && (r.host == nil || switched)
	paused, why := r.state.Paused, r.state.PausedWhy
	if seeded {
		// Stopped to switch (Now, Stop First): the stop was for the switch,
		// and what was queued is for the agent that came.
		paused, why = false, ""
	}
	r.state = p.State
	r.state.Attached, r.state.Paused, r.state.PausedWhy = true, paused, why
	if r.j != nil {
		// A chat again after a reload, or continued: titled by its journal.
		items, _ := r.j.Since("", 0)
		title = firstChatTitle(items)
	}
	if r.key != "" {
		// What this chat is, for finding it again once it is closed.
		s.chats.noteIndex(r.key, chatIndexEntry{Agent: p.State.Agent, Session: p.State.Session, Cwd: e.dir, Name: name})
	}
	hostedBefore := r.hosted
	r.host = c
	r.hosted = true
	r.cwd = e.dir
	if p.Fresh {
		r.sent = false
		// A host started again after a crash or a reload waits to be told
		// to go on; one started by a switch carries on with the queue, and
		// so does a chat's first host with what was queued for it before
		// it was up (a first message sent with its attachments).
		if !seeded && (hostedBefore || queueKept) {
			r.pauseLocked("conch chat started again")
		}
	}
	if opened {
		// Whoever subscribed before the host said which conversation this
		// is has none of it: all of it, from the start.
		r.resetLocked()
	}
	r.broadcastLocked(nil, true, true)
	r.drainLocked()
	turn := 0
	if r.j != nil {
		turn = r.j.Turn()
	}
	return proto.ChatHostAttachResult{Turn: max(turn, p.State.Turn)}, nil
}

// chatHostEvent is what changed, from the host.
func (s *Server) chatHostEvent(c *client, p proto.ChatHostEventParams) *proto.Error {
	r := s.chats.room(p.ID, false)
	if r == nil || c.paneID() != p.ID {
		return proto.Errorf(proto.ErrOutOfScope, "only the program in %s may speak for its chat", p.ID)
	}
	// The chat's title from its first message, given once the room is let
	// go: the entry's lock is not taken under the room's.
	title := ""
	defer func() { s.titleChat(p.ID, title) }()
	if p.State != nil {
		defer s.runs.chatMode(p.ID, p.State.Permission)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.host != c {
		return proto.Errorf(proto.ErrBadRequest, "attach first")
	}
	title = firstChatTitle(p.Items)
	var items []proto.ChatItem
	for _, it := range p.Items {
		if r.j == nil {
			continue
		}
		r.markCheckpointLocked(&it)
		stored, err := r.j.Put(it)
		if err != nil {
			log.Printf("chat %s: %v", r.pane, err)
			continue
		}
		items = append(items, stored)
	}
	queue := false
	if p.State != nil {
		was := r.state
		st := *p.State
		st.Attached, st.Paused, st.PausedWhy = true, was.Paused, was.PausedWhy
		r.state = st
		if r.sent && (st.Turn > r.sentAt || st.State == proto.ChatEnded) {
			r.sent = false
		}
		if st.State == proto.ChatIdle && was.State != proto.ChatIdle || st.State == proto.ChatEnded && was.State != proto.ChatEnded {
			switch st.Stop {
			case proto.ChatStopInterrupted:
				r.pauseLocked("stopped")
			case proto.ChatStopFailed, proto.ChatStopAgentEnded:
				r.pauseLocked("the last turn failed")
			}
			queue = r.state.Paused != was.Paused
		}
	}
	r.broadcastLocked(items, p.State != nil, queue)
	r.drainLocked()
	return nil
}

// chatSubscribe sends the chat so far and then each change.
func (s *Server) chatSubscribe(c *client, p proto.ChatSubscribeParams) (proto.ChatBatch, *proto.Error) {
	if e, ok := s.termPane(p.ID); ok {
		return s.termSubscribe(c, e, p)
	}
	r, perr := s.chatRoomFor(p.ID)
	if perr != nil {
		return proto.ChatBatch{}, perr
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.subs[c] = true
	b := proto.ChatBatch{ID: p.ID, Items: []proto.ChatItem{}, Queue: slices.Clone(r.queue), QueueSet: true, Reset: true}
	st := r.state
	b.State = &st
	if r.j != nil {
		b.Items, b.Reset = r.j.Since(p.Epoch, p.Seq)
		b.Epoch, b.Seq = r.j.Epoch(), r.j.Seq()
	}
	return b, nil
}

func (s *Server) chatUnsubscribe(c *client, id string) {
	if r := s.chats.room(id, false); r != nil {
		r.mu.Lock()
		delete(r.subs, c)
		r.mu.Unlock()
	}
}

// chatSend hands a message to the agent: sent when it is free, queued
// while it works, or added to the turn running — and a steer while an
// approval or a question waits is queued instead, since it must not be
// taken for the answer.
func (s *Server) chatSend(p proto.ChatSendParams) (proto.ChatSendResult, *proto.Error) {
	if strings.TrimSpace(p.Text) == "" && len(p.Files) == 0 {
		return proto.ChatSendResult{}, proto.Errorf(proto.ErrBadRequest, "nothing to send")
	}
	if _, ok := s.termPane(p.ID); ok {
		// Typed into the agent, which takes it when it is free: steering
		// is a Chat session's.
		if p.Dispatch == proto.ChatDispatchSteer {
			return proto.ChatSendResult{}, proto.Errorf(proto.ErrBadRequest, "steering is %s", termWhy)
		}
		text := p.Text
		if len(p.Files) > 0 {
			text += "\n\nAttached: " + strings.Join(p.Files, ", ")
		}
		if _, perr := s.promptAgent(proto.AgentPromptParams{ID: p.ID, Text: text}); perr != nil {
			return proto.ChatSendResult{}, perr
		}
		return proto.ChatSendResult{Done: "sent"}, nil
	}
	r, perr := s.chatRoomFor(p.ID)
	if perr != nil {
		return proto.ChatSendResult{}, perr
	}
	limit := chatQueueLimit()
	r.mu.Lock()
	defer r.mu.Unlock()
	full := func() *proto.Error {
		return proto.Errorf(proto.ErrQueueFull, "the queue is full (%d waiting, [chat] queue_max): try again once one has gone", len(r.queue))
	}
	queue := func(why string) proto.ChatSendResult {
		r.queueN++
		q := proto.ChatQueued{ID: "q" + strconv.FormatInt(time.Now().UnixNano(), 36) + strconv.Itoa(r.queueN), Text: p.Text, Files: p.Files, Time: time.Now(), By: p.By, Context: p.Context}
		r.queue = append(r.queue, q)
		r.saveQueueLocked()
		r.broadcastLocked(nil, false, true)
		return proto.ChatSendResult{Done: "queued", Queued: q.ID, Why: why}
	}
	switch p.Dispatch {
	case proto.ChatDispatchNow:
		if r.busyLocked() {
			return proto.ChatSendResult{}, proto.Errorf(proto.ErrAgentBlocked, "the agent is working: queue the message or steer with it")
		}
		if !r.sendLocked(p.Text, p.Files, p.Context) {
			return proto.ChatSendResult{}, proto.Errorf(proto.ErrBadRequest, "the chat's host is not connected")
		}
		return proto.ChatSendResult{Done: "sent"}, nil
	case proto.ChatDispatchSteer:
		if !r.state.Caps.Steer {
			why := r.state.Caps.Why["steer"]
			if why == "" {
				why = "this agent cannot be steered"
			}
			return proto.ChatSendResult{}, proto.Errorf(proto.ErrBadRequest, "%s: queue the message instead", why)
		}
		switch {
		case r.state.State == proto.ChatBlocked:
			if len(r.queue) >= limit {
				return proto.ChatSendResult{}, full()
			}
			return queue("an approval or a question is waiting: queued rather than steered"), nil
		case r.state.State == proto.ChatWorking && r.host != nil:
			if !r.commandLocked(proto.ChatHostCommand{Op: proto.ChatCmdSteer, Text: p.Text, Files: p.Files}) {
				if len(r.queue) >= limit {
					return proto.ChatSendResult{}, full()
				}
				return queue("the host did not take it"), nil
			}
			return proto.ChatSendResult{Done: "steered"}, nil
		case r.sent:
			// Handed to the host and not yet begun: the turn it would
			// steer is not running yet, so it waits its turn.
			if len(r.queue) >= limit {
				return proto.ChatSendResult{}, full()
			}
			return queue("the turn has not begun yet: queued rather than steered"), nil
		}
	case "", proto.ChatDispatchQueue:
	default:
		return proto.ChatSendResult{}, proto.Errorf(proto.ErrBadRequest, "no dispatch %q", p.Dispatch)
	}
	if !r.busyLocked() && len(r.queue) == 0 && r.sendLocked(p.Text, p.Files, p.Context) {
		return proto.ChatSendResult{Done: "sent"}, nil
	}
	why := ""
	switch {
	case r.host == nil:
		why = "the chat's host is not connected"
	case r.state.Paused:
		why = "the queue is paused: " + r.state.PausedWhy
	}
	if len(r.queue) >= limit {
		return proto.ChatSendResult{}, full()
	}
	return queue(why), nil
}

func (s *Server) chatQueue(method string, p proto.ChatQueueParams) ([]proto.ChatQueued, *proto.Error) {
	r, perr := s.chatRoomFor(p.ID)
	if perr != nil {
		return nil, perr
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	at := -1
	for i, q := range r.queue {
		if q.ID == p.Item {
			at = i
		}
	}
	if method != proto.MethodChatQueueList && method != proto.MethodChatQueueResume && at < 0 {
		return nil, proto.Errorf(proto.ErrNotFound, "no queued message %q: it may have been sent", p.Item)
	}
	switch method {
	case proto.MethodChatQueueList:
		return slices.Clone(r.queue), nil
	case proto.MethodChatQueueEdit:
		if strings.TrimSpace(p.Text) == "" {
			return nil, proto.Errorf(proto.ErrBadRequest, "drop it rather than leave it empty")
		}
		r.queue[at].Text = p.Text
	case proto.MethodChatQueueMove:
		to := min(max(at+p.Delta, 0), len(r.queue)-1)
		q := r.queue[at]
		r.queue = slices.Delete(r.queue, at, at+1)
		r.queue = slices.Insert(r.queue, to, q)
	case proto.MethodChatQueueDrop:
		r.queue = slices.Delete(r.queue, at, at+1)
		if len(r.queue) == 0 {
			r.state.Paused, r.state.PausedWhy = false, ""
		}
	case proto.MethodChatQueueResume:
		r.state.Paused, r.state.PausedWhy = false, ""
	}
	r.saveQueueLocked()
	r.broadcastLocked(nil, method == proto.MethodChatQueueResume || method == proto.MethodChatQueueDrop, true)
	r.drainLocked()
	return slices.Clone(r.queue), nil
}

// chatAnswer answers an approval or a question, if nobody has: compared
// on the item's version, so the first answer wins and every other device
// is told whose it was.
func (s *Server) chatAnswer(p proto.ChatAnswerParams) (proto.ChatItem, *proto.Error) {
	r, perr := s.chatRoomFor(p.ID)
	if perr != nil {
		return proto.ChatItem{}, perr
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.j == nil {
		return proto.ChatItem{}, proto.Errorf(proto.ErrNotFound, "no item %q", p.Item)
	}
	it, ok := r.j.Get(p.Item)
	if !ok {
		return proto.ChatItem{}, proto.Errorf(proto.ErrNotFound, "no item %q", p.Item)
	}
	switch {
	case it.Kind != proto.ChatKindApproval && it.Kind != proto.ChatKindQuestion && !(it.Kind == proto.ChatKindPlan && it.Approval != nil):
		return proto.ChatItem{}, proto.Errorf(proto.ErrBadRequest, "%s asks nothing", p.Item)
	case it.Answer != nil:
		by := it.AnsweredBy
		if by == "" {
			by = "another device"
		}
		return it, proto.Errorf(proto.ErrChatAnswered, "already answered on %s at %s", by, it.AnsweredAt.Local().Format("15:04"))
	case it.EndedAs != "":
		return it, proto.Errorf(proto.ErrChatAnswered, "it is over: %s", strings.ReplaceAll(it.EndedAs, "_", " "))
	case p.Ver != 0 && p.Ver != it.Ver:
		return it, proto.Errorf(proto.ErrChatAnswered, "it changed since you saw it")
	}
	if it.Approval != nil && it.Kind != proto.ChatKindQuestion && p.Answer.Option != "" {
		known := false
		for _, o := range it.Approval.Options {
			known = known || o.ID == p.Answer.Option
		}
		if !known {
			return proto.ChatItem{}, proto.Errorf(proto.ErrBadRequest, "%s has no option %q", p.Item, p.Answer.Option)
		}
	}
	if r.host == nil {
		return proto.ChatItem{}, proto.Errorf(proto.ErrBadRequest, "the chat's host is not connected; the answer would reach nobody")
	}
	a := p.Answer
	it.Answer, it.AnsweredBy, it.AnsweredAt = &a, p.By, time.Now()
	if it.AnsweredBy == "" {
		it.AnsweredBy = "conch"
	}
	stored, err := r.j.Put(it)
	if err != nil {
		return proto.ChatItem{}, proto.Errorf(proto.ErrInternal, "%v", err)
	}
	r.commandLocked(proto.ChatHostCommand{Op: proto.ChatCmdAnswer, Item: p.Item, Answer: &a})
	r.broadcastLocked([]proto.ChatItem{stored}, false, false)
	return stored, nil
}

// chatInterrupt is the agent's own interrupt, or with Force the end of its
// process; the queue waits after either.
func (s *Server) chatInterrupt(p proto.ChatInterruptParams) *proto.Error {
	if _, ok := s.termPane(p.ID); ok {
		// The agent's own interrupt key; Force is ctrl+c.
		_, perr := s.interruptAgent(proto.AgentInterruptParams{ID: p.ID, Hard: p.Force})
		return perr
	}
	r, perr := s.chatRoomFor(p.ID)
	if perr != nil {
		return perr
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	op := proto.ChatCmdInterrupt
	if p.Force {
		op = proto.ChatCmdForce
	}
	if !r.commandLocked(proto.ChatHostCommand{Op: op}) {
		return proto.Errorf(proto.ErrBadRequest, "the chat's host is not connected")
	}
	r.pauseLocked("stopped")
	r.broadcastLocked(nil, true, true)
	return nil
}

// chatSet changes what the agent runs with, refused — never faked — for
// a change its protocol cannot make.
func (s *Server) chatSet(p proto.ChatSetParams) *proto.Error {
	r, perr := s.chatRoomFor(p.ID)
	if perr != nil {
		return perr
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	caps := r.state.Caps
	refuse := func(feature, fallback string) *proto.Error {
		why := caps.Why[feature]
		if why == "" {
			why = fallback
		}
		return proto.Errorf(proto.ErrBadRequest, "%s", why)
	}
	switch {
	case p.Model != "" && !caps.SetModel:
		return refuse("set_model", "this agent's model cannot be changed while it runs")
	case p.PlanSet && !caps.Plan:
		return refuse("plan", "this agent has no plan mode")
	case p.Effort != "" && !slices.Contains(caps.Efforts, p.Effort):
		return refuse("effort", fmt.Sprintf("this agent has no effort %q", p.Effort))
	case p.Permission != "" && !slices.Contains(caps.Permissions, p.Permission):
		return refuse("permission", fmt.Sprintf("this agent cannot be given the permission %q", p.Permission))
	}
	set := p
	if !r.commandLocked(proto.ChatHostCommand{Op: proto.ChatCmdSet, Set: &set}) {
		return proto.Errorf(proto.ErrBadRequest, "the chat's host is not connected")
	}
	return nil
}

func (s *Server) chatOutput(p proto.ChatOutputParams) (proto.ChatOutput, *proto.Error) {
	r, perr := s.chatRoomFor(p.ID)
	if perr != nil {
		return proto.ChatOutput{}, perr
	}
	r.mu.Lock()
	j := r.j
	r.mu.Unlock()
	if j == nil {
		return proto.ChatOutput{}, proto.Errorf(proto.ErrNotFound, "no item %q", p.Item)
	}
	text, err := j.Output(p.Item)
	if err != nil {
		return proto.ChatOutput{}, proto.Errorf(proto.ErrNotFound, "%v", err)
	}
	return proto.ChatOutput{Text: text}, nil
}

// chatDispatch is the chat.* methods' part of dispatch.
func (s *Server) chatDispatch(c *client, msg proto.Message) (any, *proto.Error, bool) {
	switch msg.Method {
	case proto.MethodChatHostAttach:
		p, perr := decode[proto.ChatHostAttachParams](msg)
		if perr != nil {
			return nil, perr, true
		}
		r, perr := s.chatHostAttach(c, p)
		return r, perr, true
	case proto.MethodChatHostEvent:
		p, perr := decode[proto.ChatHostEventParams](msg)
		if perr != nil {
			return nil, perr, true
		}
		return struct{}{}, s.chatHostEvent(c, p), true
	case proto.MethodChatSubscribe:
		p, perr := decode[proto.ChatSubscribeParams](msg)
		if perr != nil {
			return nil, perr, true
		}
		r, perr := s.chatSubscribe(c, p)
		return r, perr, true
	case proto.MethodChatUnsubscribe:
		p, perr := decode[proto.PaneRef](msg)
		if perr != nil {
			return nil, perr, true
		}
		s.chatUnsubscribe(c, p.ID)
		return struct{}{}, nil, true
	case proto.MethodChatSend:
		p, perr := decode[proto.ChatSendParams](msg)
		if perr != nil {
			return nil, perr, true
		}
		r, perr := s.chatSend(p)
		return r, perr, true
	case proto.MethodChatQueueList, proto.MethodChatQueueEdit, proto.MethodChatQueueMove, proto.MethodChatQueueDrop, proto.MethodChatQueueResume:
		p, perr := decode[proto.ChatQueueParams](msg)
		if perr != nil {
			return nil, perr, true
		}
		q, perr := s.chatQueue(msg.Method, p)
		if q == nil {
			q = []proto.ChatQueued{}
		}
		return q, perr, true
	case proto.MethodChatAnswer:
		p, perr := decode[proto.ChatAnswerParams](msg)
		if perr != nil {
			return nil, perr, true
		}
		it, perr := s.chatAnswer(p)
		return it, perr, true
	case proto.MethodChatInterrupt:
		p, perr := decode[proto.ChatInterruptParams](msg)
		if perr != nil {
			return nil, perr, true
		}
		return struct{}{}, s.chatInterrupt(p), true
	case proto.MethodChatSet:
		p, perr := decode[proto.ChatSetParams](msg)
		if perr != nil {
			return nil, perr, true
		}
		return struct{}{}, s.chatSet(p), true
	case proto.MethodChatRestore, proto.MethodChatRewind:
		p, perr := decode[proto.ChatTurnParams](msg)
		if perr != nil {
			return nil, perr, true
		}
		if msg.Method == proto.MethodChatRestore {
			r, perr := s.chatRestore(p)
			return r, perr, true
		}
		r, perr := s.chatRewind(p)
		return r, perr, true
	case proto.MethodChatFork:
		p, perr := decode[proto.ChatTurnParams](msg)
		if perr != nil {
			return nil, perr, true
		}
		info, perr := s.chatFork(p)
		return info, perr, true
	case proto.MethodChatSearch:
		p, perr := decode[proto.ChatSearchParams](msg)
		if perr != nil {
			return nil, perr, true
		}
		return s.chats.search(p), nil, true
	case proto.MethodChatAsk:
		p, perr := decode[proto.ChatAskParams](msg)
		if perr != nil {
			return nil, perr, true
		}
		info, perr := s.chatAsk(p)
		return info, perr, true
	case proto.MethodChatChanges:
		p, perr := decode[proto.ChatChangesParams](msg)
		if perr != nil {
			return nil, perr, true
		}
		r, perr := s.chatChanges(p)
		return r, perr, true
	case proto.MethodChatOutput:
		p, perr := decode[proto.ChatOutputParams](msg)
		if perr != nil {
			return nil, perr, true
		}
		r, perr := s.chatOutput(p)
		return r, perr, true
	}
	return nil, nil, false
}

// chatDefaults is what a new Chat session of agent starts with (chatStart),
// [chat] read from config.toml now.
func (s *Server) chatDefaults(agent, perm, model string) (string, bool, string) {
	cfg, _ := config.Load()
	return chatStart(cfg.Chat, agent, perm, model)
}

// chatStart is what a new Chat session of agent runs with: the permission
// and model asked for, else [chat]'s — "plan" being Ask in plan mode,
// "full" only for the agents full_agents names — else Ask and the
// agent's own model.
func chatStart(c config.ChatCfg, agent, perm, model string) (string, bool, string) {
	plan := false
	if perm == "" {
		perm = c.Permission
		switch {
		case perm == config.ChatPermPlan:
			perm, plan = proto.ChatPermAsk, true
		case perm == proto.ChatPermFull && !c.FullFor(agent):
			perm = proto.ChatPermAsk
		}
	}
	if perm == "" {
		perm = proto.ChatPermAsk
	}
	if model == "" {
		model = c.Models[agent]
	}
	return perm, plan, model
}

// holdQueue holds pane's chat queue while a switch waits for the turn to
// end, or lets it go again — and sends what is next — when the switch is
// called off or fails.
func (h *chatHub) holdQueue(pane string, on bool) {
	r := h.room(pane, false)
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.hold = on
	if !on {
		r.drainLocked()
	}
}

// chatQueueLimit is how many messages a chat's queue holds, read from
// config.toml each time so a change counts at once.
func chatQueueLimit() int {
	cfg, err := config.Load()
	if err != nil {
		return config.DefaultChatQueueMax
	}
	return cfg.Chat.QueueLimit()
}
