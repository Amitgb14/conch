package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/Amitgb14/conch/internal/agentsetup"
	"github.com/Amitgb14/conch/internal/client"
	"github.com/Amitgb14/conch/internal/proto"
)

func runAgent(args []string) error {
	switch {
	case len(args) == 1 && args[0] == "status":
		return agentStatus()
	case len(args) == 2 && args[0] == "install":
		return agentInstall(args[1])
	case len(args) >= 1 && args[0] == "setup":
		return agentSetup(args[1:])
	case len(args) >= 1 && args[0] == "sync":
		return agentSync(args[1:])
	case len(args) >= 1 && args[0] == "prompt":
		return agentPrompt(args[1:])
	case len(args) >= 1 && args[0] == "skill":
		return agentSkill(args[1:])
	case len(args) >= 1 && args[0] == "library":
		return agentLibrary(args[1:])
	case len(args) >= 1 && args[0] == "add":
		return agentAdd(args[1:])
	case len(args) >= 1 && args[0] == "question":
		return agentQuestion(args[1:])
	case len(args) >= 1 && args[0] == "answer":
		return agentAnswer(args[1:])
	case len(args) >= 1 && args[0] == "team":
		return agentTeam(args[1:])
	case len(args) >= 1 && args[0] == "move":
		return agentMove(args[1:])
	case len(args) >= 1 && args[0] == "switch":
		return agentSwitch(args[1:])
	case len(args) != 2 || args[0] != "explain":
		return errors.New("usage: conch agent explain ID | status | install NAME | prompt [-wait] ID TEXT | question ID | answer [-question QID] ID CHOICE | team ID [TEAM | - | -clear] | move ID [-account NAME] | switch [-now] [-preview] ID AGENT | skill [-remove] [-apply] | setup [-agent NAME] [-copy] [DIR] | add NAME -command BINARY | " +
			"sync [-from NAME] [-to NAMES] [-apply] [-undo [STAMP]] [DIR] | library [list | add | skill | on | off | rm | import | plan | apply | undo]")
	}
	c, err := connect(false)
	if err != nil {
		return err
	}
	defer c.Close()
	id, err := resolvePane(c, args[1])
	if err != nil {
		return err
	}
	var out json.RawMessage
	if err := call(c, proto.MethodAgentExplain, proto.PaneRef{ID: id}, &out); err != nil {
		return err
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	return enc.Encode(out)
}

func agentStatus() error {
	c, err := connect(true)
	if err != nil {
		return err
	}
	defer c.Close()
	var res proto.AgentStatusResult
	if err := call(c, proto.MethodAgentStatus, nil, &res); err != nil {
		return err
	}
	for _, a := range res.Agents {
		if a.Installed {
			fmt.Printf("%s  installed  %s  %s\n", a.Name, a.Version, a.Path)
		} else {
			fmt.Printf("%s  not installed  (conch agent install %s)\n", a.Name, a.Name)
		}
	}
	return nil
}

// agentInstall runs an agent's installer in a pane and waits for it,
// showing the pane's screen when it ends.
func agentInstall(agent string) error {
	c, err := connect(true)
	if err != nil {
		return err
	}
	defer c.Close()
	var info proto.PaneInfo
	if err := call(c, proto.MethodAgentInstall, proto.AgentInstallParams{Agent: agent, Cols: 120, Rows: 40}, &info); err != nil {
		return err
	}
	fmt.Fprintf(os.Stderr, "installing %s in pane %s…\n", agent, info.ID)
	for msg := range c.Events {
		var p proto.PaneInfo
		if msg.Event != proto.EventPaneExited || json.Unmarshal(msg.Data, &p) != nil || p.ID != info.ID {
			continue
		}
		var screen proto.PaneReadResult
		_ = call(c, proto.MethodPaneRead, proto.PaneRef{ID: p.ID}, &screen)
		end := len(screen.Lines)
		for end > 0 && strings.TrimSpace(screen.Lines[end-1]) == "" {
			end--
		}
		fmt.Println(strings.Join(screen.Lines[:end], "\n"))
		_ = call(c, proto.MethodPaneClose, proto.PaneRef{ID: p.ID}, nil)
		if p.ExitCode != 0 {
			return fmt.Errorf("installing %s failed (exit %d)", agent, p.ExitCode)
		}
		return nil
	}
	return c.Err()
}

// runReport forwards an agent event to the server owning this pane. It
// runs inside the agent's hook or plugin machinery, so it prints nothing
// (some agents read hook output as instructions), always exits 0, and gives
// up quickly. Outside a conch pane it does nothing.
//
//	conch report claude-hook | gemini-hook | codex-hook   (hook JSON on stdin)
//	conch report opencode EVENT              (from conch's OpenCode plugin)
//	conch report agy-title                   (Antigravity CLI's title command; its state on stdin)
func runReport(args []string) {
	if len(args) > 0 && args[0] == "claude-status" {
		runClaudeStatus() // prints the user's status line even outside conch
		return
	}
	if len(args) > 0 && args[0] == "agy-title" {
		runAgyTitle() // prints the user's own title even outside conch
		return
	}
	paneID, sock := os.Getenv("CONCH_PANE_ID"), os.Getenv("CONCH_SOCKET")
	if paneID == "" || sock == "" || len(args) == 0 {
		return
	}
	params := proto.AgentReportParams{ID: paneID}
	switch {
	case args[0] == "opencode" && len(args) >= 2:
		params.Agent, params.Event = "opencode", args[1]
	case args[0] == "claude-hook" || args[0] == "gemini-hook" || args[0] == "codex-hook":
		var in struct {
			Event            string          `json:"hook_event_name"`
			SessionID        string          `json:"session_id"`
			NotificationType string          `json:"notification_type"`
			Message          string          `json:"message"`
			TranscriptPath   string          `json:"transcript_path"`
			AgentID          string          `json:"agent_id"`
			AgentType        string          `json:"agent_type"`
			TaskDescription  string          `json:"task_description"`
			ToolName         string          `json:"tool_name"`
			ToolInput        json.RawMessage `json:"tool_input"`
			Cwd              string          `json:"cwd"`
		}
		data, _ := io.ReadAll(io.LimitReader(os.Stdin, 4<<20))
		if json.Unmarshal(data, &in) != nil || in.Event == "" {
			return
		}
		// A permission request the person's rules answer is answered here,
		// through the hook, and never reaches the screen — so it is not
		// reported as the agent waiting, either.
		if args[0] == "claude-hook" && in.Event == "PermissionRequest" &&
			answerPermission(sock, paneID, in.ToolName, permissionSubject(in.ToolName, in.ToolInput, in.Cwd), os.Stdout) {
			return
		}
		params = proto.AgentReportParams{
			ID: paneID, Agent: strings.TrimSuffix(args[0], "-hook"), Event: in.Event,
			NotificationType: in.NotificationType, Message: in.Message, SessionID: in.SessionID,
		}
		if params.Agent == "claude" { // Claude's transcript format is the one usage reads
			params.TranscriptPath = in.TranscriptPath
		}
		// The Artifact tool's publish is told to the server, which reads the
		// transcript for what was published and tells clients.
		if params.Agent == "claude" && in.Event == "PostToolUse" && in.ToolName == "Artifact" {
			params.Tool = in.ToolName
		}
		// Every hook a subagent fires names it; only these two are about it.
		if in.Event == "SubagentStart" || in.Event == "SubagentStop" {
			params.AgentID, params.AgentType, params.TaskDescription = in.AgentID, in.AgentType, in.TaskDescription
		}
	default:
		return
	}

	done := make(chan struct{})
	go func() {
		defer close(done)
		c, err := client.Dial(sock, "conch-hook")
		if err != nil {
			return
		}
		defer c.Close()
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = c.Call(ctx, proto.MethodAgentReport, params, nil)
	}()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
	}
}

func agentSetup(args []string) error {
	fs := flag.NewFlagSet("agent setup", flag.ContinueOnError)
	agent := fs.String("agent", "", "only this agent (claude, codex, gemini, opencode)")
	copyFiles := fs.Bool("copy", false, "copy missing local files from the main checkout first")
	asJSON := fs.Bool("json", false, "print JSON")
	if err := fs.Parse(args); err != nil {
		return err
	}
	dir := "."
	if fs.NArg() > 0 {
		dir = fs.Arg(0)
	}
	if machineFlag == "" {
		if abs, err := filepath.Abs(dir); err == nil {
			dir = abs
		}
	}
	c, err := connect(true)
	if err != nil {
		return err
	}
	defer c.Close()
	params := proto.AgentSetupParams{Dir: dir, Agent: *agent}
	var res proto.AgentSetupResult
	if err := call(c, proto.MethodAgentSetup, params, &res); err != nil {
		return err
	}
	if *copyFiles {
		if res.Main == "" {
			return fmt.Errorf("%s is not a linked worktree of a project", res.Dir)
		}
		var cr proto.WorktreeFilesResult
		if err := call(c, proto.MethodWorktreeFiles, proto.WorktreeFilesParams{ProjectID: res.ProjectID, Path: res.Worktree}, &cr); err != nil {
			return err
		}
		for _, f := range cr.Copied {
			fmt.Printf("copied %s\n", f)
		}
		res = proto.AgentSetupResult{}
		if err := call(c, proto.MethodAgentSetup, params, &res); err != nil {
			return err
		}
	}
	if *asJSON {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(res)
	}
	printSetup(os.Stdout, res)
	return nil
}

// agentSync gives the other agents the setup one of them has in a
// checkout. It shows what it would do and changes nothing without -apply,
// and -undo puts a sync back.
func agentSync(args []string) error {
	fs := flag.NewFlagSet("agent sync", flag.ContinueOnError)
	from := fs.String("from", "claude", "the agent whose setup to copy")
	to := fs.String("to", "", "only these agents, comma separated")
	apply := fs.Bool("apply", false, "write the changes (without it, only says what it would do)")
	undo := fs.Bool("undo", false, "put back a sync; -stamp names which, else the last one")
	stamp := fs.String("stamp", "", "which sync to undo")
	user := fs.Bool("user", false, "your own setup (~/.claude and the rest) rather than this checkout's")
	if err := fs.Parse(args); err != nil {
		return err
	}
	dir := "."
	if fs.NArg() > 1 {
		return errors.New("usage: conch agent sync [-user] [-from NAME] [-to NAMES] [-apply] [-undo [-stamp S]] [DIR]")
	}
	if fs.NArg() == 1 {
		dir = fs.Arg(0)
	}
	if machineFlag == "" {
		if abs, err := filepath.Abs(dir); err == nil {
			dir = abs
		}
	}
	c, err := connect(true)
	if err != nil {
		return err
	}
	defer c.Close()
	want := []string{proto.CapAgentSync}
	if *user {
		want = append(want, proto.CapAgentSyncUser)
	}
	if missing := c.MissingCapabilities(want); len(missing) > 0 {
		return fmt.Errorf("the server on this machine is too old to sync agent setup (needs %s); reload it with conch update", missing[0])
	}
	var names []string
	for _, n := range strings.Split(*to, ",") {
		if n = strings.TrimSpace(n); n != "" {
			names = append(names, n)
		}
	}
	params := proto.AgentSyncParams{Dir: dir, From: *from, To: names, Apply: *apply, Undo: *undo, Stamp: *stamp, User: *user}
	var res proto.AgentSyncResult
	if err := call(c, proto.MethodAgentSync, params, &res); err != nil {
		return err
	}
	printSync(os.Stdout, res, *apply || *undo)
	return nil
}

func printSync(w io.Writer, res proto.AgentSyncResult, wrote bool) {
	printSyncWith(w, res, wrote, "", "conch agent sync -undo")
}

// printSyncWith prints a plan or its outcome; again is the command that
// applies a plan ("" says to run it with -apply), undo the one that puts
// an apply back.
func printSyncWith(w io.Writer, res proto.AgentSyncResult, wrote bool, again, undo string) {
	switch {
	case res.Undone:
		fmt.Fprintf(w, "%s · put sync %s back\n", res.Dir, res.Undo)
	default:
		fmt.Fprintf(w, "%s · %s → %s\n", res.Dir, res.From, strings.Join(res.To, ", "))
	}
	for _, n := range res.Notes {
		fmt.Fprintf(w, "  %s\n", n)
	}
	tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	n := 0
	for _, c := range res.Changes {
		mark := " "
		switch {
		case c.Error != "":
			mark = "!"
		case c.Done:
			mark = "✓"
		}
		if c.Action != proto.SyncSame && c.Action != proto.SyncSkip {
			n++
		}
		detail := c.Detail
		if c.Error != "" {
			detail = c.Error
		}
		// Where it goes is the point, especially in your home, so the path
		// is a column of its own unless it is the name again.
		where := c.Path
		if where == c.Name {
			where = ""
		}
		fmt.Fprintf(tw, "%s %s\t%s\t%s\t%s\t%s\t%s\n", mark, c.Agent, c.Kind, c.Name, c.Action, where, detail)
	}
	tw.Flush()
	switch {
	case res.Undone:
	case n == 0:
		fmt.Fprintln(w, "\nnothing to do: every agent already has it")
	case !wrote && again != "":
		fmt.Fprintf(w, "\n%d change%s; %s makes them\n", n, map[bool]string{true: "", false: "s"}[n == 1], again)
	case !wrote:
		fmt.Fprintf(w, "\n%d change%s; run it again with -apply to make them\n", n, map[bool]string{true: "", false: "s"}[n == 1])
	case res.Undo != "":
		fmt.Fprintf(w, "\nundo with: %s -stamp %s\n", undo, res.Undo)
	}
}

func printSetup(w io.Writer, res proto.AgentSetupResult) {
	fmt.Fprintf(w, "%s\n", res.Dir)
	if res.Main != "" {
		fmt.Fprintf(w, "worktree of %s\n", res.Main)
		if len(res.LocalFiles) > 0 {
			fmt.Fprintln(w, "\nLocal files (from the main checkout)")
			for _, f := range res.LocalFiles {
				fmt.Fprintf(w, "  %-8s %s\n", f.State, f.Path)
			}
		}
	}
	for _, a := range res.Agents {
		fmt.Fprintf(w, "\n== %s ==\n", a.Label)
		for _, n := range a.Notes {
			fmt.Fprintf(w, "  ! %s\n", n)
		}
		for _, g := range a.Groups {
			fmt.Fprintf(w, "  %s\n", g.Title)
			for _, it := range g.Items {
				mark := " "
				if it.Missing {
					mark = "✗"
				}
				line := fmt.Sprintf("   %s %-28s %-9s", mark, it.Name, it.Scope)
				if it.Detail != "" {
					line += " " + it.Detail
				}
				if it.Missing {
					line += " (only in the main checkout)"
				}
				fmt.Fprintln(w, strings.TrimRight(line, " "))
			}
		}
	}
}

// agentSkill installs conch's skill where the agents on the machine read
// the person's skills, so an agent in a conch pane knows how to start,
// prompt and read another. Like sync, it only says what it would do
// without -apply.
func agentSkill(args []string) error {
	fs := flag.NewFlagSet("agent skill", flag.ContinueOnError)
	agents := fs.String("agent", "", "only these agents, separated by commas (default: all)")
	skills := fs.String("skill", "", "only these of conch's skills, separated by commas: conch, conch-team, conch-review, conch-ship, conch-factory, conch-autopilot, conch-qa, conch-cicd, conch-setup, conch-status, conch-manage (default: all)")
	remove := fs.Bool("remove", false, "take conch's skill away again")
	apply := fs.Bool("apply", false, "write the changes; without it, only say what they would be")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return errors.New("usage: conch agent skill [-skill NAMES] [-agent NAMES] [-remove] [-apply]")
	}
	c, err := connect(true)
	if err != nil {
		return err
	}
	defer c.Close()
	if len(c.MissingCapabilities([]string{proto.CapAgentSkill})) > 0 {
		return errors.New("the conch server there predates `conch agent skill`; reload it with `conch server reload`")
	}
	picked := splitAgents(*skills)
	// An older server would take no notice of -skill and install them all.
	if len(picked) > 0 && len(c.MissingCapabilities([]string{proto.CapAgentSkillPick})) > 0 {
		return errors.New("the conch server there installs conch's skills only all together; reload it with `conch server reload` to pick some")
	}
	var res proto.AgentSkillResult
	if err := call(c, proto.MethodAgentSkill, proto.AgentSkillParams{Agents: splitAgents(*agents), Skills: picked, Remove: *remove, Apply: *apply}, &res); err != nil {
		return err
	}
	tw := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
	pending, failed := 0, 0
	for _, ch := range res.Changes {
		note := strings.Join(ch.Agents, ", ")
		if ch.Detail != "" {
			note += " — " + ch.Detail
		}
		if ch.Error != "" {
			note += " — failed: " + ch.Error
			failed++
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\n", ch.Action, ch.Path, note)
		if ch.Action == proto.SyncCreate || ch.Action == proto.SyncUpdate || ch.Action == proto.SyncRemove {
			pending++
		}
	}
	tw.Flush()
	switch {
	case failed > 0:
		return fmt.Errorf("%d of %d could not be written", failed, len(res.Changes))
	case pending > 0 && !res.Applied:
		fmt.Println("run again with -apply to write it")
	}
	return nil
}

// answerPermission asks the server whether a rule answers a permission
// request and, when one does, writes Claude Code's decision for its hook
// to out. It reports whether it answered; anything going wrong — no
// server, an old one, a slow one — answers nothing, and the agent asks the
// person as it always has.
func answerPermission(sock, paneID, tool, subject string, out io.Writer) bool {
	c, err := client.Dial(sock, "conch-hook")
	if err != nil {
		return false
	}
	defer c.Close()
	if len(c.MissingCapabilities([]string{proto.CapPermissionRules})) > 0 {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	var ans proto.PermissionAnswer
	ask := proto.PermissionAsk{ID: paneID, Agent: "claude", Tool: tool, Subject: subject}
	if err := c.Call(ctx, proto.MethodAgentPermission, ask, &ans); err != nil || ans.DryRun || ans.Decision == "" {
		return false
	}
	decision := map[string]any{"behavior": ans.Decision}
	if ans.Decision == proto.PermissionDeny {
		decision["message"] = "conch refused this by the rule " + ans.Rule + " (in config.toml); ask the person if it is needed"
	}
	_ = json.NewEncoder(out).Encode(map[string]any{
		"hookSpecificOutput": map[string]any{"hookEventName": "PermissionRequest", "decision": decision},
	})
	return true
}

// permissionSubject is what a tool acts on, as a rule matches it: the
// command, the file (relative to the agent's folder when it is inside),
// the URL — or the input itself, cut short, for a tool conch doesn't know.
func permissionSubject(tool string, input json.RawMessage, cwd string) string {
	var in map[string]any
	_ = json.Unmarshal(input, &in)
	str := func(k string) string { v, _ := in[k].(string); return v }
	switch tool {
	case "Bash":
		return str("command")
	case "Edit", "MultiEdit", "Write", "Read", "NotebookEdit":
		path := str("file_path")
		if path == "" {
			path = str("notebook_path")
		}
		if cwd != "" {
			if rel, err := filepath.Rel(cwd, path); err == nil && !strings.HasPrefix(rel, "..") {
				return rel
			}
		}
		return path
	case "WebFetch":
		return str("url")
	case "WebSearch":
		return str("query")
	}
	s := strings.TrimSpace(string(input))
	if len(s) > 300 {
		s = s[:300]
	}
	return s
}

// printSkill prints one of conch's skills — conch's own without a name —
// or with -list their names, a line each.
func printSkill(args []string) error {
	switch {
	case len(args) == 0:
		os.Stdout.Write(agentsetup.Skill)
		return nil
	case len(args) == 1 && args[0] == "-list":
		for _, sk := range agentsetup.Skills {
			fmt.Println(sk.Name)
		}
		return nil
	case len(args) == 1 && !strings.HasPrefix(args[0], "-"):
		sk, ok := agentsetup.BundledSkillNamed(args[0])
		if !ok {
			var names []string
			for _, s := range agentsetup.Skills {
				names = append(names, s.Name)
			}
			return fmt.Errorf("conch has no skill called %s; it has %s", args[0], strings.Join(names, ", "))
		}
		os.Stdout.Write(sk.Body)
		return nil
	}
	return errors.New("usage: conch skill [-list | NAME]")
}
