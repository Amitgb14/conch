package main

import (
	"encoding/json"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Amitgb14/conch/internal/config"
	"github.com/Amitgb14/conch/internal/proto"
)

// accountServer is a fake server that answers account.* and records what
// each call was sent.
func accountServer(t *testing.T) (*a4Server, *a4Var[map[string]json.RawMessage]) {
	t.Helper()
	a4Env(t)
	srv := startA4Server(t, config.SocketPath())
	var seen a4Var[map[string]json.RawMessage]
	seen.Set(map[string]json.RawMessage{})
	srv.setHandle(func(msg proto.Message, _ *proto.Conn) (any, *proto.Error) {
		// A copy, never the map a reader may hold: the test reads it
		// while the command it ran is still finishing its calls.
		m := maps.Clone(seen.Get())
		m[msg.Method] = msg.Params
		seen.Set(m)
		switch msg.Method {
		case proto.MethodAccountList:
			soon := time.Now().Add(90 * time.Minute)
			return proto.AccountList{Agents: []string{"claude", "codex"}, FailoverAt: 90,
				Accounts: []proto.AccountInfo{
					{Agent: "claude", Default: true, Agents: 1, Limits: &proto.PlanLimits{Agent: "claude", FiveHour: &proto.LimitWindow{UsedPct: 42, ResetsAt: soon}, Week: &proto.LimitWindow{UsedPct: 18}}},
					{Agent: "claude", Name: "work", Dir: "/h/.conch/accounts/claude/work", Agents: 2, Limits: &proto.PlanLimits{Agent: "claude", Account: "work", FiveHour: &proto.LimitWindow{UsedPct: 97}}},
					{Agent: "codex", Default: true},
					{Agent: "antigravity", Name: "team", Dir: "/h/.conch/accounts/antigravity/team", KeyEnv: "TEAM_GEMINI_KEY"},
				},
				Pins: []proto.AccountPin{{Path: "/src/app", Account: "work"}}}, nil
		case proto.MethodAccountAdd:
			var p proto.AccountAddParams
			json.Unmarshal(msg.Params, &p)
			if p.Agent == "gemini" {
				return nil, proto.Errorf(proto.ErrBadRequest, "gemini keeps one account")
			}
			return proto.AccountInfo{Agent: p.Agent, Name: p.Name, Dir: "/h/.conch/accounts/" + p.Agent + "/" + p.Name, KeyEnv: p.KeyEnv}, nil
		case proto.MethodProjectAdd:
			return proto.ProjectInfo{ID: "api", Name: "api", Path: "/src/api", Git: true, Base: "main"}, nil
		case proto.MethodTaskCreate:
			return proto.PaneInfo{ID: "p3", Cwd: "/src/api.worktrees/x", Branch: "x"}, nil
		case proto.MethodPaneCreate:
			return proto.PaneInfo{ID: "p4"}, nil
		}
		return nil, nil
	})
	return srv, &seen
}

func sent[T any](t *testing.T, seen *a4Var[map[string]json.RawMessage], method string) T {
	t.Helper()
	var v T
	raw, ok := seen.Get()[method]
	if !ok {
		t.Fatalf("%s was never called", method)
	}
	json.Unmarshal(raw, &v)
	return v
}

func TestAccountCommands(t *testing.T) {
	_, seen := accountServer(t)

	out, _, err := a4Out(t, func() error { return runAccount([]string{"list"}) })
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"claude", "default", "5h 42%", "7d 18%", "work", "5h 97%", "/h/.conch/accounts/claude/work", "2 agents", "codex",
		"/src/app", "→ work", "Failover at 90%"} {
		if !strings.Contains(out, want) {
			t.Errorf("list has no %q:\n%s", want, out)
		}
	}
	for _, line := range strings.Split(out, "\n") {
		if strings.Contains(line, "codex") && strings.Contains(line, "%") {
			t.Errorf("codex, which reported nothing, shows usage: %q", line)
		}
	}

	out, _, err = a4Out(t, func() error { return runAccount([]string{"add", "claude", "work", "-dir", "/x/y"}) })
	if err != nil || !strings.Contains(out, "/h/.conch/accounts/claude/work") || !strings.Contains(out, "conch new -agent claude -account work") {
		t.Fatalf("add: %q %v", out, err)
	}
	if p := sent[proto.AccountAddParams](t, seen, proto.MethodAccountAdd); p != (proto.AccountAddParams{Agent: "claude", Name: "work", Dir: "/x/y"}) {
		t.Errorf("add sent %+v", p)
	}
	if _, _, err := a4Out(t, func() error { return runAccount([]string{"add", "gemini", "work"}) }); err == nil || !strings.Contains(err.Error(), "one account") {
		t.Errorf("server refusal: %v", err)
	}

	if _, _, err := a4Out(t, func() error { return runAccount([]string{"remove", "claude", "work"}) }); err != nil {
		t.Fatal(err)
	}
	if p := sent[proto.AccountRef](t, seen, proto.MethodAccountRemove); p != (proto.AccountRef{Agent: "claude", Name: "work"}) {
		t.Errorf("remove sent %+v", p)
	}

	// pin: the current folder, made absolute, or the one named.
	cwd := t.TempDir()
	t.Chdir(cwd)
	if _, _, err := a4Out(t, func() error { return runAccount([]string{"pin", "work"}) }); err != nil {
		t.Fatal(err)
	}
	if p := sent[proto.AccountPinParams](t, seen, proto.MethodAccountPin); p.Path != cwd || p.Account != "work" {
		t.Errorf("pin sent %+v", p)
	}
	if _, _, err := a4Out(t, func() error { return runAccount([]string{"pin", "/src/app", "home"}) }); err != nil {
		t.Fatal(err)
	}
	if p := sent[proto.AccountPinParams](t, seen, proto.MethodAccountPin); p.Path != "/src/app" || p.Account != "home" {
		t.Errorf("pin with a path sent %+v", p)
	}
	if _, _, err := a4Out(t, func() error { return runAccount([]string{"unpin"}) }); err != nil {
		t.Fatal(err)
	}
	if p := sent[proto.AccountPinParams](t, seen, proto.MethodAccountPin); p.Path != cwd || p.Account != "" {
		t.Errorf("unpin sent %+v", p)
	}

	for arg, want := range map[string]int{"90": 90, "off": 0, "0": 0, "100%": 100} {
		if _, _, err := a4Out(t, func() error { return runAccount([]string{"failover", arg}) }); err != nil {
			t.Fatalf("failover %s: %v", arg, err)
		}
		if p := sent[proto.AccountFailoverParams](t, seen, proto.MethodAccountFailover); p.At != want {
			t.Errorf("failover %s sent %+v", arg, p)
		}
	}

	for _, bad := range [][]string{
		{"add", "claude"}, {"add"}, {"remove", "claude"}, {"pin"}, {"pin", "a", "b", "c"}, {"unpin", "a", "b"},
		{"failover"}, {"failover", "lots"}, {"failover", "101"}, {"failover", "-5"}, {"frobnicate"},
	} {
		if _, _, err := a4Out(t, func() error { return runAccount(bad) }); err == nil {
			t.Errorf("account %v gave no error", bad)
		}
	}
}

// An older server has no accounts: said, and nothing sent.
func TestAccountCommandsOnAnOlderServer(t *testing.T) {
	srv, seen := accountServer(t)
	srv.setHello(func(n int) proto.HelloResult {
		h := currentHello(n)
		h.Capabilities = nil
		return h
	})
	for _, args := range [][]string{{"list"}, {"add", "claude", "work"}, {"failover", "90"}} {
		if _, _, err := a4Out(t, func() error { return runAccount(args) }); err == nil || !strings.Contains(err.Error(), "server reload") {
			t.Errorf("account %v on an older server: %v", args, err)
		}
	}
	if _, _, err := a4Out(t, func() error { return runNew([]string{"-agent", "claude", "-account", "work"}) }); err == nil || !strings.Contains(err.Error(), "server reload") {
		t.Errorf("new -account on an older server: %v", err)
	}
	if _, _, err := a4Out(t, func() error { return runTask([]string{"-cwd", t.TempDir(), "-account", "work", "fix"}) }); err == nil || !strings.Contains(err.Error(), "server reload") {
		t.Errorf("task -account on an older server: %v", err)
	}
	for _, m := range []string{proto.MethodAccountAdd, proto.MethodPaneCreate, proto.MethodTaskCreate} {
		if _, ok := seen.Get()[m]; ok {
			t.Errorf("%s was sent to a server that has no accounts", m)
		}
	}
}

func TestNewAndTaskTakeAnAccount(t *testing.T) {
	_, seen := accountServer(t)
	if _, _, err := a4Out(t, func() error { return runNew([]string{"-agent", "claude", "-account", "work"}) }); err != nil {
		t.Fatal(err)
	}
	if p := sent[proto.PaneCreateParams](t, seen, proto.MethodPaneCreate); p.Agent != "claude" || p.Account != "work" {
		t.Errorf("new sent %+v", p)
	}
	if _, _, err := a4Out(t, func() error { return runNew([]string{"-account", "work"}) }); err == nil || !strings.Contains(err.Error(), "-agent") {
		t.Errorf("-account without an agent: %v", err)
	}

	if _, _, err := a4Out(t, func() error {
		return runTask([]string{"-cwd", t.TempDir(), "-agent", "claude", "-account", "work", "fix it"})
	}); err != nil {
		t.Fatal(err)
	}
	if p := sent[proto.TaskCreateParams](t, seen, proto.MethodTaskCreate); p.Agent != "claude" || p.Account != "work" {
		t.Errorf("task sent %+v", p)
	}
	if _, _, err := a4Out(t, func() error {
		return runTask([]string{"-cwd", t.TempDir(), "-account", "work", "-sandbox", "daytona", "fix it"})
	}); err == nil || !strings.Contains(err.Error(), "-account") {
		t.Errorf("-account in a sandbox: %v", err)
	}
}

// An Antigravity CLI account is a Gemini API key by its variable's name:
// sent as that, listed with it, and an older server is told about rather
// than sent a key it would take as nothing.
func TestAccountAddAntigravityKey(t *testing.T) {
	srv, seen := accountServer(t)
	out, _, err := a4Out(t, func() error {
		return runAccount([]string{"add", "antigravity", "team", "-key-env", "TEAM_GEMINI_KEY"})
	})
	if err != nil || !strings.Contains(out, "TEAM_GEMINI_KEY") || strings.Contains(out, "log in") {
		t.Fatalf("add: %q %v", out, err)
	}
	if p := sent[proto.AccountAddParams](t, seen, proto.MethodAccountAdd); p != (proto.AccountAddParams{Agent: "antigravity", Name: "team", KeyEnv: "TEAM_GEMINI_KEY"}) {
		t.Errorf("add sent %+v", p)
	}
	out, _, err = a4Out(t, func() error { return runAccount([]string{"list"}) })
	if err != nil || !strings.Contains(out, "key in $TEAM_GEMINI_KEY") {
		t.Errorf("list: %q %v", out, err)
	}

	seen.Set(map[string]json.RawMessage{})
	srv.setHello(func(n int) proto.HelloResult {
		h := currentHello(n)
		var caps []string
		for _, c := range h.Capabilities {
			if c != proto.CapAccountKeys {
				caps = append(caps, c)
			}
		}
		h.Capabilities = caps
		return h
	})
	if _, _, err := a4Out(t, func() error {
		return runAccount([]string{"add", "antigravity", "team", "-key-env", "TEAM_GEMINI_KEY"})
	}); err == nil || !strings.Contains(err.Error(), "server reload") {
		t.Errorf("older server: %v", err)
	}
	if _, ok := seen.Get()[proto.MethodAccountAdd]; ok {
		t.Error("sent to a server without account keys")
	}
}

// conch new -chat starts an agent as a Chat session (#428).
func TestNewChat(t *testing.T) {
	_, seen := accountServer(t)
	if _, _, err := a4Out(t, func() error {
		return runNew([]string{"-agent", "claude", "-chat", "-permission", "accept_edits", "-resume", "s-1"})
	}); err != nil {
		t.Fatal(err)
	}
	if p := sent[proto.PaneCreateParams](t, seen, proto.MethodPaneCreate); !p.Chat || p.ChatPermission != "accept_edits" || p.ChatResume != "s-1" {
		t.Errorf("new sent %+v", p)
	}
	for _, bad := range [][]string{{"-chat"}, {"-agent", "claude", "-permission", "auto"}, {"-agent", "claude", "-resume", "x"}} {
		if _, _, err := a4Out(t, func() error { return runNew(bad) }); err == nil {
			t.Errorf("new %v took it", bad)
		}
	}
}

// A server without chat.v1 is said so, and nothing is started.
func TestNewChatOnAnOlderServer(t *testing.T) {
	srv, seen := accountServer(t)
	srv.setHello(func(n int) proto.HelloResult {
		h := currentHello(n)
		h.Capabilities = slices.DeleteFunc(slices.Clone(h.Capabilities), func(c string) bool { return c == proto.CapChat })
		return h
	})
	if _, _, err := a4Out(t, func() error { return runNew([]string{"-agent", "claude", "-chat"}) }); err == nil || !strings.Contains(err.Error(), "without Chat sessions") {
		t.Fatalf("%v", err)
	}
	if _, ok := seen.Get()[proto.MethodPaneCreate]; ok {
		t.Error("pane.create sent to a server without Chat sessions")
	}
}

// conch task -chat starts the task as a Chat session, now or later; it
// is refused with -sandbox, and by a server that would start a terminal.
func TestTaskChat(t *testing.T) {
	srv, seen := accountServer(t)
	if _, _, err := a4Out(t, func() error { return runTask([]string{"-cwd", t.TempDir(), "-chat", "fix it"}) }); err != nil {
		t.Fatal(err)
	}
	if p := sent[proto.TaskCreateParams](t, seen, proto.MethodTaskCreate); !p.Chat || p.Prompt != "fix it" {
		t.Errorf("task sent %+v", p)
	}
	if _, _, err := a4Out(t, func() error { return runTask([]string{"-cwd", t.TempDir(), "-chat", "-sandbox", "daytona", "x"}) }); err == nil || !strings.Contains(err.Error(), "-chat") {
		t.Errorf("-chat in a sandbox: %v", err)
	}
	srv.setHello(func(n int) proto.HelloResult {
		h := currentHello(n)
		h.Capabilities = slices.DeleteFunc(slices.Clone(h.Capabilities), func(c string) bool { return c == proto.CapChatTask })
		return h
	})
	seen.Set(map[string]json.RawMessage{})
	if _, _, err := a4Out(t, func() error { return runTask([]string{"-cwd", t.TempDir(), "-chat", "fix"}) }); err == nil || !strings.Contains(err.Error(), "chat") {
		t.Errorf("-chat on an older server: %v", err)
	}
	if _, ok := seen.Get()[proto.MethodTaskCreate]; ok {
		t.Error("task.create sent to a server without chat.task.v1")
	}
}
