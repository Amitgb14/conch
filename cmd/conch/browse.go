package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/Amitgb14/conch/internal/client"
	"github.com/Amitgb14/conch/internal/proto"
)

// What the person does in the window with a key or a menu — a browser
// beside an agent, a terminal split in, a saved conversation opened — an
// agent does from its pane with a command. The window is the person's, so
// each of these is a request the server carries to it (view.show,
// browser.open), placed beside the asking agent's own pane unless told
// otherwise.

// placement is -right, -down and -beside, shared by every command that
// puts something on screen.
type placement struct {
	right, down *bool
	beside      *string
}

func addPlacement(fs *flag.FlagSet) placement {
	return placement{
		right:  fs.Bool("right", false, "split it in to the right of -beside"),
		down:   fs.Bool("down", false, "split it in below -beside"),
		beside: fs.String("beside", "", "the pane to split beside (default: the pane this runs in)"),
	}
}

// asked says whether a direction was given at all.
func (p placement) asked() bool { return *p.right || *p.down || *p.beside != "" }

// resolve is the direction and the pane to put things beside: the one
// named, else the caller's own pane as this server sees it — none from
// outside a pane, or on another machine, where the window puts it beside
// whatever has the keyboard.
func (p placement) resolve(c *client.Client) (split, beside string, err error) {
	switch {
	case *p.right && *p.down:
		return "", "", errors.New("-right or -down, not both")
	case *p.right:
		split = "right"
	case *p.down:
		split = "down"
	case *p.beside != "":
		split = "right" // naming a pane to put it beside is asking for a split
	}
	if *p.beside != "" {
		beside, err = resolvePane(c, *p.beside)
		return split, beside, err
	}
	if split != "" && !onRemoteMachine() && len(c.MissingCapabilities([]string{proto.CapPaneScope})) == 0 {
		var who proto.CallerInfo
		if call(c, proto.MethodPaneCaller, nil, &who) == nil {
			beside = who.Pane
		}
	}
	return split, beside, nil
}

// showPane asks the window to put panes in front of the person, placed
// as asked. Said on stderr: what the window did, nothing here can know.
func showPane(c *client.Client, ids []string, name string, at placement) error {
	if len(c.MissingCapabilities([]string{proto.CapView})) > 0 {
		return errors.New("the server here predates `conch show`; reload it with `conch server reload`")
	}
	split, beside, err := at.resolve(c)
	if err != nil {
		return err
	}
	var res proto.ViewShowResult
	if err := call(c, proto.MethodViewShow, proto.ViewShowParams{Panes: ids, Name: name, Why: mcpWho(), Split: split, Beside: beside}, &res); err != nil {
		return err
	}
	what := "asked for " + strings.Join(res.Panes, " ")
	switch {
	case split != "" && beside != "":
		what += " " + split + " of " + beside
	case split != "":
		what += " " + split + " of the focused pane"
	case len(res.Panes) > 1:
		what += " side by side"
	}
	fmt.Fprintln(os.Stderr, what)
	return nil
}

const browseUsage = `usage:
  conch browse [-right | -down] [-beside ID] URL   open a page in Conch.app's browser
  conch browse -here URL                          load it in the browser beside this pane
  conch browse -in BROWSER URL                    load it in that browser (conch browse ls)
  conch browse ls [-json]                         the browsers Conch.app has open
  conch browse reload [BROWSER] | close [BROWSER] (default: the one beside this pane)`

func runBrowse(args []string) error {
	if len(args) > 0 {
		switch args[0] {
		case "ls", "list":
			return runBrowseList(args[1:])
		case "reload", "close":
			return runBrowseAct(args[0], args[1:])
		}
	}
	fs := flag.NewFlagSet("browse", flag.ContinueOnError)
	at := addPlacement(fs)
	here := fs.Bool("here", false, "load it in the browser beside this pane (or -beside), opening one to the right when there is none")
	in := fs.String("in", "", "load it in this browser, by its ID from conch browse ls")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 1 || (*here && *in != "") {
		return errors.New(browseUsage)
	}
	c, err := connect(false)
	if err != nil {
		return err
	}
	defer c.Close()
	if len(c.MissingCapabilities([]string{proto.CapBrowserOpen})) > 0 {
		return errors.New("the server here predates `conch browse`; reload it with `conch server reload`")
	}
	p := proto.BrowserOpenParams{URL: fs.Arg(0), Why: mcpWho()}
	if *here || *in != "" {
		if len(c.MissingCapabilities([]string{proto.CapBrowserList})) > 0 {
			return errors.New("the server here predates `conch browse -here`; reload it with `conch server reload`")
		}
		p.Action, p.Browser = "go", *in
		if *here && !*at.down {
			*at.right = true // nothing beside it to load in: one opens to the right
		}
	}
	if *in == "" {
		if p.Split, p.Beside, err = at.resolve(c); err != nil {
			return err
		}
	}
	var res proto.BrowserOpenResult
	if err := call(c, proto.MethodBrowserOpen, p, &res); err != nil {
		return err
	}
	url := strings.TrimSpace(fs.Arg(0))
	switch {
	case res.Browser != "":
		fmt.Fprintf(os.Stderr, "asked Conch.app to load %s in browser %s\n", url, res.Browser)
	case p.Split != "":
		fmt.Fprintf(os.Stderr, "asked Conch.app to open %s %s of %s\n", url, p.Split, firstNonEmpty(p.Beside, "the focused pane"))
	default:
		fmt.Fprintf(os.Stderr, "asked Conch.app to open %s in a tab of its own\n", url)
	}
	return nil
}

// browseClient connects to a server that can name browsers.
func browseClient() (*client.Client, error) {
	c, err := connect(false)
	if err != nil {
		return nil, err
	}
	if len(c.MissingCapabilities([]string{proto.CapBrowserList})) > 0 {
		c.Close()
		return nil, errors.New("the server here predates `conch browse ls`; reload it with `conch server reload`")
	}
	return c, nil
}

func runBrowseList(args []string) error {
	fs := flag.NewFlagSet("browse ls", flag.ContinueOnError)
	asJSON := fs.Bool("json", false, "print them as JSON")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return errors.New(browseUsage)
	}
	c, err := browseClient()
	if err != nil {
		return err
	}
	defer c.Close()
	var st proto.BrowserState
	if err := call(c, proto.MethodBrowserList, nil, &st); err != nil {
		return err
	}
	if *asJSON {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(st.Browsers)
	}
	if len(st.Browsers) == 0 {
		fmt.Println("no browser is open in Conch.app")
		return nil
	}
	w := tabwriter.NewWriter(os.Stdout, 0, 2, 2, ' ', 0)
	for _, b := range st.Browsers {
		mark := " "
		if b.Shown {
			mark = "*"
		}
		beside := "-"
		if len(b.Panes) > 0 {
			beside = "beside " + strings.Join(b.Panes, " ")
		}
		fmt.Fprintf(w, "%s %s\t%s\t%s\t%s\n", mark, b.ID, sessionLine(b.URL, 60), sessionLine(b.Title, 40), beside)
	}
	return w.Flush()
}

// runBrowseAct reloads or closes a browser: the one named, else the one
// beside the pane this runs in.
func runBrowseAct(action string, args []string) error {
	fs := flag.NewFlagSet("browse "+action, flag.ContinueOnError)
	beside := fs.String("beside", "", "the browser beside this pane (default: the pane this runs in)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() > 1 {
		return errors.New(browseUsage)
	}
	c, err := browseClient()
	if err != nil {
		return err
	}
	defer c.Close()
	p := proto.BrowserOpenParams{Action: action, Browser: fs.Arg(0), Why: mcpWho()}
	if p.Browser == "" {
		right := false
		at := placement{right: &right, down: new(bool), beside: beside}
		*at.right = true // only to be told the caller's pane
		if _, p.Beside, err = at.resolve(c); err != nil {
			return err
		}
		if p.Beside == "" {
			return errors.New("say which browser: conch browse ls lists them")
		}
	}
	var res proto.BrowserOpenResult
	if err := call(c, proto.MethodBrowserOpen, p, &res); err != nil {
		return err
	}
	fmt.Fprintf(os.Stderr, "asked Conch.app to %s browser %s\n", action, res.Browser)
	return nil
}

func firstNonEmpty(s ...string) string {
	for _, v := range s {
		if v != "" {
			return v
		}
	}
	return ""
}

const sessionUsage = `usage:
  conch session ls [-cwd DIR] [-agent A] [-n 20] [-json]
  conch session resume [-cwd DIR] [-agent A] [-show] [-right | -down] [-beside ID] ID`

// runSession lists the agents' saved conversations for a folder's project
// and opens one again — the Sessions view's rows and its enter.
func runSession(args []string) error {
	if len(args) == 0 {
		return errors.New(sessionUsage)
	}
	switch args[0] {
	case "ls", "list":
		return runSessionList(args[1:])
	case "resume", "open":
		return runSessionResume(args[1:])
	}
	return errors.New(sessionUsage)
}

// sessionsIn lists the sessions of the project DIR is in, one agent's
// when agent is given.
func sessionsIn(c *client.Client, dir, agent string) ([]proto.SessionInfo, error) {
	if dir == "" && !onRemoteMachine() {
		dir, _ = os.Getwd()
	}
	if dir != "" && !onRemoteMachine() {
		abs, err := filepath.Abs(dir)
		if err != nil {
			return nil, err
		}
		dir = abs
	}
	var list proto.SessionList
	if err := callFor(c, proto.MethodSessionList, proto.SessionListParams{Dir: dir}, &list, time.Minute); err != nil {
		return nil, err
	}
	out := list.Sessions[:0]
	for _, s := range list.Sessions {
		if agent == "" || s.Agent == agent {
			out = append(out, s)
		}
	}
	return out, nil
}

func runSessionList(args []string) error {
	fs := flag.NewFlagSet("session ls", flag.ContinueOnError)
	cwd := fs.String("cwd", "", "a folder of the project (default: current)")
	agent := fs.String("agent", "", "only this agent's")
	n := fs.Int("n", 20, "at most this many, newest first (0: all)")
	asJSON := fs.Bool("json", false, "print the sessions as JSON")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return errors.New(sessionUsage)
	}
	c, err := connect(false)
	if err != nil {
		return err
	}
	defer c.Close()
	list, err := sessionsIn(c, *cwd, *agent)
	if err != nil {
		return err
	}
	if *n > 0 && len(list) > *n {
		list = list[:*n]
	}
	if *asJSON {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(list)
	}
	if len(list) == 0 {
		fmt.Println("no saved sessions here")
		return nil
	}
	w := tabwriter.NewWriter(os.Stdout, 0, 2, 2, ' ', 0)
	for _, s := range list {
		open := ""
		if s.PaneID != "" {
			open = "open in " + s.PaneID
		}
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\n", s.Agent, firstNonEmpty(s.ID, "-"), s.Updated.Local().Format("Jan 2 15:04"), sessionLine(s.Title, 60), open)
	}
	return w.Flush()
}

// sessionLine is a title on one line, cut to max.
func sessionLine(s string, max int) string {
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > max {
		return string(r[:max-1]) + "…"
	}
	return s
}

// findSession is the session ID names: whole, or the start of one when
// only one session starts that way.
func findSession(list []proto.SessionInfo, id string) (proto.SessionInfo, error) {
	var found []proto.SessionInfo
	for _, s := range list {
		if s.ID == id {
			return s, nil
		}
		if s.ID != "" && strings.HasPrefix(s.ID, id) {
			found = append(found, s)
		}
	}
	switch len(found) {
	case 0:
		return proto.SessionInfo{}, fmt.Errorf("no session %s here; conch session ls lists them", id)
	case 1:
		return found[0], nil
	}
	return proto.SessionInfo{}, fmt.Errorf("%s is the start of %d sessions; give more of it", id, len(found))
}

func runSessionResume(args []string) error {
	fs := flag.NewFlagSet("session resume", flag.ContinueOnError)
	cwd := fs.String("cwd", "", "a folder of the project (default: current)")
	agent := fs.String("agent", "", "only this agent's")
	show := fs.Bool("show", false, "put it in front of the person")
	at := addPlacement(fs)
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 1 || fs.Arg(0) == "" {
		return errors.New(sessionUsage)
	}
	c, err := connect(true)
	if err != nil {
		return err
	}
	defer c.Close()
	list, err := sessionsIn(c, *cwd, *agent)
	if err != nil {
		return err
	}
	s, err := findSession(list, fs.Arg(0))
	if err != nil {
		return err
	}
	id := s.PaneID // open already: shown, not started twice
	if id == "" {
		var info proto.PaneInfo
		if err := callFor(c, proto.MethodSessionResume, proto.SessionRef{Agent: s.Agent, Account: s.Account, ID: s.ID, Dir: s.Dir, Cols: 120, Rows: 40}, &info, time.Minute); err != nil {
			return err
		}
		id = info.ID
	}
	fmt.Println(id)
	if *show || at.asked() {
		return showPane(c, []string{id}, "", at)
	}
	return nil
}
