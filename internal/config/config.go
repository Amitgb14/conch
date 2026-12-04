// Package config resolves conch's on-disk locations and loads config.toml.
package config

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/BurntSushi/toml"
)

// Config is the user configuration read from config.toml.
type Config struct {
	Keys    Keys       `toml:"keys"`
	Notify  NotifyCfg  `toml:"notify"`
	UI      UICfg      `toml:"ui"`
	Shell   ShellCfg   `toml:"shell"`
	Agents  AgentsCfg  `toml:"agents"`
	Chat    ChatCfg    `toml:"chat"`
	Brain   BrainCfg   `toml:"brain"`
	Update  UpdateCfg  `toml:"update"`
	Remote  RemoteCfg  `toml:"remote"`
	Git     GitCfg     `toml:"git"`
	Verify  VerifyCfg  `toml:"verify"`
	Sandbox SandboxCfg `toml:"sandbox"`
	// Integrations are the registries integration files come from, and the
	// addresses given for self-hosted services.
	Integrations IntegrationsCfg `toml:"integrations"`
	Web          WebCfg          `toml:"web"`
	App          AppCfg          `toml:"app"`
	Cloud        CloudCfg        `toml:"cloud"`
	// Trackers are where tickets come from besides GitHub (trackers.go).
	Trackers TrackersCfg `toml:"trackers"`
	Preview  PreviewCfg  `toml:"preview"`
	// Actions are commands of your own on conch's menus. Last, because
	// TOML's array of tables has to come after the plain tables when the
	// settings screen writes this file back out.
	Actions []Action `toml:"actions,omitempty"`
	// Permissions answer an agent's permission requests by rule, the first
	// that matches deciding (permissions.go). After Actions for the same
	// reason.
	Permissions []PermissionRule `toml:"permissions,omitempty"`
	// Teams group agents by what they work on — backend, UI, a report —
	// across projects and branches (teams.go). After the plain tables too.
	Teams []Team `toml:"teams,omitempty"`
}

// WebCfg is the phone gateway, conch web. URL is the address phones open —
// the https name `tailscale serve` gives — and Port where it listens;
// either flag given to conch web wins over them.
type WebCfg struct {
	URL  string `toml:"url,omitempty"`
	Port int    `toml:"port,omitempty"`
	// Relay is a relay conch web connects out to, so a phone reaches it
	// from any network without Tailscale: wss://relay.example.com, one
	// `conch relay` serves. "" is none.
	Relay string `toml:"relay,omitempty"`
}

// PreviewCfg is where the phones of a mobile preview come from (conch
// preview, Conch.app's Mobile Preview): Xcode for the iOS simulators and
// the Android SDK for emulators. "" finds each by itself — Xcode in
// /Applications even when xcode-select points at the Command Line Tools.
type PreviewCfg struct {
	Xcode      string `toml:"xcode,omitempty"`
	AndroidSDK string `toml:"android_sdk,omitempty"`
}

// CloudCfg is Conch Cloud. API is the control plane to sign in to: ""
// is the production server; CONCH_CLOUD_URL overrides it. A device keeps
// the server it signed in to with its sign-in, so changing this takes
// effect at the next conch login.
type CloudCfg struct {
	// Enabled offers Conch Cloud: conch login, conch cloud machine, Move
	// to Conch Cloud, the settings. Off in this release; CONCH_CLOUD
	// overrides it either way (CloudEnabled).
	Enabled bool   `toml:"enabled,omitempty"`
	API     string `toml:"api,omitempty"`
}

// CloudEnv is the variable that turns Conch Cloud on (1, true, yes, on)
// or off (anything else) whatever config.toml says.
const CloudEnv = "CONCH_CLOUD"

// CloudEnabled says whether conch offers Conch Cloud. It is hidden in
// this release: off unless CONCH_CLOUD or [cloud] enabled turns it on.
// The variable, when set to anything but "", wins over the file, so one
// shell can try it — or leave it off — without editing the settings.
// Hidden is not broken: a cloud machine already in machines.json is
// still reached either way; what is switched off is offering Cloud.
func CloudEnabled(c Config) bool {
	if v := strings.TrimSpace(os.Getenv(CloudEnv)); v != "" {
		switch strings.ToLower(v) {
		case "1", "true", "yes", "on":
			return true
		}
		return false
	}
	return c.Cloud.Enabled
}

// CloudOn is CloudEnabled for the config.toml on disk. A file that
// cannot be read counts as Cloud off, unless the variable says on.
func CloudOn() bool {
	cfg, err := Load()
	if err != nil {
		cfg = Default()
	}
	return CloudEnabled(cfg)
}

// AppCfg is how Conch.app (macos/) draws its window. The TUI reads none of
// it: its tab bar, its density and its colours are the terminal's.
type AppCfg struct {
	// Tabs is where the tabs go: "" (or "top") above the panes, "left"
	// in the sidebar above the tree, grouped under each machine, or
	// "right" down the far side of the panes.
	Tabs string `toml:"tabs,omitempty"`
	// Density "compact" puts a pane's name in its border rather than a
	// header of its own, closes the gaps between splits and shortens the
	// toolbar. "" is the standard window.
	Density string `toml:"density,omitempty"`
	// Sidebar "glass" lets the desktop through the sidebar, as Finder's;
	// "" keeps them solid. Panes are always solid.
	Sidebar string `toml:"sidebar,omitempty"`
	// Background is a scene drawn behind the window: "reef", "pines",
	// "lagoon" or "stars", by day under a light theme and by night under a
	// dark one; "" is none. The frame is frosted over it, and panes let it
	// through only as far as BackgroundThrough says.
	Background string `toml:"background,omitempty"`
	// BackgroundThrough is how much of the scene shows through a pane, in
	// percent, 0 to 60; 0 keeps panes solid.
	BackgroundThrough int `toml:"background_through,omitempty"`
	// BackgroundFrost is how much of the frame's colour is laid over the
	// scene: "off", "strong", or "" for light.
	BackgroundFrost string `toml:"background_frost,omitempty"`
	// BackgroundMotion "still" draws the scene without moving it. It is
	// still anyway under macOS's Reduce Motion and in Low Power Mode.
	BackgroundMotion string `toml:"background_motion,omitempty"`
	// BackgroundFireworks plays fireworks over the scene for a moment
	// when one of the window's pull requests merges. On unless false;
	// nothing plays without a scene.
	BackgroundFireworks *bool `toml:"background_fireworks,omitempty"`
	// ProjectBackgrounds gives a project, by name, a scene of its own:
	// its window shows it, and so does any window while one of its tabs is
	// in front. "none" is no scene for that project.
	ProjectBackgrounds map[string]string `toml:"project_backgrounds,omitempty"`
	// Ports shows the TCP ports a pane's programs listen on in its header,
	// a click opening one in the browser. On unless false.
	Ports *bool `toml:"ports,omitempty"`
	// ScratchKey makes option-space show the project's scratch layer from
	// anywhere, Conch.app in the background or not, as Ghostty's quick
	// terminal does. Off: option-space works only in the window.
	ScratchKey bool `toml:"scratch_key,omitempty"`
	// PrefixKeys makes [keys] prefix work in the app's panes as in the
	// TUI: the prefix, then a key from [keys.bind]. On unless false; off,
	// the prefix goes to the program like any other key.
	PrefixKeys *bool `toml:"prefix_keys,omitempty"`
	// TextSize scales the window's own text — the sidebar, tabs, the git
	// tab, the status bar — in percent; 0 is 100. The app keeps it to
	// AppTextSizes' range.
	TextSize int `toml:"text_size,omitempty"`
	// FontSize is the terminal's font size in every pane, in points; 0 is
	// 14, as conch app's own window has it.
	FontSize float64 `toml:"font_size,omitempty"`
	// Icons is the set Settings draws its sections with, and the window's
	// sidebar its rows: "" Lucide's outlines, or the Mac's own SF Symbols,
	// "sf" in line or "sf-fill" filled.
	Icons string `toml:"icons,omitempty"`
	// IconStyle "tinted" draws each icon in its own colour,
	// "tiles" white on a square of that colour, as System Settings does;
	// "" plain, in the text's.
	IconStyle string `toml:"icon_style,omitempty"`
	// Chat is the workbench's chat, an agent's conversation drawn as
	// messages with attachments and a Stop. On unless false (CONCH_CHAT=0
	// turns it off too); off, the agent's own terminal takes its place.
	// It was off unless true in 0.2.0, a pointer since so that false is
	// written down. The app reads it; conch only keeps it.
	Chat *bool `toml:"chat,omitempty"`
	// CheckUpdates makes Conch.app ask GitHub whether a newer release of
	// itself is out — at launch and then every UpdateCheckHours ([update]
	// is the command line's). On unless false; a development build never
	// asks.
	CheckUpdates *bool `toml:"check_updates,omitempty"`
	// UpdateCheckHours is how many hours apart the app asks, 1 to 168;
	// 0 (unset) is every hour. The app reads it; conch only keeps it.
	UpdateCheckHours int `toml:"update_check_hours,omitempty"`
	// AutoUpdate installs that release as soon as the check finds one,
	// leaving the relaunch to the person. Off by default.
	AutoUpdate bool `toml:"auto_update,omitempty"`
}

// The range the app keeps the window's text size and the terminal's font
// size to, and their defaults.
const (
	AppTextSizeMin, AppTextSizeMax, AppTextSizeDefault = 80, 160, 100
	AppFontSizeMin, AppFontSizeMax, AppFontSizeDefault = 9.0, 28.0, 14.0
)

// ShowsPorts reports whether the app puts listening ports in pane headers.
func (a AppCfg) ShowsPorts() bool { return a.Ports == nil || *a.Ports }

// The range of [app] update_check_hours, and its default.
const UpdateCheckHoursMin, UpdateCheckHoursMax, UpdateCheckHoursDefault = 1, 168, 1

// ChecksUpdates reports whether Conch.app looks for newer releases.
func (a AppCfg) ChecksUpdates() bool { return a.CheckUpdates == nil || *a.CheckUpdates }

// TakesPrefix reports whether the app's panes take conch's prefix keys.
func (a AppCfg) TakesPrefix() bool { return a.PrefixKeys == nil || *a.PrefixKeys }

// ShowsChat reports whether the app's workbench offers its chat.
func (a AppCfg) ShowsChat() bool { return a.Chat == nil || *a.Chat }

// TextSizeOrDefault is the window's text size in percent, kept in range.
func (a AppCfg) TextSizeOrDefault() int {
	if a.TextSize == 0 {
		return AppTextSizeDefault
	}
	return min(max(a.TextSize, AppTextSizeMin), AppTextSizeMax)
}

// FontSizeOrDefault is the terminal's font size in points, kept in range.
func (a AppCfg) FontSizeOrDefault() float64 {
	if a.FontSize == 0 {
		return AppFontSizeDefault
	}
	return min(max(a.FontSize, AppFontSizeMin), AppFontSizeMax)
}

// DefaultWebPort is where conch web listens unless told otherwise.
const DefaultWebPort = 8722

// PortOrDefault is the port set, or the default.
func (w WebCfg) PortOrDefault() int {
	if w.Port < 1 || w.Port > 65535 {
		return DefaultWebPort
	}
	return w.Port
}

// RestoresRunning reports whether conch should remember what a sandbox
// was running and offer it back. Unset is true.
func (p ProviderCfg) RestoresRunning() bool { return p.Restore == nil || *p.Restore }

// IdleMinutes is how long a sandbox may sit idle before conch stops it:
// what was set, or IdleStopDefault when nothing was. 0 never stops one.
func (p ProviderCfg) IdleMinutes() int {
	if p.IdleStop == nil {
		return IdleStopDefault
	}
	return max(*p.IdleStop, 0)
}

// Priced reports whether a cost can be worked out at all.
func (p ProviderCfg) Priced() bool {
	return p.PriceCPUHour > 0 || p.PriceGiBHour > 0 || p.PriceDiskGiBHour > 0
}

// CostPerHour is what a sandbox of this size costs an hour while it runs,
// or 0 when no prices are set.
func (p ProviderCfg) CostPerHour(cpu, memGiB, diskGiB int) float64 {
	return float64(cpu)*p.PriceCPUHour + float64(memGiB)*p.PriceGiBHour + float64(diskGiB)*p.PriceDiskGiBHour
}

// StoppedCostPerHour is what it costs an hour while it is stopped: the
// disk it keeps. Providers charge for that until the sandbox is deleted,
// which is the cost people forget.
func (p ProviderCfg) StoppedCostPerHour(diskGiB int) float64 {
	return float64(diskGiB) * p.PriceDiskGiBHour
}

// SandboxCfg holds the sandbox providers conch can use, keyed by the
// provider's own name: `[sandbox.daytona]`, `[sandbox.e2b]` and so on.
// Every provider takes the same settings, so one conch grows needs no
// change here — and a table for a provider this build doesn't know is
// kept as it is rather than thrown away when the settings are saved.
type SandboxCfg map[string]ProviderCfg

// IntegrationsCfg is [integrations].
type IntegrationsCfg struct {
	// Registries are those besides conch's own, each trusted by its own
	// key: a company's, or a fork.
	Registries []RegistryCfg `toml:"registries,omitempty"`
	// Base is the API address given for an integration whose file asks
	// for one (base_url = "ask"): a self-hosted GitLab or Jenkins, by the
	// integration's name.
	Base map[string]string `toml:"base,omitempty"`
	// Projects are the deploy integrations a project uses that its files
	// do not show — Vercel linking a repository from its own dashboard,
	// with no vercel.json — by the project's folder (or its name), as a
	// comma-separated list: "/Users/me/web" = "vercel". The person's
	// switch in a project's Integrations sheet, or conch integration use.
	Projects map[string]string `toml:"projects,omitempty"`
}

// Chosen is the integrations [integrations.projects] gives the project
// named name at root, by its folder first, then its name.
func (c IntegrationsCfg) Chosen(name, root string) []string {
	v, ok := "", false
	if root != "" {
		for k, names := range c.Projects {
			if filepath.Clean(k) == filepath.Clean(root) {
				v, ok = names, true
			}
		}
	}
	if !ok && name != "" {
		v = c.Projects[name]
	}
	var out []string
	for _, n := range strings.Split(v, ",") {
		if n = strings.TrimSpace(n); n != "" && !slices.Contains(out, n) {
			out = append(out, n)
		}
	}
	return out
}

// SetChosen turns integration on or off for the project at root, keyed by
// its folder; a project left with none has no entry.
func (c *IntegrationsCfg) SetChosen(root, integration string, on bool) {
	root = filepath.Clean(root)
	names := c.Chosen("", root)
	for k := range c.Projects {
		if filepath.Clean(k) == root && k != root {
			delete(c.Projects, k) // one entry, under the clean folder
		}
	}
	switch {
	case !on:
		names = slices.DeleteFunc(names, func(n string) bool { return n == integration })
	case !slices.Contains(names, integration):
		names = append(names, integration)
	}
	if len(names) == 0 {
		delete(c.Projects, root)
		return
	}
	if c.Projects == nil {
		c.Projects = map[string]string{}
	}
	c.Projects[root] = strings.Join(names, ", ")
}

// RegistryCfg is one registry: where its index is, and the public key
// (ed25519, base64) its index is signed with. Without a key its index is
// read and said to be unsigned.
type RegistryCfg struct {
	Name string `toml:"name"`
	URL  string `toml:"url"`
	Key  string `toml:"key,omitempty"`
}

// Of is the configuration for a provider, or the zero value when it has
// none: every field's zero means "the provider's own default".
func (c SandboxCfg) Of(name string) ProviderCfg { return c[name] }

// RegionOr is the region new sandboxes go to: region, else the older target.
func (p ProviderCfg) RegionOr() string {
	if p.Region != "" {
		return p.Region
	}
	return p.Target
}

// ImageOr is what new sandboxes start from: image, else the older snapshot.
func (p ProviderCfg) ImageOr() string {
	if p.Image != "" {
		return p.Image
	}
	return p.Snapshot
}

// Set stores a provider's configuration, making the map if it is nil.
func (c *SandboxCfg) Set(name string, p ProviderCfg) {
	if *c == nil {
		*c = SandboxCfg{}
	}
	(*c)[name] = p
}

// IdleStopDefault is how long a sandbox may sit idle before conch stops
// it when nothing says otherwise: long enough to think, short enough that
// a forgotten sandbox costs an evening rather than a month.
const IdleStopDefault = 30

// ProviderCfg configures one sandbox provider. The API key is never
// stored: it is read from the environment variable APIKeyEnv names.
type ProviderCfg struct {
	// APIKey is the key itself, when you would rather keep it here than in
	// your environment. It is stored as it is: config.toml is written
	// 0600, but anything running as you can read it, and it travels with
	// a backup or a synced dotfile. Empty means the variable APIKeyEnv
	// names is used instead.
	APIKey string `toml:"api_key,omitempty"`
	// APIKeyEnv names the variable holding the key; "" is the provider's
	// own, e.g. DAYTONA_API_KEY. A key set above wins over it.
	APIKeyEnv string `toml:"api_key_env,omitempty"`
	// APIURL overrides the API endpoint; "" is the provider's own, or what
	// its environment variable says.
	APIURL string `toml:"api_url,omitempty"`
	// Target is the region, e.g. "us" or "eu"; "" is the account default.
	Target string `toml:"target,omitempty"`
	// Snapshot (image) new sandboxes start from; "" is the provider's own.
	// Read as Image by a provider file; Image wins when both are set.
	Snapshot string `toml:"snapshot,omitempty"`
	// Region, Image and Size are what a provider file declares can be
	// chosen ([[setting]] region and image, [size]); "" is the account's
	// or the provider's default. Region and Image take the place of Target
	// and Snapshot, which older config files still say and which are read
	// when these are empty (RegionOr, ImageOr).
	Region string `toml:"region,omitempty"`
	Image  string `toml:"image,omitempty"`
	// Size is a named size, for a provider whose machines come in them.
	Size string `toml:"size,omitempty"`
	// Template is what new sandboxes are made from, for a provider whose
	// file offers templates (InstaBox's); "" is its default.
	Template string `toml:"template,omitempty"`
	// CPU, Memory and Disk are the default size in vCPUs and GiB, for a
	// provider whose file gives limits instead of names; 0 is its default.
	CPU    int `toml:"cpu,omitempty"`
	Memory int `toml:"memory,omitempty"`
	Disk   int `toml:"disk,omitempty"`
	// AutoStop is the provider's own idle timer, in minutes; 0 (the
	// default) turns it off. Providers count only what reaches them from
	// outside — an ssh connection, an API call — so an agent working
	// quietly inside looks idle to them and would be stopped. IdleStop
	// below is conch's own, which knows better.
	AutoStop int `toml:"auto_stop,omitempty"`
	// Restore says whether conch writes down what a sandbox was running
	// when it stops, and offers it back when it starts again. Unset is
	// true: the agents' conversations are on the sandbox's own disk, so
	// the offer costs nothing until it is taken. Set it false to have
	// conch keep no note of what ran.
	Restore *bool `toml:"restore_running,omitempty"`
	// IdleStop is how many minutes a sandbox may go without an agent
	// working or a pane printing before conch stops it, keeping its files
	// and its memory. Unset is IdleStopDefault; 0 never stops one.
	IdleStop *int `toml:"idle_stop,omitempty"`
	// PriceCPUHour, PriceGiBHour and PriceDiskGiBHour are what an hour of
	// a sandbox costs, for conch to show what one has run up. conch ships
	// no price list — providers change theirs, and a stale one misleads —
	// so nothing is shown until these are set, from the provider's own
	// pricing page.
	PriceCPUHour     float64 `toml:"price_cpu_hour,omitempty"`
	PriceGiBHour     float64 `toml:"price_gib_hour,omitempty"`
	PriceDiskGiBHour float64 `toml:"price_disk_gib_hour,omitempty"`
	// Env names variables of this environment passed into new sandboxes,
	// e.g. CLAUDE_CODE_OAUTH_TOKEN. The provider keeps their values with
	// the sandbox.
	Env []string `toml:"env,omitempty"`
}

// GitCfg is how conch's own git actions behave. It is small on purpose:
// everything else about a repository is the repository's, read from it
// rather than set here.
type GitCfg struct {
	// Squash is whether merging a branch puts one commit on the base
	// instead of a merge commit. True by default, which is what the
	// merge dialog has always ticked; it is the default there and what
	// auto_merge does, so the two cannot disagree.
	Squash bool `toml:"squash"`
	// StaleDays is how long a local branch goes without a commit before
	// conch branch prune and the app's Old branches call it old; 0 is 30.
	StaleDays int `toml:"stale_days,omitempty"`
}

// VerifyCfg holds the command conch runs in a branch's worktree when its
// agent finishes, so the review queue can say whether the work stands up.
// Commands are per project and there is no default: nothing runs until you
// name one, since a project's own command can be slow or have side effects.
type VerifyCfg struct {
	// Commands maps a project ID to its command, e.g. "go test ./...".
	Commands map[string]string `toml:"commands,omitempty"`
	// AutoFix is how many times in a row a failed check is sent back to
	// the branch's agent on its own, with the output, to fix. 0 (the
	// default) never does: f in the review queue sends it when you choose.
	AutoFix int `toml:"auto_fix,omitempty"`
	// AutoMerge merges a branch's pull request on GitHub when its checks
	// turn green: the other half of AutoFix, which hands a red one back
	// to the agent. Off by default, because it writes to the base branch
	// — and held back for a draft, a conflict, one somebody asked for
	// changes on, and while conch's own check disagrees with CI, until
	// whatever held it is gone.
	AutoMerge bool `toml:"auto_merge,omitempty"`
	// AutoPR pushes a branch when its agent finishes and its check passes
	// (where the project has one), and opens a pull request for it — or
	// pushes to the one already open, which is how an agent's fix for red
	// CI reaches CI. Off by default: it publishes the agent's work.
	AutoPR bool `toml:"auto_pr,omitempty"`
	// AutoResolve is how many times in a row a pull request that conflicts
	// with its base is rebased onto it and, when that stops on a conflict,
	// handed to the branch's agent to resolve. 0 (the default) leaves
	// conflicts to you.
	AutoResolve int `toml:"auto_resolve,omitempty"`
	// RequireTests opens a pull request (auto_pr) whose branch changes code
	// and no test as a draft, which auto_merge leaves alone, and asks the
	// agent for a test; MaxDiff does the same past that many changed lines
	// (0: no limit). A later push that meets them marks it ready.
	RequireTests bool `toml:"require_tests,omitempty"`
	MaxDiff      int  `toml:"max_diff,omitempty"`
	// Reviewer is the agent asked to review a branch when its agent
	// finishes — after the check passes, where there is one — reading the
	// diff and reporting rather than editing: "codex" to have Codex read
	// Claude's work, say. Empty (the default) asks nobody, since every
	// review spends plan usage.
	Reviewer string `toml:"reviewer,omitempty"`
	// Intake maps a project ID to a GitHub label: the server takes each
	// open issue with it as a queued task by itself, once, so the backlog
	// is worked through with nobody handing it in. IntakeWIP is how many
	// agents may be busy in the project before the next waits (0: the
	// queue's default). No label, no intake: off unless named.
	Intake    map[string]string `toml:"intake,omitempty"`
	IntakeWIP int               `toml:"intake_wip,omitempty"`
	// Triage maps a project ID to the label that asks for an issue to be
	// triaged: an agent reads it and the code, changing nothing, comments
	// what done means, its size and the files it touches, and labels it
	// ready (the intake label), needs-info or too-big. TriageAgent is who
	// reads (claude when empty); TriageCommentOnly leaves the labels alone.
	// Off unless named: every triage is an agent run.
	Triage            map[string]string `toml:"triage,omitempty"`
	TriageAgent       string            `toml:"triage_agent,omitempty"`
	TriageCommentOnly bool              `toml:"triage_comment_only,omitempty"`
	// AutoReview sends what reviewers asked for on a branch's pull
	// request — a review requesting changes, an unresolved thread — to
	// its agent, each comment once, while auto_fix is on: on with the
	// autopilot, since a review that only holds the merge leaves the
	// branch waiting on somebody to pass it on. After the agent pushes,
	// each thread is answered on GitHub with what changed; with
	// ResolveThreads (off by default) it is also resolved, where the push
	// changed its file.
	AutoReview     bool `toml:"auto_review"`
	ResolveThreads bool `toml:"resolve_threads,omitempty"`
}

// RemoteCfg holds settings for panes on remote machines.
type RemoteCfg struct {
	// UploadDrops copies local files dropped (pasted as paths) into a remote
	// pane to that machine, and pastes their paths there instead.
	UploadDrops bool `toml:"upload_drops"`
	// UploadMaxMB refuses larger files; 0 or less means the default.
	UploadMaxMB int `toml:"upload_max_mb"`
	// NoCompression stops conch asking ssh to deflate its connections to
	// other machines (Compression yes in the config it generates). It is on
	// otherwise: those connections carry panes, and a frame is a screenful
	// of styled text, which deflates to a tenth or less — the tens of
	// microseconds that costs buy milliseconds back on any network. Worth
	// turning off only where the link is as fast as the processor — a
	// machine on the same host, say — or where the CPU is the scarce thing.
	// Nothing local is ever compressed: there is no connection to settle
	// it on, only a unix socket.
	NoCompression bool `toml:"no_compression,omitempty"`
}

// DefaultUploadMaxMB is the largest file dropped into a remote pane that is
// uploaded, unless config.toml says otherwise.
const DefaultUploadMaxMB = 25

// UploadLimit is the largest file to upload, in bytes.
func (r RemoteCfg) UploadLimit() int64 {
	if r.UploadMaxMB <= 0 {
		return DefaultUploadMaxMB << 20
	}
	return int64(r.UploadMaxMB) << 20
}

// UpdateCfg controls how conch looks for newer builds.
type UpdateCfg struct {
	// CheckReleases asks GitHub once a day whether a newer release exists
	// (release builds only; development builds update from source).
	CheckReleases bool `toml:"check_releases"`
	// Auto installs a newer release as soon as that check finds one —
	// staying in step with upstream without pressing u — and reloads the
	// local server onto it, keeping panes. Off by default. It needs
	// CheckReleases. `conch update rollback` goes back.
	Auto bool `toml:"auto"`
}

// BrainCfg configures conch's brain: the model behind the command bar and
// agent summaries. Requests use your own agent login or API key.
type BrainCfg struct {
	// Provider is claude (the Claude Code CLI and its login), anthropic
	// (the API, key in $ANTHROPIC_API_KEY) or openai (any OpenAI-compatible
	// endpoint: OpenAI, Ollama, LM Studio…).
	Provider string `toml:"provider"`
	// Model for the command bar; empty picks the provider's default.
	Model string `toml:"model"`
	// SummaryModel for agent summaries; empty picks a small, fast model.
	SummaryModel string `toml:"summary_model"`
	// Summaries lets conch summarise agents on its own when they finish or
	// need you. Off by default: each summary is a (small) model request.
	Summaries bool `toml:"summaries"`
	// BaseURL overrides the API endpoint (anthropic, openai).
	BaseURL string `toml:"base_url"`
	// APIKeyEnv names the environment variable holding the API key.
	APIKeyEnv string `toml:"api_key_env"`
	// Command is the claude binary; empty finds it on PATH.
	Command string `toml:"command"`
	// NoFastPath sends every request to the model, even those conch can
	// plan by itself (show, close, tell one agent or everyone, what is
	// waiting).
	NoFastPath bool `toml:"no_fast_path,omitempty"`
}

// AgentsCfg holds agent preferences.
type AgentsCfg struct {
	// Default is the agent c starts: claude, codex, gemini or opencode.
	Default string `toml:"default"`
	// OpensAs is how a new session of each agent opens in Conch.app, by
	// the agent's name: "terminal" (the default) or "chat" — a Chat
	// session spoken to in the agent's own protocol (#428). The TUI and
	// the phone open terminals either way.
	OpensAs map[string]string `toml:"opens_as,omitempty"`
	// PermissionMode is how [[permissions]] rules are used: "on" (the
	// default) answers by them, "dry-run" only records what they would
	// have answered, "off" ignores them.
	PermissionMode string `toml:"permission_mode,omitempty"`
	// UnrestrictedLaunch lets an agent calling conch from its pane start
	// panes however it likes: any command, environment and flags — a
	// helper told to ask nobody before it acts among them — and type into
	// shells. Off, an agent may choose only which agent to start and its
	// --model, and types only into panes running an agent
	// (internal/server/launchrule.go).
	UnrestrictedLaunch bool `toml:"unrestricted_launch,omitempty"`
	// NoAutoResume leaves the agents a server was running when it went —
	// a reboot, a crash — for the person to resume (I in Sessions) rather
	// than having the next server resume them by itself. A server stopped
	// on purpose (conch server stop) never resumes them either way.
	NoAutoResume bool `toml:"no_auto_resume,omitempty"`
	// AfterRestart is how the agents brought back after a reboot or a
	// crash come back: empty is each as it was — an idle agent idle and
	// parked, holding no memory until it is opened, a working or waiting
	// one running on its conversation, never prompted; AfterRestartIdle
	// brings every one back parked (internal/server/autoresume.go).
	AfterRestart string `toml:"after_restart,omitempty"`
	// NoMoveAtLimit keeps a Claude Code agent its plan stopped on its
	// account, rather than moving it to the one with most room and
	// carrying on (internal/server/accountmove.go). It stops the move
	// only: SwitchAtLimit still applies when no account has room.
	NoMoveAtLimit bool `toml:"no_move_at_limit,omitempty"`
	// MoveAtLine moves a Claude Code agent whose account is past its
	// failover line when its turn ends, before it reaches the limit.
	MoveAtLine bool `toml:"move_at_line,omitempty"`
	// SwitchAtLimit is what conch does when an agent's plan runs out and
	// no account of that agent has room (#352): empty offers a switch to
	// another agent on a card and waits to be told; an agent's name
	// ("codex") switches to it unasked, when it is installed and has room
	// itself; "wait" offers nothing and waits for the reset
	// (internal/server/switchlimit.go).
	SwitchAtLimit string `toml:"switch_at_limit,omitempty"`
	// ClaudeIdleCompaction is Claude Code's idleCompaction for the Claude
	// panes conch starts, written into conch's own --settings file and
	// never ~/.claude/settings.json. nil leaves Claude's default (on).
	ClaudeIdleCompaction *bool `toml:"claude_idle_compaction,omitempty"`
	// AntigravityAPIKeyEnv names the variable your Gemini API key is in,
	// for Antigravity CLI to use it rather than your Google sign-in. conch
	// keeps no key: the launch line says GEMINI_API_KEY="$NAME", which
	// your login shell fills in, and switches agy's modelProvider for
	// that launch alone. Empty leaves agy signed in as it is.
	AntigravityAPIKeyEnv string `toml:"antigravity_api_key_env,omitempty"`
	// HideBranch leaves the branch off each agent's row in the tree (the
	// TUI's and Conch.app's sidebar): a long branch name crowds out the
	// agent's name, and its state shows there instead. The branch is still
	// in the pane's header, the Branches section and the Agents page.
	HideBranch bool `toml:"hide_branch,omitempty"`
	// Park ends the program of an agent left idle for ParkAfter minutes,
	// to give back the memory it holds, and keeps its pane to resume the
	// conversation in when the pane is opened or anything is sent to it
	// (internal/server/park.go). Off unless asked for.
	Park bool `toml:"park,omitempty"`
	// ParkAfter is how many idle minutes park waits; 0 or unset is
	// ParkAfterDefault.
	ParkAfter int `toml:"park_after,omitempty"`
	// Warm names the agents a spare is kept started for, in the folder
	// one was last started in, so the next one there opens at once rather
	// than after the agent's own start-up (internal/server/spares.go). A
	// spare is an idle agent: it holds its memory, and spends nothing
	// until it is given a message. None unless asked for.
	Warm []string `toml:"warm,omitempty"`
}

// AfterRestartIdle is AgentsCfg.AfterRestart for bringing every agent
// back parked after a restart, whatever it was doing.
const AfterRestartIdle = "idle"

// ParkAfterDefault is how long an agent sits idle before it is parked
// when nothing says otherwise: long enough that an agent between two
// messages is left alone, short enough that the agents of a morning give
// their memory back by the afternoon.
const ParkAfterDefault = 30

// ParkMinutes is how many idle minutes an agent is parked after, or 0
// when parking is off.
func (a AgentsCfg) ParkMinutes() int {
	if !a.Park {
		return 0
	}
	if a.ParkAfter <= 0 {
		return ParkAfterDefault
	}
	return a.ParkAfter
}

// ShellCfg holds settings for terminal panes.
type ShellCfg struct {
	// OMZTheme is an Oh My Zsh theme for zsh terminals, applied after the
	// user's own .zshrc; "" keeps the theme .zshrc chooses. Terminals
	// already open follow a change (internal/server/shelltheme.go).
	OMZTheme string `toml:"omz_theme"`
	// Warm keeps a terminal started, in the folder the last one was
	// opened in, so the next one opens at once rather than after the
	// shell has read its configuration. Off unless asked for.
	Warm bool `toml:"warm,omitempty"`
}

// UICfg holds TUI preferences.
type UICfg struct {
	// Mouse lets conch handle clicks, the wheel and drags. Hold shift (option
	// in iTerm2) to select text with the terminal instead; false leaves the
	// mouse to the terminal entirely.
	Mouse bool `toml:"mouse"`
	// Theme is the colour scheme: conch, dracula, catppuccin, nord, gruvbox,
	// tokyo-night, one-dark, solarized, rose-pine, kanagawa, everforest,
	// monokai, github-dark, ayu, night-owl, firefly, cel, or a light one:
	// github-light, solarized-light, catppuccin-latte, ink or meadow.
	Theme string `toml:"theme"`
	// LightTheme, when set, is the theme Conch.app takes while macOS is in
	// light appearance, Theme being the one for dark: the app follows the
	// system as it switches. The TUI keeps to Theme, since a terminal's
	// appearance is not macOS's to say. Empty leaves the app on Theme.
	LightTheme string `toml:"light_theme,omitempty"`
	// Accent overrides the theme's accent (selections, focused borders,
	// dialogs): teal, blue, green, orange, pink, red, gray, purple, or a
	// "#rrggbb" value. Empty uses the theme's.
	Accent string `toml:"accent"`
	// Cost shows what agents have spent — a cost where the agent reports
	// one, else the tokens it used — on tree rows, in the Sessions list and
	// on the project and machine pages. On unless turned off.
	Cost bool `toml:"cost"`
	// Hover lights the row, tab or button under the pointer. It asks the
	// terminal to report every pointer move rather than only drags, which
	// is a message per cell crossed — cheap on this computer, less so on a
	// slow ssh link — so it is off until asked for.
	Hover bool `toml:"hover,omitempty"`
	// Diff is how a file's changes are read: "side" for two columns,
	// "unified" for one, and "auto" (the default, and what an empty
	// value means) for two where the terminal is wide enough and one
	// where it is not. `s` in the changes view overrides it for the file
	// being read, without writing anything down.
	Diff string `toml:"diff,omitempty"`
	// Icons is how the file explorer marks each kind of file: "text" (the
	// default, a coloured two-letter tag that works in any font), "nerd"
	// (Nerd Font glyphs) or "off". Empty means text.
	Icons string `toml:"icons,omitempty"`
	// TreeGroups is how a project's panes are grouped in the tree:
	// "sections" (the default: Agents and Terminals) or "tabs", a section
	// per tab of the bar holding the panes open in it. Panes open in no tab
	// keep their sections either way, so nothing is hidden by being closed.
	TreeGroups string `toml:"tree_groups,omitempty"`
}

// ChatCfg is what a new Chat session starts with (#428).
type ChatCfg struct {
	// Permission is what the agent may do unasked: "ask" (the default),
	// "accept_edits", "auto", "full", or "plan" — Ask, in plan mode, for
	// an agent that has one — never more than the agent itself enforces.
	Permission string `toml:"permission,omitempty"`
	// FollowUp is what Enter does with a message while the agent works:
	// "queue" (the default) or "steer"; the other key does the other.
	FollowUp string `toml:"follow_up,omitempty"`
	// NoCheckpoints stops conch saving the worktree before each turn, which
	// is what restoring files, Edit from here and Fork from here use.
	NoCheckpoints bool `toml:"no_checkpoints,omitempty"`
	// QueueMax is how many messages a chat holds while its agent works;
	// one more is refused until there is room. 0 is DefaultChatQueueMax.
	QueueMax int `toml:"queue_max,omitempty"`
	// FullAgents limits Permission "full" to these agents; the rest start
	// on Ask. None named is every agent.
	FullAgents []string `toml:"full_agents,omitempty"`
	// Models is the model a new Chat session of each agent starts on, by
	// agent; an agent not named starts on its own default.
	Models map[string]string `toml:"models,omitempty"`

	// How a chat reads, in Conch.app (board 21): Style "geist" (the
	// default), "plex" or "inter"; TextSize "small", "default" or
	// "large"; Width "readable" (a centred column, the default) or
	// "wide"; Thinking "folded" (the default) or "shown".
	Style    string `toml:"style,omitempty"`
	TextSize string `toml:"text_size,omitempty"`
	Width    string `toml:"width,omitempty"`
	Thinking string `toml:"thinking,omitempty"`
}

// ChatPermPlan is [chat] permission's "plan": Ask, in plan mode.
const ChatPermPlan = "plan"

// FullFor says Permission "full" reaches agent.
func (c ChatCfg) FullFor(agent string) bool {
	if len(c.FullAgents) == 0 {
		return true
	}
	for _, a := range c.FullAgents {
		if a == agent {
			return true
		}
	}
	return false
}

// DefaultChatQueueMax is a chat's queue when [chat] queue_max is unset.
const DefaultChatQueueMax = 10

// QueueLimit is QueueMax, or the default.
func (c ChatCfg) QueueLimit() int {
	if c.QueueMax > 0 {
		return c.QueueMax
	}
	return DefaultChatQueueMax
}

// OpensAsChat says a new session of agent opens as a Chat session.
func (c AgentsCfg) OpensAsChat(agent string) bool { return c.OpensAs[agent] == "chat" }

// NotifyCfg controls how the TUI tells you an agent needs attention while
// you are looking at a different pane.
type NotifyCfg struct {
	Enabled bool `toml:"enabled"` // master switch
	Desktop bool `toml:"desktop"` // macOS notification / notify-send
	Sound   bool `toml:"sound"`   // play a system sound
	Bell    bool `toml:"bell"`    // terminal bell
	Waiting bool `toml:"waiting"` // when an agent needs an answer
	Done    bool `toml:"done"`    // when an agent finishes
	// QuietStart and QuietEnd ("22:00", "08:00") silence alerts every day
	// between them; waiting agents still show in the sidebar. Empty: never.
	QuietStart string `toml:"quiet_start"`
	QuietEnd   string `toml:"quiet_end"`
	// Limits alerts when an agent's plan limit window (Claude's 5-hour or
	// weekly, Codex's) passes a percentage in LimitAt.
	Limits  bool  `toml:"limits"`
	LimitAt []int `toml:"limit_at"`
	// Silence is how many seconds without output count as quiet, for a
	// pane watched for it (ctrl+b M).
	Silence int `toml:"silence"`
	// Command is run, in sh, for every alert as well: the alert as JSON
	// on its stdin ({"title", "body", "at"}) and in CONCH_NOTIFY_TITLE and
	// CONCH_NOTIFY_BODY. One line sends it to ntfy, a Slack webhook or a
	// Telegram bot, and conch holds none of their tokens. Empty: none.
	Command string `toml:"command,omitempty"`
}

// DefaultSilence is how long a watched pane must be quiet, in seconds.
const DefaultSilence = 30

// SilenceAfter is Silence, or the default when it is unset or makes no
// sense.
func (n NotifyCfg) SilenceAfter() int {
	if n.Silence < 1 {
		return DefaultSilence
	}
	return n.Silence
}

// DefaultLimitAt is when plan limit alerts fire, in percent used.
var DefaultLimitAt = []int{80, 95}

// Thresholds is LimitAt cleaned up: percentages in 1..100, ascending, once
// each; the defaults when none are valid.
func (n NotifyCfg) Thresholds() []int {
	seen := map[int]bool{}
	var out []int
	for _, p := range n.LimitAt {
		if p >= 1 && p <= 100 && !seen[p] {
			seen[p] = true
			out = append(out, p)
		}
	}
	if len(out) == 0 {
		return append([]int(nil), DefaultLimitAt...)
	}
	sort.Ints(out)
	return out
}

// Quiet reports whether t falls in the configured quiet hours. The range
// may wrap past midnight.
func (n NotifyCfg) Quiet(t time.Time) bool {
	start, ok1 := clockMinutes(n.QuietStart)
	end, ok2 := clockMinutes(n.QuietEnd)
	if !ok1 || !ok2 || start == end {
		return false
	}
	now := t.Hour()*60 + t.Minute()
	if start < end {
		return now >= start && now < end
	}
	return now >= start || now < end
}

func clockMinutes(s string) (int, bool) {
	var h, m int
	if _, err := fmt.Sscanf(strings.TrimSpace(s), "%d:%d", &h, &m); err != nil || h < 0 || h > 23 || m < 0 || m > 59 {
		return 0, false
	}
	return h*60 + m, true
}

// Keys holds key bindings.
type Keys struct {
	// Prefix is the key that, while typing into a pane, hands control back
	// to conch (Bubble Tea key notation, e.g. "ctrl+b").
	Prefix string `toml:"prefix"`
	// Bind rebinds what a key *after* the prefix does: an action's name to
	// the key that runs it, as tmux's bind-key does
	// (`split_right = "\\"`). What is not named here keeps its default,
	// an empty key unbinds the action, and the names are
	// internal/keymap's — `conch keys` lists them. It is a map and not a
	// field each because the set belongs to keymap, which the TUI, the
	// doctor and that command all read; config only carries the file.
	Bind map[string]string `toml:"bind"`
}

// Default returns the built-in configuration.
func Default() Config {
	return Config{
		Keys:   Keys{Prefix: "ctrl+b"},
		Notify: NotifyCfg{Enabled: true, Desktop: true, Waiting: true, Done: true, Limits: true, LimitAt: append([]int(nil), DefaultLimitAt...), Silence: DefaultSilence},
		UI:     UICfg{Mouse: true, Theme: "conch", Cost: true},
		Agents: AgentsCfg{}, // no default chosen: Claude Code, or an agent the machine has (tui defaultAgent)
		Brain:  BrainCfg{Provider: "claude"},
		Update: UpdateCfg{CheckReleases: true},
		Remote: RemoteCfg{UploadDrops: true, UploadMaxMB: DefaultUploadMaxMB},
		Git:    GitCfg{Squash: true},
		Verify: VerifyCfg{AutoReview: true},
	}
}

// Dir returns the conch config/state directory.
// Order: $CONCH_HOME, $XDG_CONFIG_HOME/conch, ~/.config/conch.
func Dir() string {
	if d := os.Getenv("CONCH_HOME"); d != "" {
		return d
	}
	if d := os.Getenv("XDG_CONFIG_HOME"); d != "" {
		return filepath.Join(d, "conch")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return filepath.Join(os.TempDir(), "conch")
	}
	return filepath.Join(home, ".config", "conch")
}

// File is where config.toml lives, for telling somebody which file to
// edit. Load and Save already know; this is for saying so on screen.
func File() string { return filepath.Join(Dir(), "config.toml") }

// SocketPath returns the server socket path ($CONCH_SOCKET overrides).
func SocketPath() string {
	if p := os.Getenv("CONCH_SOCKET"); p != "" {
		return p
	}
	return filepath.Join(Dir(), "conch.sock")
}

// ServerLogPath returns the path the detached server logs to.
func ServerLogPath() string {
	return filepath.Join(Dir(), "server.log")
}

// Load reads config.toml from Dir(), falling back to defaults when absent.
func Load() (Config, error) { return LoadFile(File()) }

// LoadFile is Load for a config.toml somewhere else: an adapter given
// conch's directory reads the one in it.
func LoadFile(path string) (Config, error) {
	cfg := Default()
	_, err := toml.DecodeFile(path, &cfg)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return Default(), err
	}
	if cfg.Keys.Prefix == "" {
		cfg.Keys.Prefix = Default().Keys.Prefix
	}
	return cfg, nil
}

// Save writes cfg to config.toml, as the settings screen does. Comments in
// a hand-edited file are not preserved.
func Save(cfg Config) error {
	if err := os.MkdirAll(Dir(), 0o700); err != nil {
		return err
	}
	var b strings.Builder
	b.WriteString("# conch settings. The settings screen (⚙ or ,) rewrites this file.\n\n")
	if err := toml.NewEncoder(&b).Encode(cfg); err != nil {
		return err
	}
	path := File()
	keepUnreadable(path)
	return WriteFileAtomic(path, []byte(b.String()), 0o600)
}

// keepUnreadable moves aside a config.toml conch could not parse, so that
// writing the settings over it doesn't lose whatever was being edited. The
// typo is then in config.toml.invalid to be put right or thrown away.
func keepUnreadable(path string) {
	st, err := os.Lstat(path)
	if err != nil || !st.Mode().IsRegular() {
		return // nothing there, or not a file conch could have written
	}
	var probe Config
	if _, err := toml.DecodeFile(path, &probe); err == nil {
		return
	}
	_ = os.Rename(path, path+".invalid")
}

// DefaultShell returns the user's login shell.
func DefaultShell() string {
	if s := os.Getenv("SHELL"); s != "" {
		return s
	}
	return "/bin/sh"
}

// MergeEnv returns base with each KEY=VALUE in overrides set, replacing any
// existing entry for that key. Appending instead leaves duplicates, and which
// duplicate a program sees depends on its runtime.
func MergeEnv(base []string, overrides ...string) []string {
	keys := make(map[string]bool, len(overrides))
	for _, kv := range overrides {
		k, _, _ := strings.Cut(kv, "=")
		keys[k] = true
	}
	out := make([]string, 0, len(base)+len(overrides))
	for _, kv := range base {
		if k, _, _ := strings.Cut(kv, "="); !keys[k] {
			out = append(out, kv)
		}
	}
	return append(out, overrides...)
}
