package server

import (
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/Amitgb14/conch/internal/proto"
)

// What a TUI is showing is the TUI's, not the server's: the server owns
// the panes and knows nothing of tabs, splits or which one has the
// keyboard. But an agent in a pane can only reach the server, so for it
// to see the screen — or ask for something to be put in front of the
// person — the server carries both ways. A TUI publishes its layout
// (view.state), anything may read the last one (view.get), and a request
// to show panes together (view.show) is passed to every client as an
// event for the TUIs to act on.
//
// It is a request and not an order on purpose. A client showing another
// machine, or a phone with one pane on screen, does what it can and the
// person's own arrangement is never taken apart underneath them.

// viewBook keeps the last view each client published, newest first when
// asked. A client that goes away takes its view with it: a layout nobody
// is looking at is not an answer to "what is on screen".
type viewBook struct {
	mu    sync.Mutex
	views map[*client]proto.ViewState
}

func newViewBook() *viewBook { return &viewBook{views: map[*client]proto.ViewState{}} }

// put records what c is showing. An empty state (no tabs) is kept as
// such: a TUI with nothing open is a true answer.
func (b *viewBook) put(c *client, v proto.ViewState, now time.Time) {
	v.At = now
	b.mu.Lock()
	defer b.mu.Unlock()
	b.views[c] = v
}

// forget drops a client's view when it disconnects.
func (b *viewBook) forget(c *client) {
	b.mu.Lock()
	defer b.mu.Unlock()
	delete(b.views, c)
}

// latest is the most recently published view, and whether there is one.
// With a terminal and a phone both connected the newest wins, which is
// the screen somebody was last looking at.
func (b *viewBook) latest() (proto.ViewState, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	var best proto.ViewState
	found := false
	for _, v := range b.views {
		if !found || v.At.After(best.At) {
			best, found = v, true
		}
	}
	return best, found
}

// viewState records a client's layout.
func (s *Server) viewState(c *client, v proto.ViewState) {
	s.views.put(c, v, time.Now())
}

// viewGet answers with the newest layout a client published. Nothing
// published means no TUI is connected, which is a different answer from
// an empty one, so Tabs is nil and nothing pretends otherwise.
func (s *Server) viewGet() proto.ViewState {
	v, _ := s.views.latest()
	return v
}

// viewShow passes a request to show panes together to every client. The
// panes are checked here so an agent asking for one that does not exist
// is told, rather than finding out from a TUI that quietly did nothing.
func (s *Server) viewShow(p proto.ViewShowParams) (proto.ViewShowResult, *proto.Error) {
	if len(p.Panes) == 0 {
		return proto.ViewShowResult{}, proto.Errorf(proto.ErrBadRequest, "name at least one pane to show")
	}
	if perr := checkSplit(p.Split, p.Beside, s); perr != nil {
		return proto.ViewShowResult{}, perr
	}
	seen := map[string]bool{}
	panes := make([]string, 0, len(p.Panes))
	for _, id := range p.Panes {
		if seen[id] {
			continue // asking twice for the same pane is one split, not two
		}
		if _, err := s.get(id); err != nil {
			return proto.ViewShowResult{}, err
		}
		seen[id] = true
		panes = append(panes, id)
	}
	p.Panes = panes
	s.broadcast(proto.EventViewShow, p)
	return proto.ViewShowResult{Panes: panes}, nil
}

// browserOpen passes a request for a web page to the clients that show a
// browser — Conch.app's windows — and to nobody else: a TUI has no
// browser to open it in. With none connected the asker is told so, which
// is the difference between an agent saying "opened it" and saying "open
// Conch.app first". An action on a browser already open goes only to the
// window holding it.
func (s *Server) browserOpen(c *client, p proto.BrowserOpenParams) (proto.BrowserOpenResult, *proto.Error) {
	p.URL = strings.TrimSpace(p.URL)
	switch p.Action {
	case "", "go":
		if p.URL == "" {
			return proto.BrowserOpenResult{}, proto.Errorf(proto.ErrBadRequest, "name a page to open")
		}
		// The address is what the app's address bar would be given, so
		// "localhost:3000" stands; a script or a page made of its own
		// address is not something to open on an agent's word.
		low := strings.ToLower(p.URL)
		if strings.ContainsAny(p.URL, " \t\r\n") || strings.HasPrefix(low, "javascript:") || strings.HasPrefix(low, "data:") {
			return proto.BrowserOpenResult{}, proto.Errorf(proto.ErrBadRequest, "%q is not an address to open", p.URL)
		}
	case "reload", "close":
		p.URL = ""
	default:
		return proto.BrowserOpenResult{}, proto.Errorf(proto.ErrBadRequest, "a browser is opened, sent somewhere (go), reloaded or closed, not %q", p.Action)
	}
	if perr := checkSplit(p.Split, p.Beside, s); perr != nil {
		return proto.BrowserOpenResult{}, perr
	}
	shows := s.browserClients()
	if len(shows) == 0 {
		return proto.BrowserOpenResult{}, proto.Errorf(proto.ErrNotFound,
			"no Conch.app window is connected to this machine's server to show a browser in; the browser is Conch.app's")
	}
	if p.Action != "" {
		owner, b, perr := s.pickBrowser(shows, p.Browser, p.Beside)
		switch {
		case perr != nil && p.Action == "go" && p.Browser == "" && p.Split != "":
			p.Action = "" // nothing beside it to send there: open one, as asked
		case perr != nil:
			return proto.BrowserOpenResult{}, perr
		default:
			if perr := s.browserInScope(c, b); perr != nil {
				return proto.BrowserOpenResult{}, perr
			}
			p.Browser = b.ID
			owner.send(proto.Message{Event: proto.EventBrowserOpen, Data: proto.Marshal(p)})
			return proto.BrowserOpenResult{Clients: 1, Browser: b.ID}, nil
		}
	}
	msg := proto.Message{Event: proto.EventBrowserOpen, Data: proto.Marshal(p)}
	for _, c := range shows {
		c.send(msg)
	}
	return proto.BrowserOpenResult{Clients: len(shows), Opened: p.Action == "" && p.URL != ""}, nil
}

// browserClients is every connection that said it shows a browser.
func (s *Server) browserClients() []*client {
	s.mu.Lock()
	defer s.mu.Unlock()
	var shows []*client
	for c := range s.clients {
		c.mu.Lock()
		if c.browser {
			shows = append(shows, c)
		}
		c.mu.Unlock()
	}
	return shows
}

// browserState records which browsers a client holds.
func (c *client) setBrowsers(st proto.BrowserState) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.browsers = st.Browsers
}

// browserList is every browser the connected clients hold, those in front
// first, then by ID so the list reads the same each time. A client that
// went away took its browsers with it.
func (s *Server) browserList() proto.BrowserState {
	out := proto.BrowserState{Browsers: []proto.BrowserInfo{}}
	for _, c := range s.browserClients() {
		c.mu.Lock()
		out.Browsers = append(out.Browsers, c.browsers...)
		c.mu.Unlock()
	}
	sort.SliceStable(out.Browsers, func(i, j int) bool {
		a, b := out.Browsers[i], out.Browsers[j]
		if a.Shown != b.Shown {
			return a.Shown
		}
		return a.ID < b.ID
	})
	return out
}

// pickBrowser finds the browser an action is for: the one named, else the
// one in a tab with the pane beside — the one in front when there are
// several — and the client holding it.
func (s *Server) pickBrowser(shows []*client, id, beside string) (*client, proto.BrowserInfo, *proto.Error) {
	var found []proto.BrowserInfo
	var owners []*client
	for _, c := range shows {
		c.mu.Lock()
		for _, b := range c.browsers {
			if (id != "" && b.ID == id) || (id == "" && beside != "" && slices.Contains(b.Panes, beside)) {
				found, owners = append(found, b), append(owners, c)
			}
		}
		c.mu.Unlock()
	}
	switch {
	case len(found) == 0 && id != "":
		return nil, proto.BrowserInfo{}, proto.Errorf(proto.ErrNotFound, "no browser %s is open; conch browse ls lists them", id)
	case len(found) == 0 && beside != "":
		return nil, proto.BrowserInfo{}, proto.Errorf(proto.ErrNotFound, "no browser is open beside %s; conch browse ls lists them", beside)
	case len(found) == 0:
		return nil, proto.BrowserInfo{}, proto.Errorf(proto.ErrBadRequest, "say which browser: conch browse ls lists them")
	}
	for i, b := range found {
		if b.Shown {
			return owners[i], b, nil
		}
	}
	return owners[0], found[0], nil
}

// browserInScope keeps an agent to the browsers beside its own panes: a
// browser in a tab of the person's, or beside another project's agent,
// is not its to send somewhere or close.
func (s *Server) browserInScope(c *client, b proto.BrowserInfo) *proto.Error {
	caller, ok := s.scopedCaller(c)
	if !ok {
		return nil
	}
	for _, id := range b.Panes {
		if s.paneInScope(caller, proto.MethodBrowserOpen, id) == nil {
			return nil
		}
	}
	return outOfScope(caller, "act on browser %s: it is not beside any pane of this agent's", b.ID)
}

// checkSplit refuses a direction the clients do not know and a pane to
// split beside that is not there, so the asker is told rather than a
// window quietly doing something else.
func checkSplit(split, beside string, s *Server) *proto.Error {
	switch split {
	case "", "right", "down":
	default:
		return proto.Errorf(proto.ErrBadRequest, "split is right or down, not %q", split)
	}
	if beside != "" {
		if _, err := s.get(beside); err != nil {
			return err
		}
	}
	return nil
}
