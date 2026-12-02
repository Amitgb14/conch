// Package adapter knows how to launch each supported agent with conch's
// integration wired in.
package adapter

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode"

	"github.com/BurntSushi/toml"

	"github.com/Amitgb14/conch/internal/config"
)

// Adapter launches one kind of agent.
type Adapter interface {
	// Name is the agent name used in manifests and the protocol.
	Name() string
	// Label is the name people know it by, e.g. "Claude Code".
	Label() string
	// Command returns the argv that starts the agent through shell, with
	// args (shell words typed by the user) appended.
	Command(shell, args string) []string
	// PromptArgs are the shell words that give the agent a first message
	// in its interactive session.
	PromptArgs(prompt string) string
	// ResumeArgs are the shell words that reopen a saved session; with id
	// "" the most recent one in the working directory.
	ResumeArgs(id string) string
	// Env is extra environment for the agent: conch's integration.
	Env() []string
	// Detect reports whether the agent is installed, as the user's login
	// shell would find it.
	Detect(ctx context.Context, shell string) Availability
	// InstallScript is a shell script that installs the agent for the
	// current user, run visibly in a pane.
	InstallScript() string
	// Tier is how far conch's support for this agent goes: TierSupported
	// for the ones with an adapter, detection taken from the real agent
	// and sessions that list and resume; TierRunsHere for one described by
	// a manifest, which conch starts and detects and no more. Said rather
	// than implied, so nothing has to pretend it can read a session format
	// nobody has written down.
	Tier() string
}

// Availability is whether an agent is installed on this machine.
type Availability struct {
	Installed bool
	Path      string
	Version   string
}

// Registry holds the adapters available on this server, in display order.
type Registry []Adapter

// Get finds an adapter by name.
func (r Registry) Get(name string) (Adapter, bool) {
	for _, a := range r {
		if a.Name() == name {
			return a, true
		}
	}
	return nil, false
}

// New prepares every adapter. exe is the conch binary integrations call
// back into; dir is conch's config directory, where integration files are
// written.
func New(exe, dir string) (Registry, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	claude, err := newClaude(exe, dir)
	if err != nil {
		return nil, err
	}
	gemini, err := newGemini(exe, dir)
	if err != nil {
		return nil, err
	}
	opencode, err := newOpenCode(exe, dir)
	if err != nil {
		return nil, err
	}
	r := Registry{claude, newCodex(exe), gemini, opencode, newDevin(), newCopilot(), newCline(), newQwen(), newGoose()}
	// Agents described by a manifest come after the supported ones, in the
	// order their files sort. A manifest that cannot be read is reported
	// and skipped: one bad file must not cost the agents around it.
	taken := map[string]bool{}
	for _, a := range r {
		taken[a.Name()] = true
	}
	// The person's own manifests first, so one of theirs replaces a
	// shipped manifest of the same name: these are other people's flags
	// and they change.
	mine, errs := manifestAgents(ManifestDir(dir), taken)
	for _, a := range mine {
		taken[a.Name()] = true
	}
	shipped, shipErrs := shippedAgents(taken)
	for _, err := range append(errs, shipErrs...) {
		ManifestProblem(err)
	}
	for _, a := range r {
		if ca, ok := a.(*cliAgent); ok {
			ca.exe = exe
		}
	}
	for _, a := range append(append([]Adapter{}, mine...), shipped...) {
		if ca, ok := a.(*cliAgent); ok {
			ca.exe = exe
		}
		if ca, ok := a.(*cliAgent); ok && ca.name == "antigravity" {
			ca.launch = antigravityLaunch(exe, dir)
		}
		if aa, ok := a.(*acpAgent); ok && exe != "" {
			aa.exe = exe // the conch that runs in its pane as the client
		}
	}
	return append(append(r, mine...), shipped...), nil
}

// ManifestProblem is told about a manifest that could not be read, so the
// server can log it where somebody will see it. A problem with one agent's
// file is not a reason to fail the others, or the server.
var ManifestProblem = func(err error) {}

// cliAgent is an agent launched as a command in the user's login shell.
type cliAgent struct {
	name, label, binary string
	// dirs are where installers put the binary, searched before PATH: a
	// shell started before the install hasn't picked up PATH changes.
	dirs  []string
	flags string // conch's own flags, before the user's
	// promptFlag introduces a first message; "" passes it as an argument.
	promptFlag string
	// resume and resumeLast reopen a session by id (%s) or the latest.
	resume, resumeLast string
	// promptTmpl and resumeTmpl are a manifest's way of saying the same
	// thing: the words to pass, with {prompt} or {id} where the quoted
	// value goes. A manifest is written by hand, so it says what it means
	// rather than carrying a format verb somebody's prompt could break.
	promptTmpl, resumeTmpl string
	env                    []string
	install                string
	// tier is TierSupported unless this agent came from a manifest.
	tier string
	// prepare writes the files this agent is launched with — Claude's
	// --settings, Gemini's defaults, OpenCode's plugin. They are written
	// when the server starts, and again before each launch: the folder they
	// live in can go (a tidy-up, a restored sandbox, somebody clearing
	// ~/.config), and an agent started with a --settings file that is no
	// longer there fails with "Settings file not found".
	prepare func() error
	// launch, when set, is asked at every start for what goes before exec
	// and the flags that follow the binary: a setting read then, rather
	// than when the server started.
	launch func() (before, flags string)
	// chatACP is the command that starts the agent's own ACP mode, which
	// a Chat session speaks to: "gemini --acp", "goose acp". "" is an
	// agent with none, which runs only in its terminal.
	chatACP string
	// exe is the conch a Chat session of this agent runs as its host.
	exe string
}

// Ensure writes this agent's integration files again, if it has any.
func (a *cliAgent) Ensure() error {
	if a.prepare == nil {
		return nil
	}
	return a.prepare()
}

func (a *cliAgent) Name() string  { return a.name }
func (a *cliAgent) Label() string { return a.label }
func (a *cliAgent) Env() []string { return a.env }

// ResumeArgs implements Adapter.
func (a *cliAgent) ResumeArgs(id string) string {
	if id == "" {
		return a.resumeLast
	}
	if a.resumeTmpl != "" {
		return fill(a.resumeTmpl, "{id}", id)
	}
	if a.resume == "" {
		return "" // it cannot be resumed, and says so rather than guessing
	}
	return fmt.Sprintf(a.resume, ShellQuote(id))
}

// CanPrompt reports whether this agent can be given a first message when
// it starts. An agent from a manifest can only if the manifest said how.
func (a *cliAgent) CanPrompt() bool {
	return a.tier != TierRunsHere || a.promptTmpl != "" || a.promptFlag != ""
}

// CanResume reports whether this agent can reopen a saved session at all.
// An agent from a manifest may not be able to, and saying so is the point
// of the tier: the alternative is starting it afresh and calling that a
// resume.
func (a *cliAgent) CanResume() bool {
	return a.resume != "" || a.resumeTmpl != "" || a.resumeLast != ""
}

// fill puts a value into a manifest's template, quoted for the shell. A
// template without its placeholder is taken as the words that come before
// the value, which is the other way somebody will write it.
func fill(tmpl, placeholder, value string) string {
	if strings.Contains(tmpl, placeholder) {
		return strings.ReplaceAll(tmpl, placeholder, ShellQuote(value))
	}
	return tmpl + " " + ShellQuote(value)
}

// PromptArgs implements Adapter.
func (a *cliAgent) PromptArgs(prompt string) string {
	if strings.TrimSpace(prompt) == "" {
		return ""
	}
	prompt = notAnOption(prompt)
	if a.promptTmpl != "" {
		return fill(a.promptTmpl, "{prompt}", prompt)
	}
	if a.promptFlag != "" {
		return a.promptFlag + " " + ShellQuote(prompt)
	}
	if a.tier == TierRunsHere {
		// A manifest that did not say how to pass one cannot take one:
		// guessing at an argument would start some agents in a mode that
		// answers and exits. CanPrompt is how a caller asks first.
		return ""
	}
	return ShellQuote(prompt)
}

// notAnOption keeps a first message from being read as the agent's own
// option. Quoting only stops the shell: a message that begins "--yolo",
// or "--dangerously-skip-permissions", is still a flag to the agent, which
// would start in that mode instead of being told it. A space in front is
// what every parser here (commander, clap, yargs) takes as a word rather
// than an option, as a value after --prompt as well, without counting on
// each agent honouring "--".
func notAnOption(s string) string {
	if strings.HasPrefix(s, "-") {
		return " " + s
	}
	return s
}

// SessionIDOK says whether id can name a saved session to resume: it is
// passed to the agent after its resume option, where one beginning with
// "-" would be read as an option of its own ("resume --yolo"). No agent's
// session ids begin with one.
func SessionIDOK(id string) bool {
	return !strings.HasPrefix(id, "-")
}

func (a *cliAgent) InstallScript() string { return a.install }

func (a *cliAgent) Tier() string {
	if a.tier == "" {
		return TierSupported
	}
	return a.tier
}

func (a *cliAgent) pathSetup() string {
	if len(a.dirs) == 0 {
		return ""
	}
	return `PATH="` + strings.Join(a.dirs, ":") + `:$PATH"; `
}

// Command implements Adapter. exec keeps the agent as the pane's foreground
// process.
func (a *cliAgent) Command(shell, args string) []string {
	before, flags := "", a.flags
	if a.launch != nil {
		var more string
		before, more = a.launch()
		flags = strings.TrimSpace(flags + " " + more)
	}
	line := a.pathSetup() + before + "exec " + a.binary
	if flags != "" {
		line += " " + flags
	}
	if args = strings.TrimSpace(args); args != "" {
		line += " " + args
	}
	return []string{shell, "-lc", line}
}

var versionRe = regexp.MustCompile(`\d+\.\d+(\.\d+)?[0-9A-Za-z.+-]*`)

// versionOf finds the version in a --version line, without the full stop
// or dash of the sentence it ends ("GitHub Copilot CLI 1.0.112.").
func versionOf(line string) string {
	return strings.TrimRight(versionRe.FindString(line), ".+-")
}

// Detect implements Adapter.
func (a *cliAgent) Detect(ctx context.Context, shell string) Availability {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	script := a.pathSetup() + `p=$(command -v ` + a.binary + `) || exit 1; echo "$p"; ` + a.binary + ` --version 2>/dev/null | head -1`
	cmd := exec.CommandContext(ctx, shell, "-lc", script)
	cmd.WaitDelay = time.Second
	out, err := cmd.Output()
	if err != nil {
		return Availability{}
	}
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	av := Availability{Installed: true, Path: strings.TrimSpace(lines[0])}
	if len(lines) > 1 {
		av.Version = versionOf(lines[len(lines)-1])
	}
	return av
}

// withDownloader wraps an install command that pipes a script from a URL
// into a shell, checking for curl or wget first.
func withDownloader(label, url, shell string, env string) string {
	run := strings.TrimSpace(env + " " + shell) // env may be empty
	return fmt.Sprintf(`set -e
echo "Installing %[1]s with the official installer (%[2]s)"
if command -v curl >/dev/null 2>&1; then
  curl -fsSL %[2]s | %[3]s
elif command -v wget >/dev/null 2>&1; then
  wget -qO- %[2]s | %[3]s
else
  echo "the installer needs curl or wget" >&2; exit 1
fi`, label, url, run)
}

// ---- Claude Code ----

// ClaudeHookEvents are the Claude Code hook events conch listens to.
var ClaudeHookEvents = []string{
	"SessionStart", "SessionEnd",
	"UserPromptSubmit", "PreToolUse", "PostToolUse", "PostToolUseFailure",
	"PermissionRequest", "PermissionDenied", "Notification",
	"SubagentStart", "SubagentStop", "PreCompact",
	"Stop", "StopFailure",
}

type hookCommand struct {
	Type    string `json:"type"`
	Command string `json:"command"`
	Timeout int    `json:"timeout"`
}

type hookGroup struct {
	Hooks []hookCommand `json:"hooks"`
}

// newClaude launches Claude Code with conch's hooks loaded via --settings,
// which leaves the user's own settings files untouched.
func newClaude(exe, dir string) (*cliAgent, error) {
	hooks := map[string][]hookGroup{}
	for _, ev := range ClaudeHookEvents {
		hooks[ev] = []hookGroup{{Hooks: []hookCommand{{Type: "command", Command: ShellQuote(exe) + " report claude-hook", Timeout: 5}}}}
	}
	path := filepath.Join(dir, "claude-settings.json")
	// The status line is how Claude shares plan limits and the context
	// window. conch's command reports them, then runs the user's own status
	// line (if any) so it looks as before.
	statusLine := map[string]any{"type": "command", "command": ShellQuote(exe) + " report claude-status"}
	write := func() error {
		settings := map[string]any{"hooks": hooks, "statusLine": statusLine}
		// Read at every launch, so a change in Settings reaches the next
		// Claude. A file that cannot be read leaves Claude's default.
		if cfg, err := config.LoadFile(filepath.Join(dir, "config.toml")); err == nil && cfg.Agents.ClaudeIdleCompaction != nil {
			settings["idleCompaction"] = *cfg.Agents.ClaudeIdleCompaction
		}
		if err := writeJSON(path, settings); err != nil {
			return fmt.Errorf("write claude settings: %w", err)
		}
		return nil
	}
	if err := write(); err != nil {
		return nil, err
	}
	return &cliAgent{
		name: "claude", label: "Claude Code", binary: "claude",
		resume: "--resume %s", resumeLast: "--continue",
		dirs:    []string{"$HOME/.local/bin"},
		flags:   "--settings " + ShellQuote(path),
		install: claudeInstall,
		prepare: write,
	}, nil
}

// claudeInstall runs Anthropic's native installer, which installs
// ~/.local/bin/claude for the current user (no root). Alpine needs a few
// system packages first, which only root can add, so say what to run.
var claudeInstall = `if [ -f /etc/alpine-release ] && ! apk info -e libstdc++ >/dev/null 2>&1; then
  echo "Alpine needs packages first; as root run: apk add bash curl libgcc libstdc++ ripgrep" >&2
  exit 1
fi
if ! command -v bash >/dev/null 2>&1; then echo "the installer needs bash" >&2; exit 1; fi
` + withDownloader("Claude Code", "https://claude.ai/install.sh", "bash", "") + `
echo
echo "Installed: $("$HOME/.local/bin/claude" --version)"
echo "Start it from conch and log in: open the link it shows on any computer and paste the code back."`

// ---- Codex ----

// newCodex launches OpenAI's Codex CLI with conch's hooks given for that
// launch alone (codexHooksFlag), which Codex adds to the person's own.
// Where Codex runs no hooks — an older one, or hooks turned off — conch
// reads the terminal title and screen, as it always has.
func newCodex(exe string) *cliAgent {
	return &cliAgent{
		name: "codex", label: "Codex", binary: "codex",
		flags:  codexHooksFlag(exe),
		resume: "resume %s", resumeLast: "resume --last",
		dirs: []string{"$HOME/.local/bin"},
		install: withDownloader("Codex", "https://chatgpt.com/codex/install.sh", "sh", "CODEX_NON_INTERACTIVE=1") + `
echo
echo "Installed: $("$HOME/.local/bin/codex" --version)"
echo "Start it from conch and sign in with ChatGPT or an API key."`,
	}
}

// ---- Devin for Terminal ----

// newDevin launches Devin for Terminal, Cognition's `devin` CLI
// (docs.devin.ai/cli). A first message goes after `--`, so it isn't taken
// for a subcommand; sessions resume by id or name with -r, or the latest in
// the folder with -c. Its hooks follow Claude Code's shape, but conch
// doesn't pass its own yet: the per-launch --config flag isn't documented
// to merge with the user's config, and replacing that would drop their
// settings. Until that's checked against the real CLI, conch reads Devin's
// state from the process and the screen.
func newDevin() *cliAgent {
	return &cliAgent{
		name: "devin", label: "Devin", binary: "devin", chatACP: "devin acp",
		promptFlag: "--",
		resume:     "-r %s", resumeLast: "-c",
		dirs: []string{"$HOME/.local/bin"},
		install: withDownloader("Devin", "https://cli.devin.ai/install.sh", "bash", "") + `
echo
echo "Installed: $("$HOME/.local/bin/devin" --version)"
echo "Sign in with devin auth login, or start it from conch and follow its prompt."`,
	}
}

// ---- GitHub Copilot CLI ----

// newCopilot launches GitHub's Copilot CLI. -i starts it interactive with
// a first message (-p is the one that answers and exits); --resume takes
// a session id and --continue the latest, which it says it prefers from
// this folder, branch or repository. It reports its own state over OSC
// 7501 without being asked, so conch passes it nothing — its hooks are
// files in the project or in ~/.copilot, which are the person's own.
func newCopilot() *cliAgent {
	return &cliAgent{
		name: "copilot", label: "Copilot CLI", binary: "copilot", chatACP: "copilot --acp",
		promptFlag: "-i",
		resume:     "--resume %s", resumeLast: "--continue",
		dirs: []string{"$HOME/.local/bin"},
		install: withDownloader("GitHub Copilot CLI", "https://gh.io/copilot-install", "bash", "") + `
echo
echo "Installed: $("$HOME/.local/bin/copilot" --version)"
echo "Start it from conch and sign in with /login."`,
	}
}

// ---- Cline ----

// newCline launches Cline's CLI. A bare message runs once and exits, so a
// first message goes with -i, its interactive interface; --id reopens a
// session. It documents no "the latest one", so conch offers none.
func newCline() *cliAgent {
	return &cliAgent{
		name: "cline", label: "Cline", binary: "cline", chatACP: "cline --acp",
		promptFlag: "-i",
		resume:     "--id %s",
		dirs:       []string{"$HOME/.local/bin"},
		install: `set -e
echo "Installing Cline with npm (cline) into ~/.local"
if ! command -v npm >/dev/null 2>&1; then echo "Cline needs Node.js 20 or newer (nodejs.org)" >&2; exit 1; fi
npm install -g --prefix "$HOME/.local" cline
echo
echo "Installed: $("$HOME/.local/bin/cline" --version)"
echo "Start it from conch and sign in or pick a provider."`,
	}
}

// ---- Qwen Code ----

// newQwen launches Qwen Code, a fork of Gemini CLI, with Gemini's options:
// -i for a first message in an interactive session, --resume ID and
// --continue. It reports its own state over OSC 7501 without being asked.
func newQwen() *cliAgent {
	return &cliAgent{
		name: "qwen", label: "Qwen Code", binary: "qwen", chatACP: "qwen --acp",
		promptFlag: "-i",
		resume:     "--resume %s", resumeLast: "--continue",
		dirs: []string{"$HOME/.local/bin"},
		install: withDownloader("Qwen Code", "https://qwen-code-assets.oss-cn-hangzhou.aliyuncs.com/installation/install-qwen-standalone.sh", "bash", "") + `
echo
echo "Installed: $("$HOME/.local/bin/qwen" --version)"
echo "Start it from conch and sign in."`,
	}
}

// ---- Goose ----

// newGoose launches Goose. Plain `goose` is a session; a first message is
// `goose run --interactive --text MESSAGE`, which stays in the session
// afterwards. `goose session --resume --session-id ID` reopens one. Its
// own "the latest" is the latest anywhere, not in this folder — and it
// moves to that session's folder — so conch does not offer it as the
// latest here. It reports its own state over OSC 7501.
func newGoose() *cliAgent {
	return &cliAgent{
		name: "goose", label: "Goose", binary: "goose", chatACP: "goose acp",
		promptFlag: "run --interactive --text",
		resume:     "session --resume --session-id %s",
		dirs:       []string{"$HOME/.local/bin"},
		install: withDownloader("Goose", "https://github.com/aaif-goose/goose/releases/download/stable/download_cli.sh", "bash", "CONFIGURE=false") + `
echo
echo "Installed: $("$HOME/.local/bin/goose" --version)"
echo "Run goose configure in a terminal, or start it from conch, to pick a provider."`,
	}
}

// ---- Gemini CLI ----

// GeminiHookEvents are the Gemini CLI hook events conch listens to.
var GeminiHookEvents = []string{
	"SessionStart", "SessionEnd", "BeforeAgent", "AfterAgent",
	"BeforeTool", "AfterTool", "Notification", "PreCompress",
}

// newGemini launches Gemini CLI with conch's hooks in a system-defaults
// settings file: the lowest-precedence layer, whose hook lists are
// concatenated with the user's. Gemini only runs hooks in folders the user
// trusts; conch never bypasses that, and falls back to the title and
// screen elsewhere.
func newGemini(exe, dir string) (*cliAgent, error) {
	hooks := map[string][]hookGroup{}
	for _, ev := range GeminiHookEvents {
		hooks[ev] = []hookGroup{{Hooks: []hookCommand{{Type: "command", Command: ShellQuote(exe) + " report gemini-hook", Timeout: 5000}}}}
	}
	path := filepath.Join(dir, "gemini-defaults.json")
	write := func() error {
		if err := writeJSON(path, map[string]any{"hooks": hooks}); err != nil {
			return fmt.Errorf("write gemini defaults: %w", err)
		}
		return nil
	}
	if err := write(); err != nil {
		return nil, err
	}
	a := &cliAgent{
		prepare: write,
		name:    "gemini", label: "Gemini CLI", binary: "gemini", chatACP: "gemini --acp",
		resume: "--resume %s", resumeLast: "--resume latest",
		dirs: []string{"$HOME/.local/bin"},
		install: `set -e
echo "Installing Gemini CLI with npm (@google/gemini-cli) into ~/.local"
if ! command -v npm >/dev/null 2>&1; then echo "Gemini CLI needs Node.js 20 or newer (nodejs.org)" >&2; exit 1; fi
major=$(node -p 'process.versions.node.split(".")[0]')
if [ "$major" -lt 20 ]; then echo "Gemini CLI needs Node.js 20 or newer; this is $(node --version)" >&2; exit 1; fi
npm install -g --prefix "$HOME/.local" @google/gemini-cli
echo
echo "Installed: $("$HOME/.local/bin/gemini" --version)"
echo "Start it from conch and sign in."`,
	}
	if os.Getenv("GEMINI_CLI_SYSTEM_DEFAULTS_PATH") == "" { // don't displace an admin's file
		a.env = []string{"GEMINI_CLI_SYSTEM_DEFAULTS_PATH=" + path}
	}
	return a, nil
}

// ---- OpenCode ----

// openCodePlugin reports OpenCode's session events to conch. It runs inside
// OpenCode and must never disturb it.
const openCodePlugin = `// Written by conch: reports OpenCode session state to the conch pane it runs in.
import { spawn } from "node:child_process";

const conch = %s;
const forwarded = new Set(["session.idle", "session.error", "permission.asked", "permission.replied",
  "question.asked", "question.replied", "question.rejected"]);

function report(event) {
  if (!process.env.CONCH_PANE_ID) return;
  try {
    const child = spawn(conch, ["report", "opencode", event], { stdio: "ignore", detached: true });
    child.on("error", () => {});
    child.unref();
  } catch {}
}

export const ConchPlugin = async () => ({
  event: async ({ event }) => {
    if (event.type === "session.status") {
      const status = event.properties?.status?.type;
      if (status) report("session." + status);
    } else if (forwarded.has(event.type)) {
      report(event.type);
    }
  },
});
`

// newOpenCode launches OpenCode with conch's plugin added through
// OPENCODE_CONFIG_CONTENT, which is merged into the user's configuration
// (plugin lists are combined).
func newOpenCode(exe, dir string) (*cliAgent, error) {
	exeJSON, _ := json.Marshal(exe)
	path := filepath.Join(dir, "opencode-conch.js")
	write := func() error {
		if err := writeFileAtomic(path, []byte(fmt.Sprintf(openCodePlugin, exeJSON))); err != nil {
			return fmt.Errorf("write opencode plugin: %w", err)
		}
		return nil
	}
	if err := write(); err != nil {
		return nil, err
	}
	a := &cliAgent{
		prepare: write,
		name:    "opencode", label: "OpenCode", binary: "opencode", chatACP: "opencode acp",
		resume: "--session %s", resumeLast: "--continue",
		promptFlag: "--prompt", // a bare argument is a project path
		dirs:       []string{"$HOME/.opencode/bin", "$HOME/bin", "$HOME/.local/bin"},
		install: withDownloader("OpenCode", "https://opencode.ai/install", "bash", "") + `
echo
echo "Installed OpenCode; start it from conch and connect a provider (/connect)."`,
	}
	if os.Getenv("OPENCODE_CONFIG_CONTENT") == "" { // don't displace the user's own
		cfg, _ := json.Marshal(map[string]any{"plugin": []string{"file://" + path}})
		a.env = []string{"OPENCODE_CONFIG_CONTENT=" + string(cfg)}
	}
	return a, nil
}

// Preparer is an adapter that writes files an agent is launched with, and
// can write them again. The server asks before every launch: the folder
// they live in can disappear between one and the next.
type Preparer interface {
	Ensure() error
}

func writeJSON(path string, v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(path, append(b, '\n'))
}

// defaultTitles are titles agents show when they have no task yet.
var defaultTitles = map[string]bool{"claude code": true, "claude": true, "opencode": true, "gemini cli": true,
	"github copilot": true, "cline": true}

// statusPrefix matches the activity agents put at the start of their
// titles: Codex's "[ ! ] Action Required", Gemini's "✦  Working… (folder)".
var statusPrefix = regexp.MustCompile(`^\s*(\[ [!.] \] Action Required|✋\s*Action Required|[✦⏲]\s*Working…|◇\s*Ready)(\s*\([^)]*\))?`)

// CleanTitle turns a terminal title into a task label: activity prefixes,
// status symbols (spinners, ✳) and OpenCode's "OC | " are dropped, and
// titles that only name the agent become "".
func CleanTitle(title string) string {
	// Goose titles its window with its own mark and the folder, which is
	// where it is rather than what it is doing.
	if strings.HasPrefix(strings.TrimSpace(title), "🪿") {
		return ""
	}
	title = statusPrefix.ReplaceAllString(title, "")
	title = strings.TrimLeftFunc(title, func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	})
	title = strings.TrimSpace(strings.TrimPrefix(title, "OC |"))
	title = strings.TrimSpace(strings.TrimSuffix(title, " - GitHub Copilot"))
	title = strings.TrimSpace(strings.TrimPrefix(title, "> ")) // Cline's
	if strings.HasPrefix(title, "Qwen - ") {
		return "" // Qwen's title is the folder, padded to 80 columns
	}
	if defaultTitles[strings.ToLower(title)] {
		return ""
	}
	return title
}

// sessionEnv are variables an agent sets for its own session. A pane
// inheriting them (because the conch server was started from inside such a
// session) would make a new agent think it is a child of that session.
var sessionEnv = []string{
	"CLAUDECODE", "CLAUDE_PID", "CLAUDE_CODE_ENTRYPOINT", "CLAUDE_CODE_EXECPATH",
	"CLAUDE_CODE_SESSION_ID", "CLAUDE_CODE_CHILD_SESSION", "CLAUDE_CODE_SESSION_ATTENDED",
	"CLAUDE_CODE_BRIDGE_SESSION_ID", "CLAUDE_CODE_MESSAGING_SOCKET", "CLAUDE_CODE_MESSAGING_TOKEN",
	"CLAUDE_CODE_SSE_PORT",
	"CONCH_PANE_ID", // a server started from inside a pane
	"CONCH_TOKEN",   // that pane's access token, which a new pane is given its own of
}

// SanitizeEnv drops agent session variables from env.
func SanitizeEnv(env []string) []string {
	out := env[:0:0]
	for _, kv := range env {
		name, _, _ := strings.Cut(kv, "=")
		drop := false
		for _, s := range sessionEnv {
			if name == s {
				drop = true
				break
			}
		}
		if !drop {
			out = append(out, kv)
		}
	}
	return out
}

// ShellQuote quotes s for POSIX shells.
func ShellQuote(s string) string {
	if s != "" && strings.IndexFunc(s, func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("-_./:@%+=,", r))
	}) < 0 {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func writeFileAtomic(path string, data []byte) error {
	// The folder may have gone since the server started — somebody clearing
	// ~/.config in a sandbox, a tidy-up — so make it again rather than
	// failing to write what an agent is about to be launched with.
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".tmp-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// DirArgs are the words that give an agent more folders than the one it
// starts in — a task across several repos gives it every repo's worktree
// — for the agents that take them: Claude Code's and Codex's --add-dir,
// Gemini CLI's --include-directories. Any other gets nothing and works
// from where it starts, which holds the worktrees anyway.
//
// Codex takes them only where its sandbox may write — in read-only, its
// default in a folder it has not been told to trust, it refuses them and
// exits (#190) — so it is asked for workspace-write with them; TaskDirArgs
// keeps a mode the person's own config gives instead.
func DirArgs(agent string, dirs []string) string {
	return TaskDirArgs(agent, dirs, "workspace-write")
}

// TaskDirArgs is DirArgs with the sandbox Codex is started in
// (CodexTaskSandbox); other agents ignore it.
func TaskDirArgs(agent string, dirs []string, codexSandbox string) string {
	if len(dirs) == 0 {
		return ""
	}
	var words []string
	switch agent {
	case "claude", "codex":
		if agent == "codex" {
			words = append(words, "--sandbox", ShellQuote(codexSandbox))
		}
		for _, d := range dirs {
			words = append(words, "--add-dir", ShellQuote(d))
		}
	case "gemini":
		words = []string{"--include-directories", ShellQuote(strings.Join(dirs, ","))}
	}
	return strings.Join(words, " ")
}

// CodexTaskSandbox is the sandbox a task's Codex is started in so it can
// write in every worktree it is given: workspace-write, or
// danger-full-access when the person's config.toml ($CODEX_HOME, else
// ~/.codex) already chose that — a task asks for what it needs and never
// takes away what was given. A profile's setting applies when that
// profile is picked (`profile = "NAME"` at the top), over the top-level
// one, as in Codex; a profile nobody picked changes nothing.
func CodexTaskSandbox(home string, env func(string) string) string {
	dir := env("CODEX_HOME")
	if dir == "" {
		if home == "" {
			return "workspace-write"
		}
		dir = filepath.Join(home, ".codex")
	}
	var cfg struct {
		SandboxMode string `toml:"sandbox_mode"`
		Profile     string `toml:"profile"`
		Profiles    map[string]struct {
			SandboxMode string `toml:"sandbox_mode"`
		} `toml:"profiles"`
	}
	if b, err := os.ReadFile(filepath.Join(dir, "config.toml")); err == nil {
		if _, err := toml.Decode(string(b), &cfg); err == nil {
			mode := cfg.SandboxMode
			if p, ok := cfg.Profiles[cfg.Profile]; ok && cfg.Profile != "" && p.SandboxMode != "" {
				mode = p.SandboxMode
			}
			if mode == "danger-full-access" {
				return mode
			}
		}
	}
	return "workspace-write"
}
