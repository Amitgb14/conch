package configweb

import (
	"github.com/Amitgb14/conch/internal/config"
	"github.com/Amitgb14/conch/internal/keymap"
)

// The schema is what the page draws: every setting in config.toml, by its
// TOML key, with what it is for. It lives here rather than in the page so
// that a setting added to config.Config is added beside it in Go, where a
// test (TestSchemaCoversConfig) says whether one was missed.

// Kinds of field.
const (
	KindBool   = "bool"
	KindString = "string"
	KindSecret = "secret" // a string shown as dots until asked for
	KindText   = "text"   // a string of several lines, or a long command
	KindInt    = "int"
	KindFloat  = "float"
	KindSelect = "select" // one of Options; "" is allowed when Options has it
	KindList   = "list"   // a list of strings
	KindInts   = "ints"   // a list of integers
	KindMap    = "map"    // string keys to string values
	KindTables = "tables" // an array of tables, each with Fields
	KindKeyed  = "keyed"  // tables keyed by name, each with Fields
	KindTable  = "table"  // one nested table, [trackers.linear], with Fields
)

// Field is one setting.
type Field struct {
	Key         string   `json:"key"` // within its section's table
	Label       string   `json:"label"`
	Help        string   `json:"help,omitempty"`
	Kind        string   `json:"kind"`
	Options     []Option `json:"options,omitempty"`
	Placeholder string   `json:"placeholder,omitempty"`
	// Default is what an absent key means, for a field that may be left
	// out (a pointer in config.Config): the page shows it, and writes the
	// key only once it is changed.
	Default any     `json:"default,omitempty"`
	Min     *int    `json:"min,omitempty"`
	Max     *int    `json:"max,omitempty"`
	Fields  []Field `json:"fields,omitempty"` // for tables and keyed
	// KeyLabel names the key of a keyed or map entry ("Provider", "Project").
	KeyLabel string   `json:"keyLabel,omitempty"`
	Suggest  []string `json:"suggest,omitempty"` // names a keyed field offers to add, or a string field offers to pick
}

// Option is one choice of a select.
type Option struct {
	Value string `json:"value"`
	Label string `json:"label"`
}

// Section is one table of config.toml — [ui], [notify] — or, for Key "",
// the top level, where the arrays of tables are.
type Section struct {
	ID          string  `json:"id"`
	Key         string  `json:"key"` // the table; "" for the top level
	Title       string  `json:"title"`
	Description string  `json:"description"`
	Icon        string  `json:"icon"` // a lucide icon name the page knows
	Fields      []Field `json:"fields"`
}

// Choices are what the select fields offer that only the caller knows:
// the TUI's themes, the agents this build has.
type Choices struct {
	// Cloud is whether Conch Cloud is enabled (config.CloudEnabled), which
	// the server works out from the file it reads: while it is not, its
	// section offers only the switch.
	Cloud  bool
	Themes []Option
	// LightThemes are the ones drawn on a light background, which is all
	// light_theme offers: it is the theme for macOS's light appearance,
	// and a dark one there turned the window dark as the system went light.
	LightThemes []Option
	Accents     []string
	Agents      []Option
	// Providers are the sandbox providers this build knows, offered as
	// tables to add; a table for one it does not is kept and shown too.
	Providers []string
	// ZshThemes are the Oh My Zsh themes installed here, offered for
	// [shell] omz_theme; any other name can still be typed.
	ZshThemes []string
	// Scenes are the scene files of your own ($CONCH_HOME/scenes), offered
	// for [app] background after the built-in ones.
	Scenes []string
}

func opts(values ...string) []Option {
	out := make([]Option, len(values))
	for i, v := range values {
		out[i] = Option{Value: v, Label: v}
	}
	return out
}

func intp(n int) *int { return &n }

// sceneOptions is [app] background's choices: none, conch's scenes, then
// the files of your own by name.
func sceneOptions(mine []string) []Option {
	out := []Option{{"", "No scene"}, {"reef", "Reef"}, {"pines", "Snowy pines"}, {"lagoon", "Lagoon"}, {"stars", "Starfield"}, {"board", "Departure board"}}
	for _, n := range mine {
		out = append(out, Option{n, n})
	}
	return out
}

// keyActions names every action a key after the prefix can do, for
// [keys.bind]'s list to offer rather than have them typed from memory.
func keyActions() []string {
	acts := keymap.Actions()
	out := make([]string, len(acts))
	for i, a := range acts {
		out[i] = string(a)
	}
	return out
}

// Schema is every section, in the order the page lists them.
func Schema(c Choices) []Section {
	themes := c.Themes
	if len(themes) == 0 {
		themes = opts("conch")
	}
	accents := append([]Option{{Value: "", Label: "The theme's own"}}, opts(c.Accents...)...)
	agents := c.Agents
	if len(agents) == 0 {
		agents = opts("claude", "codex", "gemini", "opencode")
	}
	reviewers := append([]Option{{Value: "", Label: "Nobody"}}, agents...)
	// What happens when an agent is out of plan on every account.
	outOfPlan := []Option{{Value: "", Label: "Ask"}}
	for _, a := range agents {
		outOfPlan = append(outOfPlan, Option{Value: a.Value, Label: "Continue in " + a.Label})
	}
	outOfPlan = append(outOfPlan, Option{Value: "wait", Label: "Wait for the reset"})

	provider := []Field{
		{Key: "api_key", Label: "API key", Kind: KindSecret,
			Help: "The key itself, when you would rather keep it here than in your environment. config.toml is written 0600, but anything running as you can read it. Empty uses the variable below."},
		{Key: "api_key_env", Label: "API key variable", Kind: KindString, Placeholder: "the provider's own, e.g. DAYTONA_API_KEY",
			Help: "The environment variable holding the key. A key set above wins over it."},
		{Key: "api_url", Label: "API endpoint", Kind: KindString, Placeholder: "the provider's own",
			Help: "Overrides the provider's API address: its base, e.g. https://api.tensorlake.ai — not a path under it such as …/sandboxes."},
		{Key: "region", Label: "Region", Kind: KindString, Placeholder: "the account default", Help: "One of the regions the provider's file lists, e.g. us or eu."},
		{Key: "image", Label: "Default image", Kind: KindString, Placeholder: "the provider's own", Help: "The image or snapshot new sandboxes start from."},
		{Key: "template", Label: "Default template", Kind: KindString, Placeholder: "the provider's own", Help: "For a provider that makes machines from templates, e.g. agent-browser."},
		{Key: "size", Label: "Default size", Kind: KindString, Placeholder: "the provider's own", Help: "For a provider whose machines come in named sizes, e.g. small or large."},
		{Key: "cpu", Label: "Default vCPUs", Kind: KindInt, Min: intp(0), Help: "Within the limits the provider's file gives; 0 is its default."},
		{Key: "memory", Label: "Default memory (GiB)", Kind: KindInt, Min: intp(0), Help: "Within the limits the provider's file gives; 0 is its default."},
		{Key: "disk", Label: "Default disk (GiB)", Kind: KindInt, Min: intp(0), Help: "Within the limits the provider's file gives; 0 is its default."},
		{Key: "target", Label: "Region (older key)", Kind: KindString, Placeholder: "use Region", Help: "What older conches called the region; read when Region is empty."},
		{Key: "snapshot", Label: "Snapshot (older key)", Kind: KindString, Placeholder: "use Default image", Help: "What older conches called the default image; read when it is empty."},
		{Key: "auto_stop", Label: "Provider idle timer (minutes)", Kind: KindInt, Min: intp(0),
			Help: "The provider's own idle timer; 0 turns it off. Providers only see traffic from outside, so a quietly working agent looks idle to them."},
		{Key: "idle_stop", Label: "conch stops it after idle (minutes)", Kind: KindInt, Min: intp(0), Default: config.IdleStopDefault,
			Help: "Minutes without an agent working or a pane printing before conch stops the sandbox, keeping its files. 0 never stops one."},
		{Key: "restore_running", Label: "Offer back what was running", Kind: KindBool, Default: true,
			Help: "Write down what a sandbox was running when it stops, and offer it back when it starts again."},
		{Key: "price_cpu_hour", Label: "Price per CPU hour", Kind: KindFloat, Min: intp(0), Help: "From the provider's pricing page; nothing is shown until a price is set."},
		{Key: "price_gib_hour", Label: "Price per GiB of memory hour", Kind: KindFloat, Min: intp(0)},
		{Key: "price_disk_gib_hour", Label: "Price per GiB of disk hour", Kind: KindFloat, Min: intp(0), Help: "Charged while a sandbox is stopped, too."},
		{Key: "env", Label: "Variables passed in", Kind: KindList, Placeholder: "CLAUDE_CODE_OAUTH_TOKEN",
			Help: "Variables of this environment given to new sandboxes; the provider keeps their values with the sandbox."},
	}

	return []Section{
		{ID: "ui", Key: "ui", Title: "Appearance", Icon: "palette", Description: "Theme, mouse and how the TUI draws things.",
			Fields: []Field{
				{Key: "theme", Label: "Theme", Kind: KindSelect, Options: themes,
					Help: "The TUI's colours, and Conch.app's — in dark appearance only, when a light theme is set below."},
				{Key: "light_theme", Label: "Light theme", Kind: KindSelect,
					Options: append([]Option{{Value: "", Label: "Off"}}, c.LightThemes...),
					Help:    "Conch.app follows macOS: this theme in light appearance, the one above in dark, switching as the system does. Off keeps the app on the theme above. The TUI always uses the theme above."},
				{Key: "accent", Label: "Accent", Kind: KindSelect, Options: accents,
					Help: "Overrides the theme's accent: selections, focused borders, dialogs. A #rrggbb value works too, in the raw file."},
				{Key: "mouse", Label: "Mouse", Kind: KindBool, Help: "Let conch handle clicks, the wheel and drags. Hold shift (option in iTerm2) to select with the terminal instead."},
				{Key: "hover", Label: "Hover", Kind: KindBool, Help: "Light the row, tab or button under the pointer. A message per cell crossed, which a slow ssh link feels."},
				{Key: "cost", Label: "Show cost", Kind: KindBool, Help: "What agents have spent, on tree rows, Sessions and the project and machine pages."},
				{Key: "diff", Label: "Diff layout", Kind: KindSelect, Options: []Option{{"", "Auto, by width"}, {"side", "Side by side"}, {"unified", "Unified"}}},
				{Key: "icons", Label: "File icons", Kind: KindSelect, Options: []Option{{"", "Letters, in any font"}, {"nerd", "Nerd Font glyphs"}, {"off", "None"}}},
				{Key: "tree_groups", Label: "Group a project's panes by", Kind: KindSelect, Options: []Option{{"", "Sections: Agents and Terminals"}, {"tabs", "The tab each is open in"}}},
			}},
		{ID: "keys", Key: "keys", Title: "Keys", Icon: "keyboard", Description: "The key that hands control back to conch, and what the keys after it do.",
			Fields: []Field{
				{Key: "prefix", Label: "Prefix", Kind: KindString, Placeholder: "ctrl+b", Help: "Bubble Tea key notation, e.g. ctrl+b or ctrl+a. Takes effect when the TUI next starts."},
				{Key: "bind", Label: "Rebind a key after the prefix", Kind: KindMap, KeyLabel: "What it does", Placeholder: "\\",
					Help: "As tmux's bind-key: the name of what the key does (split_right, next_tab, zoom — `conch keys` lists them all) and the key to put it on. tmux's spelling is taken too (C-n, Space). An empty key unbinds it; what is not named here keeps its default.", Suggest: keyActions()},
			}},
		{ID: "notify", Key: "notify", Title: "Notifications", Icon: "bell", Description: "How conch tells you an agent needs you.",
			Fields: []Field{
				{Key: "enabled", Label: "Notifications", Kind: KindBool, Help: "The master switch."},
				{Key: "desktop", Label: "Desktop notification", Kind: KindBool},
				{Key: "sound", Label: "Sound", Kind: KindBool},
				{Key: "bell", Label: "Terminal bell", Kind: KindBool},
				{Key: "waiting", Label: "When an agent needs an answer", Kind: KindBool},
				{Key: "done", Label: "When an agent finishes", Kind: KindBool},
				{Key: "limits", Label: "Plan limits", Kind: KindBool, Help: "When Claude's or Codex's limit window passes a percentage below."},
				{Key: "limit_at", Label: "Limit alerts at (%)", Kind: KindInts, Placeholder: "80, 95"},
				{Key: "quiet_start", Label: "Quiet from", Kind: KindString, Placeholder: "22:00", Help: "Alerts are silenced every day between these; waiting agents still show."},
				{Key: "quiet_end", Label: "Quiet until", Kind: KindString, Placeholder: "08:00"},
				{Key: "silence", Label: "Quiet after (seconds)", Kind: KindInt, Min: intp(1), Help: "Seconds without output that count as quiet, for a pane watched with ctrl+b M."},
				{Key: "command", Label: "Command for every alert", Kind: KindText, Placeholder: "curl -d \"$CONCH_NOTIFY_BODY\" ntfy.sh/my-topic",
					Help: "Run in sh with the alert as JSON on stdin and in CONCH_NOTIFY_TITLE and CONCH_NOTIFY_BODY."},
			}},
		{ID: "chat", Key: "chat", Title: "Chat", Icon: "message-square", Description: "How a chat reads in Conch.app, and what a new Chat session starts with.",
			Fields: []Field{
				{Key: "style", Label: "Text style", Kind: KindSelect,
					Options: []Option{{"", "Geist (the default)"}, {"plex", "IBM Plex"}, {"inter", "Inter + JetBrains Mono"}},
					Help:    "What answers are set in, and the mono beside it for commands, paths and output. Bundled with the app (OFL)."},
				{Key: "text_size", Label: "Text size", Kind: KindSelect,
					Options: []Option{{"small", "Small"}, {"", "Default"}, {"large", "Large"}},
					Help:    "Answers at 14, 15 or 17 points; code and the lines about the work follow."},
				{Key: "width", Label: "Conversation width", Kind: KindSelect,
					Options: []Option{{"", "Readable"}, {"wide", "Wide"}},
					Help:    "Readable keeps a 720-point column in the middle; Wide fills the pane."},
				{Key: "permission", Label: "Default mode", Kind: KindSelect,
					Options: []Option{{"", "Ask (the default)"}, {"accept_edits", "Accept edits"}, {"auto", "Auto"}, {"plan", "Plan"}, {"full", "Full access"}},
					Help:    "What a new chat may do unasked. Plan is Ask in plan mode, for agents that have one. Full access runs every command and edit without asking. A chat an agent starts from its own pane starts on Ask."},
				{Key: "full_agents", Label: "Full access only for these agents", Kind: KindList, Placeholder: "claude",
					Help: "None named is every agent; the rest start on Ask."},
				{Key: "models", Label: "Model", Kind: KindMap, KeyLabel: "Agent", Placeholder: "claude-haiku-5-5",
					Help: "The model a new chat of each agent starts on; an agent not named starts on its own default. The pill in the box changes one chat."},
				{Key: "follow_up", Label: "A message while the agent works", Kind: KindSelect,
					Options: []Option{{"", "Queue it"}, {"steer", "Steer the running turn"}}},
				{Key: "queue_max", Label: "Queue limit", Kind: KindInt, Min: intp(0),
					Help: "How many messages wait while the agent works; one more is refused, and kept in the box it was typed in, until one has gone. 0 is 10."},
				{Key: "thinking", Label: "Thinking", Kind: KindSelect,
					Options: []Option{{"", "Folded"}, {"shown", "Shown"}},
					Help:    "The agent's reasoning folded to one line, or shown as it comes."},
				{Key: "no_checkpoints", Label: "No checkpoints", Kind: KindBool,
					Help: "Stop saving the worktree before each turn: restoring files, Edit from here and Fork from here need them. Kept 14 days."},
			}},
		{ID: "agents", Key: "agents", Title: "Agents", Icon: "bot", Description: "Which agent c starts, and how permission rules are used.",
			Fields: []Field{
				{Key: "default", Label: "Default agent", Kind: KindSelect, Options: agents},
				{Key: "opens_as", Label: "Open new sessions as", Kind: KindMap, KeyLabel: "Agent", Placeholder: "chat",
					Help: "terminal (the default) or chat, by agent, for Conch.app: a Chat session speaks the agent's own protocol (Claude Code, Codex, ACP agents). The TUI and the phone open terminals either way."},
				{Key: "permission_mode", Label: "Permission Rules", Kind: KindSelect,
					Options: []Option{{"", "On: answer by them"}, {config.PermissionsDryRun, "Dry run: only record"}, {config.PermissionsOff, "Off"}}},
				{Key: "unrestricted_launch", Label: "Let agents start agents however they like", Kind: KindBool,
					Help: "Off: an agent driving conch picks which agent to start and its --model, nothing else, and types only into agents, never a shell. On: any command, environment and flags, a helper that asks nobody before it acts among them, and typing into shells."},
				{Key: "no_auto_resume", Label: "Don't resume agents after a restart", Kind: KindBool,
					Help: "Off: after a reboot or a crash, the agents that were running come back by themselves, each on its own conversation. On: they wait in Sessions for I. conch server stop never brings them back."},
				{Key: "after_restart", Label: "After a restart, agents come back", Kind: KindSelect,
					Options: []Option{{"", "As they were (the default)"}, {config.AfterRestartIdle, "All idle"}},
					Help:    "As they were: an agent that was idle comes back parked — in its pane and team, holding no memory until you open it or send it something — and one that was working or waiting comes back running on its conversation, never prompted. All idle: every agent comes back parked."},
				{Key: "no_move_at_limit", Label: "Keep agents on their account at its limit", Kind: KindBool,
					Help: "Off: a Claude Code agent whose plan runs out moves, after a few seconds anyone can cancel, to the account with most room and carries on. On: it waits for its own account to reset — unless no account has room, when When out of plan still applies."},
				{Key: "move_at_line", Label: "Move agents at the failover line", Kind: KindBool,
					Help: "On: a Claude Code agent whose account is past its failover line moves to the account with most room when its turn ends, before it hits the limit."},
				{Key: "switch_at_limit", Label: "When out of plan", Kind: KindSelect, Options: outOfPlan,
					Help: "When an agent's plan runs out and no account of that agent has room. Ask: a card offers another agent, which takes the whole conversation and carries on. Continue in an agent: switches to it unasked, after a few seconds anyone can cancel, when it is installed and has room itself. Wait: nothing is offered. Either way its own session stays, and Switch back is offered."},
				{Key: "claude_idle_compaction", Label: "Compact Claude while idle", Kind: KindBool, Default: true,
					Help: "Claude Code compacts a conversation left idle before its prompt cache expires. Off stops that in the Claude panes conch starts, from each one's next start; a Claude started outside conch still reads ~/.claude/settings.json."},
				{Key: "park", Label: "Park idle agents", Kind: KindBool,
					Help: "On: an agent left idle has its program ended to give back its memory (often 150–300 MB each), and its pane stays where it was, showing its last screen. Opening the pane, typing in it, or sending it anything — conch send, a teammate, the autopilot — resumes its conversation there, and what was sent is delivered once it is ready. An agent waiting on a question, running background commands or listening on a port is never parked."},
				{Key: "park_after", Label: "Park after (idle minutes)", Kind: KindInt, Min: intp(1), Default: config.ParkAfterDefault,
					Help: "How long an agent must sit idle before it is parked, when Park idle agents is on."},
				{Key: "warm", Label: "Keep a spare started", Kind: KindList, Placeholder: "claude",
					Help: "Agents to keep one spare of, already started in the folder one was last started in, so the next one there opens at once instead of after its start-up. A spare is an idle agent: it holds its memory (often 150–300 MB) and spends nothing until it is given a message. Only a plain start takes it — not a task, a prompt, a chat or another account."},
				{Key: "hide_branch", Label: "Hide each agent's branch in the sidebar", Kind: KindBool,
					Help: "Off: an agent's row shows the branch it works on. On: its name has the room and its state shows instead, for branch names too long to fit. The branch is still in the pane's header and under Branches."},
				{Key: "antigravity_api_key_env", Label: "Antigravity CLI: variable holding a Gemini API key", Kind: KindString, Placeholder: "GEMINI_API_KEY",
					Help: "The name of a variable your login shell sets, not the key: Antigravity CLI panes conch starts then use that Gemini API key instead of your Google sign-in. conch keeps no key and leaves agy's settings.json alone. Empty: agy signs in as it is."},
			}},
		{ID: "verify", Key: "verify", Title: "Checks & Autopilot", Icon: "shield-check", Description: "What runs when an agent finishes, and what conch does with the result.",
			Fields: []Field{
				{Key: "commands", Label: "Check command per project", Kind: KindMap, KeyLabel: "Project ID", Placeholder: "go test ./...",
					Help: "Run in the branch's worktree when its agent finishes. Nothing runs until you name one."},
				{Key: "auto_fix", Label: "Send a failed check back (times)", Kind: KindInt, Min: intp(0), Help: "0 never does: f in the review queue sends it when you choose."},
				{Key: "auto_pr", Label: "Open a pull request when it passes", Kind: KindBool, Help: "Publishes the agent's work."},
				{Key: "auto_merge", Label: "Merge when CI is green", Kind: KindBool, Help: "Writes to the base branch. Held back for drafts, conflicts and requested changes."},
				{Key: "auto_resolve", Label: "Resolve conflicts (times)", Kind: KindInt, Min: intp(0)},
				{Key: "auto_review", Label: "Send review comments to the agent", Kind: KindBool,
					Help: "While a failed check goes back (auto_fix): a review asking for changes and each new unresolved thread on its pull request, once each. After it pushes, each thread is answered on GitHub with what changed."},
				{Key: "resolve_threads", Label: "Resolve a thread the push answered", Kind: KindBool, Help: "Only where the push changed the thread's file. Off: the reviewer resolves it."},
				{Key: "require_tests", Label: "Draft a PR that changes code and no test", Kind: KindBool},
				{Key: "max_diff", Label: "Draft past this many changed lines", Kind: KindInt, Min: intp(0), Help: "0: no limit."},
				{Key: "reviewer", Label: "Reviewer agent", Kind: KindSelect, Options: reviewers, Help: "Asked to read a branch's diff and report. Every review spends plan usage."},
				{Key: "intake", Label: "Take issues with this label", Kind: KindMap, KeyLabel: "Project ID", Placeholder: "ready",
					Help: "Every few minutes, each open GitHub issue with the label becomes a queued task, once, and says so on the issue. Nothing is taken until you name a label."},
				{Key: "intake_wip", Label: "Busy agents before the next issue waits", Kind: KindInt, Min: intp(0), Max: intp(20), Help: "0: the queue's default, 3."},
				{Key: "triage", Label: "Triage issues with this label", Kind: KindMap, KeyLabel: "Project ID", Placeholder: "new",
					Help: "An agent reads each one and the code, changing nothing, comments what done means, its size and the files it touches, and labels it ready (the intake label), needs-info or too-big. One agent run per issue."},
				{Key: "triage_agent", Label: "Triage agent", Kind: KindSelect, Options: reviewers, Help: "Who reads the issues; claude when empty."},
				{Key: "triage_comment_only", Label: "Triage only comments", Kind: KindBool, Help: "Leave the labels to you."},
			}},
		{ID: "git", Key: "git", Title: "Git", Icon: "git-merge", Description: "How conch merges, when a branch counts as old, and what a finished branch goes through on its way to the base.",
			Fields: []Field{
				{Key: "squash", Label: "Squash when merging", Kind: KindBool, Help: "One commit on the base instead of a merge commit."},
				{Key: "stale_days", Label: "Old branch after (days)", Kind: KindInt, Min: intp(0), Placeholder: "30",
					Help: "A local branch with no commit for this long is listed by conch branch prune and under Old branches; 0 is 30."},
			}},
		{ID: "brain", Key: "brain", Title: "Brain", Icon: "sparkles", Description: "The model behind ✦ Ask and agent summaries.",
			Fields: []Field{
				{Key: "provider", Label: "Provider", Kind: KindSelect, Options: []Option{{"claude", "Claude Code CLI"}, {"anthropic", "Anthropic API"}, {"openai", "OpenAI-compatible"}}},
				{Key: "model", Label: "Model", Kind: KindString, Placeholder: "the provider's default"},
				{Key: "summary_model", Label: "Summary model", Kind: KindString, Placeholder: "a small, fast model"},
				{Key: "summaries", Label: "Summarise agents on their own", Kind: KindBool, Help: "Each summary is a (small) model request."},
				{Key: "base_url", Label: "API endpoint", Kind: KindString, Placeholder: "https://api.openai.com/v1", Help: "For anthropic and openai: Ollama, LM Studio and the like."},
				{Key: "api_key_env", Label: "API key variable", Kind: KindString, Placeholder: "ANTHROPIC_API_KEY"},
				{Key: "command", Label: "claude binary", Kind: KindString, Placeholder: "found on PATH"},
				{Key: "no_fast_path", Label: "Always ask the model", Kind: KindBool, Help: "Otherwise show, close, tell one agent or everyone, and what is waiting are planned at once, without a model call."},
			}},
		{ID: "shell", Key: "shell", Title: "Terminals", Icon: "terminal", Description: "New terminal panes.",
			Fields: []Field{
				{Key: "omz_theme", Label: "Oh My Zsh theme", Kind: KindString, Placeholder: "the one .zshrc chooses", Help: "Applied after your own .zshrc in zsh terminals — the ones already open too, redrawn as it is saved.", Suggest: c.ZshThemes},
				{Key: "warm", Label: "Keep a spare terminal started", Kind: KindBool,
					Help: "A terminal kept started in the folder the last one was opened in, so the next one there opens at once, its shell's configuration already read."},
			}},
		{ID: "remote", Key: "remote", Title: "Remote Machines", Icon: "server", Description: "Panes on machines reached over ssh.",
			Fields: []Field{
				{Key: "upload_drops", Label: "Upload dropped files", Kind: KindBool, Help: "Copy local files dropped into a remote pane to that machine and paste their paths there."},
				{Key: "upload_max_mb", Label: "Largest upload (MB)", Kind: KindInt, Min: intp(0), Help: "0 is the default, 25."},
				{Key: "no_compression", Label: "Don't compress ssh", Kind: KindBool, Help: "Only worth it where the link is as fast as the processor. Applies to new connections."},
			}},
		{ID: "update", Key: "update", Title: "Updates", Icon: "refresh-cw", Description: "How conch looks for newer builds.",
			Fields: []Field{
				{Key: "check_releases", Label: "Check for releases daily", Kind: KindBool},
				{Key: "auto", Label: "Install them on their own", Kind: KindBool, Help: "Needs the daily check. conch update rollback goes back."},
			}},
		{ID: "web", Key: "web", Title: "Phone", Icon: "smartphone", Description: "Your agents from your phone, over Tailscale or a relay.",
			Fields: []Field{
				{Key: "url", Label: "Address phones open", Kind: KindString, Placeholder: "https://laptop.tail1234.ts.net"},
				{Key: "port", Label: "Port", Kind: KindInt, Min: intp(0), Max: intp(65535), Placeholder: "8722"},
				{Key: "relay", Label: "Relay", Kind: KindString, Placeholder: "wss://relay.example.com",
					Help: "A relay conch web connects out to, so a phone reaches this computer from any network without Tailscale. " +
						"Run one with `conch relay` on a server of your own. Phone and computer encrypt everything with a key from the pairing QR code, but the relay serves the phone's app, so use only a relay you trust as you trust this computer."},
			}},
		{ID: "preview", Key: "preview", Title: "Mobile Preview", Icon: "tablet-smartphone", Description: "The phone simulators Conch.app's Mobile Preview and conch preview show your app on.",
			Fields: []Field{
				{Key: "xcode", Label: "Xcode", Kind: KindString, Placeholder: "found by itself: /Applications/Xcode.app",
					Help: "Where the iPhone and iPad simulators come from: Xcode.app, or its Contents/Developer folder. Empty finds Xcode in Applications, even when xcode-select points at the Command Line Tools, which have no simulators."},
				{Key: "android_sdk", Label: "Android SDK", Kind: KindString, Placeholder: "found by itself: ~/Library/Android/sdk",
					Help: "For conch preview's Android emulators and phones. Empty looks in ANDROID_HOME and where Android Studio installs it."},
			}},
		cloudSection(c.Cloud),
		{ID: "app", Key: "app", Title: "Mac App", Icon: "laptop", Description: "How Conch.app draws its window. The TUI keeps its own.",
			Fields: []Field{
				{Key: "tabs", Label: "Tabs", Kind: KindSelect, Options: []Option{{"", "Above the panes"}, {"left", "Left, grouped by machine"}, {"right", "Right"}},
					Help: "On the left, tabs sit in the sidebar under each machine, the tree below them."},
				{Key: "density", Label: "Density", Kind: KindSelect, Options: []Option{{"", "Standard"}, {"compact", "Compact"}},
					Help: "Compact puts a pane's name in its border, closes the gaps between splits and shortens the toolbar."},
				{Key: "sidebar", Label: "Sidebar", Kind: KindSelect, Options: []Option{{"", "Solid"}, {"glass", "Glass"}},
					Help: "Glass lets the desktop through the sidebar, as Finder's does. Panes stay solid."},
				{Key: "background", Label: "Background", Kind: KindSelect, Options: sceneOptions(c.Scenes),
					Help: "A scene behind the window, by day under a light theme and by night under a dark one. The toolbar, sidebar and tabs are frosted over it. Departure board lists the window's agents; your own are files in the scenes folder."},
				{Key: "background_through", Label: "Scene through panes (%)", Kind: KindInt, Min: intp(0), Max: intp(60), Placeholder: "0",
					Help: "How much of the scene shows through a pane, 0 to 60. 0 keeps terminals solid."},
				{Key: "background_frost", Label: "Frost", Kind: KindSelect, Options: []Option{{"off", "Off"}, {"", "Light"}, {"strong", "Strong"}},
					Help: "How much of the window's own colour is laid over the scene behind the toolbar, sidebar and tabs."},
				{Key: "background_motion", Label: "Motion", Kind: KindSelect, Options: []Option{{"", "Moves"}, {"still", "Still"}},
					Help: "The scene is always still when Reduce Motion is on in macOS, and in Low Power Mode."},
				{Key: "background_fireworks", Label: "Celebrate merges", Kind: KindBool, Default: true,
					Help: "Fireworks over the scene for a moment when one of the window's pull requests merges. Under Reduce Motion, only the note."},
				{Key: "project_backgrounds", Label: "A project's own scene", Kind: KindMap, KeyLabel: "Project", Placeholder: "pines",
					Help: "reef, pines, lagoon, stars, board, one of your own or none, by project name. Its window shows it, and so does any window while one of its tabs is in front."},
				{Key: "ports", Label: "Ports in pane headers", Kind: KindBool, Default: true,
					Help: "The ports a pane's programs listen on, a click opening one in the browser."},
				{Key: "chat", Label: "Workbench chat", Kind: KindBool, Default: true,
					Help: "An agent's conversation as messages in the workbench, beside its terminal, with attachments and a Stop. Off (or CONCH_CHAT=0), the agent's own terminal is used."},
				{Key: "scratch_key", Label: "Option-space anywhere", Kind: KindBool,
					Help: "Show the scratch layer with Conch.app in the background, as Ghostty's quick terminal does. Off, option-space works in the window only."},
				{Key: "prefix_keys", Label: "Prefix keys in panes", Kind: KindBool, Default: true,
					Help: "The TUI's prefix (ctrl+b) and the keys after it, from [keys], work in the app's panes too. Off, the prefix goes to the program."},
				{Key: "text_size", Label: "Window text size", Kind: KindInt, Placeholder: "100",
					Help: "Percent, for the window's own text — the sidebar, tabs, the git tab, the status bar — 80 to 160; empty is 100. Shift-command-plus and minus step it: 90, 110, 125, 140."},
				{Key: "icons", Label: "Icon set", Kind: KindSelect, Options: []Option{{"", "Lucide"}, {"sf", "SF Symbols"}, {"sf-fill", "SF Symbols Fill"}},
					Help: "The pictures beside each section of Settings and each row of the window's sidebar: Lucide's outlines, or the Mac's own SF Symbols, line or filled. In the app, hover one to try it; click to choose."},
				{Key: "icon_style", Label: "Style", Kind: KindSelect, Options: []Option{{"", "Plain"}, {"tinted", "Tinted"}, {"tiles", "Tiles"}},
					Help: "Plain follows the text colour; Tinted gives each section a colour; Tiles puts it on a coloured square, as System Settings does."},
				{Key: "font_size", Label: "Terminal font size", Kind: KindFloat, Placeholder: "14",
					Help: "Points, for the text in every pane, 9 to 28; empty is 14. Command-plus and minus change it too."},
				{Key: "check_updates", Label: "Automatically check for updates", Kind: KindBool, Default: true,
					Help: "At launch and then every hour (or as often as below) Conch.app asks GitHub whether a newer release of itself is out, and says so in the status bar. Conch → Check for Updates… asks now. A build from source never asks."},
				{Key: "update_check_hours", Label: "Hours between checks", Kind: KindInt, Min: intp(config.UpdateCheckHoursMin), Max: intp(config.UpdateCheckHoursMax), Placeholder: "1",
					Help: "How often the app asks, 1 to 168 hours (a week); empty is every hour. Each asking is one small request to GitHub."},
				{Key: "auto_update", Label: "Install updates automatically", Kind: KindBool,
					Help: "Download, verify and install a newer release as soon as the check finds one; it runs from the next launch. Off, the app asks first."},
			}},
		{ID: "sandbox", Key: "sandbox", Title: "Sandboxes", Icon: "box", Description: "Hosted sandbox providers, one table each.",
			Fields: []Field{
				{Key: "", Label: "Providers", Kind: KindKeyed, KeyLabel: "Provider", Fields: provider, Suggest: c.Providers},
			}},
		{ID: "integrations", Key: "integrations", Title: "Integrations", Icon: "blocks", Description: "Where integration files come from, the address of a service you run yourself, and which projects deploy where.",
			Fields: []Field{
				{Key: "registries", Label: "Registries", Kind: KindTables, Help: "Registries besides conch's own; each is trusted by its key, and an index it has not signed is said to be unsigned.", Fields: []Field{
					{Key: "name", Label: "Name", Kind: KindString, Placeholder: "acme"},
					{Key: "url", Label: "Index address", Kind: KindString, Placeholder: "https://acme.github.io/conch-integrations"},
					{Key: "key", Label: "Signing key", Kind: KindString, Placeholder: "base64 ed25519 public key", Help: "The public half of the key its index is signed with."},
				}},
				{Key: "base", Label: "Self-hosted addresses", Kind: KindMap, Help: "An integration's name and its API's address, for one that asks: gitlab-ci = https://gitlab.example.com/api/v4."},
				{Key: "projects", Label: "Deploy integrations per project", Kind: KindMap, KeyLabel: "Project folder", Placeholder: "vercel",
					Help: "For a project its files do not show deploying there (Vercel linking a repository from its own dashboard): its folder, and the deploy integrations it uses, comma-separated. Set by a project's Integrations sheet."},
			}},
		{ID: "trackers", Key: "trackers", Title: "Trackers", Icon: "ticket", Description: "Tickets from Linear and Jira for conch task -ticket, besides GitHub issues.",
			Fields: []Field{
				{Key: "linear", Label: "Linear", Kind: KindTable, Help: "A personal API key, from Linear's Settings → Security & access.", Fields: []Field{
					{Key: "api_key", Label: "API key", Kind: KindSecret, Help: "Kept in this file as it is. Leave it empty to read the variable below, or the Keychain's conch-mcp item of that name."},
					{Key: "api_key_env", Label: "Key's variable", Kind: KindString, Placeholder: "LINEAR_API_KEY"},
					{Key: "team", Label: "Team", Kind: KindString, Placeholder: "ENG", Help: "The team whose tickets are listed; empty is every team."},
					{Key: "api_url", Label: "API address", Kind: KindString, Placeholder: "https://api.linear.app/graphql"},
				}},
				{Key: "jira", Label: "Jira Cloud", Kind: KindTable, Help: "Your Atlassian account's email and an API token, from id.atlassian.com → Security → API tokens.", Fields: []Field{
					{Key: "url", Label: "Site", Kind: KindString, Placeholder: "https://acme.atlassian.net", Help: "Your site's address; a link copied from Jira in your browser works too."},
					{Key: "email", Label: "Email", Kind: KindString, Placeholder: "you@example.com"},
					{Key: "api_token", Label: "API token", Kind: KindSecret, Help: "Kept in this file as it is. Leave it empty to read the variable below, or the Keychain's conch-mcp item of that name."},
					{Key: "api_token_env", Label: "Token's variable", Kind: KindString, Placeholder: "JIRA_API_TOKEN"},
					{Key: "project", Label: "Project", Kind: KindString, Placeholder: "PROJ", Help: "The project whose tickets are listed; empty is every project."},
				}},
				{Key: "projects", Label: "Projects", Kind: KindTables, Help: "Which tracker a conch project's tickets come from, when more than one is set up.", Fields: []Field{
					{Key: "project", Label: "Project", Kind: KindString, Placeholder: "conch", Help: "By name or path."},
					{Key: "tracker", Label: "Tracker", Kind: KindSelect, Options: opts("linear", "jira")},
					{Key: "key", Label: "Team or project key", Kind: KindString, Placeholder: "ENG"},
				}},
			}},
		{ID: "actions", Key: "", Title: "Actions", Icon: "zap", Description: "Commands of your own on the row menus (m, or right-click), or run by the server on events.",
			Fields: []Field{
				{Key: "actions", Label: "Actions", Kind: KindTables, Fields: []Field{
					{Key: "name", Label: "Name", Kind: KindString, Placeholder: "Run tests"},
					{Key: "run", Label: "Command", Kind: KindText, Placeholder: "go test ./...", Help: "Whatever sh -lc takes. CONCH_MACHINE, CONCH_PROJECT, CONCH_BRANCH, CONCH_WORKTREE and CONCH_PANE are set."},
					{Key: "on", Label: "Offered on, or run on", Kind: KindList, Options: opts(append(append([]string(nil), config.ActionPlaces...), config.HookEvents...)...),
						Help: "Rows (pane, branch, project, machine) put it on their menus; none is every kind of row. Events (worktree.created, agent.done, agent.waiting, pr.opened, pr.merged, task.failed) make it a hook the server runs when one happens, with CONCH_EVENT, CONCH_BRANCH, CONCH_PANE and the rest set; an action naming only events is on no menu."},
					{Key: "keep", Label: "Keep the terminal open after", Kind: KindBool, Default: true},
					{Key: "timeout", Label: "Hook timeout (seconds)", Kind: KindInt, Min: intp(0), Placeholder: "300", Help: "How long a run on an event may take before it is stopped, with what it started. Empty is 5 minutes. Menus ignore it."},
				}},
			}},
		{ID: "teams", Key: "", Title: "Teams", Icon: "users", Description: "Group agents by what they work on. A new agent joins the first team whose project or branch matches; one put in a team by hand stays there.",
			Fields: []Field{
				{Key: "teams", Label: "Teams", Kind: KindTables, Fields: []Field{
					{Key: "name", Label: "Name", Kind: KindString, Placeholder: "Backend"},
					{Key: "color", Label: "Colour", Kind: KindSelect, Options: append([]Option{{Value: "", Label: "By its place"}}, opts(config.TeamColors...)...)},
					{Key: "projects", Label: "Projects", Kind: KindList, Help: "Project names whose agents join it."},
					{Key: "branches", Label: "Branches", Kind: KindList, Help: "Branch patterns, * for anything: ui/*, *-redesign."},
				}},
			}},
		{ID: "permissions", Key: "", Title: "Permission Rules", Icon: "lock", Description: "Answer an agent's tool requests by rule; the first that matches decides.",
			Fields: []Field{
				{Key: "permissions", Label: "Rules", Kind: KindTables, Fields: []Field{
					{Key: "tool", Label: "Tool", Kind: KindString, Placeholder: "Bash", Help: "As the agent names it: Bash, Edit, mcp__github__create_issue. * and ? work."},
					{Key: "match", Label: "Matching", Kind: KindString, Placeholder: "go test *", Help: "The command, file or URL; * for anything. Empty is anything."},
					{Key: "action", Label: "Answer", Kind: KindSelect, Options: opts("allow", "deny")},
					{Key: "agent", Label: "Agent", Kind: KindSelect, Options: append([]Option{{Value: "", Label: "Every agent"}}, agents...)},
					{Key: "project", Label: "Project", Kind: KindString, Placeholder: "every project", Help: "By name or path."},
				}},
			}},
	}
}

// cloudSection is [cloud]. Conch Cloud is hidden in this release, so
// while it is off the section is only the switch that turns it on; its
// server is shown once it is on. A hidden key is still in the page's
// copy of the file, so saving keeps it.
func cloudSection(on bool) Section {
	enabled := Field{Key: "enabled", Label: "Enabled", Kind: KindBool,
		Help: "Offers Conch Cloud: conch login, cloud machines, and moving a project to one. Not enabled in this release; CONCH_CLOUD=1 or 0 in the environment overrides this."}
	if !on {
		return Section{ID: "cloud", Key: "cloud", Title: "Conch Cloud", Icon: "cloud",
			Description: "Not enabled in this release. Turn it on to try it.", Fields: []Field{enabled}}
	}
	return Section{ID: "cloud", Key: "cloud", Title: "Conch Cloud", Icon: "cloud", Description: "Cloud machines that keep your agents working with the laptop closed.",
		Fields: []Field{
			enabled,
			{Key: "api", Label: "Server", Kind: KindString, Placeholder: "https://api.cloud.conch.dev",
				Help: "The Conch Cloud server conch login signs in to. Empty is Conch Cloud itself; CONCH_CLOUD_URL overrides it. Takes effect at the next sign-in."},
		}}
}
