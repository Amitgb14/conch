package main

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"testing"

	"github.com/Amitgb14/conch/internal/agentsetup"
	"github.com/Amitgb14/conch/internal/config"
	"github.com/Amitgb14/conch/internal/proto"
)

// The skill teaches agents commands; each must be one conch has, with the
// flags it takes. A skill that drifts from the CLI teaches an agent to
// fail. Checked against the usage text, which lists every command.
func TestSkillCommandsExist(t *testing.T) {
	for _, sk := range agentsetup.Skills {
		t.Run(sk.Name, func(t *testing.T) { skillCommandsExist(t, string(sk.Body)) })
	}
}

// skillT is what skillCommandsExist reports through: a test, or a
// recorder in the test of the check itself.
type skillT interface {
	Helper()
	Errorf(format string, args ...any)
	Fatalf(format string, args ...any)
}

func skillCommandsExist(t skillT, text string) {
	// Only code — fenced blocks and `spans` — holds commands; prose says
	// "a conch pane" without meaning one.
	var code []string
	for _, m := range regexp.MustCompile("(?s)```[a-z]*\n(.*?)```").FindAllStringSubmatch(text, -1) {
		code = append(code, strings.Split(m[1], "\n")...)
	}
	for _, m := range regexp.MustCompile("`([^`\n]+)`").FindAllStringSubmatch(text, -1) {
		code = append(code, m[1])
	}
	// A line can hold more than one command — a prompt in quotes telling
	// a helper to run `conch review -branch B` — so each is read on its
	// own: its words run to the next command or the next quote.
	// A command's name may hold a dash (commit-message), and integration's
	// subcommands each have a usage line of their own.
	re := regexp.MustCompile(`(?:^|[\s;&|("'])conch ((?:agent |server |integration )?[a-z][a-z-]*)`)
	usageLines := strings.Split(usage, "\n")
	type use struct{ cmd, rest string }
	var uses []use
	for _, snippet := range code {
		ms := re.FindAllStringSubmatchIndex(snippet, -1)
		for i, m := range ms {
			end := len(snippet)
			if i+1 < len(ms) {
				end = ms[i+1][0]
			}
			rest := snippet[m[1]:end]
			if q := strings.IndexAny(rest, `"'`); q >= 0 {
				rest = rest[:q]
			}
			uses = append(uses, use{snippet[m[2]:m[3]], rest})
		}
	}
	seen := 0
	for _, u := range uses {
		cmd, rest := u.cmd, u.rest
		// A subcommand with a usage line of its own (conch branch prune)
		// is checked against that line, not its command's first one.
		if f := strings.Fields(rest); len(f) > 0 && !strings.HasPrefix(f[0], "-") {
			for _, l := range usageLines {
				if strings.Contains(l, "conch "+cmd+" "+f[0]+" ") {
					cmd, rest = cmd+" "+f[0], strings.TrimPrefix(strings.TrimSpace(rest), f[0])
					break
				}
			}
		}
		// Every usage line of the command counts: one command can have
		// several (conch new, and conch new -agent claude; each sandbox
		// verb), and a subcommand can be one of a line's alternatives
		// (conch agent status | install claude).
		parent, sub, hasSub := strings.Cut(cmd, " ")
		var lines []string
		for i, l := range usageLines {
			// A command another machine can run is listed as
			// "conch [-m MACHINE] autopilot push".
			l := strings.Replace(l, "conch [-m MACHINE] ", "conch ", 1)
			alt := hasSub && strings.Contains(l, "conch "+parent+" ") && (strings.Contains(l, "| "+sub+" ") || strings.HasSuffix(strings.TrimSpace(l), "| "+sub))
			if alt || strings.Contains(l, "conch "+cmd+" ") || strings.HasSuffix(strings.TrimSpace(l), "conch "+cmd) || strings.Contains(l, "conch "+cmd+"\t") {
				// A command's flags may continue on its next lines.
				lines = append(lines, strings.Join(usageLines[i:min(i+4, len(usageLines))], " "))
			}
		}
		line := strings.Join(lines, " ")
		if line == "" {
			t.Errorf("the skill uses `conch %s`, which conch doesn't have", cmd)
			continue
		}
		seen++
		for _, flag := range regexp.MustCompile(`(?:^|\s)(-[a-z]+)`).FindAllStringSubmatch(rest, -1) {
			// Every branch subcommand takes -branch and -cwd (branchFlags),
			// which the usage says once, on branch commit's line.
			if strings.HasPrefix(cmd, "branch ") && (flag[1] == "-branch" || flag[1] == "-cwd") {
				continue
			}
			if !strings.Contains(line, "["+flag[1]) && !strings.Contains(line, " "+flag[1]+" ") && !strings.Contains(line, "| "+flag[1]+"]") {
				t.Errorf("the skill passes %s to `conch %s`, which doesn't take it:\n%s", flag[1], cmd, line)
			}
		}
	}
	if seen < 5 {
		t.Fatalf("found only %d commands in the skill: the pattern has gone wrong", seen)
	}
}

func TestA4AgentSkill(t *testing.T) {
	a4Env(t)
	srv := startA4Server(t, config.SocketPath())
	var applied bool
	srv.setHandle(func(msg proto.Message, _ *proto.Conn) (any, *proto.Error) {
		if msg.Method != proto.MethodAgentSkill {
			return nil, nil
		}
		var p proto.AgentSkillParams
		if err := json.Unmarshal(msg.Params, &p); err != nil {
			t.Error(err)
		}
		applied = p.Apply
		return proto.AgentSkillResult{Applied: p.Apply, Changes: []proto.SkillChange{
			{Path: "/h/.claude/skills/conch/SKILL.md", Agents: []string{"claude"}, Action: proto.SyncCreate},
			{Path: "/h/.agents/skills/conch/SKILL.md", Agents: []string{"codex", "gemini", "opencode"}, Action: proto.SyncSkip,
				Detail: "a conch skill there isn't conch's own; left as it is"},
		}}, nil
	})
	var err error
	out, _ := a4Capture(t, "", func() { err = runAgent([]string{"skill"}) })
	if err != nil || applied {
		t.Fatalf("plan: %v applied=%v", err, applied)
	}
	for _, want := range []string{
		"create  /h/.claude/skills/conch/SKILL.md  claude\n",
		"skip    /h/.agents/skills/conch/SKILL.md  codex, gemini, opencode — a conch skill there isn't conch's own; left as it is\n",
		"run again with -apply to write it\n",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("plan output lacks %q:\n%s", want, out)
		}
	}
	out, _ = a4Capture(t, "", func() { err = runAgent([]string{"skill", "-apply", "-agent", "Claude, codex"}) })
	var p proto.AgentSkillParams
	srv.params(t, proto.MethodAgentSkill, &p)
	if err != nil || !p.Apply || strings.Join(p.Agents, ",") != "claude,codex" || p.Remove || strings.Contains(out, "-apply") {
		t.Fatalf("apply: %q %v %+v", out, err, p)
	}
	a4Capture(t, "", func() { err = runAgent([]string{"skill", "-remove", "-apply"}) })
	p = proto.AgentSkillParams{}
	srv.params(t, proto.MethodAgentSkill, &p)
	if err != nil || !p.Remove || len(p.Agents) != 0 {
		t.Fatalf("remove: %v %+v", err, p)
	}

	// A file that couldn't be written fails the command, after saying which.
	srv.setHandle(func(msg proto.Message, _ *proto.Conn) (any, *proto.Error) {
		return proto.AgentSkillResult{Applied: true, Changes: []proto.SkillChange{
			{Path: "/h/a", Agents: []string{"claude"}, Action: proto.SyncCreate, Error: "permission denied"},
			{Path: "/h/b", Agents: []string{"codex"}, Action: proto.SyncCreate}}}, nil
	})
	out, _ = a4Capture(t, "", func() { err = runAgent([]string{"skill", "-apply"}) })
	if err == nil || err.Error() != "1 of 2 could not be written" || !strings.Contains(out, "failed: permission denied") {
		t.Fatalf("failure: %q %v", out, err)
	}
	// The server's own refusal (an unknown agent) comes through.
	srv.setHandle(func(msg proto.Message, _ *proto.Conn) (any, *proto.Error) {
		return nil, proto.Errorf(proto.ErrBadRequest, "conch doesn't know where aider keeps skills")
	})
	if err := runAgent([]string{"skill", "-agent", "aider"}); err == nil || !strings.Contains(err.Error(), "aider keeps skills") {
		t.Fatalf("unknown agent: %v", err)
	}
	if err := runAgent([]string{"skill", "extra"}); err == nil || !strings.Contains(err.Error(), "usage: conch agent skill") {
		t.Fatalf("usage: %v", err)
	}
}

func TestA4AgentSkillOldServer(t *testing.T) {
	a4Env(t)
	srv := startA4Server(t, config.SocketPath())
	srv.setHello(func(n int) proto.HelloResult {
		h := currentHello(n)
		h.Capabilities = []string{"pane.v1", proto.CapAgentSync}
		return h
	})
	if err := runAgent([]string{"skill"}); err == nil || !strings.Contains(err.Error(), "predates `conch agent skill`") {
		t.Fatalf("old server: %v", err)
	}
	if called(srv, proto.MethodAgentSkill) {
		t.Fatal("asked anyway")
	}
}

// conch skill NAME prints one of conch's skills as the installer writes
// it, -list names them, and a name conch lacks lists the ones it has.
func TestPrintSkill(t *testing.T) {
	for _, sk := range agentsetup.Skills {
		var err error
		out, _ := a4Capture(t, "", func() { err = printSkill([]string{sk.Name}) })
		if err != nil || out != string(sk.Body) {
			t.Fatalf("%s: %v, %d bytes", sk.Name, err, len(out))
		}
	}
	var err error
	out, _ := a4Capture(t, "", func() { err = printSkill([]string{"-list"}) })
	if err != nil || out != "conch\nconch-autopilot\nconch-cicd\nconch-factory\nconch-manage\nconch-qa\nconch-review\nconch-setup\nconch-ship\nconch-status\nconch-team\n" {
		t.Fatalf("-list: %v %q", err, out)
	}
	out, _ = a4Capture(t, "", func() { err = printSkill(nil) })
	if err != nil || out != string(agentsetup.Skill) {
		t.Fatal("no name: not conch's own")
	}
	if err := printSkill([]string{"nope"}); err == nil || !strings.Contains(err.Error(), "no skill called nope; it has conch, conch-autopilot, conch-cicd") {
		t.Fatalf("unknown: %v", err)
	}
	for _, bad := range [][]string{{"-x"}, {"a", "b"}} {
		if err := printSkill(bad); err == nil || !strings.Contains(err.Error(), "usage: conch skill") {
			t.Fatalf("%v: %v", bad, err)
		}
	}
}

// recordT keeps what the check said, so the check itself can be tested.
type recordT struct{ errs []string }

func (r *recordT) Helper()                   {}
func (r *recordT) Errorf(f string, a ...any) { r.errs = append(r.errs, fmt.Sprintf(f, a...)) }
func (r *recordT) Fatalf(f string, a ...any) { r.errs = append(r.errs, fmt.Sprintf(f, a...)) }

// The check reads every usage line of a command, so a command with more
// than one (conch new -agent, each sandbox verb) or a subcommand given as
// an alternative (conch agent status | install) passes — and still fails
// a flag none of them takes, or a command conch doesn't have.
func TestSkillCheckCatchesMistakes(t *testing.T) {
	good := "```sh\n" + strings.Join([]string{
		"conch status -json", "conch view", "conch new -agent claude", "conch new -name x -- ls",
		"conch agent install claude", "conch agent status",
		"conch sandbox -provider daytona snapshot -name base ID", "conch sandbox -provider daytona stop -y ID",
		"conch wait -state done -timeout 30m p1",
	}, "\n") + "\n```\n"
	var r recordT
	skillCommandsExist(&r, good)
	if len(r.errs) != 0 {
		t.Fatalf("real commands refused: %q", r.errs)
	}
	for _, bad := range []string{
		"conch new -bogus x", "conch frobnicate", "conch agent install -everything claude",
		"conch sandbox -provider daytona create -colour red", "conch wait -forever p1",
	} {
		var r recordT
		// Four good lines with it, so the check finds enough to look at.
		skillCommandsExist(&r, "```sh\nconch status\nconch view\nconch doctor\nconch machine ls\nconch status -json\n"+bad+"\n```\n")
		if len(r.errs) == 0 {
			t.Errorf("%q passed the check", bad)
		}
	}
}
