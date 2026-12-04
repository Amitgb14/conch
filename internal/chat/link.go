package chat

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"time"

	"github.com/Amitgb14/conch/internal/client"
	"github.com/Amitgb14/conch/internal/proto"
)

// ServerLink is the host's Link to its own server over the socket, with
// the pane's token: it reconnects when the server goes — a reload execs
// it, the pty carries the host through — attaches again, and sends what
// it kept meanwhile. Items kept are merged by ID, so a long absence costs
// one copy of each item rather than every version of it.
type ServerLink struct {
	sock string
	dial func(sock string) (*client.Client, error)

	mu       sync.Mutex
	c        *client.Client
	attach   *proto.ChatHostAttachParams // what to say again on reconnecting
	kept     []string                    // item IDs in order
	items    map[string]keptItem
	gen      int
	state    *proto.ChatState
	cmds     chan proto.ChatHostCommand
	wake     chan struct{}
	closed   bool
	attached bool
	// ever says an attach went through once: later ones are a reconnect,
	// not a host that has just started.
	ever bool
}

// keptItem is an item waiting to be sent, and which change it is, so
// one changed while it was on its way stays to be sent again.
type keptItem struct {
	it  proto.ChatItem
	gen int
}

// NewServerLink is a link to the server at sock. It tries for up to wait
// to connect before it returns — the host asks the journal what it has
// before it starts the agent — and then goes on trying in the
// background, so a host starts whether or not the server is there.
func NewServerLink(sock string, wait time.Duration) *ServerLink {
	l := &ServerLink{sock: sock, items: map[string]keptItem{}, cmds: make(chan proto.ChatHostCommand, 64), wake: make(chan struct{}, 1),
		dial: func(sock string) (*client.Client, error) { return client.Dial(sock, "conch chat") }}
	deadline := time.Now().Add(wait)
	for {
		c, err := l.dial(sock)
		if err == nil {
			l.c = c
			go l.read(c)
			break
		}
		if time.Now().After(deadline) {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	go l.loop()
	return l
}

// Close ends the link.
func (l *ServerLink) Close() {
	l.mu.Lock()
	l.closed = true
	c := l.c
	l.mu.Unlock()
	if c != nil {
		c.Close()
	}
	l.poke()
}

func (l *ServerLink) poke() {
	select {
	case l.wake <- struct{}{}:
	default:
	}
}

// loop keeps the link up and what was kept flowing.
func (l *ServerLink) loop() {
	backoff := 50 * time.Millisecond
	for {
		l.mu.Lock()
		if l.closed {
			l.mu.Unlock()
			return
		}
		c := l.c
		l.mu.Unlock()
		if c == nil {
			nc, err := l.dial(l.sock)
			if err != nil {
				select {
				case <-time.After(backoff):
				case <-l.wake:
				}
				backoff = min(backoff*2, 2*time.Second)
				continue
			}
			backoff = 50 * time.Millisecond
			l.mu.Lock()
			l.c = nc
			l.mu.Unlock()
			go l.read(nc)
			c = nc
			if !l.reattach(c) {
				continue
			}
		}
		l.flush(c)
		select {
		case <-l.wake:
		case <-time.After(time.Second):
		}
	}
}

// reattach says again which chat this is, after the server came back.
func (l *ServerLink) reattach(c *client.Client) bool {
	l.mu.Lock()
	a := l.attach
	l.mu.Unlock()
	if a == nil {
		return true
	}
	p := l.again()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var r proto.ChatHostAttachResult
	if err := c.Call(ctx, proto.MethodChatHostAttach, p, &r); err != nil {
		l.drop(c)
		return false
	}
	l.mu.Lock()
	l.attached, l.ever = true, true
	l.mu.Unlock()
	return true
}

// again is what a reattach says: the first attach with the state as it
// is now, and the journal the chat was first kept under, which a session
// changed since (/clear) would otherwise lose.
func (l *ServerLink) again() proto.ChatHostAttachParams {
	l.mu.Lock()
	p := *l.attach
	p.Fresh = !l.ever
	l.mu.Unlock()
	if p.Journal == "" && p.State.Session != "" {
		p.Journal = p.State.Agent + "-" + p.State.Session
	}
	if st := l.lastState(); st != nil {
		p.State = *st
	}
	return p
}

func (l *ServerLink) lastState() *proto.ChatState {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.state == nil {
		return nil
	}
	st := *l.state
	return &st
}

func (l *ServerLink) drop(c *client.Client) {
	c.Close()
	l.mu.Lock()
	if l.c == c {
		l.c = nil
		l.attached = false
	}
	l.mu.Unlock()
}

// read hands the server's commands on until the connection ends.
func (l *ServerLink) read(c *client.Client) {
	for m := range c.Events {
		if m.Event != proto.EventChatHostCommand {
			continue
		}
		var cmd proto.ChatHostCommand
		if json.Unmarshal(m.Data, &cmd) == nil {
			l.cmds <- cmd
		}
	}
	l.drop(c)
	l.poke()
}

// flush sends what was kept, while the link is attached.
func (l *ServerLink) flush(c *client.Client) {
	for {
		l.mu.Lock()
		if !l.attached || (len(l.kept) == 0 && l.state == nil) {
			l.mu.Unlock()
			return
		}
		p := proto.ChatHostEventParams{ID: l.attach.ID}
		n := min(len(l.kept), 64)
		gens := map[string]int{}
		for _, id := range l.kept[:n] {
			k := l.items[id]
			p.Items = append(p.Items, k.it)
			gens[id] = k.gen
		}
		sentState := l.state
		if sentState != nil {
			st := *sentState
			p.State = &st
		}
		l.mu.Unlock()
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		err := c.Call(ctx, proto.MethodChatHostEvent, p, nil)
		cancel()
		if err != nil {
			l.drop(c)
			return
		}
		l.mu.Lock()
		for id, gen := range gens {
			// A newer version kept meanwhile stays to be sent.
			if l.items[id].gen == gen {
				delete(l.items, id)
			}
		}
		rest := l.kept[:0]
		for _, id := range l.kept {
			if _, ok := l.items[id]; ok {
				rest = append(rest, id)
			}
		}
		l.kept = rest
		if l.state == sentState {
			l.state = nil
		}
		l.mu.Unlock()
	}
}

// Attach implements Link.
func (l *ServerLink) Attach(ctx context.Context, p proto.ChatHostAttachParams) (proto.ChatHostAttachResult, error) {
	l.mu.Lock()
	keep := p
	l.attach = &keep
	c := l.c
	l.mu.Unlock()
	var r proto.ChatHostAttachResult
	if c == nil {
		// Not there yet: said when the link connects.
		l.poke()
		return r, errors.New("the conch server is not connected yet")
	}
	if err := c.Call(ctx, proto.MethodChatHostAttach, p, &r); err != nil {
		return r, err
	}
	l.mu.Lock()
	l.attached, l.ever = true, true
	l.mu.Unlock()
	return r, nil
}

// Event implements Link: kept, and sent as soon as it can be.
func (l *ServerLink) Event(p proto.ChatHostEventParams) {
	l.mu.Lock()
	for _, it := range p.Items {
		if _, ok := l.items[it.ID]; !ok {
			l.kept = append(l.kept, it.ID)
		}
		l.gen++
		l.items[it.ID] = keptItem{it: it, gen: l.gen}
	}
	if p.State != nil {
		st := *p.State
		l.state = &st
		if l.attach != nil {
			// The journal is the session's the chat was first kept under:
			// noted before a new session (/clear) takes its place.
			if a := l.attach; a.Journal == "" && a.State.Session != "" && st.Session != a.State.Session {
				a.Journal = a.State.Agent + "-" + a.State.Session
			}
			l.attach.State = st
		}
	}
	l.mu.Unlock()
	l.poke()
}

// Commands implements Link.
func (l *ServerLink) Commands() <-chan proto.ChatHostCommand { return l.cmds }

func (l *ServerLink) call(ctx context.Context, method string, params, out any) error {
	l.mu.Lock()
	c := l.c
	attached := l.attached
	l.mu.Unlock()
	if c == nil || !attached {
		return errors.New("the conch server is not connected")
	}
	return c.Call(ctx, method, params, out)
}

func (l *ServerLink) pane() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.attach == nil {
		return ""
	}
	return l.attach.ID
}

// Send implements Link.
func (l *ServerLink) Send(ctx context.Context, text string) (proto.ChatSendResult, error) {
	var r proto.ChatSendResult
	err := l.call(ctx, proto.MethodChatSend, proto.ChatSendParams{ID: l.pane(), Text: text, By: "its terminal"}, &r)
	return r, err
}

// Resume implements Link.
func (l *ServerLink) Resume(ctx context.Context) error {
	return l.call(ctx, proto.MethodChatQueueResume, proto.ChatQueueParams{ID: l.pane()}, nil)
}

// Answer implements Link.
func (l *ServerLink) Answer(ctx context.Context, item string, a proto.ChatAnswer) error {
	return l.call(ctx, proto.MethodChatAnswer, proto.ChatAnswerParams{ID: l.pane(), Item: item, Answer: a, By: "its terminal"}, nil)
}

// Interrupt implements Link.
func (l *ServerLink) Interrupt(ctx context.Context, force bool) error {
	return l.call(ctx, proto.MethodChatInterrupt, proto.ChatInterruptParams{ID: l.pane(), Force: force}, nil)
}
