package adapter

import (
	"strings"
	"testing"
)

// What a switch carries back of an agent's own flags: the model and the
// effort it was started with, never a session or anything else.
func TestModelArgs(t *testing.T) {
	for in, want := range map[string]string{
		"--model haiku":                       "--model haiku",
		"--model=opus --resume abc --verbose": "--model=opus",
		"-m gpt-5 -c model_reasoning_effort=high -c sandbox_mode=x": "-m gpt-5 -c model_reasoning_effort=high",
		"--effort low --session-id 1234":                            "--effort low",
		"-c model=o4":                                               "-c model=o4",
		"resume abc":                                                "",
		"":                                                          "",
		"--model":                                                   "",
	} {
		if got := ModelArgs(in); got != want {
			t.Errorf("ModelArgs(%q) = %q, want %q", in, got, want)
		}
	}
}

// Every agent with an ACP mode of its own can be a chat, spoken to in
// it; one without says it runs in its terminal. The commands are each
// agent's own (its --help, and an ACP initialize answered on 2026-11-29).
func TestEveryAgentWithACPCanBeAChat(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("GEMINI_CLI_SYSTEM_DEFAULTS_PATH", "")
	reg, err := New("/x/conch", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	acpOf := map[string]string{
		"gemini": "gemini --acp", "qwen": "qwen --acp", "copilot": "copilot --acp", "cline": "cline --acp",
		"goose": "goose acp", "opencode": "opencode acp", "devin": "devin acp",
		"auggie": "auggie --acp", "kimi": "kimi acp", "kiro": "kiro-cli acp", "cursor": "cursor-agent acp",
		"kilo": "kilo acp", "antigravity": "agy acp", "vibe": "vibe-acp",
	}
	terminalOnly := []string{"droid", "pi", "amp", "crush", "continue", "grok", "aider"}
	for name, cmd := range acpOf {
		ad, ok := reg.Get(name)
		if !ok {
			t.Errorf("%s: not in the registry", name)
			continue
		}
		if b, why := ChatBackend(ad); b != ChatACP {
			t.Errorf("%s: backend %q (%s), want acp", name, b, why)
			continue
		}
		argv, err := ChatCommand(ad, "/bin/sh", ChatLaunch{Args: "--model x", Resume: "s1"})
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		line := argv[2]
		// The host, with the agent's ACP command after it — and not the
		// person's terminal flags, which an ACP mode need not take.
		if !strings.Contains(line, " chat -agent "+ShellQuote(name)+" ") || !strings.Contains(line, " -backend acp ") ||
			!strings.HasSuffix(line, " -- "+cmd) {
			t.Errorf("%s: %s", name, line)
		}
	}
	for _, name := range terminalOnly {
		ad, ok := reg.Get(name)
		if !ok {
			t.Errorf("%s: not in the registry", name)
			continue
		}
		if b, why := ChatBackend(ad); b != "" || !strings.Contains(why, "terminal") {
			t.Errorf("%s: backend %q (%s), want none", name, b, why)
		}
	}
	for _, name := range []string{"claude", "codex"} {
		ad, _ := reg.Get(name)
		if b, _ := ChatBackend(ad); b != name {
			t.Errorf("%s: backend %q", name, b)
		}
	}
}
