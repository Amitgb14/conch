package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/Amitgb14/conch/internal/agentsetup"
	"github.com/Amitgb14/conch/internal/buildinfo"
	"github.com/Amitgb14/conch/internal/client"
	"github.com/Amitgb14/conch/internal/config"
	"github.com/Amitgb14/conch/internal/proto"
	"github.com/Amitgb14/conch/internal/remote"
	"github.com/Amitgb14/conch/internal/sandbox"
	"github.com/Amitgb14/conch/internal/server"
)

func TestA4MainHelpAndVersion(t *testing.T) {
	a4Env(t)
	oldArgs := os.Args
	defer func() { os.Args = oldArgs }()

	for _, arg := range []string{"help", "--help", "-h"} {
		os.Args = []string{"conch", arg}
		out, _ := a4Capture(t, "", main)
		if out != shortUsage {
			t.Fatalf("%s printed %q", arg, out)
		}
		// Every command, with all.
		os.Args = []string{"conch", arg, "all"}
		if out, _ := a4Capture(t, "", main); out != fullUsage() {
			t.Fatalf("%s all printed %q", arg, out)
		}
	}
	for _, arg := range []string{"version", "--version", "-v"} {
		os.Args = []string{"conch", arg}
		out, _ := a4Capture(t, "", main)
		if !strings.HasPrefix(out, "conch "+proto.Version+" (build ") || !strings.Contains(out, buildinfo.Platform()) {
			t.Fatalf("%s printed %q", arg, out)
		}
	}
	// The skill itself, for an agent conch cannot install it for. It is
	// the same bytes the installer writes, frontmatter and all, so what
	// is pasted somewhere else is what an agent would have read.
	for _, arg := range []string{"skill", "--skill"} {
		os.Args = []string{"conch", arg}
		out, _ := a4Capture(t, "", main)
		if out != string(agentsetup.Skill) {
			t.Fatalf("%s printed %d bytes, want the skill's %d", arg, len(out), len(agentsetup.Skill))
		}
		if !strings.HasPrefix(out, "---\nname: conch\n") || !strings.Contains(out, "CONCH_PANE_ID") {
			t.Fatalf("%s printed something else:\n%s", arg, out[:min(len(out), 120)])
		}
	}

	os.Args = []string{"conch", "version", "--json"}
	out, _ := a4Capture(t, "", main)
	var info buildinfo.Info
	if err := json.Unmarshal([]byte(out), &info); err != nil || info.Version != proto.Version || len(info.Capabilities) != len(proto.Capabilities) {
		t.Fatalf("version --json: %q %v", out, err)
	}

	// -m is consumed before the command, repeatedly; the last one wins.
	os.Args = []string{"conch", "-m", "one", "--machine", "two", "help"}
	a4Capture(t, "", main)
	if machineFlag != "two" {
		t.Fatalf("machine flag %q", machineFlag)
	}
	machineFlag = ""

	// report outside a pane does nothing and never fails.
	os.Args = []string{"conch", "report", "claude-hook"}
	if out, errOut := a4Capture(t, `{"hook_event_name":"Stop"}`, main); out != "" || errOut != "" {
		t.Fatalf("report printed %q %q", out, errOut)
	}
}

func TestA4MainExitCodes(t *testing.T) {
	a4Env(t)
	code, out, errOut := a4RunMain(t, "", "frobnicate")
	if code != 2 || out != "" || !strings.Contains(errOut, `conch: unknown command "frobnicate"`) || !strings.Contains(errOut, "conch help all") {
		t.Fatalf("unknown command: %d %q %q", code, out, errOut)
	}
	code, _, errOut = a4RunMain(t, "", "send", "only-id")
	if code != 1 || !strings.Contains(errOut, "conch: usage: conch send") {
		t.Fatalf("usage error: %d %q", code, errOut)
	}
	code, out, _ = a4RunMain(t, "", "status")
	if code != 0 || out != "server: not running\n" {
		t.Fatalf("status without server: %d %q", code, out)
	}
	code, _, errOut = a4RunMain(t, "", "server", "bogus")
	if code != 1 || !strings.Contains(errOut, `unknown server subcommand "bogus"`) {
		t.Fatalf("server bogus: %d %q", code, errOut)
	}
}

func TestA4UsageErrors(t *testing.T) {
	a4Env(t)
	cases := []struct {
		name string
		run  func() error
		want string
	}{
		{"send none", func() error { return runSend(nil) }, "usage: conch send"},
		{"send bad flag", func() error { return runSend([]string{"-nope"}) }, "flag provided but not defined"},
		{"read none", func() error { return runRead(nil) }, "usage: conch read [-history] ID"},
		{"read two", func() error { return runRead([]string{"a", "b"}) }, "usage: conch read [-history] ID"},
		{"close none", func() error { return runClose(nil) }, "usage: conch close ID"},
		{"new bad flag", func() error { return runNew([]string{"-bogus"}) }, "flag provided but not defined"},
		{"server reload bad flag", func() error { return runServer([]string{"reload", "-x"}) }, "flag provided but not defined"},
		{"server unknown", func() error { return runServer([]string{"restart"}) }, `unknown server subcommand "restart"`},
		{"agent none", func() error { return runAgent(nil) }, "usage: conch agent explain ID"},
		{"agent explain none", func() error { return runAgent([]string{"explain"}) }, "usage: conch agent"},
		{"agent status extra", func() error { return runAgent([]string{"status", "x"}) }, "usage: conch agent"},
		{"agent setup bad flag", func() error { return runAgent([]string{"setup", "-bad"}) }, "flag provided but not defined"},
		{"agent sync bad flag", func() error { return runAgent([]string{"sync", "-bad"}) }, "flag provided but not defined"},
		{"agent sync two dirs", func() error { return runAgent([]string{"sync", "a", "b"}) }, "usage: conch agent sync"},
		{"task no prompt", func() error { return runTask(nil) }, "usage: conch task"},
		{"task bad flag", func() error { return runTask([]string{"-zzz"}) }, "flag provided but not defined"},
		{"ask no request", func() error { return runAsk([]string{"-y", "  "}) }, "usage: conch ask"},
		{"ask bad flag", func() error { return runAsk([]string{"-q"}) }, "flag provided but not defined"},
		{"machine unknown", func() error { return runMachine([]string{"reboot"}) }, `unknown machine subcommand "reboot"`},
		{"machine rm none", func() error { return runMachine([]string{"rm"}) }, "usage: conch machine rm ID"},
		{"machine upgrade none", func() error { return runMachine([]string{"upgrade"}) }, "usage: conch machine upgrade ID"},
		{"machine add none", func() error { return runMachine([]string{"add"}) }, "usage: conch machine add"},
		{"machine add two", func() error { return runMachine([]string{"add", "a", "b"}) }, "usage: conch machine add"},
		{"machine add bad flag", func() error { return runMachine([]string{"add", "-x", "a"}) }, "flag provided but not defined"},
		// -o is an ssh_config setting, not an ssh flag: a machine is
		// reached again and again, so what it needs is what a config
		// file holds, and a bare word would reach ssh as the host.
		{"machine add bare -o", func() error { return runMachine([]string{"add", "-o", "-J", "a"}) }, "Setting=value"},
		{"machine add -o nothing ssh takes", func() error {
			return runMachine([]string{"add", "-o", "Local Forward=x", "a"})
		}, "not an ssh option"},
	}
	for _, c := range cases {
		var err error
		a4Capture(t, "", func() { err = c.run() })
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v, want %q", c.name, err, c.want)
		}
	}
}

func TestA4NoServer(t *testing.T) {
	a4Env(t)
	// Commands that don't start a server fail to dial.
	for name, run := range map[string]func() error{
		"send":          func() error { return runSend([]string{"p1", "hi"}) },
		"read":          func() error { return runRead([]string{"p1"}) },
		"close":         func() error { return runClose([]string{"p1"}) },
		"agent explain": func() error { return runAgent([]string{"explain", "p1"}) },
	} {
		if err := run(); err == nil {
			t.Errorf("%s without a server succeeded", name)
		}
	}
	// Not "run conch to start it": starting a server to stop it is no answer.
	if err := runServer([]string{"stop"}); err == nil || err.Error() != "the conch server is not running, so there is nothing to stop" {
		t.Fatalf("stop: %v", err)
	}
	if err := runServer([]string{"reload"}); err == nil || !strings.HasPrefix(err.Error(), "the conch server is not running, so there is nothing to reload") {
		t.Fatalf("reload: %v", err)
	}
	// Commands that start one run this binary as `conch server`, which the
	// test binary refuses: the failure must surface, not hang.
	var err error
	a4Capture(t, "", func() { err = runProject([]string{"ls"}) })
	if err == nil || !strings.Contains(err.Error(), "server exited during startup") {
		t.Fatalf("project ls without a server: %v", err)
	}
}

func TestA4Status(t *testing.T) {
	a4Env(t)
	srv := startA4Server(t, config.SocketPath())
	long := strings.Repeat("x", 70)
	srv.setHandle(func(msg proto.Message, _ *proto.Conn) (any, *proto.Error) {
		return proto.PaneList{Panes: []proto.PaneInfo{
			{ID: "p1", Name: "shell", State: proto.PaneRunning, Cols: 80, Rows: 24, Cwd: "/src", Command: []string{"/bin/sh", "-c", "echo a\n  echo   b"}},
			{ID: "p3", Name: "box", State: proto.PaneRunning, Cols: 80, Rows: 24, Cwd: "/src", Command: []string{"ssh", "-p", "22", "me@box"}, SSH: "me@box"},
			{ID: "p2", Name: "agent", State: proto.PaneExited, ExitCode: 7, Cols: 120, Rows: 40, Cwd: "/w", Command: []string{long},
				Agent: &proto.AgentStatus{Name: "claude", State: "idle"}},
		}}, nil
	})
	var err error
	out, _ := a4Capture(t, "", func() { err = runStatus(nil) })
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if len(lines) != 5 || !strings.HasPrefix(lines[0], "server: running  version "+proto.Version+"  pid 1000  up ") {
		t.Fatalf("status:\n%s", out)
	}
	if f := strings.Fields(lines[1]); strings.Join(f, " ") != "ID NAME STATE AGENT SSH SIZE CWD COMMAND" {
		t.Fatalf("header %q", lines[1])
	}
	// A server that has never reloaded says nothing about it: "up" is the
	// whole truth there.
	if strings.Contains(lines[0], "reloaded") {
		t.Fatalf("a server that never reloaded: %q", lines[0])
	}
	if !strings.Contains(lines[2], "p1") || !strings.Contains(lines[2], "running") || !strings.Contains(lines[2], "80x24") ||
		!strings.HasSuffix(lines[2], "/bin/sh -c echo a echo b") || !strings.Contains(lines[2], " - ") {
		t.Fatalf("pane row %q", lines[2])
	}
	// A terminal on ssh names the host, in its own column.
	if f := strings.Fields(lines[3]); len(f) < 5 || f[0] != "p3" || f[3] != "-" || f[4] != "me@box" {
		t.Fatalf("ssh row %q", lines[3])
	}
	if f := strings.Fields(lines[2]); len(f) < 5 || f[4] != "-" {
		t.Fatalf("not on ssh: %q", lines[2])
	}
	if !strings.Contains(lines[4], "exited(7)") || !strings.Contains(lines[4], "claude:idle") ||
		!strings.HasSuffix(lines[4], strings.Repeat("x", 59)+"…") {
		t.Fatalf("exited row %q", lines[4])
	}

	srv.setHandle(func(proto.Message, *proto.Conn) (any, *proto.Error) { return proto.PaneList{}, nil })
	out, _ = a4Capture(t, "", func() { err = runStatus(nil) })
	if err != nil || !strings.HasSuffix(out, "no panes\n") {
		t.Fatalf("empty: %q %v", out, err)
	}

	srv.setHandle(func(proto.Message, *proto.Conn) (any, *proto.Error) {
		return nil, proto.Errorf(proto.ErrUnknown, "unknown method")
	})
	a4Capture(t, "", func() { err = runStatus(nil) })
	if err == nil || !strings.Contains(err.Error(), "older build without pane.list") || !strings.Contains(err.Error(), "pid 1000") {
		t.Fatalf("old server: %v", err)
	}
}

func TestA4PaneCommandsAgainstFake(t *testing.T) {
	a4Env(t)
	srv := startA4Server(t, config.SocketPath())
	srv.setHandle(func(msg proto.Message, _ *proto.Conn) (any, *proto.Error) {
		switch msg.Method {
		case proto.MethodPaneCreate:
			return proto.PaneInfo{ID: "p9"}, nil
		case proto.MethodPaneRead:
			return proto.PaneReadResult{Lines: []string{"$ ls", "", "a b", "", "", ""}}, nil
		case proto.MethodPaneClose:
			return nil, proto.Errorf(proto.ErrNotFound, "no pane")
		case proto.MethodAgentExplain:
			return map[string]any{"state": "idle", "why": []string{"hook"}}, nil
		}
		return nil, nil
	})

	var err error
	cwd := t.TempDir()
	out, _ := a4Capture(t, "", func() {
		err = runNew([]string{"-cwd", cwd, "-name", "build", "--", "make", "test"})
	})
	if err != nil || out != "p9\n" {
		t.Fatalf("new: %q %v", out, err)
	}
	var create proto.PaneCreateParams
	create = proto.PaneCreateParams{}
	srv.params(t, proto.MethodPaneCreate, &create)
	if create.Name != "build" || create.Cwd != cwd || strings.Join(create.Command, " ") != "make test" || create.Agent != "" || create.Cols != 120 || create.Rows != 40 {
		t.Fatalf("create params %+v", create)
	}

	// No command: none is sent, and the server starts its login shell —
	// the one command an agent's pane may ask for (launchrule.go). In the
	// current directory, made absolute.
	t.Chdir(cwd)
	a4Capture(t, "", func() { err = runNew([]string{"-cwd", "."}) })
	create = proto.PaneCreateParams{}
	srv.params(t, proto.MethodPaneCreate, &create)
	if err != nil || len(create.Command) != 0 || create.Cwd != cwd {
		t.Fatalf("default shell %+v %v", create, err)
	}
	a4Capture(t, "", func() { err = runNew(nil) })
	create = proto.PaneCreateParams{}
	srv.params(t, proto.MethodPaneCreate, &create)
	if err != nil || create.Cwd != cwd {
		t.Fatalf("default cwd %+v %v", create, err)
	}

	// -agent: the remaining args are shell-quoted for the agent, and no
	// command is sent. The fake server starts nothing.
	a4Capture(t, "", func() { err = runNew([]string{"-agent", "claude", "--", "--model", "opus plan", "it's"}) })
	create = proto.PaneCreateParams{}
	srv.params(t, proto.MethodPaneCreate, &create)
	if err != nil || create.Agent != "claude" || create.Command != nil || create.AgentArgs != `--model 'opus plan' 'it'\''s' ` {
		t.Fatalf("agent create %+v %v", create, err)
	}

	if err := runSend([]string{"p9", "hello", "world"}); err != nil {
		t.Fatal(err)
	}
	var text proto.PaneSendTextParams
	srv.params(t, proto.MethodPaneSendText, &text)
	if text.ID != "p9" || text.Text != "hello world" {
		t.Fatalf("send text %+v", text)
	}
	if err := runSend([]string{"-keys", "p9", "ctrl+c", "enter"}); err != nil {
		t.Fatal(err)
	}
	var keys proto.PaneSendKeysParams
	srv.params(t, proto.MethodPaneSendKeys, &keys)
	if keys.ID != "p9" || strings.Join(keys.Keys, ",") != "ctrl+c,enter" {
		t.Fatalf("send keys %+v", keys)
	}

	out, _ = a4Capture(t, "", func() { err = runRead([]string{"p9"}) })
	if err != nil || out != "$ ls\n\na b\n" {
		t.Fatalf("read: %q %v", out, err)
	}

	if err := runClose([]string{"p9"}); err == nil || !strings.Contains(err.Error(), "no pane") {
		t.Fatalf("close: %v", err)
	}

	out, _ = a4Capture(t, "", func() { err = runAgent([]string{"explain", "p9"}) })
	var explained map[string]any
	if err != nil || json.Unmarshal([]byte(out), &explained) != nil || explained["state"] != "idle" || !strings.Contains(out, "\n  ") {
		t.Fatalf("explain: %q %v", out, err)
	}
}

func TestA4ReadFailsOnServerError(t *testing.T) {
	a4Env(t)
	srv := startA4Server(t, config.SocketPath())
	srv.setHandle(func(proto.Message, *proto.Conn) (any, *proto.Error) {
		return nil, proto.Errorf(proto.ErrNotFound, "gone")
	})
	for name, run := range map[string]func() error{
		"read":    func() error { return runRead([]string{"p1"}) },
		"new":     func() error { return runNew([]string{"--", "true"}) },
		"explain": func() error { return runAgent([]string{"explain", "p1"}) },
	} {
		var err error
		a4Capture(t, "", func() { err = run() })
		if err == nil || !strings.Contains(err.Error(), "gone") {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestA4ServerStop(t *testing.T) {
	a4Env(t)
	srv := startA4Server(t, config.SocketPath())
	if err := runServer([]string{"stop"}); err != nil {
		t.Fatal(err)
	}
	if m := srv.methods(); len(m) != 1 || m[0] != proto.MethodServerStop {
		t.Fatalf("methods %v", m)
	}
	if _, err := net.Dial("unix", config.SocketPath()); err == nil {
		t.Fatal("still listening")
	}
}

func TestA4ServerStopRefused(t *testing.T) {
	a4Env(t)
	srv := startA4Server(t, config.SocketPath())
	srv.setHandle(func(msg proto.Message, _ *proto.Conn) (any, *proto.Error) {
		return nil, proto.Errorf("denied", "not now")
	})
	if err := runServer([]string{"stop"}); err == nil || !strings.Contains(err.Error(), "not now") {
		t.Fatalf("refused stop: %v", err)
	}
}

func TestA4ServerAlreadyRunning(t *testing.T) {
	a4Env(t)
	t.Setenv("GODEBUG", "")
	startA4Server(t, config.SocketPath())
	// On macOS the server starts itself again with async preemption off:
	// asked of execSelf, which a test never lets happen.
	var asked []string
	old := execSelf
	t.Cleanup(func() { execSelf = old })
	execSelf = func(_ string, _ []string, env []string) error {
		for _, e := range env {
			if strings.HasPrefix(e, "GODEBUG=") {
				asked = append(asked, e)
			}
		}
		return errors.New("not in a test")
	}
	err := runServer(nil)
	if want := runtime.GOOS == "darwin"; (len(asked) == 1 && asked[0] == "GODEBUG=asyncpreemptoff=1") != want {
		t.Fatalf("started again with %v (on %s)", asked, runtime.GOOS)
	}
	if !errors.Is(err, server.ErrAlreadyRunning) || !strings.Contains(err.Error(), config.SocketPath()) {
		t.Fatalf("second server: %v", err)
	}
}

func TestA4ServerReload(t *testing.T) {
	a4Env(t)
	srv := startA4Server(t, config.SocketPath())
	srv.setHello(func(n int) proto.HelloResult {
		h := currentHello(n)
		if n > 1 {
			h.Started = h.Started.Add(time.Hour) // the same process, started again
			h.Build = "newbuild"
		}
		return h
	})
	var err error
	out, _ := a4Capture(t, "", func() { err = runServer([]string{"reload", "-binary", "/opt/conch-next"}) })
	if err != nil || out != "server reloaded: build newbuild, pid 1000 (panes kept)\n" {
		t.Fatalf("reload: %q %v", out, err)
	}
	var p proto.ServerReloadParams
	if !srv.params(t, proto.MethodServerReload, &p) || p.Binary != "/opt/conch-next" {
		t.Fatalf("reload params %+v", p)
	}
}

func TestA4ReloadServerOutcomes(t *testing.T) {
	a4Env(t)
	srv := startA4Server(t, config.SocketPath())
	dial := func() *client.Client {
		c, err := client.Dial(config.SocketPath(), "test")
		if err != nil {
			t.Fatal(err)
		}
		return c
	}

	// Another server took the socket: report it instead of trusting it.
	srv.setHello(func(n int) proto.HelloResult {
		h := currentHello(n)
		if n > 1 {
			h.PID = 2000
		}
		return h
	})
	if _, err := reloadServer(dial(), ""); err == nil || !strings.Contains(err.Error(), "a different server answered") || !strings.Contains(err.Error(), config.ServerLogPath()) {
		t.Fatalf("different pid: %v", err)
	}

	// The server refuses to reload.
	srv.setHandle(func(msg proto.Message, _ *proto.Conn) (any, *proto.Error) {
		return nil, proto.Errorf(proto.ErrBadRequest, "no such binary")
	})
	if _, err := reloadServer(dial(), "/nope"); err == nil || !strings.Contains(err.Error(), "no such binary") {
		t.Fatalf("refused: %v", err)
	}
}

func TestA4OfferUpgrade(t *testing.T) {
	a4Env(t)
	srv := startA4Server(t, config.SocketPath())
	var reloaded atomic.Bool
	withReload := func(n int) proto.HelloResult {
		h := currentHello(n)
		h.Capabilities = []string{"pane.v1", "server.reload.v1"}
		if reloaded.Load() {
			h.Capabilities = proto.Capabilities
			h.Started = h.Started.Add(time.Minute)
		}
		return h
	}
	srv.setHello(withReload)
	srv.setHandle(func(msg proto.Message, _ *proto.Conn) (any, *proto.Error) {
		switch msg.Method {
		case proto.MethodPaneList:
			return proto.PaneList{Panes: []proto.PaneInfo{{ID: "a", State: proto.PaneRunning}, {ID: "b", State: proto.PaneExited}}}, nil
		case proto.MethodServerReload:
			reloaded.Store(true)
		}
		return nil, nil
	})
	dial := func() *client.Client {
		c, err := client.Dial(config.SocketPath(), "test")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { c.Close() })
		return c
	}

	// Current server: nothing to ask.
	srv.setHello(currentHello)
	c := dial()
	if got, err := offerUpgrade(c); err != nil || got != c {
		t.Fatalf("current: %v %v", got, err)
	}

	// A current server on a machine that gave it no file watches: it
	// leaves worktree.watch.v1 out, and is this build all the same, so
	// nothing is asked (no answer is given: a prompt would read EOF).
	srv.setHello(func(n int) proto.HelloResult {
		h := currentHello(n)
		h.Capabilities = slices.DeleteFunc(slices.Clone(h.Capabilities), func(c string) bool { return c == proto.CapWorktreeWatch })
		return h
	})
	c = dial()
	var kept *client.Client
	var keptErr error
	if _, errOut := a4Capture(t, "", func() { kept, keptErr = offerUpgrade(c) }); errOut != "" {
		t.Fatalf("a server with no file watches was offered an upgrade: %q", errOut)
	}
	if keptErr != nil || kept != c || reloaded.Load() {
		t.Fatalf("no watches: %v %v reloaded=%v", kept, keptErr, reloaded.Load())
	}

	// Reloadable, declined.
	srv.setHello(withReload)
	c = dial()
	var got *client.Client
	var err error
	_, errOut := a4Capture(t, "n\n", func() { got, err = offerUpgrade(c) })
	if err != nil || got != c || !strings.Contains(errOut, "lacks: pane.frame.v1") || !strings.Contains(errOut, "Reload it onto this build? Panes keep running. [Y/n]") {
		t.Fatalf("declined: %v %q", err, errOut)
	}
	if strings.Contains(strings.Join(srv.methods(), ","), proto.MethodServerReload) {
		t.Fatal("reloaded although declined")
	}

	// Reloadable, accepted by default: reloads onto this executable.
	c = dial()
	a4Capture(t, "\n", func() { got, err = offerUpgrade(c) })
	if err != nil || got == nil || got == c || len(got.MissingCapabilities(proto.Capabilities)) != 0 {
		t.Fatalf("accepted: %v %v", got, err)
	}
	got.Close()
	exe, _ := os.Executable()
	var p proto.ServerReloadParams
	if !srv.params(t, proto.MethodServerReload, &p) || p.Binary != exe {
		t.Fatalf("reload binary %q, want %q", p.Binary, exe)
	}

	// Not reloadable: restarting stops panes, so the default is no.
	srv.setHello(func(n int) proto.HelloResult {
		h := currentHello(n)
		h.Capabilities = []string{"pane.v1"}
		return h
	})
	c = dial()
	_, errOut = a4Capture(t, "\n", func() { got, err = offerUpgrade(c) })
	if err != nil || got != c || !strings.Contains(errOut, "Restarting it stops its 1 running pane(s).") || !strings.Contains(errOut, "[y/N]") {
		t.Fatalf("restart declined: %v %q", err, errOut)
	}
	if strings.Contains(strings.Join(srv.methods(), ","), proto.MethodServerStop) {
		t.Fatal("stopped although declined")
	}

	// Accepted: stop the server, then start one again. The test binary
	// refuses to be a server, so that start fails.
	c = dial()
	a4Capture(t, "yes\n", func() { got, err = offerUpgrade(c) })
	if err == nil || !strings.Contains(err.Error(), "server exited during startup") {
		t.Fatalf("restart: %v %v", got, err)
	}
	if !strings.Contains(strings.Join(srv.methods(), ","), proto.MethodServerStop) {
		t.Fatal("server not stopped")
	}
}

func TestA4Bridge(t *testing.T) {
	a4Env(t)
	startA4Server(t, config.SocketPath())

	inR, inW, _ := os.Pipe()
	outR, outW, _ := os.Pipe()
	oldIn, oldOut := os.Stdin, os.Stdout
	os.Stdin, os.Stdout = inR, outW
	done := make(chan error, 1)
	go func() { done <- runBridge() }()
	restore := func() { os.Stdin, os.Stdout = oldIn, oldOut }

	enc := json.NewEncoder(inW)
	enc.Encode(proto.Message{ID: "1", Method: proto.MethodHello, Params: proto.Marshal(proto.HelloParams{Client: "t"})})
	line, err := bufio.NewReader(outR).ReadString('\n')
	if err != nil {
		restore()
		t.Fatal(err)
	}
	var reply proto.Message
	var hello proto.HelloResult
	if json.Unmarshal([]byte(line), &reply) != nil || reply.ID != "1" || json.Unmarshal(reply.Result, &hello) != nil || hello.PID != 1000 {
		restore()
		t.Fatalf("reply through bridge %q", line)
	}
	inW.Close() // the client hangs up: the bridge ends
	select {
	case err = <-done:
	case <-time.After(10 * time.Second):
		restore()
		t.Fatal("bridge did not end")
	}
	restore()
	outW.Close()
	if err != nil {
		t.Fatal(err)
	}

	// No server and none can be started.
	os.Remove(config.SocketPath())
	t.Setenv("CONCH_SOCKET", filepath.Join(t.TempDir(), "none.sock"))
	var berr error
	a4Capture(t, "", func() { berr = runBridge() })
	if berr == nil {
		t.Fatal("bridge without a server")
	}
}

func TestA4Report(t *testing.T) {
	a4Env(t)
	srv := startA4Server(t, "")
	t.Setenv("CONCH_SOCKET", srv.sock)

	// Outside a pane: nothing happens.
	t.Setenv("CONCH_PANE_ID", "")
	a4Capture(t, `{"hook_event_name":"Stop"}`, func() { runReport([]string{"claude-hook"}) })
	t.Setenv("CONCH_PANE_ID", "p7")
	a4Capture(t, "", func() { runReport(nil) })
	a4Capture(t, "", func() { runReport([]string{"unknown-agent"}) })
	a4Capture(t, "", func() { runReport([]string{"opencode"}) }) // no event
	a4Capture(t, "not json", func() { runReport([]string{"claude-hook"}) })
	a4Capture(t, `{"session_id":"s"}`, func() { runReport([]string{"gemini-hook"}) }) // no event name
	if m := srv.methods(); len(m) != 0 {
		t.Fatalf("reported %v", m)
	}

	out, errOut := a4Capture(t, `{"hook_event_name":"Notification","session_id":"s1","notification_type":"permission_prompt","message":"Allow?","transcript_path":"/t.jsonl"}`,
		func() { runReport([]string{"claude-hook"}) })
	if out != "" || errOut != "" {
		t.Fatalf("report printed %q %q", out, errOut)
	}
	var p proto.AgentReportParams
	if !srv.params(t, proto.MethodAgentReport, &p) || p.ID != "p7" || p.Agent != "claude" || p.Event != "Notification" ||
		p.SessionID != "s1" || p.NotificationType != "permission_prompt" || p.Message != "Allow?" || p.TranscriptPath != "/t.jsonl" {
		t.Fatalf("claude report %+v", p)
	}

	a4Capture(t, `{"hook_event_name":"AfterAgent","transcript_path":"/g.json"}`, func() { runReport([]string{"gemini-hook"}) })
	p = proto.AgentReportParams{}
	srv.params(t, proto.MethodAgentReport, &p)
	if p.Agent != "gemini" || p.Event != "AfterAgent" || p.TranscriptPath != "" {
		t.Fatalf("gemini report (transcripts are claude-only) %+v", p)
	}

	// Codex: its hook JSON is Claude's shape. Its permission request is
	// reported, never answered here (the answer is in Claude's format), and
	// it prints nothing, which Codex would read as the hook's decision.
	out, errOut = a4Capture(t, `{"hook_event_name":"PermissionRequest","session_id":"c1","tool_name":"Bash","tool_input":{"command":"ls"},"transcript_path":"/c.jsonl"}`,
		func() { runReport([]string{"codex-hook"}) })
	if out != "" || errOut != "" {
		t.Fatalf("codex report printed %q %q", out, errOut)
	}
	p = proto.AgentReportParams{}
	srv.params(t, proto.MethodAgentReport, &p)
	if p.Agent != "codex" || p.Event != "PermissionRequest" || p.SessionID != "c1" || p.TranscriptPath != "" {
		t.Fatalf("codex report %+v", p)
	}

	a4Capture(t, "", func() { runReport([]string{"opencode", "session.idle"}) })
	p = proto.AgentReportParams{}
	srv.params(t, proto.MethodAgentReport, &p)
	if p.Agent != "opencode" || p.Event != "session.idle" || p.ID != "p7" {
		t.Fatalf("opencode report %+v", p)
	}

	// A dead socket is ignored quickly.
	t.Setenv("CONCH_SOCKET", filepath.Join(t.TempDir(), "dead.sock"))
	start := time.Now()
	a4Capture(t, "", func() { runReport([]string{"opencode", "x"}) })
	if time.Since(start) > 3500*time.Millisecond {
		t.Fatal("report blocked on a dead socket")
	}
}

func TestA4ClaudeStatus(t *testing.T) {
	a4Env(t)
	srv := startA4Server(t, "")
	project := t.TempDir()
	os.MkdirAll(filepath.Join(project, ".claude"), 0o755)
	b, _ := json.Marshal(map[string]any{"statusLine": map[string]any{"type": "command", "command": `read line; echo "mine: $line"`}})
	os.WriteFile(filepath.Join(project, ".claude", "settings.json"), b, 0o644)

	input := `{"session_id":"s9","cwd":"` + project + `","context_window":{"total_input_tokens":10,"context_window_size":100}}`

	// Outside a pane: only the user's own status line runs.
	t.Setenv("CONCH_SOCKET", srv.sock)
	t.Setenv("CONCH_PANE_ID", "")
	out, _ := a4Capture(t, input+"\n", func() { runReport([]string{"claude-status"}) })
	if !strings.HasPrefix(out, "mine: {") || !strings.Contains(out, `"session_id":"s9"`) {
		t.Fatalf("user status line got %q", out)
	}
	if len(srv.methods()) != 0 {
		t.Fatal("reported outside a pane")
	}

	// Inside a pane: also reported.
	t.Setenv("CONCH_PANE_ID", "p3")
	a4Capture(t, input+"\n", runClaudeStatus)
	var p proto.AgentReportParams
	if !srv.params(t, proto.MethodAgentReport, &p) || p.ID != "p3" || p.Event != "StatusLine" || p.SessionID != "s9" || p.ContextUsed != 10 || p.ContextSize != 100 {
		t.Fatalf("status report %+v", p)
	}

	// No user status line and a dead socket: prints nothing, returns.
	os.Remove(filepath.Join(project, ".claude", "settings.json"))
	t.Setenv("CONCH_SOCKET", filepath.Join(t.TempDir(), "dead.sock"))
	if out, _ := a4Capture(t, "garbage", runClaudeStatus); out != "" {
		t.Fatalf("printed %q", out)
	}
}

func TestA4UserStatusLineSkipsBadSettings(t *testing.T) {
	a4Env(t)
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	project := t.TempDir()
	dir := filepath.Join(project, ".claude")
	os.MkdirAll(dir, 0o755)
	os.WriteFile(filepath.Join(dir, "settings.local.json"), []byte("{broken"), 0o644)
	os.WriteFile(filepath.Join(dir, "settings.json"), []byte(`{"statusLine":{"type":"static","command":"nope"}}`), 0o644)
	os.WriteFile(filepath.Join(os.Getenv("CLAUDE_CONFIG_DIR"), "settings.json"), []byte(`{"statusLine":{"type":"command","command":"  "}}`), 0o644)
	var in statusInput
	in.Cwd = project // no project_dir: cwd is used
	if got := userStatusLine(in); got != "" {
		t.Fatalf("got %q", got)
	}
	os.WriteFile(filepath.Join(os.Getenv("CLAUDE_CONFIG_DIR"), "settings.json"), []byte(`{"statusLine":{"type":"command","command":" from-config-dir "}}`), 0o644)
	if got := userStatusLine(in); got != "from-config-dir" {
		t.Fatalf("CLAUDE_CONFIG_DIR: %q", got)
	}
	if got := userStatusLine(statusInput{}); got != "from-config-dir" {
		t.Fatalf("no project: %q", got)
	}
}

func TestA4StatusParamsWindows(t *testing.T) {
	var in statusInput
	json.Unmarshal([]byte(`{"rate_limits":{"spend_limit":{"used_percentage":3},"five_hour":null}}`), &in)
	p := statusParams("p", in, time.Unix(5, 0))
	if p.Limits == nil || p.Limits.FiveHour != nil || p.Limits.Week != nil || p.Limits.Spend == nil ||
		p.Limits.Spend.UsedPct != 3 || !p.Limits.Spend.ResetsAt.IsZero() || !p.Limits.At.Equal(time.Unix(5, 0)) {
		t.Fatalf("limits %+v", p.Limits)
	}
}

func TestA4Confirm(t *testing.T) {
	a4Env(t)
	cases := []struct {
		in   string
		def  bool
		want bool
	}{
		{"y\n", false, true}, {"YES\n", false, true}, {"n\n", true, false}, {"No\n", true, false},
		{"\n", true, true}, {"\n", false, false}, {"maybe\n", true, true}, {"", false, false},
	}
	for _, c := range cases {
		var got bool
		_, errOut := a4Capture(t, c.in, func() { got = confirm("Proceed? ", c.def) })
		if got != c.want || errOut != "Proceed? " {
			t.Errorf("confirm(%q, %v) = %v (prompt %q)", c.in, c.def, got, errOut)
		}
	}
	_, errOut := a4Capture(t, "", func() { progress("working") })
	if errOut != "  working…\n" {
		t.Fatalf("progress %q", errOut)
	}
}

func TestA4FirstNonEmptyStr(t *testing.T) {
	if firstNonEmptyStr() != "" || firstNonEmptyStr("", "") != "" || firstNonEmptyStr("", "b", "c") != "b" {
		t.Fatal("firstNonEmptyStr")
	}
}

// TestA4RealServerPanes drives pane commands against an in-process server
// running /bin/sh panes only.
func TestA4RealServerPanes(t *testing.T) {
	dir := a4Env(t)
	srv := server.New(config.SocketPath(), dir)
	go srv.Run()
	t.Cleanup(func() {
		srv.StopAndWait()
		for i := 0; i < 100; i++ {
			if _, err := os.Stat(config.SocketPath()); err != nil {
				break
			}
			time.Sleep(20 * time.Millisecond)
		}
	})
	for i := 0; ; i++ {
		if c, err := client.Dial(config.SocketPath(), "test"); err == nil {
			c.Close()
			break
		}
		if i == 200 {
			t.Fatal("server did not start")
		}
		time.Sleep(20 * time.Millisecond)
	}

	var err error
	out, _ := a4Capture(t, "", func() {
		err = runNew([]string{"-cwd", dir, "-name", "a4pane", "--", "/bin/sh", "-c", "echo ready-$((6*7)); read x; echo got-$x; sleep 30"})
	})
	id := strings.TrimSpace(out)
	if err != nil || id == "" {
		t.Fatalf("new: %q %v", out, err)
	}
	waitScreen := func(want string) string {
		t.Helper()
		var screen string
		for i := 0; i < 300; i++ {
			screen, _ = a4Capture(t, "", func() { err = runRead([]string{id}) })
			if err == nil && strings.Contains(screen, want) {
				return screen
			}
			time.Sleep(20 * time.Millisecond)
		}
		t.Fatalf("screen never showed %q: %q %v", want, screen, err)
		return ""
	}
	waitScreen("ready-42")

	if err := runSend([]string{id, "abc"}); err != nil {
		t.Fatal(err)
	}
	if err := runSend([]string{"-keys", id, "enter"}); err != nil {
		t.Fatal(err)
	}
	waitScreen("got-abc")
	out, _ = a4Capture(t, "", func() { err = runRead([]string{"-history", id}) })
	if err != nil || !strings.Contains(out, "ready-42\n") || !strings.Contains(out, "got-abc\n") || strings.HasSuffix(out, "\n\n") {
		t.Fatalf("read -history: %q %v", out, err)
	}

	out, _ = a4Capture(t, "", func() { err = runStatus(nil) })
	if err != nil || !strings.Contains(out, id) || !strings.Contains(out, "a4pane") || !strings.Contains(out, "running") {
		t.Fatalf("status: %q %v", out, err)
	}
	out, _ = a4Capture(t, "", func() { err = runAgent([]string{"explain", id}) })
	if err != nil || !strings.HasPrefix(strings.TrimSpace(out), "{") {
		t.Fatalf("explain: %q %v", out, err)
	}

	if err := runClose([]string{id}); err != nil {
		t.Fatal(err)
	}
	if err := runClose([]string{"no-such-pane"}); err == nil {
		t.Fatal("closing an unknown pane succeeded")
	}
	if err := runSend([]string{"no-such-pane", "x"}); err == nil {
		t.Fatal("sending to an unknown pane succeeded")
	}
}

// TestA4MainDispatch runs successful commands through main() in-process
// against a fake server that accepts everything.
func TestA4MainDispatch(t *testing.T) {
	a4Env(t)
	srv := startA4Server(t, config.SocketPath())
	srv.setHandle(func(msg proto.Message, _ *proto.Conn) (any, *proto.Error) {
		switch msg.Method {
		case proto.MethodPaneCreate:
			return proto.PaneInfo{ID: "p1"}, nil
		case proto.MethodProjectAdd:
			return proto.ProjectInfo{ID: "proj", Git: true}, nil
		case proto.MethodTaskCreate:
			return proto.PaneInfo{ID: "p2"}, nil
		}
		return nil, nil
	})
	oldArgs := os.Args
	defer func() { os.Args = oldArgs }()
	// main sets the Keychain lookup for sandbox keys; in a test binary it
	// must not outlive this test (TestA4SandboxCreateRefusesBeforeSpending
	// once found a key a test before it had cached).
	oldLookup := sandbox.KeyLookup
	defer func() { sandbox.KeyLookup = oldLookup }()
	for _, args := range [][]string{
		{"status"}, {"ls"}, {"new", "--", "true"}, {"send", "p1", "x"}, {"read", "p1"}, {"close", "p1"},
		{"agent", "status"}, {"project", "ls"}, {"task", "-agent", "codex", "do", "it"},
		{"machine", "ls"}, {"machines", "hosts"},
	} {
		os.Args = append([]string{"conch"}, args...)
		a4Capture(t, "", main)
	}
	want := []string{proto.MethodPaneList, proto.MethodPaneList, proto.MethodPaneCreate, proto.MethodPaneSendText, proto.MethodPaneRead,
		proto.MethodPaneClose, proto.MethodAgentStatus, proto.MethodProjectList, proto.MethodProjectAdd, proto.MethodTaskCreate}
	if got := srv.methods(); strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("methods\n got %v\nwant %v", got, want)
	}
}

// conch inside one of its own panes would draw a TUI inside the pane it
// runs in: keys and the mouse go to the inner one, and closing the pane
// kills it. It is refused, unless the pane belongs to another server.
func TestRunTUIRefusesToNestInItsOwnPane(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("CONCH_HOME", dir)
	sock := filepath.Join(dir, "conch.sock")
	t.Setenv("CONCH_SOCKET", sock)
	t.Setenv("CONCH_PANE_ID", "p7")
	old := machineFlag
	t.Cleanup(func() { machineFlag = old })
	machineFlag = ""

	if got := nestedPane(); got != "p7" {
		t.Fatalf("in a pane of this server: %q", got)
	}
	err := runTUI()
	if err == nil || !strings.Contains(err.Error(), "already conch, in pane p7") || !strings.Contains(err.Error(), "CONCH_PANE_ID= conch") {
		t.Fatalf("nested: %v", err)
	}
	if !strings.Contains(err.Error(), "ctrl+b d") {
		t.Fatalf("names the detach key: %v", err)
	}
	// The configured prefix is used.
	os.WriteFile(filepath.Join(dir, "config.toml"), []byte("[keys]\nprefix = \"ctrl+a\"\n"), 0o600)
	if err := runTUI(); err == nil || !strings.Contains(err.Error(), "ctrl+a d") {
		t.Fatalf("configured prefix: %v", err)
	}
	os.Remove(filepath.Join(dir, "config.toml"))

	// Not nested: no pane, another server's socket, or another machine.
	t.Setenv("CONCH_PANE_ID", "")
	if got := nestedPane(); got != "" {
		t.Fatalf("outside a pane: %q", got)
	}
	t.Setenv("CONCH_PANE_ID", "p7")
	t.Setenv("CONCH_SOCKET", "")
	if got := nestedPane(); got != "" {
		t.Fatal("a pane whose server socket is unset (a separate server) is not nesting")
	}
	t.Setenv("CONCH_SOCKET", sock)
	machineFlag = "devbox"
	if got := nestedPane(); got != "" {
		t.Fatal("a remote machine's TUI is not nesting")
	}
	machineFlag = "local"
	if got := nestedPane(); got != "p7" {
		t.Fatalf("-m local is this server: %q", got)
	}
}

// conch redraw asks the server to draw a pane's screen again, and says so
// plainly when the server is too old or the pane is unknown.
func TestRunRedraw(t *testing.T) {
	a4Env(t)
	if err := runRedraw(nil); err == nil || !strings.Contains(err.Error(), "usage: conch redraw ID") {
		t.Fatalf("no ID: %v", err)
	}
	if err := runRedraw([]string{"p1", "p2"}); err == nil || !strings.Contains(err.Error(), "usage") {
		t.Fatalf("two IDs: %v", err)
	}
	if err := runRedraw([]string{"p1"}); err == nil {
		t.Fatal("redraw without a server succeeded")
	}

	srv := startA4Server(t, config.SocketPath())
	srv.setHandle(func(msg proto.Message, _ *proto.Conn) (any, *proto.Error) {
		if msg.Method == proto.MethodPaneRedraw && strings.Contains(string(msg.Params), `"nope"`) {
			return nil, &proto.Error{Code: proto.ErrNotFound, Message: `no pane "nope"`}
		}
		return proto.PaneInfo{ID: "p1"}, nil
	})
	if err := runRedraw([]string{"p1"}); err != nil {
		t.Fatalf("redraw: %v", err)
	}
	var ref proto.PaneRef
	if !srv.params(t, proto.MethodPaneRedraw, &ref) || ref.ID != "p1" {
		t.Fatalf("sent %+v", ref)
	}
	if err := runRedraw([]string{"nope"}); err == nil || !strings.Contains(err.Error(), "no pane") {
		t.Fatalf("unknown pane: %v", err)
	}

	// A server from before redraw existed is named, with what to do.
	srv.setHello(func(int) proto.HelloResult {
		h := currentHello(0)
		var caps []string
		for _, c := range h.Capabilities {
			if c != "pane.redraw.v1" {
				caps = append(caps, c)
			}
		}
		h.Capabilities = caps
		return h
	})
	if err := runRedraw([]string{"p1"}); err == nil || !strings.Contains(err.Error(), "predates redrawing") || !strings.Contains(err.Error(), "conch server reload") {
		t.Fatalf("old server: %v", err)
	}
}

// A socket left behind by a server that stopped serving reads as a server
// that is there, so `conch status` says what it is and how to get back.
func TestA4StatusUnservedSocket(t *testing.T) {
	dir := a4Env(t)
	sock := filepath.Join(dir, "s.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		var held []net.Conn
		defer func() {
			for _, nc := range held {
				nc.Close()
			}
		}()
		for {
			nc, err := ln.Accept()
			if err != nil {
				return
			}
			held = append(held, nc) // accepted, never answered
		}
	}()
	code, out, _ := a4RunMain(t, "", "status")
	if code != 0 || !strings.Contains(out, "not answering") || !strings.Contains(out, "start a fresh server") {
		t.Fatalf("status on an unserved socket: %d %q", code, out)
	}
}

// The server runs with async preemption off, because a reload is a
// syscall.Exec and macOS makes that wait for preemption signals a busy
// server never takes. It starts itself again once to get there, and only
// once.
func TestA4AsyncPreemptOff(t *testing.T) {
	for _, c := range []struct {
		goos, godebug, want string
		again               bool
	}{
		{"darwin", "", "asyncpreemptoff=1", true},
		{"darwin", "madvdontneed=1", "madvdontneed=1,asyncpreemptoff=1", true},
		{"darwin", "asyncpreemptoff=1", "asyncpreemptoff=1", false},
		{"darwin", "madvdontneed=1,asyncpreemptoff=1", "madvdontneed=1,asyncpreemptoff=1", false},
		{"darwin", "asyncpreemptoff=0", "asyncpreemptoff=0,asyncpreemptoff=1", true}, // last wins
		{"linux", "", "", false},
		{"linux", "asyncpreemptoff=1", "asyncpreemptoff=1", false},
	} {
		got, again := asyncPreemptOff(c.goos, c.godebug)
		if got != c.want || again != c.again {
			t.Errorf("asyncPreemptOff(%q, %q) = %q, %v; want %q, %v", c.goos, c.godebug, got, again, c.want, c.again)
		}
	}
}

// A config.toml conch can't parse used to stop the TUI starting at all.
// It starts on the defaults now and says so.
func TestA4ConfigForTUI(t *testing.T) {
	dir := a4Env(t)
	path := filepath.Join(dir, "config.toml")

	// Nothing there: the defaults, no warning.
	cfg, warning := configForTUI()
	if warning != "" || cfg.Keys.Prefix == "" {
		t.Fatalf("no config at all: %q %+v", warning, cfg.Keys)
	}
	// A good one is read, still without a warning.
	if err := os.WriteFile(path, []byte("[ui]\ntheme = \"light\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if cfg, warning = configForTUI(); warning != "" || cfg.UI.Theme != "light" {
		t.Fatalf("good config: %q %+v", warning, cfg.UI)
	}
	// A broken one: the defaults, and the reason to put on screen.
	if err := os.WriteFile(path, []byte("nonsense = [[[\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, warning = configForTUI()
	if !strings.Contains(warning, "settings not read") || !strings.Contains(warning, "using the defaults") {
		t.Fatalf("broken config: %q", warning)
	}
	if cfg.UI.Theme == "light" || cfg.Keys.Prefix == "" {
		t.Fatalf("want the defaults after a broken config: %+v", cfg)
	}
}

// Restarting onto a new build stays on the alternate screen, so the shell
// underneath never shows between the old TUI quitting and the new one
// drawing.
func TestA4RestartScreen(t *testing.T) {
	if !strings.HasPrefix(restartScreen, altScreen) {
		t.Fatalf("the restart screen has to enter the alternate screen first: %q", restartScreen)
	}
	if !strings.Contains(restartScreen, "\x1b[2J") {
		t.Fatalf("it should be cleared: %q", restartScreen)
	}
	if !strings.Contains(restartScreen, "new build") {
		t.Fatalf("it should say what is happening: %q", restartScreen)
	}
	if leaveAltScreen != "\x1b[?1049l" || leaveAltScreen == altScreen {
		t.Fatalf("giving the terminal back: %q", leaveAltScreen)
	}
	// Nothing in it may move the cursor into the scrollback or print a
	// bare newline, which would leave a mark on the shell's screen.
	if strings.Contains(restartScreen, "\n") && !strings.Contains(restartScreen, "\r\n") {
		t.Fatalf("a bare newline would scroll the screen: %q", restartScreen)
	}
}

// TestA4StatusSaysWhenItReloaded: "up" counts from the first server of a
// chain of reloads, so it says nothing about which build is running. A
// server upgraded a minute ago read as days old, and somebody took that
// for proof their change had not reached the machine.
func TestA4StatusSaysWhenItReloaded(t *testing.T) {
	a4Env(t)
	srv := startA4Server(t, config.SocketPath())
	srv.Hello = func(n int) proto.HelloResult {
		h := currentHello(n)
		h.Started = time.Now().Add(-90 * time.Hour)
		h.LoadedAt = time.Now().Add(-6 * time.Minute)
		return h
	}
	srv.setHandle(func(proto.Message, *proto.Conn) (any, *proto.Error) { return proto.PaneList{}, nil })
	var err error
	out, _ := a4Capture(t, "", func() { err = runStatus(nil) })
	if err != nil {
		t.Fatal(err)
	}
	first := strings.SplitN(out, "\n", 2)[0]
	if !strings.Contains(first, "up 90h0m0s") || !strings.Contains(first, "(reloaded 6m0s ago)") {
		t.Fatalf("status:\n%s", first)
	}

	// A server from before loaded_at, and one whose reload predates its
	// start, are not described either way.
	for _, at := range []time.Time{{}, time.Now().Add(-100 * time.Hour)} {
		srv.Hello = func(n int) proto.HelloResult {
			h := currentHello(n)
			h.Started = time.Now().Add(-90 * time.Hour)
			h.LoadedAt = at
			return h
		}
		out, _ := a4Capture(t, "", func() { _ = runStatus(nil) })
		if strings.Contains(out, "reloaded") {
			t.Fatalf("loaded_at %v: %q", at, strings.SplitN(out, "\n", 2)[0])
		}
	}
}

// TestMachineUpgradeUnknown: upgrading something conch has never heard
// of says so and names what it has. FindMachine turns an unknown ref
// into an ssh target, which is right for `conch -m user@host` and wrong
// here: `conch machine upgrade dxb01` answered "Could not resolve
// hostname dxb01" for a sandbox that was simply not in the catalog.
func TestMachineUpgradeUnknown(t *testing.T) {
	a4Env(t)
	// No ssh to reach anything with, so every attempt fails and what is
	// being read here is what the failure says.
	t.Setenv("CONCH_SSH", filepath.Join(t.TempDir(), "no-such-ssh"))
	err := runMachine([]string{"upgrade", "dxb01"})
	if err == nil || !strings.Contains(err.Error(), `no machine "dxb01"`) || !strings.Contains(err.Error(), "none yet") {
		t.Fatalf("with no machines: %v", err)
	}
	if _, err := remote.SaveMachine(remote.Machine{Label: "box", Target: "dev@box"}); err != nil {
		t.Fatal(err)
	}
	err = runMachine([]string{"upgrade", "dxb01"})
	if err == nil || !strings.Contains(err.Error(), `no machine "dxb01"`) || !strings.Contains(err.Error(), "conch has box") {
		t.Fatalf("with one machine: %v", err)
	}
	// A machine conch does have fails on its own terms: nothing is said
	// about names, because the ref was not the problem.
	if err := runMachine([]string{"upgrade", "box"}); err == nil || strings.Contains(err.Error(), "no machine") {
		t.Fatalf("a machine conch has: %v", err)
	}
}

// The short help is for somebody starting out, so it has to stay short and
// stay true: every command it names is one the full list has, and no line
// is wider than a terminal of 80 columns.
func TestShortUsage(t *testing.T) {
	lines := strings.Split(strings.TrimSuffix(shortUsage, "\n"), "\n")
	if len(lines) > 30 {
		t.Fatalf("%d lines: that is not short", len(lines))
	}
	for _, l := range lines {
		if n := utf8.RuneCountInString(l); n > 80 {
			t.Errorf("%d columns: %q", n, l)
		}
		// The command is the first column, up to where its description
		// starts.
		if !strings.HasPrefix(l, "  conch") || len(l) < 30 {
			continue
		}
		f := strings.Fields(l[:30])
		if len(f) < 2 {
			continue // conch on its own
		}
		// The command and its first word after it, as the full list has
		// them: "conch project add", "conch new -agent".
		cmd := "  conch " + f[1]
		if len(f) > 2 && (f[1] == "project" || f[1] == "machine" || f[1] == "new") {
			cmd += " " + f[2]
		}
		if !strings.Contains(usage, cmd) {
			t.Errorf("%q is not in the full usage", strings.TrimSpace(cmd))
		}
	}
	for _, want := range []string{"conch help all", "? lists every key", "https://"} {
		if !strings.Contains(shortUsage, want) {
			t.Errorf("does not say %q", want)
		}
	}
}

func TestReadHistoryPagesAndOlderServer(t *testing.T) {
	a4Env(t)
	srv := startA4Server(t, config.SocketPath())
	// 25 lines given back ten at a time, newest first.
	all := make([]string, 25)
	for i := range all {
		all[i] = "l" + strconv.Itoa(i)
	}
	srv.setHandle(func(msg proto.Message, _ *proto.Conn) (any, *proto.Error) {
		var p proto.PaneReadParams
		_ = json.Unmarshal(msg.Params, &p)
		end := len(all)
		if p.Before > 0 {
			end = p.Before
		}
		start := max(0, end-10)
		return proto.PaneReadResult{Lines: all[start:end], Start: start, Total: len(all)}, nil
	})
	dial := func() *client.Client {
		c, err := client.Dial(config.SocketPath(), "test")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { c.Close() })
		return c
	}
	srv.setHello(currentHello)
	got, err := readHistory(dial(), "p1")
	if err != nil || !slices.Equal(got, all) {
		t.Fatalf("paged: %q %v", got, err)
	}

	srv.setHello(func(n int) proto.HelloResult {
		h := currentHello(n)
		h.Capabilities = slices.DeleteFunc(slices.Clone(h.Capabilities), func(c string) bool { return c == proto.CapPaneReadHistory })
		return h
	})
	if _, err := readHistory(dial(), "p1"); err == nil || !strings.Contains(err.Error(), "older") {
		t.Fatalf("older server: %v", err)
	}
}
