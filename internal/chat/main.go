package chat

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/charmbracelet/x/term"

	"github.com/Amitgb14/conch/internal/client"
	"github.com/Amitgb14/conch/internal/proto"
)

const usage = "usage: conch chat -backend claude|codex|acp [-agent NAME] [-label LABEL] [-prompt TEXT] [-resume SESSION] [-model M] [-permission P] [-plan] -- COMMAND [ARGS...]"

type mainFlags struct {
	agent, label, backend, prompt, resume, model, permission, forkAt string
	plan, fork                                                       bool
	env, command                                                     []string
}

func parseMain(args []string) (mainFlags, error) {
	var own, command []string
	found := false
	for i, a := range args {
		if a == "--" {
			own, command, found = args[:i], args[i+1:], true
			break
		}
	}
	if !found {
		return mainFlags{}, errors.New(usage)
	}
	var f mainFlags
	fs := flag.NewFlagSet("chat", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.StringVar(&f.agent, "agent", "", "the agent's name in conch")
	fs.StringVar(&f.label, "label", "", "the name people know it by")
	fs.StringVar(&f.backend, "backend", "", "the protocol: claude, codex or acp")
	fs.StringVar(&f.prompt, "prompt", "", "a first message")
	fs.StringVar(&f.resume, "resume", "", "a conversation to continue")
	fs.StringVar(&f.model, "model", "", "the model to start with")
	fs.StringVar(&f.permission, "permission", "", "ask, accept_edits, auto or full")
	fs.BoolVar(&f.plan, "plan", false, "start in plan mode")
	fs.BoolVar(&f.fork, "fork", false, "fork -resume's conversation rather than continue it")
	fs.StringVar(&f.forkAt, "fork-at", "", "fork through this turn (the agent's own name for it)")
	if err := fs.Parse(own); err != nil {
		return mainFlags{}, fmt.Errorf("%v\n%s", err, usage)
	}
	if fs.NArg() > 0 {
		return mainFlags{}, fmt.Errorf("conch chat takes no %q before --\n%s", fs.Arg(0), usage)
	}
	if f.backend == "" {
		return mainFlags{}, errors.New("no -backend: " + usage)
	}
	if f.agent == "" {
		f.agent = f.backend
	}
	switch f.permission {
	case "", proto.ChatPermAsk, proto.ChatPermAcceptEdits, proto.ChatPermAuto, proto.ChatPermFull:
	default:
		return mainFlags{}, fmt.Errorf("no permission %q: ask, accept_edits, auto or full", f.permission)
	}
	if strings.HasPrefix(f.resume, "-") {
		return mainFlags{}, fmt.Errorf("%q is not a session id", f.resume)
	}
	if f.fork && f.resume == "" {
		return mainFlags{}, errors.New("-fork needs -resume: the conversation to fork")
	}
	// NAME=value words before the program, as a shell would take them.
	for len(command) > 0 && assignment(command[0]) {
		f.env = append(f.env, command[0])
		command = command[1:]
	}
	if len(command) == 0 {
		return mainFlags{}, errors.New("no command after --: " + usage)
	}
	f.command = command
	return f, nil
}

// assignment is a NAME=value word.
func assignment(w string) bool {
	name, _, ok := strings.Cut(w, "=")
	if !ok || name == "" {
		return false
	}
	for i, r := range name {
		if !(r == '_' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || i > 0 && r >= '0' && r <= '9') {
			return false
		}
	}
	return true
}

// Main is `conch chat ARGS`: the host run in a Chat session's pane, on
// this process's terminal, reporting to the server in CONCH_SOCKET. It is
// here rather than in cmd/conch so a test binary standing in for conch in
// a pane can run it too.
func Main(args []string) error {
	f, err := parseMain(args)
	if err != nil {
		return err
	}
	dir, err := os.Getwd()
	if err != nil {
		return err
	}
	in, out := os.Stdin, os.Stdout
	if term.IsTerminal(in.Fd()) {
		state, err := term.MakeRaw(in.Fd())
		if err != nil {
			return err
		}
		defer term.Restore(in.Fd(), state) //nolint:errcheck
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGHUP)
	defer stop()

	o := HostOptions{Agent: f.agent, Label: f.label, Backend: f.backend, Prompt: f.prompt, In: in, Out: out,
		Start: Options{Argv: f.command, Env: append(os.Environ(), f.env...), Dir: dir, Resume: f.resume,
			Model: f.model, Permission: f.permission, Plan: f.plan, Fork: f.fork, ForkAt: f.forkAt}}
	if sock := os.Getenv("CONCH_SOCKET"); sock != "" {
		link := NewServerLink(sock, 5*time.Second)
		defer link.Close()
		o.Link = link
		o.Pane = paneOf(link, sock)
	}
	err = RunHost(ctx, o)
	if errors.Is(err, context.Canceled) {
		return nil
	}
	return err
}

// paneOf is the pane the host runs in, as its server names it: asked of
// the server, which knows by the process tree, and CONCH_PANE_ID only
// when it cannot say.
func paneOf(l *ServerLink, sock string) string {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	l.mu.Lock()
	c := l.c
	l.mu.Unlock()
	if c != nil {
		var who proto.CallerInfo
		if c.Call(ctx, proto.MethodPaneCaller, nil, &who) == nil && who.Pane != "" {
			return who.Pane
		}
	}
	if c == nil {
		if nc, err := client.Dial(sock, "conch chat"); err == nil {
			defer nc.Close()
			var who proto.CallerInfo
			if nc.Call(ctx, proto.MethodPaneCaller, nil, &who) == nil && who.Pane != "" {
				return who.Pane
			}
		}
	}
	return os.Getenv("CONCH_PANE_ID")
}
