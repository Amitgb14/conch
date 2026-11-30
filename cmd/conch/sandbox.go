package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"text/tabwriter"
	"time"

	"github.com/Amitgb14/conch/internal/client"
	"github.com/Amitgb14/conch/internal/config"
	"github.com/Amitgb14/conch/internal/integration"
	"github.com/Amitgb14/conch/internal/proto"
	"github.com/Amitgb14/conch/internal/remote"
	"github.com/Amitgb14/conch/internal/sandbox"
	"github.com/Amitgb14/conch/internal/sshkey"
)

// sandboxProvider is the provider a command works with. Every command but
// stats must name one: there is no default, since a provider the user
// never chose could bill an account they didn't mean, and a sandbox named
// under the wrong provider is refused rather than quietly taken from its
// machine.
var sandboxProvider string

// takeProvider pulls -provider NAME out of the arguments before the
// subcommand sees them, so it can be given in front of any of them.
func takeProvider(args []string) ([]string, error) {
	sandboxProvider = "" // each command starts clean
	out := make([]string, 0, len(args))
	for i := 0; i < len(args); i++ {
		name := ""
		switch {
		case args[i] == "-provider" || args[i] == "--provider":
			if i+1 >= len(args) {
				return nil, errors.New("-provider needs a name, e.g. -provider boat")
			}
			name = args[i+1]
			i++
		case strings.HasPrefix(args[i], "-provider="):
			name = strings.TrimPrefix(args[i], "-provider=")
		case strings.HasPrefix(args[i], "--provider="):
			name = strings.TrimPrefix(args[i], "--provider=")
		default:
			out = append(out, args[i])
			continue
		}
		if why, gone := sandbox.Dropped(name); gone {
			return nil, errors.New(why)
		}
		if !sandbox.Known(name) {
			return nil, fmt.Errorf("unknown sandbox provider %q; %s", name, installedWords())
		}
		sandboxProvider = name
	}
	return out, nil
}

// sandboxWait bounds creating or starting a sandbox and setting conch up
// in it; tests shorten it.
var sandboxWait = 10 * time.Minute

func runSandbox(args []string) error {
	args, err := takeProvider(args)
	if err != nil {
		return err
	}
	if len(args) == 0 {
		args = []string{"ls"}
	}
	if args[0] == "stats" {
		return sandboxStats(args[1:])
	}
	if args[0] == "providers" {
		return sandboxProviders(args[1:])
	}
	if args[0] == "adapt" {
		return sandboxAdapt(args[1:])
	}
	if args[0] == "provider" {
		return sandboxProviderCmd(args[1:])
	}
	if sandboxProvider == "" {
		return errNoProvider()
	}
	if err := sandboxCan(sandboxProvider, args[0]); err != nil {
		return err
	}
	switch args[0] {
	case "create", "new":
		return sandboxCreate(args[1:])
	case "add", "adopt":
		return sandboxAdd(args[1:])
	case "ls", "list":
		return sandboxList()
	case "start":
		return sandboxStart(args[1:])
	case "stop":
		return sandboxStop(args[1:])
	case "rm", "remove", "delete":
		return sandboxRemove(args[1:])
	case "url", "preview":
		return sandboxURL(args[1:])
	case "snapshot":
		return sandboxSnapshot(args[1:])
	case "snapshots":
		return sandboxSnapshots(args[1:])
	case "usage", "cost":
		return sandboxUsage(args[1:])
	case "settings":
		return sandboxSettings(args[1:])
	case "ssh", "shell", "exec":
		return sandboxShell(args[1:])
	}
	return unknownSubcommand("sandbox", args[0])
}

// verbOps are the operation each verb needs of a provider, as the
// registry names them.
var verbOps = map[string]string{
	"create": "create", "new": "create", "start": "start", "stop": "stop", "rm": "delete", "remove": "delete", "delete": "delete",
	"url": "preview", "preview": "preview", "snapshot": "snapshot_save", "snapshots": "snapshot_list", "usage": "usage", "cost": "usage",
}

// sandboxCan refuses a verb the provider cannot do, by what it says it
// can (sandbox.CapabilitiesOf); one that says nothing is left to its file.
func sandboxCan(provider, verb string) error {
	op, ok := verbOps[verb]
	if !ok {
		return nil
	}
	if c := sandbox.CapabilitiesOf(provider); !c.Can(op) {
		return fmt.Errorf("%s cannot %s: its file has no %s", sandbox.ProviderLabel(provider), verbWords[op], op)
	}
	return nil
}

var verbWords = map[string]string{
	"create": "make sandboxes", "start": "start a sandbox", "stop": "stop a sandbox", "delete": "delete a sandbox",
	"preview": "give a link to a port", "snapshot_save": "keep snapshots", "snapshot_list": "list snapshots", "usage": "say what a sandbox has cost",
}

// names collects a repeated flag.
type names []string

func (n *names) String() string     { return strings.Join(*n, ",") }
func (n *names) Set(v string) error { *n = append(*n, v); return nil }

// errNoProvider asks for the provider every command but stats needs.
func errNoProvider() error {
	return fmt.Errorf("which provider? give -provider NAME (%s), e.g. conch sandbox -provider daytona ls; conch sandbox stats shows them all",
		installedWords())
}

// installedWords names the providers installed here, or says how to get one.
func installedWords() string {
	if names := sandbox.Names(); len(names) > 0 {
		return "installed: " + strings.Join(names, ", ")
	}
	return "none is installed: conch sandbox provider search lists the registry's"
}

// sandboxCmd is a conch sandbox command line to suggest, with the provider
// it needs.
func sandboxCmd(provider, rest string) string {
	return "conch sandbox -provider " + provider + " " + rest
}

// wrongProvider refuses a sandbox named under a provider that isn't its own.
func wrongProvider(ref, provider string) error {
	return fmt.Errorf("%s is a %s sandbox, not %s: give -provider %s",
		ref, sandbox.ProviderLabel(provider), sandbox.ProviderLabel(sandboxProvider), provider)
}

func openSandboxes() (sandbox.Provider, error) {
	if sandboxProvider == "" {
		return nil, errNoProvider()
	}
	p, err := remote.OpenProvider(sandboxProvider)
	if err != nil {
		return nil, err
	}
	return p, p.Check()
}

func sandboxCreate(args []string) error {
	fs := flag.NewFlagSet("sandbox create", flag.ContinueOnError)
	label := fs.String("label", "", "name shown in the sidebar (default: sandbox-ID)")
	snapshot := fs.String("snapshot", "", "snapshot or image to start from (default: config.toml's image, or the provider's)")
	image := fs.String("image", "", "the same as -snapshot")
	region := fs.String("region", "", "where it runs, one the provider's file offers (default: config.toml's region)")
	size := fs.String("size", "", "a named size, for a provider whose machines come in them")
	template := fs.String("template", "", "what to make it from, for a provider whose file offers templates (default: config.toml's)")
	cpu := fs.Int("cpu", 0, "vCPUs (default: the snapshot's)")
	memory := fs.Int("memory", 0, "memory in GiB")
	disk := fs.Int("disk", 0, "disk in GiB")
	yes := fs.Bool("yes", false, "delete the sandbox without asking if setting it up fails")
	keep := fs.Bool("keep", false, "keep the sandbox without asking if setting it up fails")
	progressFile := fs.String("progress", "", "also write each step to this file, a JSON object a line (for Conch.app)")
	var env names
	fs.Var(&env, "env", "pass this environment variable in (repeat for more)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return errors.New("usage: conch sandbox -provider P create [-label L] [-snapshot S] [-cpu N] [-memory GiB] [-disk GiB] [-env NAME]... [-yes | -keep] [-progress FILE]")
	}
	if *cpu < 0 || *memory < 0 || *disk < 0 {
		return errors.New("-cpu, -memory and -disk can't be negative")
	}
	if *yes && *keep {
		return errors.New("give -yes or -keep, not both: one deletes a sandbox that fails, the other keeps it")
	}
	pl, err := openProgress(*progressFile)
	if err != nil {
		return err
	}
	stepLog = pl
	defer func() { stepLog = nil; pl.close() }()
	ctx, cancel := context.WithTimeout(context.Background(), sandboxWait)
	defer cancel()
	if *image != "" && *snapshot != "" && *image != *snapshot {
		return errors.New("give -image or -snapshot, not both: they are the same")
	}
	saved, sb, c, err := makeSandbox(ctx, *label, sandbox.Spec{Snapshot: firstSetStr(*image, *snapshot), Region: *region, Size: *size, Template: *template,
		CPU: *cpu, Memory: *memory, Disk: *disk}, env, *yes, *keep)
	if err != nil {
		return err
	}
	defer c.Close()
	stepLog.ready(saved.ID, saved.Label)
	fmt.Printf("added %s (%s): %s sandbox %s, server pid %d on %s\n", saved.ID, saved.Label, sandboxProvider, sb.ID, c.Server.PID, c.Server.Hostname)
	return nil
}

// makeSandbox creates a sandbox with the provider sandboxProvider names,
// installs conch there and saves it as a machine, returning a connection to
// its server that lives as long as ctx. A sandbox whose setting up fails is
// offered for deletion (or deleted, with yes): it costs while it runs.
func makeSandbox(ctx context.Context, label string, spec sandbox.Spec, env []string, yes, keep bool) (remote.Machine, sandbox.Sandbox, *client.Client, error) {
	fail := func(sb sandbox.Sandbox, err error, kept bool) (remote.Machine, sandbox.Sandbox, *client.Client, error) {
		stepLog.failed(err, kept)
		return remote.Machine{}, sb, nil, err
	}
	cfg, err := config.Load()
	if err != nil {
		return fail(sandbox.Sandbox{}, err, false)
	}
	pc := cfg.Sandbox.Of(sandboxProvider)
	vars, err := sandbox.EnvFrom(append(append([]string{}, pc.Env...), env...))
	if err != nil {
		return fail(sandbox.Sandbox{}, err, false)
	}
	p, err := openSandboxes()
	if err != nil {
		return fail(sandbox.Sandbox{}, err, false)
	}
	what := "Creating a " + sandbox.ProviderLabel(sandboxProvider) + " sandbox"
	fmt.Fprintln(os.Stderr, what+"…")
	stepLog.begin(stepCreate, what)
	spec.Env, spec.AutoStop = vars, pc.AutoStop
	sb, err := p.Create(ctx, spec)
	if err != nil {
		kept := false
		if sb.ID != "" {
			stepLog.sandbox(sb.ID)
			kept = !abandonSandbox(p, sb.ID, err, yes, keep)
		}
		return fail(sb, err, kept)
	}
	fmt.Fprintf(os.Stderr, "  sandbox %s started\n", sb.ID)
	stepLog.sandbox(sb.ID)
	saved, c, err := setUpSandboxMachine(ctx, label, sb.ID)
	if err != nil {
		err = refusedKey(p, err)
		kept := true
		if c == nil { // setting up failed, not saving
			kept = !abandonSandbox(p, sb.ID, err, yes, keep)
		}
		return fail(sb, err, kept)
	}
	return saved, sb, c, nil
}

// setUpSandboxMachine installs conch in a running sandbox and saves it as a
// machine, for create and add alike. A failure to save still returns the
// (closed) client, so the caller can tell it from a failure to set up.
func setUpSandboxMachine(ctx context.Context, label, id string) (remote.Machine, *client.Client, error) {
	m := remote.Machine{Label: strings.TrimSpace(label), Target: remote.SandboxTarget(sandboxProvider, id)}
	if m.Label == "" {
		m.Label = remote.DefaultSandboxLabel(id)
	}
	c, err := remote.SetUpSandbox(ctx, m, progress)
	if err != nil {
		return remote.Machine{}, nil, err
	}
	saved, err := remote.SaveMachine(m)
	if err != nil {
		c.Close()
		return remote.Machine{}, c, err
	}
	return saved, c, nil
}

// sandboxAdd makes a sandbox conch has no machine for one of conch's
// machines: started if it is stopped, conch installed, and saved. Only a
// sandbox the provider lists will do — what sandbox ls shows "with no
// machine here". Daytona and Devin list only what conch made (by its label
// or tag), and one of theirs added anyway would be listed as gone, with
// advice to rm it; a Devin session made by hand is somebody's work, which
// conch's wake message would interrupt. Nothing is deleted if setting up
// fails, since the sandbox and what is in it are somebody's own.
func sandboxAdd(args []string) error {
	fs := flag.NewFlagSet("sandbox add", flag.ContinueOnError)
	label := fs.String("label", "", "name shown in the sidebar (default: sandbox-ID)")
	progressFile := fs.String("progress", "", "also write each step to this file, a JSON object a line (for Conch.app)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return errors.New("usage: conch sandbox -provider P add [-label L] [-progress FILE] ID")
	}
	pl, err := openProgress(*progressFile)
	if err != nil {
		return err
	}
	stepLog = pl
	defer func() { stepLog = nil; pl.close() }()
	// Nothing is deleted here, so a failure always leaves it as it was.
	fail := func(err error) error { stepLog.failed(err, true); return err }
	m, id, err := resolveSandbox(fs.Arg(0))
	if err != nil {
		return fail(err)
	}
	if m != nil {
		return fail(fmt.Errorf("%s is already machine %s (%s)", id, m.ID, m.Label))
	}
	stepLog.sandbox(id)
	p, err := openSandboxes()
	if err != nil {
		return fail(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), sandboxWait)
	defer cancel()
	boxes, err := p.List(ctx)
	if err != nil {
		return fail(err)
	}
	listed := false
	for _, b := range boxes {
		listed = listed || b.ID == id
	}
	if !listed {
		return fail(fmt.Errorf("%s is no %s sandbox conch lists; %s shows the ones it can add",
			id, sandbox.ProviderLabel(sandboxProvider), sandboxCmd(sandboxProvider, "ls")))
	}
	// Start returns at once for one already running, and knows what else
	// a provider needs — an archived Devin session reports running.
	fmt.Fprintf(os.Stderr, "Starting %s…\n", id)
	stepLog.begin(stepCreate, "Starting "+id)
	if _, err := p.Start(ctx, id); err != nil {
		return fail(err)
	}
	saved, c, err := setUpSandboxMachine(ctx, *label, id)
	if err != nil {
		err = refusedKey(p, err)
		if c == nil {
			return fail(fmt.Errorf("%w (sandbox %s is left as it was)", err, id))
		}
		return fail(err)
	}
	defer c.Close()
	stepLog.ready(saved.ID, saved.Label)
	fmt.Printf("added %s (%s): %s sandbox %s, server pid %d on %s\n", saved.ID, saved.Label, sandboxProvider, id, c.Server.PID, c.Server.Hostname)
	// A sandbox is given its variables and idle timer when it is made, so
	// one conch did not make has neither — and conch cannot tell which.
	if cfg, err := config.Load(); err == nil {
		if pc := cfg.Sandbox.Of(sandboxProvider); len(pc.Env) > 0 || pc.AutoStop > 0 {
			fmt.Fprintf(os.Stderr, "  if conch did not make this sandbox, [sandbox.%s] env and auto_stop never reached it: they are given when one is made\n", sandboxProvider)
		}
	}
	return nil
}

// abandonSandbox offers to delete a sandbox whose setting up failed, since
// it costs for as long as it runs.
// refusedKey says in plain words that the provider's gateway refused the
// ssh key, and how to get it registered, when that is what failed. A
// provider whose gateway lets in only keys registered with the account
// (Tensorlake) fails setting up in ssh's own words — "never answered:
// Permission denied (publickey)", with advice about answering ssh prompts
// that does not help — and the sandbox it has just made is left running.
func refusedKey(p sandbox.Provider, err error) error {
	ak, ok := p.(sandbox.AccountKeyed)
	if !ok || !ak.AccountKey() || !strings.Contains(err.Error(), "Permission denied (publickey)") {
		return err
	}
	how := "register your public key with your account there"
	if n, ok := p.(sandbox.Noted); ok && n.Note() != "" {
		how = n.Note()
	}
	return fmt.Errorf("%s refused your ssh key, so conch could not log in to set the sandbox up. %s", sandbox.ProviderLabel(p.Name()), how)
}

// Why it failed is said first: asked before the reason, somebody answers
// without it, and the reason came after — in Conch.app, in a tab that
// closed as the command ended, so it was never seen at all.
// It reports whether the sandbox is gone. keep leaves it without asking:
// Conch.app asks itself, after showing why.
func abandonSandbox(p sandbox.Provider, id string, why error, yes, keep bool) bool {
	if why != nil {
		fmt.Fprintf(os.Stderr, "  failed: %v\n", why)
	}
	if keep || (!yes && !confirm(fmt.Sprintf("  Setting up sandbox %s failed. Delete it? [Y/n] ", id), true)) {
		fmt.Fprintf(os.Stderr, "  kept it; delete it with: %s\n", sandboxCmd(p.Name(), "rm "+id))
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	if err := p.Delete(ctx, id); err != nil && !errors.Is(err, sandbox.ErrNotFound) {
		fmt.Fprintf(os.Stderr, "  couldn't delete it (%v); try: %s\n", err, sandboxCmd(p.Name(), "rm "+id))
		return false
	}
	noteDeletedSandbox(p.Name(), id, time.Now())
	forgetSandboxHostKeys(p.Name(), id)
	fmt.Fprintf(os.Stderr, "  deleted sandbox %s\n", id)
	return true
}

func sandboxList() error {
	ms, err := remote.Machines()
	if err != nil {
		return err
	}
	p, err := openSandboxes()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	boxes, err := p.List(ctx)
	if err != nil {
		return err
	}
	byID := map[string]sandbox.Sandbox{}
	listed := map[string]bool{}
	for _, s := range boxes {
		byID[s.ID] = s
		listed[s.ID] = true
	}
	now := time.Now()
	deleting := deletedSandboxes(sandboxProvider, now)
	forgetDeleted(sandboxProvider, listed, now)
	tw := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "ID\tLABEL\tSANDBOX\tSTATE\tSIZE")
	gone := 0
	for _, m := range ms {
		provider, id, ok := remote.ParseSandboxTarget(m.Target)
		if !ok || provider != sandboxProvider {
			continue
		}
		s, found := byID[id]
		delete(byID, id)
		state := "gone" // deleted outside conch, or on its way out
		if found {
			state = string(s.State)
			if deleting[id] {
				state = "deleting"
			}
		} else {
			gone++
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", m.ID, m.Label, id, state, size(s))
	}
	// No machine here: a create that failed half-way, a machine removed
	// with conch machine rm, or — where a provider lists the whole account
	// — a sandbox somebody made themselves.
	stray := 0
	for _, s := range boxes {
		if _, left := byID[s.ID]; left {
			state := string(s.State)
			if deleting[s.ID] {
				state = "deleting" // conch deleted it; the provider has yet to finish
			} else {
				stray++
			}
			fmt.Fprintf(tw, "-\t-\t%s\t%s\t%s\n", s.ID, state, size(s))
		}
	}
	if err := tw.Flush(); err != nil {
		return err
	}
	if stray > 0 {
		fmt.Fprintf(os.Stderr, "\n%d with no machine here: made outside conch, or its machine was removed · %s makes one a machine, %s deletes one, and it costs until then\n",
			stray, sandboxCmd(sandboxProvider, "add ID"), sandboxCmd(sandboxProvider, "rm ID"))
	}
	if gone > 0 {
		// Deleted in Daytona's own interface, say: the machine is still
		// here, and nothing else says how to be rid of it.
		fmt.Fprintf(os.Stderr, "\n%d gone: deleted outside conch · %s removes what is left here\n", gone, sandboxCmd(sandboxProvider, "rm ID"))
	}
	return nil
}

// size is what a sandbox is, naming only what the provider reported: boat
// says nothing about disk, and "0 GiB disk" would read like a machine with
// none.
func size(s sandbox.Sandbox) string {
	var parts []string
	for _, part := range []struct {
		n    int
		unit string
	}{{s.CPU, "vCPU"}, {s.Memory, "GiB"}, {s.Disk, "GiB disk"}} {
		if part.n > 0 {
			parts = append(parts, fmt.Sprintf("%d %s", part.n, part.unit))
		}
	}
	if len(parts) == 0 {
		return "-"
	}
	return strings.Join(parts, ", ")
}

// resolveSandbox finds a sandbox by its machine's ID, label or target, or
// by the provider's own ID. m is nil when conch has no machine for it.
func resolveSandbox(ref string) (m *remote.Machine, id string, err error) {
	if ref == "" {
		return nil, "", errors.New("which sandbox?")
	}
	ms, err := remote.Machines()
	if err != nil {
		return nil, "", err
	}
	for i := range ms {
		// The provider's own ID names its machine too, so rm and stop
		// given one still find what conch keeps for it.
		if ms[i].ID != ref && ms[i].Label != ref && ms[i].Target != ref && ms[i].Target != remote.SandboxTarget(sandboxProvider, ref) {
			continue
		}
		provider, id, ok := remote.ParseSandboxTarget(ms[i].Target)
		if !ok {
			return nil, "", fmt.Errorf("%s is not a sandbox", ref)
		}
		if provider != sandboxProvider {
			return nil, "", wrongProvider(ref, provider)
		}
		return &ms[i], id, nil
	}
	if provider, id, ok := remote.ParseSandboxTarget(ref); ok {
		if provider != sandboxProvider {
			return nil, "", wrongProvider(ref, provider)
		}
		return nil, id, nil
	}
	if strings.ContainsAny(ref, "@/: ") {
		return nil, "", fmt.Errorf("no sandbox %q", ref)
	}
	return nil, ref, nil
}

func sandboxName(m *remote.Machine, id string) string {
	if m != nil {
		return m.Label
	}
	return id
}

func sandboxStart(args []string) error {
	if len(args) != 1 {
		return errors.New("usage: conch sandbox -provider P start ID")
	}
	m, id, err := resolveSandbox(args[0])
	if err != nil {
		return err
	}
	p, err := openSandboxes()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), sandboxWait)
	defer cancel()
	fmt.Fprintf(os.Stderr, "Starting %s…\n", sandboxName(m, id))
	if _, err := p.Start(ctx, id); err != nil {
		return err
	}
	fmt.Printf("%s started\n", sandboxName(m, id))
	return nil
}

func sandboxStop(args []string) error {
	fs := flag.NewFlagSet("sandbox stop", flag.ContinueOnError)
	yes := fs.Bool("y", false, "don't ask")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return errors.New("usage: conch sandbox -provider P stop [-y] ID")
	}
	m, id, err := resolveSandbox(fs.Arg(0))
	if err != nil {
		return err
	}
	p, err := openSandboxes()
	if err != nil {
		return err
	}
	name := sandboxName(m, id)
	if !*yes && !confirm(fmt.Sprintf("Stop %s? Its agents and terminals end; its files stay. [y/N] ", name), false) {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), sandboxWait)
	defer cancel()
	if err := p.Stop(ctx, id); err != nil {
		return err
	}
	fmt.Printf("%s stopped\n", name)
	return nil
}

// sandboxURL prints a link to a port inside a sandbox, and can open it.
func sandboxURL(args []string) error {
	fs := flag.NewFlagSet("sandbox url", flag.ContinueOnError)
	expires := fs.Duration("expires", time.Hour, "how long the link lasts (up to 24h)")
	open := fs.Bool("open", false, "open it in the browser as well")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 2 {
		return errors.New("usage: conch sandbox -provider P url [-expires 1h] [-open] ID PORT")
	}
	port, err := strconv.Atoi(fs.Arg(1))
	if err != nil || port < 1 || port > 65535 {
		return fmt.Errorf("%q: give a port between 1 and 65535", fs.Arg(1))
	}
	m, id, err := resolveSandbox(fs.Arg(0))
	if err != nil {
		return err
	}
	p, err := openSandboxes()
	if err != nil {
		return err
	}
	pv, ok := sandbox.As[sandbox.Previewer](p)
	if !ok {
		return fmt.Errorf("%s cannot give a link to a port", sandboxProvider)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	url, err := pv.PreviewURL(ctx, id, port, *expires)
	if err != nil {
		return err
	}
	fmt.Println(url)
	if *open {
		// Anyone with the link can reach that port, so say so once.
		fmt.Fprintf(os.Stderr, "opening %s · the link works for anyone until it expires\n", sandboxName(m, id))
		return openInBrowser(url)
	}
	return nil
}

// snapshotter is the provider's snapshot side, or an error saying it has
// none.
func snapshotter() (sandbox.Snapshotter, error) {
	p, err := openSandboxes()
	if err != nil {
		return nil, err
	}
	sn, ok := sandbox.As[sandbox.Snapshotter](p)
	if !ok {
		return nil, fmt.Errorf("%s cannot keep snapshots", sandboxProvider)
	}
	return sn, nil
}

// sandboxSnapshot keeps a sandbox as it stands, to make others from.
func sandboxSnapshot(args []string) error {
	fs := flag.NewFlagSet("sandbox snapshot", flag.ContinueOnError)
	name := fs.String("name", "", "what to call it (default: the sandbox's label and the date)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return errors.New("usage: conch sandbox -provider P snapshot [-name N] ID")
	}
	m, id, err := resolveSandbox(fs.Arg(0))
	if err != nil {
		return err
	}
	sn, err := snapshotter()
	if err != nil {
		return err
	}
	label := *name
	if label == "" {
		who := id
		if m != nil {
			who = m.Label
		}
		label = fmt.Sprintf("%s-%s", who, time.Now().Format("2006-01-02-1504"))
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	if err := sn.Snapshot(ctx, id, label); err != nil {
		return err
	}
	fmt.Printf("keeping %s as %s\n", sandboxName(m, id), label)
	fmt.Fprintf(os.Stderr, "it takes a few minutes to become usable · %s makes one from it\n", sandboxCmd(sandboxProvider, "create -snapshot "+label))
	return nil
}

// sandboxSnapshots lists what has been kept, and removes one.
func sandboxSnapshots(args []string) error {
	fs := flag.NewFlagSet("sandbox snapshots", flag.ContinueOnError)
	rm := fs.String("rm", "", "forget this one instead of listing")
	yes := fs.Bool("y", false, "don't ask before forgetting")
	if err := fs.Parse(args); err != nil {
		return err
	}
	sn, err := snapshotter()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	if *rm != "" {
		if !*yes && !confirm(fmt.Sprintf("Forget snapshot %s? Sandboxes already made from it are not touched. [y/N] ", *rm), false) {
			return nil
		}
		if err := sn.ForgetSnapshot(ctx, *rm); err != nil {
			return err
		}
		fmt.Printf("forgot %s\n", *rm)
		return nil
	}
	list, err := sn.Snapshots(ctx)
	if err != nil {
		return err
	}
	if len(list) == 0 {
		fmt.Fprintln(os.Stderr, "no snapshots · "+sandboxCmd(sandboxProvider, "snapshot ID")+" keeps one")
		return nil
	}
	tw := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "NAME\tSTATE\tSIZE\tKEPT")
	for _, s := range list {
		kept := "-"
		if !s.Created.IsZero() {
			kept = s.Created.Local().Format("2006-01-02 15:04")
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", s.Name, firstNonEmptyStr(s.State, "-"), firstNonEmptyStr(s.Size, "-"), kept)
	}
	return tw.Flush()
}

// periodWhat says what the sandbox was doing for a billed period, naming
// only what the provider reported: one that charges for machine time alone
// says nothing about disk.
func periodWhat(p sandbox.UsagePeriod) string {
	var parts []string
	for _, part := range []struct {
		n    int
		unit string
	}{{p.CPU, "vCPU"}, {p.MemGiB, "GiB"}, {p.DiskGiB, "GiB disk"}} {
		if part.n > 0 {
			parts = append(parts, fmt.Sprintf("%d %s", part.n, part.unit))
		}
	}
	state := "stopped"
	if p.Running() {
		state = "running"
	}
	if len(parts) == 0 {
		return state
	}
	return state + ", " + strings.Join(parts, ", ")
}

// openInBrowser hands a link to the desktop. A variable so tests can check
// what would open without a window appearing on whoever runs them.
var openInBrowser = func(url string) error {
	tool := "xdg-open"
	if runtime.GOOS == "darwin" {
		tool = "open"
	}
	return exec.Command(tool, url).Start()
}

// sandboxUsage prints what a sandbox has cost, and where it went.
func sandboxUsage(args []string) error {
	fs := flag.NewFlagSet("sandbox usage", flag.ContinueOnError)
	since := fs.Duration("since", 30*24*time.Hour, "how far back to ask")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return errors.New("usage: conch sandbox -provider P usage [-since 720h] ID")
	}
	m, id, err := resolveSandbox(fs.Arg(0))
	if err != nil {
		return err
	}
	p, err := openSandboxes()
	if err != nil {
		return err
	}
	metered, ok := sandbox.As[sandbox.Metered](p)
	if !ok {
		return fmt.Errorf("%s does not say what a sandbox has cost", sandboxProvider)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	now := time.Now()
	u, err := metered.Usage(ctx, id, now.Add(-*since), now)
	if err != nil {
		return err
	}
	if !u.Known || len(u.Periods) == 0 {
		fmt.Fprintf(os.Stderr, "%s has nothing to report for %s yet; its figures settle hours behind\n",
			sandboxProvider, sandboxName(m, id))
		return nil
	}
	tw := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "FROM\tFOR\tCOST\tWHAT")
	for _, pd := range u.Periods {
		fmt.Fprintf(tw, "%s\t%s\t$%.6f\t%s\n", pd.From.Local().Format("2006-01-02 15:04"),
			pd.To.Sub(pd.From).Round(time.Second), pd.Cost, periodWhat(pd))
	}
	fmt.Fprintf(tw, "\t\t$%.6f\ttotal since %s\n", u.Cost, u.From.Local().Format("2006-01-02 15:04"))
	return tw.Flush()
}

func sandboxRemove(args []string) error {
	fs := flag.NewFlagSet("sandbox rm", flag.ContinueOnError)
	yes := fs.Bool("y", false, "don't ask")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return errors.New("usage: conch sandbox -provider P rm [-y] ID")
	}
	m, id, err := resolveSandbox(fs.Arg(0))
	if err != nil {
		return err
	}
	p, err := openSandboxes()
	if err != nil {
		return err
	}
	name := sandboxName(m, id)
	if !*yes {
		if m != nil {
			for _, line := range unsavedWork(*m) {
				fmt.Fprintf(os.Stderr, "  %s\n", line)
			}
		}
		if !confirm(fmt.Sprintf("Delete %s and everything in it? This can't be undone. [y/N] ", name), false) {
			return nil
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	switch err := p.Delete(ctx, id); {
	case errors.Is(err, sandbox.ErrNotFound):
		fmt.Fprintf(os.Stderr, "  %s was already gone from %s\n", name, sandbox.ProviderLabel(sandboxProvider))
	case err != nil:
		return err
	default:
		noteDeletedSandbox(sandboxProvider, id, time.Now())
	}
	forgetSandboxHostKeys(sandboxProvider, id)
	if m != nil {
		if err := remote.RemoveMachine(m.ID); err != nil {
			return err
		}
	}
	fmt.Printf("deleted %s\n", name)
	return nil
}

// unsavedWork lists what deleting the sandbox would lose: branches with
// commits no remote has, and uncommitted changes. It says so when it can't
// tell, rather than implying there is nothing.
func unsavedWork(m remote.Machine) []string {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	tr, err := remote.TransportFor(ctx, m.Label, m.Target, false)
	var stopped *remote.SandboxStoppedError
	switch {
	case errors.As(err, &stopped):
		return []string{fmt.Sprintf("%s is %s, so conch can't check it for work that isn't pushed", m.Label, stopped.State)}
	case err != nil:
		return []string{"couldn't check for work that isn't pushed: " + err.Error()}
	}
	c, err := remote.Connect(ctx, tr, remote.Options{})
	var outdated *remote.OutdatedServerError
	if err != nil && !errors.As(err, &outdated) {
		return []string{"couldn't check for work that isn't pushed: " + err.Error()}
	}
	defer c.Close()
	var list proto.ProjectList
	if err := c.Call(ctx, proto.MethodProjectList, nil, &list); err != nil {
		return []string{"couldn't check for work that isn't pushed: " + err.Error()}
	}
	return remote.UnsavedWork(list.Projects)
}

// exitStatus is a command run elsewhere that exited non-zero: its own
// output has said why, so main exits with its status and adds nothing.
type exitStatus int

func (e exitStatus) Error() string { return fmt.Sprintf("exit status %d", int(e)) }

// sandboxShellCommand builds the ssh for conch sandbox ssh; tests replace
// the ssh binary through $CONCH_SSH, not this.
var sandboxShellCommand = remote.SandboxShell

// sandboxShell opens a shell in a sandbox, or runs a command there, over
// the same fresh access conch itself connects with.
func sandboxShell(args []string) error {
	fs := flag.NewFlagSet("sandbox ssh", flag.ContinueOnError)
	tty := fs.Bool("t", false, "give the command a terminal, for one that draws a screen")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() < 1 {
		return errors.New("usage: conch sandbox -provider P ssh [-t] ID [COMMAND...]")
	}
	m, id, err := resolveSandbox(fs.Arg(0))
	if err != nil {
		return err
	}
	label, target := sandboxName(m, id), remote.SandboxTarget(sandboxProvider, id)
	if m != nil {
		target = m.Target
	}
	command := strings.Join(fs.Args()[1:], " ")
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	cmd, err := sandboxShellCommand(ctx, label, target, command, *tty)
	var stopped *remote.SandboxStoppedError
	if errors.As(err, &stopped) {
		return fmt.Errorf("%w; run: %s", err, sandboxCmd(sandboxProvider, "start "+fs.Arg(0)))
	}
	if err != nil {
		return err
	}
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	err = cmd.Run()
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() > 0 {
		return exitStatus(exit.ExitCode())
	}
	return err
}

// providerStats is what one provider said for conch sandbox stats.
type providerStats struct {
	name  string
	boxes []sandbox.Sandbox
	err   error // nil, or why it couldn't be asked
}

// sandboxStats lists every provider's sandboxes together, with a line per
// provider, so nothing running and costing hides behind a provider nobody
// thought to ask. -provider narrows it to one.
func sandboxStats(args []string) error {
	if len(args) != 0 {
		return errors.New("usage: conch sandbox stats [-provider P]")
	}
	ms, err := remote.Machines()
	if err != nil {
		return err
	}
	names := sandbox.Names()
	if sandboxProvider != "" {
		names = []string{sandboxProvider}
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	// Ask them all at once: one that hangs costs its own wait, not theirs.
	stats := make([]providerStats, len(names))
	var wg sync.WaitGroup
	for i, name := range names {
		wg.Add(1)
		go func() {
			defer wg.Done()
			stats[i] = providerStats{name: name}
			p, err := remote.OpenProvider(name)
			if err == nil {
				err = p.Check()
			}
			if err == nil {
				stats[i].boxes, err = p.List(ctx)
			}
			stats[i].err = err
		}()
	}
	wg.Wait()

	tw := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "PROVIDER\tID\tLABEL\tSANDBOX\tSTATE\tSIZE")
	var summary []string
	failed := 0
	for _, st := range stats {
		label := sandbox.ProviderLabel(st.name)
		byID := map[string]sandbox.Sandbox{}
		for _, s := range st.boxes {
			byID[s.ID] = s
		}
		states := map[string]int{}
		var order []string
		count := func(state string) {
			if states[state] == 0 {
				order = append(order, state)
			}
			states[state]++
		}
		cpu, mem := 0, 0
		machines := 0
		for _, m := range ms {
			provider, id, ok := remote.ParseSandboxTarget(m.Target)
			if !ok || provider != st.name {
				continue
			}
			machines++
			s, found := byID[id]
			delete(byID, id)
			state := "gone"
			switch {
			case st.err != nil:
				state = "?" // the provider couldn't be asked
			case found:
				state = string(s.State)
			}
			if st.err == nil {
				count(state)
			}
			if s.State == sandbox.StateStarted {
				cpu, mem = cpu+s.CPU, mem+s.Memory
			}
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\n", label, m.ID, m.Label, id, state, size(s))
		}
		stray := 0
		for _, s := range st.boxes {
			if _, left := byID[s.ID]; !left {
				continue
			}
			stray++
			count(string(s.State))
			if s.State == sandbox.StateStarted {
				cpu, mem = cpu+s.CPU, mem+s.Memory
			}
			fmt.Fprintf(tw, "%s\t-\t-\t%s\t%s\t%s\n", label, s.ID, s.State, size(s))
		}
		switch {
		case errors.Is(st.err, sandbox.ErrNotConfigured) && machines == 0:
			summary = append(summary, fmt.Sprintf("%s: not set up (%v)", label, st.err))
		case st.err != nil:
			failed++
			summary = append(summary, fmt.Sprintf("%s: couldn't ask it: %v", label, st.err))
		default:
			line := fmt.Sprintf("%s: %s", label, counted(machines+stray, "sandbox"))
			var parts []string
			for _, state := range order {
				parts = append(parts, fmt.Sprintf("%d %s", states[state], state))
			}
			if len(parts) > 0 {
				line += " · " + strings.Join(parts, ", ")
			}
			if cpu > 0 || mem > 0 {
				line += fmt.Sprintf(" · %d vCPU, %d GiB running", cpu, mem)
			}
			if stray > 0 {
				line += fmt.Sprintf(" · %d with no machine here", stray)
			}
			summary = append(summary, line)
		}
	}
	if err := tw.Flush(); err != nil {
		return err
	}
	fmt.Println()
	for _, line := range summary {
		fmt.Println(line)
	}
	if failed > 0 {
		return fmt.Errorf("%s of %d couldn't be asked", counted(failed, "provider"), len(stats))
	}
	return nil
}

// counted is n and what, made plural when n isn't one.
func counted(n int, what string) string {
	if n == 1 {
		return "1 " + what
	}
	if strings.HasSuffix(what, "x") {
		return fmt.Sprintf("%d %ses", n, what)
	}
	return fmt.Sprintf("%d %ss", n, what)
}

// providerJSON is one provider as `conch sandbox providers -json` gives it:
// what a window offering New sandbox… needs to draw its choice — whether
// it has its key (and if not, what is missing), and what goes where the
// snapshot does.
type providerJSON struct {
	Name  string `json:"name"`
	Label string `json:"label"`
	Ready bool   `json:"ready"`
	// Why is what is missing when it isn't ready: its API key, said as
	// the provider says it.
	Why string `json:"why,omitempty"`
	// Sizes are the named sizes its machines come in, smallest first; a
	// provider without them takes a snapshot and numbers.
	Sizes []string `json:"sizes,omitempty"`
	// Place is what its snapshot field takes instead, for one that places
	// its machines rather than sizing them.
	// Note is what it says before a sandbox is made: a cost or a limit.
	Note string `json:"note,omitempty"`
	// Adapted is a provider described by a file of the person's rather
	// than built in, and File is where that file is.
	Adapted bool   `json:"adapted,omitempty"`
	File    string `json:"file,omitempty"`
	// Capabilities are what it can do (sandbox.CapabilitiesOf): the
	// sandbox menus offer only those.
	Capabilities *integration.Capabilities `json:"capabilities,omitempty"`
}

// sandboxProviders lists the providers conch offers for making a sandbox
// (sandbox.Offered), and whether each is set up here. Conch.app's New
// Sandbox sheet and its Sandboxes settings are drawn from it.
func sandboxProviders(args []string) error {
	asJSON := len(args) == 1 && args[0] == "-json"
	if len(args) > 0 && !asJSON {
		return errors.New("usage: conch sandbox providers [-json]")
	}
	out := []providerJSON{}
	installed, _ := sandbox.ReadInstalled()
	for _, name := range sandbox.Offered() {
		// Adapted is a file of the person's own rather than one installed
		// from the registry: conch has no provider of its own.
		_, fromRegistry := installed[name]
		j := providerJSON{Name: name, Label: sandbox.ProviderLabel(name), Adapted: !fromRegistry, File: sandbox.ProviderFilePath(name),
			Capabilities: sandbox.CapabilitiesOf(name)}
		p, err := remote.OpenProvider(name)
		if err == nil {
			err = p.Check()
		}
		if err != nil {
			j.Why = strings.TrimPrefix(err.Error(), sandbox.ErrNotConfigured.Error()+": ")
		} else {
			j.Ready = true
		}
		if p != nil {
			if ns, ok := sandbox.As[sandbox.NamedSizes](p); ok {
				j.Sizes = ns.SizeNames()
			}
			if n, ok := p.(sandbox.Noted); ok {
				j.Note = n.Note()
			}
		}
		out = append(out, j)
	}
	if asJSON {
		b, err := json.Marshal(out)
		if err != nil {
			return err
		}
		fmt.Println(string(b))
		return nil
	}
	tw := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "PROVIDER\tNAME\tREADY")
	for _, j := range out {
		ready := "yes"
		if !j.Ready {
			ready = "no: " + j.Why
		}
		label := j.Label
		if j.Adapted {
			label += " (adapted)"
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\n", j.Name, label, ready)
	}
	return tw.Flush()
}

// forgetSandboxHostKeys drops a deleted sandbox's host keys from conch's
// file, saying so when it cannot: a line left behind names that sandbox
// alone, so it refuses no other, and the delete itself went through.
func forgetSandboxHostKeys(provider, id string) {
	if err := sshkey.ForgetSandbox(provider, id); err != nil {
		fmt.Fprintf(os.Stderr, "  couldn't forget its host key (%v): it is in %s\n", err, sshkey.KnownHosts())
	}
}
