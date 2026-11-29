package adapter

import (
	"fmt"
	"strings"
)

// An agent opened as a Chat session (#428) runs behind `conch chat` in
// its pane: the host, speaking the agent's own protocol — Claude Code's
// stream-json, Codex's app-server, or ACP — rather than drawing its
// terminal interface. The agent is still started through the login shell
// with the same flags conch gives it in a terminal (Claude's --settings,
// Codex's hooks), so its hooks, accounts and usage keep working; the host
// adds the protocol's own flags after them.

// The protocols a Chat session can be spoken to in.
const (
	ChatClaude = "claude"
	ChatCodex  = "codex"
	ChatACP    = "acp"
)

// ChatBackend is the protocol a Chat session of ad is spoken to in, or ""
// and why there is none.
func ChatBackend(ad Adapter) (backend, why string) {
	switch a := ad.(type) {
	case *acpAgent:
		return ChatACP, ""
	case *cliAgent:
		switch a.name {
		case "claude":
			return ChatClaude, ""
		case "codex":
			return ChatCodex, ""
		}
		if a.chatACP != "" {
			return ChatACP, ""
		}
	}
	return "", fmt.Sprintf("conch speaks no protocol of %s's: it runs in its terminal", ad.Label())
}

// ChatLaunch is how a Chat session starts: Args are the person's own
// flags for the agent, Prompt a first message, Resume a conversation to
// continue, and Model, Permission and Plan what to run with.
type ChatLaunch struct {
	Args, Prompt, Resume, Model, Permission string
	Plan                                    bool
	// Fork forks Resume, through ForkAt where it is set.
	Fork   bool
	ForkAt string
}

// ChatCommand is the command a Chat session of ad runs in its pane.
func ChatCommand(ad Adapter, shell string, l ChatLaunch) ([]string, error) {
	backend, why := ChatBackend(ad)
	if backend == "" {
		return nil, fmt.Errorf("%s", why)
	}
	var setup, exe, agent string
	switch a := ad.(type) {
	case *acpAgent:
		setup, exe, agent = a.pathSetup(), a.exe, a.command
	case *cliAgent:
		before, flags := "", a.flags
		if a.launch != nil {
			var more string
			before, more = a.launch()
			flags = strings.TrimSpace(flags + " " + more)
		}
		setup, exe, agent = a.pathSetup()+before, a.exe, a.binary
		if a.chatACP != "" {
			// Its ACP mode alone: the flags conch and the person give its
			// terminal belong to that interface, and a subcommand such as
			// `goose acp` need not take them. What goes before exec (its
			// environment) still applies.
			agent = a.chatACP
			l.Args = ""
		} else if flags != "" {
			agent += " " + flags
		}
	}
	if exe == "" {
		exe = "conch"
	}
	line := setup + "exec " + ShellQuote(exe) + " chat -agent " + ShellQuote(ad.Name()) + " -label " + ShellQuote(ad.Label()) +
		" -backend " + backend
	for _, f := range []struct{ flag, v string }{{"-prompt", l.Prompt}, {"-resume", l.Resume}, {"-model", l.Model}, {"-permission", l.Permission}} {
		if strings.TrimSpace(f.v) != "" {
			line += " " + f.flag + " " + ShellQuote(f.v)
		}
	}
	if l.Plan {
		line += " -plan"
	}
	if l.Fork {
		line += " -fork"
		if l.ForkAt != "" {
			line += " -fork-at " + ShellQuote(l.ForkAt)
		}
	}
	line += " -- " + agent
	if args := strings.TrimSpace(l.Args); args != "" {
		line += " " + args
	}
	return []string{shell, "-lc", line}, nil
}

// ModelArgs is the model and effort an agent was started with, from its
// flags — what a switch back to it carries, so it comes back as it was
// rather than on its defaults. Nothing else is kept: a session or resume
// flag would name the wrong conversation, and the rest is the person's to
// give again.
func ModelArgs(args string) string {
	f := strings.Fields(args)
	var out []string
	for i := 0; i < len(f); i++ {
		a := f[i]
		switch {
		case strings.HasPrefix(a, "--model=") || strings.HasPrefix(a, "--effort="):
			out = append(out, a)
		case (a == "--model" || a == "-m" || a == "--effort") && i+1 < len(f):
			out = append(out, a, f[i+1])
			i++
		case a == "-c" && i+1 < len(f):
			if k, _, _ := strings.Cut(f[i+1], "="); k == "model" || k == "model_reasoning_effort" {
				out = append(out, a, f[i+1])
			}
			i++
		}
	}
	return strings.Join(out, " ")
}
