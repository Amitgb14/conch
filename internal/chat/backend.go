package chat

import (
	"context"
	"fmt"
	"sort"
	"sync"
	"sync/atomic"

	"github.com/Amitgb14/conch/internal/proto"
)

// A backend speaks one agent's protocol and says what it does as
// proto.ChatItems. It knows nothing of turns' numbers, the journal or the
// server: the host gives items their turn, settles what a turn left open
// and coalesces streaming text.

// Event is one thing a session reports.
type Event struct {
	// Item is an item new or changed; Partial while its text streams.
	Item *proto.ChatItem
	// Started says a turn began on the agent's own account — a steer the
	// agent took as a turn of its own, a session reopened mid-turn.
	Started bool
	// Ended ends the turn running.
	Ended *proto.ChatTurnEnd
	// Info is what the session now runs with, when that changed.
	Info *Info
	// Problem is something worth saying that is not the conversation.
	Problem string
	// Settled is an approval or question the agent stopped waiting for.
	Settled string
	// Took says the agent took in the oldest steered message it had not
	// yet, now: within the turn running, or — the turn it was typed in
	// having ended first — as the start of one of its own.
	Took bool
}

// Info is what a session runs with. An empty field is unchanged.
type Info struct {
	Session, Version, Model, Effort, Permission string
	Plan                                        *bool
	Context                                     float64
	Caps                                        *proto.ChatCaps
}

// Options start a session.
type Options struct {
	// Argv runs the agent: its program and conch's flags for it, before
	// the backend adds the protocol's own.
	Argv []string
	Env  []string
	Dir  string
	// Resume is a session to reopen; Replay asks for its history to be
	// reported as items, for a chat that has none of it (one continued
	// from a Terminal session).
	Resume string
	Replay bool
	// Fork makes Resume a new conversation rather than continuing it,
	// through ForkAt (the agent's own name for a turn; "" is all of it).
	Fork   bool
	ForkAt string
	// Model, Effort, Permission and Plan are what to start with; empty is
	// the agent's own default.
	Model, Effort, Permission string
	Plan                      bool
}

// Session is a running agent.
type Session interface {
	// Info is what it runs with now, its Caps included.
	Info() Info
	// Send starts a turn.
	Send(text string, files []string) error
	// Steer adds text to the turn running; an error where it cannot.
	Steer(text string) error
	// Interrupt asks the agent to stop the turn.
	Interrupt() error
	// Rewind takes the conversation back to before the turn the agent
	// calls ref; an error where it cannot.
	Rewind(ref string) error
	// Answer answers approval or question item.
	Answer(item string, a proto.ChatAnswer) error
	// Set changes model, effort, permission or plan mode.
	Set(p proto.ChatSetParams) error
	Events() <-chan Event
	// Done is closed when the agent's process has ended; Why says why.
	Done() <-chan struct{}
	Why() string
	// Close ends the agent's process.
	Close()
}

// starters are the backends, by the name a manifest or adapter gives.
var starters = map[string]func(context.Context, Options) (Session, error){}

var startersMu sync.Mutex

func register(name string, f func(context.Context, Options) (Session, error)) {
	startersMu.Lock()
	defer startersMu.Unlock()
	starters[name] = f
}

// Backends are the backends there are.
func Backends() []string {
	startersMu.Lock()
	defer startersMu.Unlock()
	var out []string
	for k := range starters {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// Start starts backend name.
func Start(ctx context.Context, name string, o Options) (Session, error) {
	startersMu.Lock()
	f := starters[name]
	startersMu.Unlock()
	if f == nil {
		return nil, fmt.Errorf("conch chat speaks no protocol called %q", name)
	}
	if len(o.Argv) == 0 {
		return nil, fmt.Errorf("no command to run the agent with")
	}
	return f(ctx, o)
}

// ids names the items a protocol gives no id of its own: a run's random
// prefix, so a resumed session's items never take those of the run before.
type ids struct {
	run string
	n   atomic.Int64
}

func newIDs() *ids { return &ids{run: newEpoch()[:6]} }

func (g *ids) next(kind string) string {
	return fmt.Sprintf("%s-%s-%d", kind, g.run, g.n.Add(1))
}

// events is a session's event channel, closed once.
type events struct {
	ch   chan Event
	once sync.Once
	done chan struct{}
}

func newEvents() *events {
	return &events{ch: make(chan Event, 1024), done: make(chan struct{})}
}

// emit hands ev on, or drops it once the session has ended.
func (e *events) emit(ev Event) {
	select {
	case <-e.done:
	case e.ch <- ev:
	}
}

func (e *events) item(it proto.ChatItem) { e.emit(Event{Item: &it}) }

func (e *events) end() { e.once.Do(func() { close(e.done) }) }

// why returns the reason a feature is missing, recorded in caps.
func whyNot(c *proto.ChatCaps, feature, why string) {
	if c.Why == nil {
		c.Why = map[string]string{}
	}
	c.Why[feature] = why
}
