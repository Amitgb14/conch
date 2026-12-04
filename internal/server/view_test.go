package server_test

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Amitgb14/conch/internal/client"
	"github.com/Amitgb14/conch/internal/proto"
)

// view.show names panes the server has, refuses one it does not, drops a
// pane asked for twice — one pane twice is one split — and reaches every
// client as an event, since the layout belongs to whoever is drawing it.
func TestViewShowChecksItsPanesAndIsBroadcast(t *testing.T) {
	c, dir := startServer(t)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	events := a5Collect(c)

	var perr error
	if perr = c.Call(ctx, proto.MethodViewShow, proto.ViewShowParams{}, nil); perr == nil {
		t.Fatal("showing nothing was allowed")
	}
	if perr = c.Call(ctx, proto.MethodViewShow, proto.ViewShowParams{Panes: []string{"p404"}}, nil); perr == nil {
		t.Fatal("a pane that is not there was passed on")
	}

	var info proto.PaneInfo
	if err := c.Call(ctx, proto.MethodPaneCreate, proto.PaneCreateParams{
		Name: "one", Command: []string{"/bin/sh", "-c", "read x"}, Cwd: dir, Cols: 20, Rows: 5, NoProject: true,
	}, &info); err != nil {
		t.Fatal(err)
	}
	var res proto.ViewShowResult
	if err := c.Call(ctx, proto.MethodViewShow,
		proto.ViewShowParams{Panes: []string{info.ID, info.ID}, Name: "those two", Why: "claude"}, &res); err != nil {
		t.Fatal(err)
	}
	if len(res.Panes) != 1 || res.Panes[0] != info.ID {
		t.Fatalf("asked twice for one pane: %v", res.Panes)
	}
	events.wait(t, "view.show", func(m proto.Message) bool { return m.Event == proto.EventViewShow })

	// The layout a client publishes is what view.get answers with, and
	// nothing is invented before one does.
	var got proto.ViewState
	if err := c.Call(ctx, proto.MethodViewGet, nil, &got); err != nil || len(got.Tabs) != 0 {
		t.Fatalf("before any TUI: %+v %v", got, err)
	}
	state := proto.ViewState{Client: "tui", Focus: info.ID,
		Tabs: []proto.ViewTab{{Name: "api", Panes: []string{info.ID}, Active: true}}}
	c.Notify(proto.MethodViewState, state)
	deadline := time.Now().Add(5 * time.Second)
	for {
		if err := c.Call(ctx, proto.MethodViewGet, nil, &got); err != nil {
			t.Fatal(err)
		}
		if got.Focus == info.ID && len(got.Tabs) == 1 && got.Tabs[0].Name == "api" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("view.get never answered with what was published: %+v", got)
		}
		time.Sleep(10 * time.Millisecond)
	}
	if got.At.IsZero() {
		t.Fatal("the server did not stamp when it was published")
	}
}

// browser.open reaches only the clients that said they show a browser —
// Conch.app, not a TUI — and says so when none is connected, so an agent
// is told rather than left believing a page opened. What it would open,
// and where, is checked before anything is sent.
func TestBrowserOpenGoesToBrowsersOnly(t *testing.T) {
	c, dir := startServer(t)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	tui := a5Collect(c)

	open := func(c *client.Client, p proto.BrowserOpenParams) (proto.BrowserOpenResult, error) {
		var res proto.BrowserOpenResult
		err := c.Call(ctx, proto.MethodBrowserOpen, p, &res)
		return res, err
	}
	if _, err := open(c, proto.BrowserOpenParams{URL: "http://localhost:3000"}); err == nil || !strings.Contains(err.Error(), "Conch.app") {
		t.Fatalf("with no app connected: %v", err)
	}

	app, err := client.Dial(filepath.Join(dir, "s.sock"), "conch-mac")
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()
	if err := app.Call(ctx, proto.MethodHello, proto.HelloParams{Client: "conch-mac", Protocol: proto.ProtocolVersion,
		Capabilities: []string{proto.ClientCapBrowser}}, nil); err != nil {
		t.Fatal(err)
	}
	shown := a5Collect(app)

	for _, bad := range []proto.BrowserOpenParams{
		{URL: ""}, {URL: "   "}, {URL: "javascript:alert(1)"}, {URL: "DATA:text/html,hi"}, {URL: "http://a b"},
		{URL: "http://localhost:3000", Split: "left"},
		{URL: "http://localhost:3000", Split: "right", Beside: "p404"},
	} {
		if _, err := open(c, bad); err == nil {
			t.Errorf("%+v was passed on", bad)
		}
	}

	var info proto.PaneInfo
	if err := c.Call(ctx, proto.MethodPaneCreate, proto.PaneCreateParams{
		Name: "agent", Command: []string{"/bin/sh", "-c", "read x"}, Cwd: dir, Cols: 20, Rows: 5, NoProject: true,
	}, &info); err != nil {
		t.Fatal(err)
	}
	res, err := open(c, proto.BrowserOpenParams{URL: " localhost:3000 ", Split: "right", Beside: info.ID, Why: "claude"})
	if err != nil || res.Clients != 1 {
		t.Fatalf("open: %+v %v", res, err)
	}
	m := shown.wait(t, "browser.open", func(m proto.Message) bool { return m.Event == proto.EventBrowserOpen })
	var got proto.BrowserOpenParams
	if err := json.Unmarshal(m.Data, &got); err != nil || got.URL != "localhost:3000" || got.Split != "right" || got.Beside != info.ID || got.Why != "claude" {
		t.Fatalf("the app was sent %+v %v", got, err)
	}
	// A view.show carries its direction too, and refuses one nobody knows.
	if err := c.Call(ctx, proto.MethodViewShow, proto.ViewShowParams{Panes: []string{info.ID}, Split: "sideways"}, nil); err == nil {
		t.Fatal("an unknown direction was passed on")
	}
	if err := c.Call(ctx, proto.MethodViewShow, proto.ViewShowParams{Panes: []string{info.ID}, Split: "down", Beside: info.ID}, nil); err != nil {
		t.Fatal(err)
	}
	shown.wait(t, "view.show", func(m proto.Message) bool { return m.Event == proto.EventViewShow })
	tui.wait(t, "view.show", func(m proto.Message) bool { return m.Event == proto.EventViewShow })
	tui.mu.Lock()
	defer tui.mu.Unlock()
	for _, m := range tui.msgs {
		if m.Event == proto.EventBrowserOpen {
			t.Fatal("a client without a browser was sent browser.open")
		}
	}
}

// A browser already open is named by the ID its window reported
// (browser.state, browser.list), and an action on it — go, reload, close —
// goes only to the window holding it: by its ID, or as the browser in a
// tab with the asking pane. A go that finds none opens one when a
// direction was given, and says so.
func TestBrowserActionsReachTheWindowHoldingIt(t *testing.T) {
	c, dir := startServer(t)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	var info proto.PaneInfo
	if err := c.Call(ctx, proto.MethodPaneCreate, proto.PaneCreateParams{
		Name: "agent", Command: []string{"/bin/sh", "-c", "read x"}, Cwd: dir, Cols: 20, Rows: 5, NoProject: true,
	}, &info); err != nil {
		t.Fatal(err)
	}
	window := func(browsers ...proto.BrowserInfo) (*client.Client, *a5Collector) {
		w, err := client.Dial(filepath.Join(dir, "s.sock"), "conch-mac")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { w.Close() })
		if err := w.Call(ctx, proto.MethodHello, proto.HelloParams{Client: "conch-mac", Protocol: proto.ProtocolVersion,
			Capabilities: []string{proto.ClientCapBrowser}}, nil); err != nil {
			t.Fatal(err)
		}
		if err := w.Call(ctx, proto.MethodBrowserState, proto.BrowserState{Browsers: browsers}, nil); err != nil {
			t.Fatal(err)
		}
		return w, a5Collect(w)
	}
	one, oneEvents := window(proto.BrowserInfo{ID: "b1", URL: "https://google.com", Panes: []string{info.ID}, Shown: true})
	_, twoEvents := window(proto.BrowserInfo{ID: "b2", URL: "https://example.com"})

	var list proto.BrowserState
	if err := c.Call(ctx, proto.MethodBrowserList, nil, &list); err != nil || len(list.Browsers) != 2 || list.Browsers[0].ID != "b1" {
		t.Fatalf("list: %+v %v", list, err)
	}

	act := func(p proto.BrowserOpenParams) (proto.BrowserOpenResult, error) {
		var res proto.BrowserOpenResult
		err := c.Call(ctx, proto.MethodBrowserOpen, p, &res)
		return res, err
	}
	// Beside the agent: window one's browser, and only window one hears.
	res, err := act(proto.BrowserOpenParams{Action: "go", URL: "https://youtube.com", Beside: info.ID, Split: "right"})
	if err != nil || res.Browser != "b1" || res.Opened {
		t.Fatalf("go beside: %+v %v", res, err)
	}
	m := oneEvents.wait(t, "go", func(m proto.Message) bool { return m.Event == proto.EventBrowserOpen })
	var got proto.BrowserOpenParams
	if json.Unmarshal(m.Data, &got); got.Action != "go" || got.Browser != "b1" || got.URL != "https://youtube.com" {
		t.Fatalf("window one was sent %+v", got)
	}
	if res, err := act(proto.BrowserOpenParams{Action: "close", Browser: "b2"}); err != nil || res.Browser != "b2" {
		t.Fatalf("close b2: %+v %v", res, err)
	}
	twoEvents.wait(t, "close", func(m proto.Message) bool { return m.Event == proto.EventBrowserOpen })
	oneEvents.mu.Lock()
	n := 0
	for _, m := range oneEvents.msgs {
		if m.Event == proto.EventBrowserOpen {
			n++
		}
	}
	oneEvents.mu.Unlock()
	if n != 1 {
		t.Fatalf("window one heard %d browser requests, want only its own", n)
	}

	for _, bad := range []proto.BrowserOpenParams{
		{Action: "reload", Browser: "b9"},                  // not open
		{Action: "reload"},                                 // which?
		{Action: "go", Browser: "b1"},                      // where to?
		{Action: "go", URL: "javascript:x", Browser: "b1"}, // not an address
		{Action: "shake", Browser: "b1"},
	} {
		if _, err := act(bad); err == nil {
			t.Errorf("%+v was passed on", bad)
		}
	}

	// Nothing beside a pane with no browser: a go with a direction opens
	// one; without one it is refused.
	var other proto.PaneInfo
	if err := c.Call(ctx, proto.MethodPaneCreate, proto.PaneCreateParams{
		Name: "other", Command: []string{"/bin/sh", "-c", "read x"}, Cwd: dir, Cols: 20, Rows: 5, NoProject: true,
	}, &other); err != nil {
		t.Fatal(err)
	}
	if res, err := act(proto.BrowserOpenParams{Action: "go", URL: "localhost:3000", Beside: other.ID, Split: "right"}); err != nil || !res.Opened || res.Clients != 2 {
		t.Fatalf("go with nothing beside: %+v %v", res, err)
	}
	if _, err := act(proto.BrowserOpenParams{Action: "go", URL: "localhost:3000", Beside: other.ID}); err == nil {
		t.Fatal("a go with nothing beside and no direction was passed on")
	}

	// A window that goes takes its browsers with it.
	one.Close()
	deadline := time.Now().Add(5 * time.Second)
	for {
		if err := c.Call(ctx, proto.MethodBrowserList, nil, &list); err != nil {
			t.Fatal(err)
		}
		if len(list.Browsers) == 1 && list.Browsers[0].ID == "b2" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("a closed window's browsers stayed: %+v", list)
		}
		time.Sleep(10 * time.Millisecond)
	}
}
