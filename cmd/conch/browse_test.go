package main

import (
	"strings"
	"testing"
	"time"

	"github.com/Amitgb14/conch/internal/config"
	"github.com/Amitgb14/conch/internal/proto"
)

// conch browse asks the server to open a page, split in beside the pane
// the command runs in (pane.caller) when a direction is given, and names
// that pane rather than guessing from CONCH_PANE_ID; with none given it
// asks for a tab of its own and does not ask who is calling.
func TestBrowseAsksBesideTheCaller(t *testing.T) {
	a4Env(t)
	srv := startA4Server(t, config.SocketPath())
	srv.setHandle(func(msg proto.Message, _ *proto.Conn) (any, *proto.Error) {
		switch msg.Method {
		case proto.MethodPaneCaller:
			return proto.CallerInfo{Pane: "p7", Agent: "claude", Scoped: true}, nil
		case proto.MethodBrowserOpen:
			return proto.BrowserOpenResult{Clients: 1}, nil
		}
		return nil, nil
	})
	if code, _, errOut := a4RunMain(t, "", "browse", "-right", "localhost:3000"); code != 0 || !strings.Contains(errOut, "right of p7") {
		t.Fatalf("code %d %q", code, errOut)
	}
	var got proto.BrowserOpenParams
	if !srv.params(t, proto.MethodBrowserOpen, &got) || got.URL != "localhost:3000" || got.Split != "right" || got.Beside != "p7" {
		t.Fatalf("asked %+v", got)
	}

	srv2 := startA4Server(t, "")
	t.Setenv("CONCH_SOCKET", srv2.sock)
	srv2.setHandle(func(msg proto.Message, _ *proto.Conn) (any, *proto.Error) {
		return proto.BrowserOpenResult{Clients: 1}, nil
	})
	if code, _, errOut := a4RunMain(t, "", "browse", "https://example.com"); code != 0 || !strings.Contains(errOut, "tab of its own") {
		t.Fatalf("code %d %q", code, errOut)
	}
	for _, m := range srv2.methods() {
		if m == proto.MethodPaneCaller {
			t.Fatal("asked who is calling for a tab of its own")
		}
	}
	got = proto.BrowserOpenParams{}
	if !srv2.params(t, proto.MethodBrowserOpen, &got) || got.Split != "" || got.Beside != "" {
		t.Fatalf("asked %+v", got)
	}
}

// What the server says goes to the person as it is — no Conch.app open
// is the answer an agent has to pass on — and wrong use is refused
// before anything is asked.
func TestBrowseRefusals(t *testing.T) {
	a4Env(t)
	srv := startA4Server(t, config.SocketPath())
	srv.setHandle(func(msg proto.Message, _ *proto.Conn) (any, *proto.Error) {
		if msg.Method == proto.MethodBrowserOpen {
			return nil, proto.Errorf(proto.ErrNotFound, "no Conch.app window is connected")
		}
		return nil, nil
	})
	if code, _, errOut := a4RunMain(t, "", "browse", "localhost:3000"); code != 1 || !strings.Contains(errOut, "no Conch.app window") {
		t.Fatalf("code %d %q", code, errOut)
	}
	for _, args := range [][]string{{"browse"}, {"browse", "a", "b"}, {"browse", "-right", "-down", "x"}} {
		if code, _, _ := a4RunMain(t, "", args...); code == 0 {
			t.Errorf("%v succeeded", args)
		}
	}
	// A server without browser.open is told apart from a refusal.
	srv.setHello(func(int) proto.HelloResult {
		h := currentHello(0)
		h.Capabilities = without(h.Capabilities, proto.CapBrowserOpen)
		return h
	})
	if code, _, errOut := a4RunMain(t, "", "browse", "localhost:3000"); code != 1 || !strings.Contains(errOut, "predates `conch browse`") {
		t.Fatalf("old server: code %d %q", code, errOut)
	}
}

func without(caps []string, drop string) []string {
	var out []string
	for _, c := range caps {
		if c != drop {
			out = append(out, c)
		}
	}
	return out
}

// conch show and conch new -show carry a direction and the pane to put
// things beside, named or the caller's own.
func TestShowAndNewSplitBeside(t *testing.T) {
	a4Env(t)
	srv := startA4Server(t, config.SocketPath())
	panes := []proto.PaneInfo{{ID: "p4", Name: "reviewer", State: "running"}, {ID: "p5", Name: "tests", State: "running"}}
	srv.setHandle(func(msg proto.Message, _ *proto.Conn) (any, *proto.Error) {
		switch msg.Method {
		case proto.MethodPaneList:
			return proto.PaneList{Panes: panes}, nil
		case proto.MethodPaneCaller:
			return proto.CallerInfo{Pane: "p7"}, nil
		case proto.MethodPaneCreate:
			return proto.PaneInfo{ID: "p9", State: "running"}, nil
		case proto.MethodViewShow:
			return proto.ViewShowResult{Panes: []string{"p9"}}, nil
		}
		return nil, nil
	})
	var got proto.ViewShowParams
	if code, _, errOut := a4RunMain(t, "", "show", "-down", "-beside", "reviewer", "tests"); code != 0 {
		t.Fatalf("show: %d %q", code, errOut)
	}
	if srv.params(t, proto.MethodViewShow, &got); got.Split != "down" || got.Beside != "p4" || strings.Join(got.Panes, ",") != "p5" {
		t.Fatalf("show asked %+v", got)
	}
	got = proto.ViewShowParams{}
	code, out, errOut := a4RunMain(t, "", "new", "-right", "-name", "logs")
	if code != 0 || strings.TrimSpace(out) != "p9" {
		t.Fatalf("new: %d %q %q", code, out, errOut)
	}
	if srv.params(t, proto.MethodViewShow, &got); got.Split != "right" || got.Beside != "p7" || strings.Join(got.Panes, ",") != "p9" {
		t.Fatalf("new -right asked %+v", got)
	}
	// Without -show or a direction, a new pane is only started.
	before := len(srv.methods())
	if code, _, _ := a4RunMain(t, "", "new"); code != 0 {
		t.Fatal("new")
	}
	for _, m := range srv.methods()[before:] {
		if m == proto.MethodViewShow {
			t.Fatal("a plain new asked for the screen")
		}
	}
}

// conch session ls lists the folder's project's saved conversations, and
// resume opens one by its ID or the start of one; an open one is shown
// rather than started twice, and an ambiguous start is refused.
func TestSessionListAndResume(t *testing.T) {
	a4Env(t)
	srv := startA4Server(t, config.SocketPath())
	now := time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC)
	sessions := []proto.SessionInfo{
		{Agent: "claude", ID: "abc123", Dir: "/w", Title: "fix the\nlogin", Updated: now},
		{Agent: "codex", ID: "abd999", Dir: "/w", Title: "tests", Updated: now, PaneID: "p3"},
		{Agent: "claude", ID: "", Dir: "/w", Title: "interrupted", Updated: now, Interrupted: true},
	}
	srv.setHandle(func(msg proto.Message, _ *proto.Conn) (any, *proto.Error) {
		switch msg.Method {
		case proto.MethodSessionList:
			return proto.SessionList{Sessions: sessions}, nil
		case proto.MethodSessionResume:
			return proto.PaneInfo{ID: "p8", State: "running"}, nil
		case proto.MethodPaneCaller:
			return proto.CallerInfo{Pane: "p7"}, nil
		case proto.MethodViewShow:
			return proto.ViewShowResult{Panes: []string{"p8"}}, nil
		}
		return nil, nil
	})
	code, out, errOut := a4RunMain(t, "", "session", "ls", "-agent", "claude")
	if code != 0 || !strings.Contains(out, "abc123") || !strings.Contains(out, "fix the login") || strings.Contains(out, "abd999") {
		t.Fatalf("ls: %d %q %q", code, out, errOut)
	}
	if code, out, _ := a4RunMain(t, "", "session", "ls", "-json"); code != 0 || !strings.Contains(out, `"pane_id": "p3"`) {
		t.Fatalf("ls -json: %d %q", code, out)
	}

	code, out, errOut = a4RunMain(t, "", "session", "resume", "-right", "abc")
	if code != 0 || strings.TrimSpace(out) != "p8" {
		t.Fatalf("resume: %d %q %q", code, out, errOut)
	}
	var ref proto.SessionRef
	if srv.params(t, proto.MethodSessionResume, &ref); ref.Agent != "claude" || ref.ID != "abc123" || ref.Dir != "/w" {
		t.Fatalf("resumed %+v", ref)
	}
	var shown proto.ViewShowParams
	if srv.params(t, proto.MethodViewShow, &shown); shown.Split != "right" || shown.Beside != "p7" || strings.Join(shown.Panes, ",") != "p8" {
		t.Fatalf("shown %+v", shown)
	}

	// Open already: its pane, and no second agent on it.
	before := len(srv.methods())
	if code, out, _ := a4RunMain(t, "", "session", "resume", "abd999"); code != 0 || strings.TrimSpace(out) != "p3" {
		t.Fatalf("open one: %d %q", code, out)
	}
	for _, m := range srv.methods()[before:] {
		if m == proto.MethodSessionResume {
			t.Fatal("an open session was started a second time")
		}
	}
	for _, args := range [][]string{
		{"session", "resume", "ab"}, {"session", "resume", "zzz"}, {"session", "resume"}, {"session"}, {"session", "frob"},
	} {
		if code, _, _ := a4RunMain(t, "", args...); code == 0 {
			t.Errorf("%v succeeded", args)
		}
	}
}

// conch browse -here sends the browser beside the caller's pane to the
// page — with a direction for when there is none — and -in names one; ls
// lists what the windows reported, and reload and close act on the one
// beside the caller unless one is named.
func TestBrowseActsOnAnOpenBrowser(t *testing.T) {
	a4Env(t)
	srv := startA4Server(t, config.SocketPath())
	srv.setHandle(func(msg proto.Message, _ *proto.Conn) (any, *proto.Error) {
		switch msg.Method {
		case proto.MethodPaneCaller:
			return proto.CallerInfo{Pane: "p60"}, nil
		case proto.MethodBrowserOpen:
			return proto.BrowserOpenResult{Clients: 1, Browser: "b1a2b3"}, nil
		case proto.MethodBrowserList:
			return proto.BrowserState{Browsers: []proto.BrowserInfo{
				{ID: "b1a2b3", URL: "https://google.com", Title: "Google", Panes: []string{"p60"}, Shown: true},
				{ID: "b9", URL: "https://example.com"},
			}}, nil
		}
		return nil, nil
	})
	var got proto.BrowserOpenParams
	last := func() proto.BrowserOpenParams {
		got = proto.BrowserOpenParams{}
		srv.params(t, proto.MethodBrowserOpen, &got)
		return got
	}
	if code, _, errOut := a4RunMain(t, "", "browse", "-here", "https://youtube.com"); code != 0 || !strings.Contains(errOut, "in browser b1a2b3") {
		t.Fatalf("-here: %d %q", code, errOut)
	}
	if p := last(); p.Action != "go" || p.Beside != "p60" || p.Split != "right" || p.Browser != "" || p.URL != "https://youtube.com" {
		t.Fatalf("-here asked %+v", p)
	}
	if code, _, _ := a4RunMain(t, "", "browse", "-in", "b9", "youtube.com"); code != 0 {
		t.Fatal("-in")
	}
	if p := last(); p.Action != "go" || p.Browser != "b9" || p.Beside != "" || p.Split != "" {
		t.Fatalf("-in asked %+v", p)
	}
	code, out, _ := a4RunMain(t, "", "browse", "ls")
	if code != 0 || !strings.Contains(out, "* b1a2b3") || !strings.Contains(out, "beside p60") || !strings.Contains(out, "example.com") {
		t.Fatalf("ls: %d %q", code, out)
	}
	if code, _, _ := a4RunMain(t, "", "browse", "reload"); code != 0 {
		t.Fatal("reload")
	}
	if p := last(); p.Action != "reload" || p.Beside != "p60" || p.Split != "" {
		t.Fatalf("reload asked %+v", p)
	}
	if code, _, _ := a4RunMain(t, "", "browse", "close", "b9"); code != 0 {
		t.Fatal("close")
	}
	if p := last(); p.Action != "close" || p.Browser != "b9" {
		t.Fatalf("close asked %+v", p)
	}
	for _, args := range [][]string{{"browse", "-here", "-in", "b9", "x"}, {"browse", "close", "a", "b"}, {"browse", "ls", "extra"}} {
		if code, _, _ := a4RunMain(t, "", args...); code == 0 {
			t.Errorf("%v succeeded", args)
		}
	}
	// A server that can open but not name browsers says so for -here.
	srv.setHello(func(int) proto.HelloResult {
		h := currentHello(0)
		h.Capabilities = without(h.Capabilities, proto.CapBrowserList)
		return h
	})
	if code, _, errOut := a4RunMain(t, "", "browse", "-here", "x.com"); code != 1 || !strings.Contains(errOut, "predates") {
		t.Fatalf("old server: %d %q", code, errOut)
	}
}
