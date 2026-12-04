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
