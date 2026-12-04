package config

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/BurntSushi/toml"
)

func TestMergeEnv(t *testing.T) {
	got := MergeEnv([]string{"PATH=/bin", "CONCH_SOCKET=/outer.sock", "HOME=/h", "CONCH_SOCKET=/dup.sock"},
		"CONCH_SOCKET=/inner.sock", "TERM=xterm")
	if want := "PATH=/bin,HOME=/h,CONCH_SOCKET=/inner.sock,TERM=xterm"; strings.Join(got, ",") != want {
		t.Fatalf("got %v, want %s", got, want)
	}
}

func TestSaveLoadAndOldFiles(t *testing.T) {
	t.Setenv("CONCH_HOME", t.TempDir())
	cfg := Default()
	cfg.UI.Theme, cfg.Notify.Sound, cfg.Notify.Done, cfg.Shell.OMZTheme = "nord", true, false, "agnoster"
	if err := Save(cfg); err != nil {
		t.Fatal(err)
	}
	got, err := Load()
	if err != nil || got.UI.Theme != "nord" || !got.Notify.Sound || got.Notify.Done || got.Shell.OMZTheme != "agnoster" || got.Keys.Prefix != "ctrl+b" {
		t.Fatalf("round trip: %+v %v", got, err)
	}
}

func TestSandboxSettings(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("CONCH_HOME", dir)
	// A file from before [sandbox] existed loads with Daytona unset, which
	// means never auto-stopping.
	if err := os.WriteFile(filepath.Join(dir, "config.toml"), []byte("[ui]\ntheme = \"nord\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := Load()
	if err != nil || got.Sandbox.Of("daytona").AutoStop != 0 || got.Sandbox.Of("daytona").APIKeyEnv != "" {
		t.Fatalf("old file: %+v %v", got.Sandbox, err)
	}
	toml := "[sandbox.daytona]\napi_key_env = \"DT_KEY\"\ntarget = \"eu\"\nsnapshot = \"daytona-medium\"\nauto_stop = 60\nenv = [\"CLAUDE_CODE_OAUTH_TOKEN\"]\n"
	if err := os.WriteFile(filepath.Join(dir, "config.toml"), []byte(toml), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err = Load()
	d := got.Sandbox.Of("daytona")
	if err != nil || d.APIKeyEnv != "DT_KEY" || d.Target != "eu" || d.Snapshot != "daytona-medium" || d.AutoStop != 60 ||
		len(d.Env) != 1 || d.Env[0] != "CLAUDE_CODE_OAUTH_TOKEN" {
		t.Fatalf("loaded %+v %v", d, err)
	}
	if err := Save(got); err != nil {
		t.Fatal(err)
	}
	again, err := Load()
	if err != nil || again.Sandbox.Of("daytona").AutoStop != 60 || again.Sandbox.Of("daytona").Env[0] != "CLAUDE_CODE_OAUTH_TOKEN" {
		t.Fatalf("round trip %+v %v", again.Sandbox, err)
	}

	// Every provider takes the same settings under its own name, and one
	// this build doesn't know is kept rather than dropped when the
	// settings are saved.
	toml = "[sandbox.daytona]\nsnapshot = \"dt\"\n\n[sandbox.e2b]\napi_key_env = \"E2B_KEY\"\nsnapshot = \"base\"\n\n[sandbox.later]\ntarget = \"eu\"\n"
	if err := os.WriteFile(filepath.Join(dir, "config.toml"), []byte(toml), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err = Load()
	if err != nil || got.Sandbox.Of("e2b").APIKeyEnv != "E2B_KEY" || got.Sandbox.Of("e2b").Snapshot != "base" ||
		got.Sandbox.Of("daytona").Snapshot != "dt" || got.Sandbox.Of("later").Target != "eu" {
		t.Fatalf("several providers: %+v %v", got.Sandbox, err)
	}
	got.Sandbox.Set("e2b", ProviderCfg{Snapshot: "other"})
	if err := Save(got); err != nil {
		t.Fatal(err)
	}
	again, err = Load()
	if err != nil || again.Sandbox.Of("e2b").Snapshot != "other" || again.Sandbox.Of("later").Target != "eu" ||
		again.Sandbox.Of("daytona").Snapshot != "dt" {
		t.Fatalf("saved %+v %v", again.Sandbox, err)
	}
	// A key kept in the settings round-trips, and the file it lands in is
	// readable by nobody else.
	got.Sandbox.Set("daytona", ProviderCfg{APIKey: "dtn_secret", Snapshot: "dt"})
	if err := Save(got); err != nil {
		t.Fatal(err)
	}
	if st, err := os.Stat(filepath.Join(dir, "config.toml")); err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("config.toml is %v (%v)", st.Mode().Perm(), err)
	}
	again, err = Load()
	if err != nil || again.Sandbox.Of("daytona").APIKey != "dtn_secret" {
		t.Fatalf("the key did not survive: %+v %v", again.Sandbox, err)
	}

	// A provider with nothing set answers with zeroes rather than panicking.
	var empty SandboxCfg
	if got := empty.Of("nope"); got.Snapshot != "" || got.AutoStop != 0 {
		t.Fatalf("empty: %+v", got)
	}
	empty.Set("nope", ProviderCfg{Target: "us"}) // makes the map
	if empty.Of("nope").Target != "us" {
		t.Fatalf("set on a nil map: %+v", empty)
	}
}

func TestQuietHours(t *testing.T) {
	at := func(h, m int) time.Time { return time.Date(2026, 9, 13, h, m, 0, 0, time.Local) }
	night := NotifyCfg{QuietStart: "22:00", QuietEnd: "08:00"}
	day := NotifyCfg{QuietStart: "09:00", QuietEnd: "18:30"}
	for _, tc := range []struct {
		cfg  NotifyCfg
		t    time.Time
		want bool
	}{
		{night, at(23, 0), true}, {night, at(3, 0), true}, {night, at(8, 0), false}, {night, at(21, 59), false},
		{day, at(9, 0), true}, {day, at(18, 29), true}, {day, at(18, 30), false},
		{NotifyCfg{}, at(3, 0), false}, {NotifyCfg{QuietStart: "25:00", QuietEnd: "08:00"}, at(3, 0), false},
	} {
		if got := tc.cfg.Quiet(tc.t); got != tc.want {
			t.Errorf("%s-%s at %s: %v", tc.cfg.QuietStart, tc.cfg.QuietEnd, tc.t.Format("15:04"), got)
		}
	}
}

// A config.toml with a typo in it must not take conch's settings with it:
// Load falls back to the defaults and says why, and saving keeps the file
// that could not be read instead of writing over it.
func TestLoadAndSaveWithABrokenConfig(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("CONCH_HOME", dir)
	path := filepath.Join(dir, "config.toml")
	if err := os.WriteFile(path, []byte("this is not = valid toml [[[\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load()
	if err == nil {
		t.Fatal("want an error for a config that cannot be parsed")
	}
	if cfg.Keys.Prefix != Default().Keys.Prefix || cfg.UI.Theme != Default().UI.Theme {
		t.Fatalf("want the defaults back, got %+v", cfg)
	}

	// Saving keeps the unreadable file and writes a good one.
	cfg.UI.Theme = "light"
	if err := Save(cfg); err != nil {
		t.Fatal(err)
	}
	kept, err := os.ReadFile(path + ".invalid")
	if err != nil || !strings.Contains(string(kept), "not = valid toml") {
		t.Fatalf("the unreadable config was not kept: %v", err)
	}
	again, err := Load()
	if err != nil || again.UI.Theme != "light" {
		t.Fatalf("after saving: %+v %v", again, err)
	}

	// A config that reads fine is written over as before, with no copy.
	if err := Save(again); err != nil {
		t.Fatal(err)
	}
	if entries, _ := filepath.Glob(filepath.Join(dir, "*.invalid")); len(entries) != 1 {
		t.Fatalf("a readable config should not be copied aside: %v", entries)
	}
	// And a config that isn't there at all is no trouble either.
	os.Remove(path)
	if err := Save(Default()); err != nil {
		t.Fatal(err)
	}
	// Something that isn't a file of ours — a directory in its place — is
	// left where it is, and saving fails as it always did.
	other := t.TempDir()
	t.Setenv("CONCH_HOME", other)
	if err := os.MkdirAll(filepath.Join(other, "config.toml", "x"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := Save(Default()); err == nil {
		t.Fatal("want an error when config.toml is a directory")
	}
	if _, err := os.Stat(filepath.Join(other, "config.toml", "x")); err != nil {
		t.Fatalf("the directory was moved aside: %v", err)
	}
}

func TestAppSettings(t *testing.T) {
	home := t.TempDir()
	t.Setenv("CONCH_HOME", home)
	// A file from before [app]: the standard window, ports shown.
	os.WriteFile(filepath.Join(home, "config.toml"), []byte("[ui]\ntheme = \"nord\"\n"), 0o644)
	got, err := Load()
	if err != nil || !reflect.DeepEqual(got.App, AppCfg{}) || !got.App.ShowsPorts() || !got.App.TakesPrefix() || !got.App.ShowsChat() {
		t.Fatalf("old file: %+v %v", got.App, err)
	}
	off := false
	cfg := Default()
	cfg.App = AppCfg{Tabs: "left", Density: "compact", Sidebar: "glass", Ports: &off, ScratchKey: true, PrefixKeys: &off, Chat: &off}
	if err := Save(cfg); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(filepath.Join(home, "config.toml"))
	if !strings.Contains(string(b), "[app]") || !strings.Contains(string(b), `tabs = "left"`) {
		t.Fatalf("saved without [app]:\n%s", b)
	}
	got, err = Load()
	if err != nil || got.App.Tabs != "left" || got.App.Density != "compact" || got.App.Sidebar != "glass" || got.App.ShowsPorts() || !got.App.ScratchKey || got.App.TakesPrefix() || got.App.ShowsChat() {
		t.Fatalf("round trip: %+v %v", got.App, err)
	}
	if !strings.Contains(string(b), "chat = false") {
		t.Fatalf("chat turned off is not written down:\n%s", b)
	}
	// 0.2.0's way of turning it on still reads, and still means on.
	os.WriteFile(filepath.Join(home, "config.toml"), []byte("[app]\nchat = true\n"), 0o644)
	if got, err := Load(); err != nil || !got.App.ShowsChat() {
		t.Fatalf("chat = true: %+v %v", got.App, err)
	}
	if err := Save(cfg); err != nil {
		t.Fatal(err)
	}
	// Left alone, the defaults write nothing of [app]'s keys.
	if err := Save(Default()); err != nil {
		t.Fatal(err)
	}
	b, _ = os.ReadFile(filepath.Join(home, "config.toml"))
	for _, k := range []string{"tabs =", "density =", "sidebar =", "ports =", "scratch_key =", "prefix_keys =", "chat ="} {
		if strings.Contains(string(b), k) {
			t.Fatalf("default config wrote %q:\n%s", k, b)
		}
	}
}

// [app] background and its settings round-trip as the app reads them
// (macos ConchKit SceneLook), and leave nothing in a default file.
func TestAppBackground(t *testing.T) {
	home := t.TempDir()
	t.Setenv("CONCH_HOME", home)
	cfg := Default()
	cfg.App = AppCfg{Background: "reef", BackgroundThrough: 24, BackgroundFrost: "strong", BackgroundMotion: "still"}
	if err := Save(cfg); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(filepath.Join(home, "config.toml"))
	for _, want := range []string{`background = "reef"`, "background_through = 24", `background_frost = "strong"`, `background_motion = "still"`} {
		if !strings.Contains(string(b), want) {
			t.Fatalf("saved without %q:\n%s", want, b)
		}
	}
	got, err := Load()
	if err != nil || !reflect.DeepEqual(got.App, cfg.App) {
		t.Fatalf("round trip: %+v %v", got.App, err)
	}
	// A project's own scene and fireworks off, after the window's keys:
	// a table under [app] that Go and the app both read back.
	off := false
	cfg.App.BackgroundFireworks = &off
	cfg.App.ProjectBackgrounds = map[string]string{"conch": "pines", "my.site": "none"}
	if err := Save(cfg); err != nil {
		t.Fatal(err)
	}
	b, _ = os.ReadFile(filepath.Join(home, "config.toml"))
	for _, want := range []string{"background_fireworks = false", "[app.project_backgrounds]", `conch = "pines"`, `"my.site" = "none"`} {
		if !strings.Contains(string(b), want) {
			t.Fatalf("saved without %q:\n%s", want, b)
		}
	}
	got, err = Load()
	if err != nil || !reflect.DeepEqual(got.App, cfg.App) {
		t.Fatalf("round trip: %+v %v", got.App, err)
	}
	if err := Save(Default()); err != nil {
		t.Fatal(err)
	}
	b, _ = os.ReadFile(filepath.Join(home, "config.toml"))
	// Zero numbers are written, as text_size's is; the choices are not.
	for _, k := range []string{"background =", "background_frost =", "background_motion =", "background_fireworks", "project_backgrounds"} {
		if strings.Contains(string(b), k) {
			t.Fatalf("default config wrote %q:\n%s", k, b)
		}
	}
}

// The window's text size and the terminal's font size: absent is the
// default, a value out of range is kept to it, and both survive a save —
// written by the app's own keys as bare numbers, which Go must read.
func TestAppTextAndFontSize(t *testing.T) {
	if (AppCfg{}).TextSizeOrDefault() != 100 || (AppCfg{}).FontSizeOrDefault() != 14 {
		t.Fatal("defaults")
	}
	for _, c := range []struct {
		in   AppCfg
		text int
		font float64
	}{
		{AppCfg{TextSize: 125, FontSize: 16.5}, 125, 16.5},
		{AppCfg{TextSize: 500, FontSize: 99}, AppTextSizeMax, AppFontSizeMax},
		{AppCfg{TextSize: 10, FontSize: 2}, AppTextSizeMin, AppFontSizeMin},
	} {
		if c.in.TextSizeOrDefault() != c.text || c.in.FontSizeOrDefault() != c.font {
			t.Errorf("%+v: %d %v", c.in, c.in.TextSizeOrDefault(), c.in.FontSizeOrDefault())
		}
	}
	home := t.TempDir()
	t.Setenv("CONCH_HOME", home)
	// As the app's ⌘+ writes them: bare numbers in [app].
	os.WriteFile(filepath.Join(home, "config.toml"), []byte("[app]\ntabs = \"left\"\ntext_size = 140\nfont_size = 18\n"), 0o644)
	got, err := Load()
	if err != nil || got.App.TextSize != 140 || got.App.FontSize != 18 || got.App.Tabs != "left" {
		t.Fatalf("read: %+v %v", got.App, err)
	}
	if err := Save(got); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(filepath.Join(home, "config.toml"))
	if !strings.Contains(string(b), "text_size = 140") || !strings.Contains(string(b), "font_size = 18") {
		t.Fatalf("saved:\n%s", b)
	}
	// A half point survives too.
	os.WriteFile(filepath.Join(home, "config.toml"), []byte("[app]\nfont_size = 13.5\n"), 0o644)
	if got, err = Load(); err != nil || got.App.FontSize != 13.5 {
		t.Fatalf("half point: %+v %v", got.App, err)
	}
}

// Conch.app's own updates: checked for by default, installed only when
// asked, and neither written by a default config.
func TestAppUpdateSettings(t *testing.T) {
	home := t.TempDir()
	t.Setenv("CONCH_HOME", home)
	if a := (AppCfg{}); !a.ChecksUpdates() || a.AutoUpdate {
		t.Fatalf("defaults: %+v", a)
	}
	os.WriteFile(filepath.Join(home, "config.toml"), []byte("[app]\ncheck_updates = false\nauto_update = true\nupdate_check_hours = 6\n"), 0o644)
	got, err := Load()
	if err != nil || got.App.ChecksUpdates() || !got.App.AutoUpdate || got.App.UpdateCheckHours != 6 {
		t.Fatalf("read: %+v %v", got.App, err)
	}
	if err := Save(Default()); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(filepath.Join(home, "config.toml"))
	if strings.Contains(string(b), "check_updates") || strings.Contains(string(b), "auto_update") {
		t.Fatalf("default config wrote them:\n%s", b)
	}
	// update_check_hours is written as 0 (the encoder keeps a zero number,
	// as it does text_size), which the app reads as every hour.
	if cfg, err := Load(); err != nil || cfg.App.UpdateCheckHours != 0 {
		t.Fatalf("default read back: %+v %v", cfg.App, err)
	}
	// Kept through a save, as the settings page writes it.
	t.Setenv("CONCH_HOME", t.TempDir())
	if err := Save(got); err != nil {
		t.Fatal(err)
	}
	if again, err := Load(); err != nil || again.App.UpdateCheckHours != 6 {
		t.Fatalf("after save: %+v %v", again.App, err)
	}
}

// auto_review is on with the autopilot: a config.toml from before it, with
// a [verify] of its own, has it on; turned off, it stays off through a
// save; resolve_threads is off unless named.
func TestAutoReviewDefault(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("CONCH_HOME", dir)
	path := filepath.Join(dir, "config.toml")
	os.WriteFile(path, []byte("[verify]\nauto_fix = 2\n"), 0o600)
	cfg, err := Load()
	if err != nil || !cfg.Verify.AutoReview || cfg.Verify.ResolveThreads || cfg.Verify.AutoFix != 2 {
		t.Fatalf("an older file: %+v %v", cfg.Verify, err)
	}
	cfg.Verify.AutoReview, cfg.Verify.ResolveThreads = false, true
	if err := Save(cfg); err != nil {
		t.Fatal(err)
	}
	cfg, err = Load()
	if err != nil || cfg.Verify.AutoReview || !cfg.Verify.ResolveThreads {
		t.Fatalf("after a save: %+v %v", cfg.Verify, err)
	}
}

// [chat]'s new keys load, and a config without them still does.
func TestChatLooksAndDefaultsLoad(t *testing.T) {
	var c Config
	if _, err := toml.Decode(`[chat]
style = "plex"
text_size = "large"
width = "wide"
thinking = "shown"
permission = "plan"
full_agents = ["claude"]
[chat.models]
claude = "claude-haiku-5-5"
`, &c); err != nil {
		t.Fatal(err)
	}
	ch := c.Chat
	if ch.Style != "plex" || ch.TextSize != "large" || ch.Width != "wide" || ch.Thinking != "shown" ||
		ch.Permission != "plan" || len(ch.FullAgents) != 1 || ch.Models["claude"] != "claude-haiku-5-5" {
		t.Fatalf("%+v", ch)
	}
	var old Config
	if _, err := toml.Decode("[chat]\npermission = \"full\"\n", &old); err != nil || old.Chat.Permission != "full" || old.Chat.Models != nil {
		t.Fatalf("%+v %v", old.Chat, err)
	}
}

// Full access reaches only the agents full_agents names; none named is every agent.
func TestChatFullFor(t *testing.T) {
	every := ChatCfg{Permission: "full"}
	if !every.FullFor("claude") || !every.FullFor("codex") {
		t.Fatal("full_agents empty is every agent")
	}
	some := ChatCfg{Permission: "full", FullAgents: []string{"claude"}}
	if !some.FullFor("claude") || some.FullFor("codex") {
		t.Fatal("only the agents named")
	}
}
