package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Amitgb14/conch/internal/config"
	"github.com/Amitgb14/conch/internal/proto"
	"github.com/Amitgb14/conch/internal/remote"
	"github.com/Amitgb14/conch/internal/sandbox"
	"github.com/Amitgb14/conch/internal/sshkey"
)

// a4Daytona is Daytona's API as the sandbox commands use it: sandboxes
// change state at once, and ssh access names a fake gateway.
type a4Daytona struct {
	usage   string // the analytics reply; "" is a sensible default
	mu      sync.Mutex
	boxes   map[string]string // id → state
	created []map[string]any
	bodies  map[string][]byte
	calls   []string
	// createState is the state a new sandbox reports ("" is started).
	createState string
	// foreign are sandboxes made in Daytona's own interface: without
	// conch's label, so a list asking for it leaves them out.
	foreign map[string]bool
}

func newA4Daytona(t *testing.T) *a4Daytona {
	t.Helper()
	d := &a4Daytona{boxes: map[string]string{}, bodies: map[string][]byte{}}
	srv := httptest.NewServer(d)
	t.Cleanup(srv.Close)
	t.Setenv("DAYTONA_API_KEY", "k-test")
	installProviderFile(t, "daytona", srv.URL)
	return d
}

func (d *a4Daytona) state(id string) string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.boxes[id]
}

func (d *a4Daytona) set(id, state string) {
	d.mu.Lock()
	d.boxes[id] = state
	d.mu.Unlock()
}

func (d *a4Daytona) called() string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return strings.Join(d.calls, "\n")
}

// body is what a call was sent, for a test to check.
func (d *a4Daytona) body(key string) []byte {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]byte(nil), d.bodies[key]...)
}

func (d *a4Daytona) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if strings.HasSuffix(r.URL.Path, "/usage") && strings.Contains(r.URL.Path, "/organization/") {
		d.calls = append(d.calls, r.Method+" "+r.URL.Path)
		w.Header().Set("Content-Type", "application/json")
		if d.usage != "" {
			fmt.Fprint(w, d.usage)
			return
		}
		fmt.Fprint(w, `[{"startAt":"2026-09-26T10:00:00Z","endAt":"2026-09-26T10:02:00Z","cpu":1,"ramGB":1,"diskGB":3,"price":0.002},`+
			`{"startAt":"2026-09-26T10:02:00Z","endAt":"2026-09-26T10:30:00Z","cpu":0,"ramGB":0,"diskGB":3,"price":0.001}]`)
		return
	}
	if parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/"); len(parts) == 5 && parts[4] == "signed-preview-url" {
		d.calls = append(d.calls, r.Method+" "+r.URL.Path+"?"+r.URL.RawQuery)
		if d.boxes[parts[1]] == "" {
			w.WriteHeader(http.StatusNotFound)
			fmt.Fprintf(w, `{"statusCode":404,"message":"not found"}`)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"url":"https://%s-signed.proxy.daytona.work","token":"signed"}`, parts[3])
		return
	}
	d.calls = append(d.calls, r.Method+" "+r.URL.Path)
	if r.Body != nil {
		if b, _ := io.ReadAll(io.LimitReader(r.Body, 1<<20)); len(b) > 0 {
			d.bodies[r.Method+" "+r.URL.Path] = b
			r.Body = io.NopCloser(bytes.NewReader(b)) // handlers read it again
		}
	}
	if r.Header.Get("Authorization") != "Bearer k-test" {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
	box := func(id string) map[string]any {
		return map[string]any{"id": id, "organizationId": "org-1", "state": d.boxes[id],
			"cpu": 1, "memory": 1, "disk": 3}
	}
	reply := func(v any) { _ = json.NewEncoder(w).Encode(v) }
	switch {
	case r.Method == http.MethodGet && r.URL.Path == "/snapshots":
		fmt.Fprint(w, `{"items":[{"name":"live-2026-09-20-1000","state":"active","cpu":1,"mem":1,"disk":3,"createdAt":"2026-09-20T10:00:00Z"},`+
			`{"name":"older","state":"active","createdAt":"2026-09-18T10:00:00Z"}]}`)
	case len(strings.Split(strings.Trim(r.URL.Path, "/"), "/")) == 2 && strings.HasPrefix(r.URL.Path, "/snapshots/") && r.Method == http.MethodDelete:
		w.WriteHeader(http.StatusNoContent)
	case r.Method == http.MethodPost && r.URL.Path == "/sandbox":
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		d.created = append(d.created, body)
		id := fmt.Sprintf("sbx%d-0123456789", len(d.created))
		d.boxes[id] = "started"
		if d.createState != "" {
			d.boxes[id] = d.createState
		}
		reply(box(id))
	case r.Method == http.MethodGet && r.URL.Path == "/sandbox":
		items := []any{}
		for id := range d.boxes {
			if d.foreign[id] && r.URL.Query().Get("labels") != "" {
				continue
			}
			items = append(items, box(id))
		}
		reply(map[string]any{"items": items, "nextCursor": nil})
	case len(parts) >= 2 && parts[0] == "sandbox":
		id := parts[1]
		if _, ok := d.boxes[id]; !ok {
			w.WriteHeader(http.StatusNotFound)
			fmt.Fprint(w, `{"message":"Sandbox not found"}`)
			return
		}
		switch {
		case r.Method == http.MethodGet:
			reply(box(id))
		case r.Method == http.MethodDelete:
			delete(d.boxes, id)
		case parts[len(parts)-1] == "start":
			d.boxes[id] = "started"
		case parts[len(parts)-1] == "stop":
			d.boxes[id] = "stopped"
		case parts[len(parts)-1] == "ssh-access":
			reply(map[string]any{"token": "tok-secret", "sshCommand": "ssh tok-secret@gw.test", "expiresAt": time.Now().Add(time.Hour).Format(time.RFC3339)})
		}
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

// a4SandboxMachine sets up the fake ssh gateway: a new sandbox has no
// conch until it is installed, then reports this build, and its bridge
// reaches a fake server.
func a4SandboxMachine(t *testing.T) (*a4SSH, *a4Server) {
	t.Helper()
	f := newA4SSH(t)
	platform, s, m := a4OtherPlatform()
	f.setProbe(t, s+"\n"+m+"\n")
	f.setProbeAfterInstall(t, a4CurrentProbe())
	srv := startA4Server(t, "")
	srv.setHello(func(n int) proto.HelloResult {
		h := currentHello(n)
		h.PID, h.Hostname, h.Platform = 777, "sandbox-host", platform
		return h
	})
	t.Setenv("A4_BRIDGE_SOCK", srv.sock)
	bin := filepath.Join(t.TempDir(), "conch-remote")
	os.WriteFile(bin, []byte("remote build"), 0o755)
	t.Setenv("CONCH_REMOTE_BINARY", bin)
	return f, srv
}

func TestA4SandboxCreate(t *testing.T) {
	a4Env(t)
	d := newA4Daytona(t)
	f, _ := a4SandboxMachine(t)
	t.Setenv("MY_TOKEN", "oauth-value")
	os.WriteFile(filepath.Join(os.Getenv("CONCH_HOME"), "config.toml"),
		[]byte("[sandbox.daytona]\nsnapshot = \"daytona-medium\"\nenv = [\"MY_TOKEN\"]\n"), 0o600)

	var err error
	out, errOut := a4Capture(t, "", func() {
		err = runSandbox([]string{"-provider", "daytona", "create", "-label", "fix-login"})
	})
	if err != nil {
		t.Fatalf("create: %v\n%s", err, errOut)
	}
	if out != "added fix-login (fix-login): daytona sandbox sbx1-0123456789, server pid 777 on sandbox-host\n" {
		t.Fatalf("out %q", out)
	}
	for _, want := range []string{"Creating a Daytona sandbox…", "sandbox sbx1-0123456789 started", "probing fix-login…", "copying conch to fix-login"} {
		if !strings.Contains(errOut, want) {
			t.Errorf("stderr lacks %q:\n%s", want, errOut)
		}
	}
	if strings.Contains(out+errOut, "tok-secret") {
		t.Fatalf("the ssh token was printed:\n%s%s", out, errOut)
	}
	body := d.created[0]
	// The snapshot is the size: Daytona refuses a size with one.
	if body["snapshot"] != "daytona-medium" || body["cpu"] != nil || body["autoStopInterval"] != 0.0 {
		t.Fatalf("create body %v", body)
	}
	if env, _ := body["env"].(map[string]any); env["MY_TOKEN"] != "oauth-value" {
		t.Fatalf("env %v", body["env"])
	}
	// -cpu is refused before anything is made: dropped, it would make a
	// sandbox of another size than asked.
	n := len(d.created)
	if _, errOut := a4Capture(t, "", func() {
		err = runSandbox([]string{"-provider", "daytona", "create", "-label", "big", "-cpu", "2"})
	}); err == nil || !strings.Contains(err.Error(), "Daytona takes no vCPUs") || len(d.created) != n {
		t.Fatalf("-cpu: %v\n%s", err, errOut)
	}
	ms, _ := remote.Machines()
	if len(ms) != 1 || ms[0].ID != "fix-login" || ms[0].Target != "daytona:sbx1-0123456789" {
		t.Fatalf("saved %+v", ms)
	}
	if argv := f.argv(t); !strings.Contains(argv, "tok-secret@gw.test") || !strings.Contains(argv, "StrictHostKeyChecking=accept-new") {
		t.Fatalf("ssh argv:\n%s", argv)
	}
	if b, _ := os.ReadFile(filepath.Join(f.dir, "installed.bin")); string(b) != "remote build" {
		t.Fatalf("installed %q", b)
	}

	// No label: named after the sandbox.
	out, _ = a4Capture(t, "", func() { err = runSandbox([]string{"-provider", "daytona", "create"}) })
	if err != nil || !strings.HasPrefix(out, "added sandbox-sbx2-012 (sandbox-sbx2-012)") {
		t.Fatalf("default label: %q %v", out, err)
	}
}

func TestA4SandboxCreateRefusesBeforeSpending(t *testing.T) {
	a4Env(t)
	installProviderFile(t, "daytona", "http://127.0.0.1:1")
	var err error
	// No key: nothing is created.
	a4Capture(t, "", func() { err = runSandbox([]string{"-provider", "daytona", "create"}) })
	if err == nil || !strings.Contains(err.Error(), "$DAYTONA_API_KEY") {
		t.Fatalf("no key: %v", err)
	}
	d := newA4Daytona(t)
	t.Setenv("UNSET_ONE", "")
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"-provider", "daytona", "create", "-env", "UNSET_ONE"}, "$UNSET_ONE isn't set here"},
		{[]string{"-provider", "daytona", "create", "-env", "A=B"}, "give a variable name"},
		{[]string{"-provider", "daytona", "create", "-env", ""}, "give a variable name"},
		{[]string{"-provider", "daytona", "create", "-cpu", "-1"}, "can't be negative"},
		{[]string{"-provider", "daytona", "create", "extra"}, "usage: conch sandbox -provider P create"},
		{[]string{"-provider", "daytona", "create", "-bogus"}, "flag provided but not defined"},
		// No provider: there is no default to bill.
		{[]string{"create"}, "which provider? give -provider NAME (installed: daytona)"},
		{[]string{"create", "-label", "x"}, "which provider?"},
		{[]string{"ls"}, "which provider?"},
		{nil, "which provider?"}, // plain conch sandbox lists, and so needs one too
	} {
		a4Capture(t, "", func() { err = runSandbox(c.args) })
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%v: %v, want %q", c.args, err, c.want)
		}
	}
	if d.called() != "" {
		t.Fatalf("Daytona was called:\n%s", d.called())
	}
	if err := runSandbox([]string{"-provider", "daytona", "frobnicate"}); err == nil || !strings.Contains(err.Error(), `unknown sandbox subcommand "frobnicate"`) {
		t.Fatalf("unknown: %v", err)
	}
}

func TestA4SandboxCreateFailsHalfWay(t *testing.T) {
	a4Env(t)
	d := newA4Daytona(t)
	a4SandboxMachine(t)
	t.Setenv("A4_PROBE_FAIL", "tok-secret@gw.test: Permission denied (publickey).")
	// As if ssh had taken each new sandbox's host key before failing.
	keys := "conch-daytona-sbx1-0123456789 k1\nconch-daytona-sbx2-0123456789 k2\nconch-daytona-sbx3-0123456789 k3\n"
	os.MkdirAll(filepath.Dir(sshkey.KnownHosts()), 0o700)
	os.WriteFile(sshkey.KnownHosts(), []byte(keys), 0o600)

	// Asked, and the default deletes it.
	var err error
	_, errOut := a4Capture(t, "\n", func() { err = runSandbox([]string{"-provider", "daytona", "create"}) })
	if err == nil || strings.Contains(err.Error(), "tok-secret") || !strings.Contains(err.Error(), "Permission denied") {
		t.Fatalf("err %v", err)
	}
	if !strings.Contains(errOut, "Setting up sandbox sbx1-0123456789 failed. Delete it? [Y/n]") || !strings.Contains(errOut, "deleted sandbox sbx1-0123456789") {
		t.Fatalf("stderr:\n%s", errOut)
	}
	// Why, before the question: answered without it, the reason came after,
	// and in Conch.app's tab it was never seen. The token stays out of it.
	why, ask := strings.Index(errOut, "  failed: "), strings.Index(errOut, "Delete it?")
	if why < 0 || why > ask || !strings.Contains(errOut[why:ask], "Permission denied") || strings.Contains(errOut, "tok-secret") {
		t.Fatalf("reason not said before the question, or with the token:\n%s", errOut)
	}
	if d.state("sbx1-0123456789") != "" {
		t.Fatal("the failed sandbox is still there")
	}
	if ms, _ := remote.Machines(); len(ms) != 0 {
		t.Fatalf("saved %+v", ms)
	}

	// Kept when the user says no.
	_, errOut = a4Capture(t, "n\n", func() { err = runSandbox([]string{"-provider", "daytona", "create"}) })
	if err == nil || !strings.Contains(errOut, "kept it; delete it with: conch sandbox -provider daytona rm sbx2-0123456789") || d.state("sbx2-0123456789") != "started" {
		t.Fatalf("kept: %v\n%s", err, errOut)
	}

	// -yes deletes without asking.
	_, errOut = a4Capture(t, "", func() { err = runSandbox([]string{"-provider", "daytona", "create", "-yes"}) })
	if err == nil || strings.Contains(errOut, "[Y/n]") || d.state("sbx3-0123456789") != "" {
		t.Fatalf("-yes: %v\n%s", err, errOut)
	}
	// The deleted ones' host keys are forgotten; the kept one's is not.
	if b, _ := os.ReadFile(sshkey.KnownHosts()); string(b) != "conch-daytona-sbx2-0123456789 k2\n" {
		t.Fatalf("known hosts: %q", b)
	}
}

func TestA4SandboxCreateThatNeverStarts(t *testing.T) {
	a4Env(t)
	d := newA4Daytona(t)
	d.createState = "build_failed"
	var err error
	_, errOut := a4Capture(t, "", func() { err = runSandbox([]string{"-provider", "daytona", "create", "-yes"}) })
	if err == nil || !strings.Contains(err.Error(), "build_failed") {
		t.Fatalf("err %v", err)
	}
	if !strings.Contains(errOut, "deleted sandbox sbx1-0123456789") || d.state("sbx1-0123456789") != "" {
		t.Fatalf("not cleaned up:\n%s", errOut)
	}
}

func TestA4SandboxListStartStopRemove(t *testing.T) {
	a4Env(t)
	d := newA4Daytona(t)
	d.set("sb-live", "started")
	d.set("sb-orphan", "stopped")
	for _, m := range []remote.Machine{
		{Label: "live", Target: "daytona:sb-live"},
		{Label: "gone", Target: "daytona:sb-deleted"},
		{Label: "gpu", Target: "dev@gpu.lab"},
	} {
		if _, err := remote.SaveMachine(m); err != nil {
			t.Fatal(err)
		}
	}

	var err error
	out, errOut := a4Capture(t, "", func() { err = runSandbox([]string{"-provider", "daytona"}) })
	if err != nil {
		t.Fatal(err)
	}
	// Both kinds of row nobody could otherwise account for say what to do.
	for _, want := range []string{"1 with no machine here", "conch sandbox -provider daytona rm ID deletes one", "conch sandbox -provider daytona add ID makes one a machine",
		"1 gone: deleted outside conch"} {
		if !strings.Contains(errOut, want) {
			t.Fatalf("stderr lacks %q:\n%s", want, errOut)
		}
	}
	rows := strings.Split(strings.TrimSpace(out), "\n")
	flat := func(s string) string { return strings.Join(strings.Fields(s), " ") }
	if len(rows) != 4 || flat(rows[0]) != "ID LABEL SANDBOX STATE SIZE" ||
		flat(rows[1]) != "live live sb-live started 1 vCPU, 1 GiB, 3 GiB disk" ||
		flat(rows[2]) != "gone gone sb-deleted gone -" ||
		flat(rows[3]) != "- - sb-orphan stopped 1 vCPU, 1 GiB, 3 GiB disk" {
		t.Fatalf("ls:\n%s", out)
	}

	// Stop asks first; no leaves it running.
	a4Capture(t, "n\n", func() { err = runSandbox([]string{"-provider", "daytona", "stop", "live"}) })
	if err != nil || d.state("sb-live") != "started" {
		t.Fatalf("declined stop: %v %s", err, d.state("sb-live"))
	}
	out, _ = a4Capture(t, "", func() { err = runSandbox([]string{"-provider", "daytona", "stop", "-y", "live"}) })
	if err != nil || out != "live stopped\n" || d.state("sb-live") != "stopped" {
		t.Fatalf("stop: %q %v", out, err)
	}

	// A stopped sandbox can't be reached, and -m says what to run.
	machineFlag = "live"
	_, err = connectMachine("live")
	machineFlag = ""
	if err == nil || !strings.Contains(err.Error(), "sandbox live is stopped; run: conch sandbox -provider daytona start live") {
		t.Fatalf("-m stopped: %v", err)
	}
	err = machineUpgrade(remote.FindMachine("live"))
	if err == nil || !strings.Contains(err.Error(), "conch sandbox -provider daytona start live") {
		t.Fatalf("upgrade stopped: %v", err)
	}

	out, _ = a4Capture(t, "", func() { err = runSandbox([]string{"-provider", "daytona", "start", "daytona:sb-live"}) })
	if err != nil || out != "live started\n" || d.state("sb-live") != "started" {
		t.Fatalf("start by target: %q %v", out, err)
	}
	out, _ = a4Capture(t, "", func() { err = runSandbox([]string{"-provider", "daytona", "start", "sb-orphan"}) })
	if err != nil || out != "sb-orphan started\n" {
		t.Fatalf("start by sandbox id: %q %v", out, err)
	}

	// rm forgets the sandbox's host key, gone already or not.
	os.MkdirAll(filepath.Dir(sshkey.KnownHosts()), 0o700)
	os.WriteFile(sshkey.KnownHosts(), []byte("conch-daytona-sb-deleted k1\n[conch-daytona-sb-live]:2222 k2\nconch-daytona-sb-orphan k3\n"), 0o600)
	// rm of one Daytona has lost still forgets it.
	out, errOut = a4Capture(t, "", func() { err = runSandbox([]string{"-provider", "daytona", "rm", "-y", "gone"}) })
	if err != nil || out != "deleted gone\n" || !strings.Contains(errOut, "already gone from Daytona") {
		t.Fatalf("rm gone: %q %q %v", out, errOut, err)
	}
	// rm asks, and no keeps everything.
	d.set("sb-live", "stopped")
	_, errOut = a4Capture(t, "\n", func() { err = runSandbox([]string{"-provider", "daytona", "rm", "live"}) })
	if err != nil || d.state("sb-live") != "stopped" || !strings.Contains(errOut, "live is stopped, so conch can't check it") {
		t.Fatalf("declined rm: %v\n%s", err, errOut)
	}
	out, _ = a4Capture(t, "y\n", func() { err = runSandbox([]string{"-provider", "daytona", "rm", "live"}) })
	if err != nil || out != "deleted live\n" || d.state("sb-live") != "" {
		t.Fatalf("rm: %q %v", out, err)
	}
	ms, _ := remote.Machines()
	if len(ms) != 1 || ms[0].ID != "gpu" {
		t.Fatalf("machines left %+v", ms)
	}
	if b, _ := os.ReadFile(sshkey.KnownHosts()); string(b) != "conch-daytona-sb-orphan k3\n" {
		t.Fatalf("known hosts after rm: %q", b)
	}

	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"-provider", "daytona", "start"}, "usage: conch sandbox -provider P start ID"},
		{[]string{"-provider", "daytona", "stop"}, "usage: conch sandbox -provider P stop"},
		{[]string{"-provider", "daytona", "rm", "a", "b"}, "usage: conch sandbox -provider P rm"},
		{[]string{"-provider", "daytona", "start", "gpu"}, "gpu is not a sandbox"},
		{[]string{"-provider", "daytona", "rm", "-y", "dev@elsewhere"}, `no sandbox "dev@elsewhere"`},
		{[]string{"-provider", "daytona", "start", "nope"}, "no such sandbox"},
		// Every command names the provider, and a sandbox under another's
		// is refused (a machine under another's: TestA4SandboxShell).
		{[]string{"start", "gpu"}, "which provider? give -provider NAME"},
		{[]string{"-provider", "boat", "start", "daytona:sb-live"}, "daytona:sb-live is a Daytona sandbox, not boat.dev"},
	} {
		a4Capture(t, "", func() { err = runSandbox(c.args) })
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%v: %v, want %q", c.args, err, c.want)
		}
	}
}

// rm shows what would be lost from a running sandbox before asking.
func TestA4SandboxRemoveWarnsAboutUnpushedWork(t *testing.T) {
	a4Env(t)
	d := newA4Daytona(t)
	_, srv := a4SandboxMachine(t)
	d.set("sb1", "started")
	remote.SaveMachine(remote.Machine{Label: "box", Target: "daytona:sb1"})
	srv.setHandle(func(msg proto.Message, conn *proto.Conn) (any, *proto.Error) {
		if msg.Method != proto.MethodProjectList {
			return nil, nil
		}
		return proto.ProjectList{Projects: []proto.ProjectInfo{{Name: "api",
			Worktrees: []proto.WorktreeInfo{{Path: "/w/feat", Branch: "feat", Status: &proto.GitStatus{Files: 3}}},
			Branches:  []proto.BranchInfo{{Name: "feat", BaseAhead: 2, Worktree: "/w/feat"}, {Name: "main"}}}}}, nil
	})
	f := filepath.Join(t.TempDir(), "probe")
	os.WriteFile(f, []byte(a4CurrentProbe()), 0o600)
	t.Setenv("A4_PROBE", f) // conch is already there

	var err error
	_, errOut := a4Capture(t, "n\n", func() { err = runSandbox([]string{"-provider", "daytona", "rm", "box"}) })
	if err != nil || !strings.Contains(errOut, "api feat: 2 commits on no remote, 3 files uncommitted") || d.state("sb1") != "started" {
		t.Fatalf("%v\n%s", err, errOut)
	}
}

func TestA4MachineAddRefusesASandboxTarget(t *testing.T) {
	a4Env(t)
	if err := runMachine([]string{"add", "daytona:sb1"}); err == nil || !strings.Contains(err.Error(), "conch sandbox -provider daytona create") {
		t.Fatalf("err %v", err)
	}
}

// A sandbox destroyed in Daytona's own interface: conch lists it as gone
// rather than stuck at "destroying", says what clears it, and rm clears it
// even while Daytona is still deleting.
func TestA4SandboxDestroyedElsewhere(t *testing.T) {
	a4Env(t)
	d := newA4Daytona(t)
	d.set("sb-going", "destroying")
	if _, err := remote.SaveMachine(remote.Machine{Label: "box", Target: "daytona:sb-going"}); err != nil {
		t.Fatal(err)
	}

	var err error
	out, errOut := a4Capture(t, "", func() { err = runSandbox([]string{"-provider", "daytona", "ls"}) })
	if err != nil {
		t.Fatal(err)
	}
	row := strings.Join(strings.Fields(strings.Split(strings.TrimSpace(out), "\n")[1]), " ")
	if row != "box box sb-going gone -" {
		t.Fatalf("ls row %q in\n%s", row, out)
	}
	if !strings.Contains(errOut, "1 gone: deleted outside conch") || !strings.Contains(errOut, "conch sandbox -provider daytona rm ID") {
		t.Fatalf("ls said nothing about it: %q", errOut)
	}

	// Starting or stopping it says it is gone, rather than waiting.
	for _, args := range [][]string{{"-provider", "daytona", "start", "box"}, {"-provider", "daytona", "stop", "-y", "box"}} {
		if _, _ = a4Capture(t, "", func() { err = runSandbox(args) }); err == nil {
			t.Fatalf("%v on a deleted sandbox", args)
		}
	}

	// rm clears what is left here, and the machine is gone from the catalog.
	out, _ = a4Capture(t, "", func() { err = runSandbox([]string{"-provider", "daytona", "rm", "-y", "box"}) })
	if err != nil || !strings.Contains(out, "deleted box") {
		t.Fatalf("rm: %q %v", out, err)
	}
	ms, err := remote.Machines()
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range ms {
		if m.Target == "daytona:sb-going" {
			t.Fatalf("the machine is still in the catalog: %+v", m)
		}
	}
}

// conch sandbox url prints a link to a port inside a sandbox.
func TestA4SandboxURL(t *testing.T) {
	a4Env(t)
	d := newA4Daytona(t)
	d.set("sb-live", "started")
	if _, err := remote.SaveMachine(remote.Machine{Label: "live", Target: "daytona:sb-live"}); err != nil {
		t.Fatal(err)
	}

	var err error
	out, _ := a4Capture(t, "", func() { err = runSandbox([]string{"-provider", "daytona", "url", "live", "3000"}) })
	if err != nil || strings.TrimSpace(out) != "https://3000-signed.proxy.daytona.work" {
		t.Fatalf("url: %q %v", out, err)
	}
	if !strings.Contains(d.called(), "expiresInSeconds=3600") {
		t.Fatalf("asked for: %s", d.called())
	}
	// -open hands the link to the desktop rather than only printing it —
	// and says once that anyone with the link can reach that port. Nothing
	// opens here: the test replaces the handing over.
	var opened string
	oldOpen := openInBrowser
	openInBrowser = func(url string) error { opened = url; return nil }
	t.Cleanup(func() { openInBrowser = oldOpen })
	out, errOut := a4Capture(t, "", func() { err = runSandbox([]string{"-provider", "daytona", "url", "-open", "live", "3000"}) })
	if err != nil || opened != "https://3000-signed.proxy.daytona.work" {
		t.Fatalf("-open: opened %q (%q) %v", opened, out, err)
	}
	if !strings.Contains(errOut, "the link works for anyone until it expires") {
		t.Fatalf("-open said: %q", errOut)
	}

	// A time of its own, in the shape a Go duration takes.
	if _, _ = a4Capture(t, "", func() { err = runSandbox([]string{"-provider", "daytona", "url", "-expires", "10m", "live", "3000"}) }); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(d.called(), "expiresInSeconds=600") {
		t.Fatalf("10m asked for: %s", d.called())
	}
	// What it refuses: a port that isn't one, too few arguments, an
	// unknown sandbox.
	for _, args := range [][]string{
		{"-provider", "daytona", "url", "live", "nope"},
		{"-provider", "daytona", "url", "live", "0"},
		{"-provider", "daytona", "url", "live"},
		{"-provider", "daytona", "url"},
	} {
		if _, _, err := a4Out(t, func() error { return runSandbox(args) }); err == nil {
			t.Fatalf("%v was accepted", args)
		}
	}
}

// conch sandbox usage prints what a sandbox has cost, period by period.
// Daytona's published file says nothing of usage — its figures are on
// another host, which a file's key never goes to — so this one is told
// where the fake keeps them.
func TestA4SandboxUsage(t *testing.T) {
	a4Env(t)
	d := newA4Daytona(t)
	appendProviderFile(t, "daytona", `
[usage]
call = "GET /organization/org-1/sandbox/{id}/usage?from={from}&to={to}"
items = "[*]"
from = "startAt"
to = "endAt"
cpu = "cpu"
memory_gib = "ramGB"
disk_gib = "diskGB"
cost = "price"
`)
	d.set("sb-live", "started")
	if _, err := remote.SaveMachine(remote.Machine{Label: "live", Target: "daytona:sb-live"}); err != nil {
		t.Fatal(err)
	}

	var err error
	out, errOut := a4Capture(t, "", func() { err = runSandbox([]string{"-provider", "daytona", "usage", "live"}) })
	if err != nil {
		t.Fatal(err)
	}
	rows := strings.Split(strings.TrimSpace(out), "\n")
	flat := func(s string) string { return strings.Join(strings.Fields(s), " ") }
	if len(rows) != 4 || flat(rows[0]) != "FROM FOR COST WHAT" {
		t.Fatalf("usage:\n%s", out)
	}
	if !strings.Contains(flat(rows[1]), "running, 1 vCPU, 1 GiB, 3 GiB disk") ||
		!strings.Contains(flat(rows[2]), "stopped, 3 GiB disk") {
		t.Fatalf("periods:\n%s", out)
	}
	if !strings.Contains(flat(rows[3]), "$0.003000 total since") {
		t.Fatalf("total:\n%s", out)
	}
	if errOut != "" {
		t.Fatalf("said on stderr: %q", errOut)
	}

	// Nothing reported yet says so, and is not an error.
	d.usage = "[]"
	out, errOut = a4Capture(t, "", func() { err = runSandbox([]string{"-provider", "daytona", "usage", "live"}) })
	if err != nil || out != "" || !strings.Contains(errOut, "nothing to report") {
		t.Fatalf("nothing yet: %q %q %v", out, errOut, err)
	}
	// And what it refuses.
	for _, args := range [][]string{{"-provider", "daytona", "usage"}, {"-provider", "daytona", "usage", "live", "extra"}} {
		if _, _, err := a4Out(t, func() error { return runSandbox(args) }); err == nil {
			t.Fatalf("%v was accepted", args)
		}
	}
}

// a4Boat is boat.dev's API as the sandbox commands use it: its sandboxes
// have an sshd of their own, so a key is authorized and there is no token.
type a4Boat struct {
	mu      sync.Mutex
	boxes   map[string]string // id → state
	created []map[string]any
	keys    []string
	calls   []string
}

func newA4Boat(t *testing.T) *a4Boat {
	t.Helper()
	b := &a4Boat{boxes: map[string]string{}}
	srv := httptest.NewServer(b)
	t.Cleanup(srv.Close)
	t.Setenv("BOAT_API_KEY", "boat_test")
	installProviderFile(t, "boat", srv.URL)
	// A key of conch's own, so nothing has to make one.
	ssh := filepath.Join(os.Getenv("HOME"), ".ssh")
	os.MkdirAll(ssh, 0o700)
	os.WriteFile(filepath.Join(ssh, "id_ed25519.pub"),
		[]byte("ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIExample conch@test\n"), 0o644)
	return b
}

func (b *a4Boat) called() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return strings.Join(b.calls, "\n")
}

func (b *a4Boat) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.calls = append(b.calls, r.Method+" "+r.URL.Path)
	if r.Header.Get("Authorization") != "Bearer boat_test" {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	var body map[string]any
	if r.Body != nil {
		_ = json.NewDecoder(r.Body).Decode(&body)
	}
	box := func(id string) map[string]any {
		return map[string]any{"id": id, "name": id, "state": b.boxes[id], "vcpu": 4, "memoryGB": 8,
			"ip": "198.51.100.7", "subdomain": "frazil-pneuma-rallye"}
	}
	reply := func(v any) { _ = json.NewEncoder(w).Encode(v) }
	parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
	switch {
	case r.Method == http.MethodPost && r.URL.Path == "/sandboxes":
		b.created = append(b.created, body)
		id := fmt.Sprintf("bx_23456%d", len(b.created))
		b.boxes[id] = "ready"
		reply(map[string]any{"ok": true, "sandbox": box(id)})
	case r.Method == http.MethodGet && r.URL.Path == "/sandboxes":
		var list []any
		for id := range b.boxes {
			list = append(list, box(id))
		}
		reply(map[string]any{"ok": true, "sandboxes": list})
	case len(parts) >= 2 && parts[0] == "sandboxes":
		id := parts[1]
		if _, ok := b.boxes[id]; !ok {
			w.WriteHeader(http.StatusNotFound)
			fmt.Fprint(w, `{"ok":false,"error":{"code":"not_found","message":"sandbox not found"}}`)
			return
		}
		switch {
		case r.Method == http.MethodGet && len(parts) == 2:
			reply(map[string]any{"ok": true, "sandbox": box(id)})
		case r.Method == http.MethodDelete:
			delete(b.boxes, id)
		case len(parts) == 3 && parts[2] == "sshkey":
			key, _ := body["key"].(string)
			b.keys = append(b.keys, key)
			reply(map[string]any{"ok": true, "machineIp": "198.51.100.7"})
		case len(parts) == 3 && parts[2] == "stop":
			b.boxes[id] = "archived"
			reply(map[string]any{"ok": true, "sandbox": box(id)})
		case len(parts) == 3 && parts[2] == "resume":
			b.boxes[id] = "ready"
			reply(map[string]any{"ok": true, "sandbox": box(id)})
		case len(parts) == 3 && parts[2] == "host":
			reply(map[string]any{"ok": true, "url": fmt.Sprintf("https://frazil-pneuma-rallye-%v.on.boat.dev", body["port"])})
		case len(parts) == 3 && parts[2] == "usage":
			fmt.Fprint(w, `{"ok":true,"seconds":3600,"dollars":0.25,"running":true}`)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

// -provider names whose sandboxes a command means, for every command; a
// sandbox named under another provider is refused.
func TestA4SandboxProviderFlag(t *testing.T) {
	a4Env(t)
	b := newA4Boat(t)
	f, _ := a4SandboxMachine(t)

	var err error
	out, errOut := a4Capture(t, "", func() {
		err = runSandbox([]string{"-provider", "boat", "create", "-label", "hull"})
	})
	if err != nil {
		t.Fatalf("create: %v\n%s", err, errOut)
	}
	if out != "added hull (hull): boat sandbox bx_234561, server pid 777 on sandbox-host\n" {
		t.Fatalf("out %q", out)
	}
	if !strings.Contains(errOut, "Creating a boat.dev sandbox…") {
		t.Fatalf("stderr:\n%s", errOut)
	}
	// conch's own key opened it, and ssh went to the machine as user.
	if len(b.keys) != 1 || !strings.HasPrefix(b.keys[0], "ssh-ed25519 ") {
		t.Fatalf("authorized %q", b.keys)
	}
	if argv := f.argv(t); !strings.Contains(argv, "user@198.51.100.7") {
		t.Fatalf("ssh argv:\n%s", argv)
	}
	ms, _ := remote.Machines()
	if len(ms) != 1 || ms[0].Target != "boat:bx_234561" {
		t.Fatalf("saved %+v", ms)
	}

	// The next command starts clean: without the flag there is no provider
	// to make one with, and boat is asked nothing.
	before := b.called()
	if err := runSandbox([]string{"create"}); err == nil || !strings.Contains(err.Error(), "which provider? give -provider NAME (installed: boat)") {
		t.Fatalf("without the flag: %v", err)
	}
	if b.called() != before {
		t.Fatalf("boat was asked anyway:\n%s", b.called())
	}
	// A named sandbox takes its provider from its own machine.
	out, _ = a4Capture(t, "", func() { err = runSandbox([]string{"-provider", "boat", "usage", "hull"}) })
	// boat charges for machine time only, so the line says what was
	// running and nothing about disk.
	if err != nil || !strings.Contains(out, "$0.250000") || !strings.Contains(out, "running, 4 vCPU, 8 GiB") ||
		strings.Contains(out, "GiB disk") {
		t.Fatalf("usage: %q %v", out, err)
	}
	out, _ = a4Capture(t, "", func() { err = runSandbox([]string{"-provider", "boat", "url", "hull", "3000"}) })
	if err != nil || !strings.Contains(out, "https://frazil-pneuma-rallye-3000.on.boat.dev") {
		t.Fatalf("url: %q %v", out, err)
	}
	out, _ = a4Capture(t, "", func() { err = runSandbox([]string{"-provider", "boat", "ls"}) })
	// boat says nothing about disk, so the size column doesn't invent it.
	if err != nil || !strings.Contains(out, "bx_234561") || !strings.Contains(out, "hull") ||
		!strings.Contains(out, "4 vCPU, 8 GiB") || strings.Contains(out, "GiB disk") {
		t.Fatalf("ls: %q %v", out, err)
	}
	// Stopping and starting it again go to boat, not Daytona.
	out, _ = a4Capture(t, "", func() { err = runSandbox([]string{"-provider", "boat", "stop", "-y", "hull"}) })
	if err != nil || !strings.Contains(out, "stopped") {
		t.Fatalf("stop: %q %v", out, err)
	}
	if !strings.Contains(b.called(), "POST /sandboxes/bx_234561/stop") {
		t.Fatalf("boat was not told to stop:\n%s", b.called())
	}

	// A provider conch doesn't know, and a flag with nothing after it.
	for _, c := range []struct{ args, want []string }{
		{[]string{"-provider", "fly", "ls"}, []string{`unknown sandbox provider "fly"`, "installed: boat"}},
		{[]string{"-provider"}, []string{"-provider needs a name"}},
		{[]string{"--provider=nope", "ls"}, []string{`unknown sandbox provider "nope"`}},
	} {
		err := runSandbox(c.args)
		for _, want := range c.want {
			if err == nil || !strings.Contains(err.Error(), want) {
				t.Fatalf("%v: %v, want %q", c.args, err, want)
			}
		}
	}
	// The long and short spellings both work, anywhere in the arguments.
	for _, args := range [][]string{{"--provider", "boat", "ls"}, {"-provider=boat", "ls"}, {"ls", "-provider", "boat"}} {
		if _, _ = a4Capture(t, "", func() { err = runSandbox(args) }); err != nil {
			t.Fatalf("%v: %v", args, err)
		}
	}
}

// conch sandbox snapshot keeps a sandbox to make others from, and
// snapshots lists what is kept or forgets one.
func TestA4SandboxSnapshots(t *testing.T) {
	a4Env(t)
	d := newA4Daytona(t)
	d.set("sb-live", "stopped")
	if _, err := remote.SaveMachine(remote.Machine{Label: "live", Target: "daytona:sb-live"}); err != nil {
		t.Fatal(err)
	}
	var err error

	// A name of its own, and the advice that it takes a while.
	out, errOut := a4Capture(t, "", func() { err = runSandbox([]string{"-provider", "daytona", "snapshot", "-name", "base", "live"}) })
	if err != nil || strings.TrimSpace(out) != "keeping live as base" {
		t.Fatalf("snapshot: %q %v", out, err)
	}
	if !strings.Contains(errOut, "conch sandbox -provider daytona create -snapshot base") {
		t.Fatalf("it said: %q", errOut)
	}
	var body map[string]any
	_ = json.Unmarshal(d.body("POST /sandbox/sb-live/snapshot"), &body)
	if body["name"] != "base" || body["includeMemory"] != false {
		t.Fatalf("snapshot body %v", body)
	}
	// No name: the label and the date, so two are never the same.
	out, _ = a4Capture(t, "", func() { err = runSandbox([]string{"-provider", "daytona", "snapshot", "live"}) })
	if err != nil || !strings.HasPrefix(strings.TrimSpace(out), "keeping live as live-") {
		t.Fatalf("default name: %q %v", out, err)
	}

	// The list, newest first, with what each one is.
	out, _ = a4Capture(t, "", func() { err = runSandbox([]string{"-provider", "daytona", "snapshots"}) })
	rows := strings.Split(strings.TrimSpace(out), "\n")
	flat := func(s string) string { return strings.Join(strings.Fields(s), " ") }
	if err != nil || len(rows) != 3 || flat(rows[0]) != "NAME STATE SIZE KEPT" ||
		!strings.HasPrefix(flat(rows[1]), "live-2026-09-20-1000 active 1 vCPU, 1 GiB, 3 GiB disk") ||
		!strings.HasPrefix(flat(rows[2]), "older active") {
		t.Fatalf("snapshots:\n%s\n%v", out, err)
	}

	// Forgetting one asks first; no leaves it alone.
	a4Capture(t, "n\n", func() { err = runSandbox([]string{"-provider", "daytona", "snapshots", "-rm", "older"}) })
	if err != nil || strings.Contains(d.called(), "DELETE /snapshots/older") {
		t.Fatalf("declined: %v\n%s", err, d.called())
	}
	out, _ = a4Capture(t, "y\n", func() { err = runSandbox([]string{"-provider", "daytona", "snapshots", "-rm", "older"}) })
	if err != nil || !strings.Contains(out, "forgot older") || !strings.Contains(d.called(), "DELETE /snapshots/older") {
		t.Fatalf("forgot: %q %v", out, err)
	}
	// -y forgets without asking.
	out, _ = a4Capture(t, "", func() { err = runSandbox([]string{"-provider", "daytona", "snapshots", "-rm", "base", "-y"}) })
	if err != nil || !strings.Contains(out, "forgot base") {
		t.Fatalf("-y: %q %v", out, err)
	}

	// What it refuses: a sandbox it doesn't know, no sandbox at all, and a
	// provider that cannot keep snapshots.
	for _, c := range []struct{ args, want []string }{
		{[]string{"-provider", "daytona", "snapshot"}, []string{"usage: conch sandbox -provider P snapshot"}},
		{[]string{"-provider", "daytona", "snapshot", "nope"}, []string{"Sandbox not found"}}, // a name conch has no machine for goes to the provider
		{[]string{"snapshot", "live"}, []string{"which provider?"}},
		{[]string{"snapshots"}, []string{"which provider?"}},
		{[]string{"-provider", "daytona", "snapshot", "-bogus", "live"}, []string{"flag provided but not defined"}},
	} {
		err = runSandbox(c.args)
		for _, want := range c.want {
			if err == nil || !strings.Contains(err.Error(), want) {
				t.Fatalf("%v: %v, want %q", c.args, err, want)
			}
		}
	}
}

// conch sandbox ssh opens a shell in a sandbox, or runs a command there,
// wired to this terminal and exiting with the command's status.
func TestA4SandboxShell(t *testing.T) {
	a4Env(t)
	d := newA4Daytona(t)
	d.set("sb-live", "started")
	d.set("sb-orphan", "started")
	d.set("sb-off", "stopped")
	for _, m := range []remote.Machine{{Label: "live", Target: "daytona:sb-live"}, {Label: "off", Target: "daytona:sb-off"}, {Label: "gpu", Target: "dev@gpu.lab"}} {
		if _, err := remote.SaveMachine(m); err != nil {
			t.Fatal(err)
		}
	}
	// ssh says what it was asked, echoes what it is given, and exits as told.
	dir := t.TempDir()
	ssh := filepath.Join(dir, "ssh")
	os.WriteFile(ssh, []byte("#!/bin/sh\nfor a; do printf '[%s]' \"$a\"; done; echo\ncat\nexit ${FAKE_EXIT:-0}\n"), 0o755)
	t.Setenv("CONCH_SSH", ssh)
	t.Setenv("FAKE_EXIT", "")

	var err error
	out, _ := a4Capture(t, "typed\n", func() { err = runSandbox([]string{"-provider", "daytona", "ssh", "live"}) })
	if err != nil || !strings.HasSuffix(out, "[--][tok-secret@gw.test]\ntyped\n") || strings.Contains(out, "[-t]") {
		t.Fatalf("shell: %q %v", out, err)
	}
	// The command's words reach ssh as one, flags after the ID included.
	out, _ = a4Capture(t, "", func() { err = runSandbox([]string{"-provider", "daytona", "shell", "-t", "live", "ls", "-la", "/tmp"}) })
	if err != nil || !strings.Contains(out, "[-t]") || !strings.Contains(out, "[tok-secret@gw.test][ls -la /tmp]\n") {
		t.Fatalf("command: %q %v", out, err)
	}
	// By its catalog target, which names the provider itself.
	out, _ = a4Capture(t, "", func() { err = runSandbox([]string{"-provider", "daytona", "ssh", "daytona:sb-live", "pwd"}) })
	if err != nil || !strings.Contains(out, "[tok-secret@gw.test][pwd]") {
		t.Fatalf("by target: %q %v", out, err)
	}
	// By the provider's own ID, which then needs the provider named.
	out, _ = a4Capture(t, "", func() { err = runSandbox([]string{"-provider", "daytona", "exec", "sb-orphan", "uptime"}) })
	if err != nil || !strings.Contains(out, "[uptime]") {
		t.Fatalf("by sandbox id: %q %v", out, err)
	}
	// A command that fails passes its status on, and nothing more.
	t.Setenv("FAKE_EXIT", "3")
	_, _ = a4Capture(t, "", func() { err = runSandbox([]string{"-provider", "daytona", "ssh", "live", "false"}) })
	if err != exitStatus(3) {
		t.Fatalf("exit: %v", err)
	}
	t.Setenv("FAKE_EXIT", "")

	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"-provider", "daytona", "ssh"}, "usage: conch sandbox -provider P ssh [-t] ID [COMMAND...]"},
		{[]string{"-provider", "daytona", "ssh", "-bogus", "live"}, "flag provided but not defined"},
		{[]string{"-provider", "daytona", "ssh", "gpu"}, "gpu is not a sandbox"},
		{[]string{"-provider", "daytona", "ssh", "off"}, "sandbox off is stopped; run: conch sandbox -provider daytona start off"},
		{[]string{"ssh", "live"}, "which provider?"},
		{[]string{"-provider", "boat", "ssh", "live"}, "live is a Daytona sandbox, not boat.dev"},
		{[]string{"-provider", "daytona", "ssh", "nope"}, "no longer exists"},
	} {
		a4Capture(t, "", func() { err = runSandbox(c.args) })
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%v: %v, want %q", c.args, err, c.want)
		}
	}
}

// main exits with the status of a command run in a sandbox, adding no
// "conch:" line of its own.
func TestA4SandboxShellExitStatus(t *testing.T) {
	a4Env(t)
	d := newA4Daytona(t)
	d.set("sb-live", "started")
	if _, err := remote.SaveMachine(remote.Machine{Label: "live", Target: "daytona:sb-live"}); err != nil {
		t.Fatal(err)
	}
	ssh := filepath.Join(t.TempDir(), "ssh")
	os.WriteFile(ssh, []byte("#!/bin/sh\necho ran >&2\nexit 7\n"), 0o755)
	t.Setenv("CONCH_SSH", ssh)
	code, _, errOut := a4RunMain(t, "", "sandbox", "-provider", "daytona", "ssh", "live", "false")
	if code != 7 || strings.Contains(errOut, "conch:") || !strings.Contains(errOut, "ran") {
		t.Fatalf("code %d, stderr %q", code, errOut)
	}
}

// conch sandbox stats shows every provider's sandboxes together, and needs
// no -provider.
func TestA4SandboxStats(t *testing.T) {
	a4Env(t)
	d := newA4Daytona(t)
	d.set("sb-live", "started")
	d.set("sb-orphan", "stopped")
	b := newA4Boat(t)
	b.boxes["bx_1"] = "ready"
	for _, m := range []remote.Machine{
		{Label: "live", Target: "daytona:sb-live"},
		{Label: "gone", Target: "daytona:sb-deleted"},
		{Label: "hull", Target: "boat:bx_1"},
		{Label: "gpu", Target: "dev@gpu.lab"},
	} {
		if _, err := remote.SaveMachine(m); err != nil {
			t.Fatal(err)
		}
	}
	flat := func(s string) string { return strings.Join(strings.Fields(s), " ") }
	var err error
	out, _ := a4Capture(t, "", func() { err = runSandbox([]string{"stats"}) })
	if err != nil {
		t.Fatalf("stats: %v\n%s", err, out)
	}
	for _, want := range []string{
		"PROVIDER ID LABEL SANDBOX STATE SIZE",
		"Daytona live live sb-live started 1 vCPU, 1 GiB, 3 GiB disk",
		"Daytona gone gone sb-deleted gone -",
		"Daytona - - sb-orphan stopped 1 vCPU, 1 GiB, 3 GiB disk",
		"boat.dev hull hull bx_1 started 4 vCPU, 8 GiB",
		"Daytona: 3 sandboxes · 1 started, 1 gone, 1 stopped · 1 vCPU, 1 GiB running · 1 with no machine here",
		"boat.dev: 1 sandbox · 1 started · 4 vCPU, 8 GiB running",
	} {
		if !strings.Contains(flat(out), want) {
			t.Errorf("stats lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "gpu") {
		t.Errorf("an ssh machine is listed:\n%s", out)
	}
	// -provider narrows it to one.
	out, _ = a4Capture(t, "", func() { err = runSandbox([]string{"-provider", "boat", "stats"}) })
	if err != nil || strings.Contains(out, "Daytona") || !strings.Contains(out, "boat.dev: 1 sandbox") {
		t.Fatalf("one provider: %q %v", out, err)
	}
	if err := runSandbox([]string{"stats", "extra"}); err == nil || !strings.Contains(err.Error(), "usage: conch sandbox stats") {
		t.Fatalf("extra args: %v", err)
	}

	// A provider with no key and no sandboxes of conch's is only not set up.
	b.boxes = map[string]string{}
	if err := remote.RemoveMachine(remote.FindMachine("hull").ID); err != nil {
		t.Fatal(err)
	}
	t.Setenv("BOAT_API_KEY", "")
	out, _ = a4Capture(t, "", func() { err = runSandbox([]string{"stats"}) })
	if err != nil || !strings.Contains(out, "boat.dev: not set up") || !strings.Contains(out, "Daytona: 3 sandboxes") {
		t.Fatalf("not set up: %q %v", out, err)
	}
	// With a machine of its own it can't be asked about, it says so, shows
	// the machine as unknown, and the command fails.
	remote.SaveMachine(remote.Machine{Label: "hull", Target: "boat:bx_1"})
	out, _ = a4Capture(t, "", func() { err = runSandbox([]string{"stats"}) })
	if err == nil || !strings.Contains(err.Error(), "1 provider of 2 couldn't be asked") ||
		!strings.Contains(flat(out), "boat.dev hull hull bx_1 ? -") || !strings.Contains(out, "boat.dev: couldn't ask it:") ||
		!strings.Contains(out, "Daytona: 3 sandboxes") {
		t.Fatalf("unknown: %q %v", out, err)
	}
	// A provider that is down fails the command too, the other still shown.
	installProviderFile(t, "daytona", "http://127.0.0.1:1")
	out, _ = a4Capture(t, "", func() { err = runSandbox([]string{"stats"}) })
	if err == nil || !strings.Contains(err.Error(), "2 providers of 2") || !strings.Contains(out, "Daytona: couldn't ask it:") {
		t.Fatalf("down: %q %v", out, err)
	}
}

// The 0.1.5 failure, as a test: a sandbox is made, the connection to it
// drops, and conch used to give up at once and delete it — with "install
// conch: exit status 255" for a reason, which said nothing.
func TestA4SandboxCreateSurvivesADroppedConnection(t *testing.T) {
	a4Env(t)
	d := newA4Daytona(t)
	f, _ := a4SandboxMachine(t)
	oldTries, oldWait := remote.ConnectionTriesForTest(3, time.Millisecond)
	t.Cleanup(func() { remote.ConnectionTriesForTest(oldTries, oldWait) })

	// An ssh whose first two copies drop the connection, as a gateway does
	// to a machine that has only just started.
	f.dropCopies(t, 2)

	var err error
	out, errOut := a4Capture(t, "", func() { err = runSandbox([]string{"-provider", "daytona", "create", "-label", "flaky"}) })
	if err != nil {
		t.Fatalf("create: %v\n%s", err, errOut)
	}
	if !strings.HasPrefix(out, "added flaky (flaky): daytona sandbox") {
		t.Fatalf("out %q", out)
	}
	// It said which attempt it was on, and the sandbox was never deleted.
	if !strings.Contains(errOut, "attempt 2") {
		t.Fatalf("it never said it was trying again:\n%s", errOut)
	}
	if strings.Contains(errOut, "deleted sandbox") {
		t.Fatalf("it threw the sandbox away:\n%s", errOut)
	}
	if ms, _ := remote.Machines(); len(ms) != 1 {
		t.Fatalf("saved %+v", ms)
	}
	if d.state("sbx1-0123456789") != "started" {
		t.Fatalf("the sandbox is %q", d.state("sbx1-0123456789"))
	}
}

// And when it really cannot connect: the reason says what ssh meant, not
// the number it exited with, and the sandbox is deleted rather than left
// to cost.
func TestA4SandboxCreateSaysWhyItCouldNotConnect(t *testing.T) {
	a4Env(t)
	d := newA4Daytona(t)
	a4SandboxMachine(t)
	oldTries, oldWait := remote.ConnectionTriesForTest(2, time.Millisecond)
	t.Cleanup(func() { remote.ConnectionTriesForTest(oldTries, oldWait) })
	t.Setenv("A4_PROBE_FAIL", "") // ssh itself fails, saying nothing at all
	t.Setenv("A4_SSH_SILENT_255", "1")

	var err error
	_, errOut := a4Capture(t, "", func() { err = runSandbox([]string{"-provider", "daytona", "create", "-yes"}) })
	if err == nil {
		t.Fatal("a machine that never answers should fail")
	}
	if !strings.Contains(err.Error(), "the ssh connection failed (255)") {
		t.Fatalf("the reason reads %q", err)
	}
	if !strings.Contains(errOut, "deleted sandbox sbx1-0123456789") || d.state("sbx1-0123456789") != "" {
		t.Fatalf("it was not deleted: %q %s", d.state("sbx1-0123456789"), errOut)
	}
}

// Devin Cloud is no longer a sandbox provider: asking for it says so and
// what to do about a sandbox that is still there, rather than "unknown".
func TestA4SandboxDevinDropped(t *testing.T) {
	a4Env(t)
	var err error
	a4Capture(t, "", func() { err = runSandbox([]string{"-provider", "devin", "ls"}) })
	if err == nil || !strings.Contains(err.Error(), "Devin Cloud is no longer a sandbox provider") || !strings.Contains(err.Error(), "remove the machine") {
		t.Fatalf("devin: %v", err)
	}
	a4Capture(t, "", func() { err = runSandbox([]string{"-provider", "nosuch", "ls"}) })
	if err == nil || !strings.Contains(err.Error(), "none is installed") {
		t.Fatalf("an unknown one with none installed: %v", err)
	}
}

func TestA4TaskInASandbox(t *testing.T) {
	a4Env(t)
	d := newA4Daytona(t)
	_, box := a4SandboxMachine(t)
	local := startA4Server(t, config.SocketPath())
	remoteURL := "https://github.com/o/api.git"
	local.setHandle(func(msg proto.Message, _ *proto.Conn) (any, *proto.Error) {
		if msg.Method == proto.MethodProjectAdd {
			return proto.ProjectInfo{ID: "r1", Name: "api", Git: true, Remote: remoteURL}, nil
		}
		return nil, nil
	})
	box.setHandle(func(msg proto.Message, _ *proto.Conn) (any, *proto.Error) {
		switch msg.Method {
		case proto.MethodProjectClone:
			return proto.ProjectInfo{ID: "s1", Name: "api", Base: "main", Git: true}, nil
		case proto.MethodTaskCreate:
			return proto.PaneInfo{ID: "p1", Cwd: "/home/daytona/api.worktrees/fix", Branch: "api/fix"}, nil
		}
		return nil, nil
	})
	t.Chdir(t.TempDir())
	var err error
	out, errOut := a4Capture(t, "", func() { err = runTask([]string{"-sandbox", "daytona", "-agent", "codex", "fix", "it"}) })
	if err != nil {
		t.Fatalf("%v\n%s", err, errOut)
	}
	if !strings.HasPrefix(out, "p1  /home/daytona/api.worktrees/fix  api/fix  on api-task") {
		t.Fatalf("out %q", out)
	}
	if len(d.created) != 1 || !strings.Contains(errOut, "cloning "+remoteURL) {
		t.Fatalf("created %d, stderr:\n%s", len(d.created), errOut)
	}
	var clone proto.ProjectCloneParams
	box.params(t, proto.MethodProjectClone, &clone)
	var tp proto.TaskCreateParams
	box.params(t, proto.MethodTaskCreate, &tp)
	if clone.URL != remoteURL || clone.Path != "~/api" || tp.ProjectID != "s1" || tp.Agent != "codex" || tp.Prompt != "fix it" {
		t.Fatalf("clone %+v task %+v", clone, tp)
	}

	// Refused before a sandbox is made.
	before := len(d.created)
	for _, args := range [][]string{
		{"-sandbox", "daytona", "-queue", "x"},
		{"-sandbox", "daytona", "-at", "+1h", "x"},
		{"-sandbox", "daytona", "-n", "2", "x"},
		{"-sandbox", "nosuch", "x"},
	} {
		if a4Capture(t, "", func() { err = runTask(args) }); err == nil {
			t.Errorf("%v was taken", args)
		}
	}
	remoteURL = ""
	if a4Capture(t, "", func() { err = runTask([]string{"-sandbox", "daytona", "x"}) }); err == nil || !strings.Contains(err.Error(), "origin remote") {
		t.Fatalf("no remote: %v", err)
	}
	if len(d.created) != before {
		t.Fatalf("a refused task made %d sandboxes", len(d.created)-before)
	}

	// A clone that fails says the sandbox is there, so it isn't forgotten.
	remoteURL = "https://github.com/o/api.git"
	box.setHandle(func(msg proto.Message, _ *proto.Conn) (any, *proto.Error) {
		if msg.Method == proto.MethodProjectClone {
			return nil, proto.Errorf(proto.ErrBadRequest, "authentication required")
		}
		return nil, nil
	})
	if a4Capture(t, "", func() { err = runTask([]string{"-sandbox", "daytona", "x"}) }); err == nil ||
		!strings.Contains(err.Error(), "is up, but cloning failed") || !strings.Contains(err.Error(), "authentication required") {
		t.Fatalf("clone failure: %v", err)
	}
}

// conch sandbox add takes over a sandbox conch lists but has no machine
// for: it is started if stopped, conch installed and the machine saved —
// and never deleted when that fails, since it is somebody's own. One the
// provider does not list for conch is refused: Daytona lists by conch's
// label, and one of its own added anyway would be listed as gone.
func TestA4SandboxAdd(t *testing.T) {
	a4Env(t)
	d := newA4Daytona(t)
	f, _ := a4SandboxMachine(t)
	d.set("sb-mine", "stopped")
	d.set("sb-handmade", "started")
	d.foreign = map[string]bool{"sb-handmade": true}
	if err := os.WriteFile(filepath.Join(os.Getenv("CONCH_HOME"), "config.toml"),
		[]byte("[sandbox.daytona]\nenv = [\"MY_TOKEN\"]\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	var err error
	out, errOut := a4Capture(t, "", func() {
		err = runSandbox([]string{"-provider", "daytona", "add", "-label", "mine", "sb-mine"})
	})
	if err != nil {
		t.Fatalf("add: %v\n%s", err, errOut)
	}
	if out != "added mine (mine): daytona sandbox sb-mine, server pid 777 on sandbox-host\n" {
		t.Fatalf("out %q", out)
	}
	if d.state("sb-mine") != "started" || !strings.Contains(errOut, "Starting sb-mine…") {
		t.Fatalf("not started (%s):\n%s", d.state("sb-mine"), errOut)
	}
	if !strings.Contains(errOut, "if conch did not make this sandbox, [sandbox.daytona] env and auto_stop never reached it") {
		t.Errorf("nothing said about env:\n%s", errOut)
	}
	if strings.Contains(out+errOut, "tok-secret") {
		t.Fatalf("the ssh token was printed:\n%s%s", out, errOut)
	}
	if b, _ := os.ReadFile(filepath.Join(f.dir, "installed.bin")); string(b) != "remote build" {
		t.Fatalf("installed %q", b)
	}
	ms, _ := remote.Machines()
	if len(ms) != 1 || ms[0].ID != "mine" || ms[0].Target != "daytona:sb-mine" {
		t.Fatalf("saved %+v", ms)
	}
	// ls now lists it as the machine, started — not gone, not stray.
	out, errOut = a4Capture(t, "", func() { err = runSandbox([]string{"-provider", "daytona", "ls"}) })
	if err != nil || !strings.Contains(strings.Join(strings.Fields(out), " "), "mine mine sb-mine started") ||
		strings.Contains(errOut, "gone") || strings.Contains(errOut, "no machine here") {
		t.Fatalf("ls after add: %v\n%s%s", err, out, errOut)
	}

	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"add", "sb-mine"}, "sb-mine is already machine mine (mine)"},
		{[]string{"add", "mine"}, "already machine mine"},
		{[]string{"add", "daytona:sb-mine"}, "already machine mine"},
		{[]string{"add", "sb-handmade"}, "sb-handmade is no Daytona sandbox conch lists; conch sandbox -provider daytona ls shows the ones it can add"},
		{[]string{"add", "sb-nowhere"}, "sb-nowhere is no Daytona sandbox conch lists"},
		{[]string{"add", "boat:bx1"}, "is a boat.dev sandbox, not Daytona"},
		{[]string{"add", "dev@host"}, `no sandbox "dev@host"`},
		{[]string{"add"}, "usage: conch sandbox -provider P add"},
		{[]string{"add", "a", "b"}, "usage: conch sandbox -provider P add"},
	} {
		a4Capture(t, "", func() { err = runSandbox(append([]string{"-provider", "daytona"}, c.args...)) })
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%v: %v, want %q", c.args, err, c.want)
		}
	}
	if ms, _ := remote.Machines(); len(ms) != 1 {
		t.Fatalf("a refused add saved a machine: %+v", ms)
	}
	if d.state("sb-handmade") != "started" || strings.Contains(d.called(), "sb-handmade") {
		t.Fatalf("a refused add touched Daytona's own sandbox:\n%s", d.called())
	}

	// A sandbox already running is not started again; one whose setting up
	// fails is left alone, with nothing saved.
	d.set("sb-running", "started")
	t.Setenv("A4_PROBE_FAIL", "tok-secret@gw.test: Permission denied (publickey).")
	_, errOut = a4Capture(t, "", func() { err = runSandbox([]string{"-provider", "daytona", "add", "sb-running"}) })
	if err == nil || !strings.Contains(err.Error(), "Permission denied") || !strings.Contains(err.Error(), "sandbox sb-running is left as it was") {
		t.Fatalf("failed setup: %v", err)
	}
	if strings.Contains(errOut, "Delete it?") || d.state("sb-running") != "started" {
		t.Fatalf("a failed add touched the sandbox (%s):\n%s", d.state("sb-running"), errOut)
	}
	if strings.Contains(d.called(), "/sandbox/sb-running/start") {
		t.Fatalf("a running sandbox was started again:\n%s", d.called())
	}
	if ms, _ := remote.Machines(); len(ms) != 1 {
		t.Fatalf("a failed add saved a machine: %+v", ms)
	}
}

// The provider's own ID names a sandbox's machine too: rm given it removes
// the machine as well as the sandbox, rather than leaving one pointing at
// nothing.
func TestA4SandboxRemoveByProviderID(t *testing.T) {
	a4Env(t)
	d := newA4Daytona(t)
	d.set("sb-123", "stopped")
	if _, err := remote.SaveMachine(remote.Machine{Label: "dt", Target: "daytona:sb-123"}); err != nil {
		t.Fatal(err)
	}
	var err error
	out, errOut := a4Capture(t, "", func() { err = runSandbox([]string{"-provider", "daytona", "rm", "-y", "sb-123"}) })
	if err != nil || !strings.Contains(out, "deleted dt") {
		t.Fatalf("rm: %v\n%s%s", err, out, errOut)
	}
	if d.state("sb-123") != "" {
		t.Fatal("the sandbox is still there")
	}
	if ms, _ := remote.Machines(); len(ms) != 0 {
		t.Fatalf("the machine is still in the catalog: %+v", ms)
	}
}

// conch sandbox providers says which providers are installed and have
// their key here — for a window offering New sandbox… — and what each
// takes where a snapshot goes. conch has none of its own: nothing is
// installed, nothing is offered.
func TestSandboxProviders(t *testing.T) {
	a4Env(t)
	var err error
	out, _ := a4Capture(t, "", func() { err = runSandbox([]string{"providers", "-json"}) })
	if err != nil || strings.TrimSpace(out) != "[]" {
		t.Fatalf("none installed: %q %v", out, err)
	}
	installProviderFile(t, "daytona", "https://app.daytona.io/api")
	installProviderFile(t, "boat", "https://boat.dev/api/v1")
	installProviderFile(t, "tensorlake", "https://api.tensorlake.ai")
	t.Setenv("DAYTONA_API_KEY", "k-test")
	out, _ = a4Capture(t, "", func() { err = runSandbox([]string{"providers", "-json"}) })
	if err != nil {
		t.Fatal(err)
	}
	var ps []providerJSON
	if err := json.Unmarshal([]byte(strings.TrimSpace(out)), &ps); err != nil {
		t.Fatalf("%q: %v", out, err)
	}
	by := map[string]providerJSON{}
	for _, p := range ps {
		by[p.Name] = p
	}
	if len(ps) != 3 || by["devin"].Name != "" {
		t.Fatalf("providers: %+v", ps)
	}
	if d := by["daytona"]; !d.Ready || d.Why != "" || d.Label != "Daytona" || d.File == "" || !d.Adapted {
		t.Errorf("daytona with its key, a file of one's own: %+v", d)
	}
	if b := by["boat"]; b.Ready || !strings.Contains(b.Why, "BOAT_API_KEY") || len(b.Sizes) != 3 || b.Label != "boat.dev" {
		t.Errorf("boat without its key: %+v", b)
	}
	// Tensorlake is offered now, its note saying how to register a key in
	// the words today's tl takes.
	if tl := by["tensorlake"]; !strings.Contains(tl.Note, "tl sbx ssh keys add") {
		t.Errorf("tensorlake's note: %+v", tl)
	}
	// No -provider needed, and the table says the same.
	out, _ = a4Capture(t, "", func() { err = runSandbox([]string{"providers"}) })
	if err != nil || !strings.Contains(out, "daytona") || !strings.Contains(out, "no: set $BOAT_API_KEY") {
		t.Fatalf("table: %q %v", out, err)
	}
	a4Capture(t, "", func() { err = runSandbox([]string{"providers", "-x"}) })
	if err == nil {
		t.Error("providers -x was taken")
	}
}

// A gateway that lets in only keys registered with the account refused
// the key: said in plain words with how to register it, not as ssh's
// "never answered: Permission denied (publickey)" with advice about ssh
// prompts — which is all a Tensorlake sandbox said, left running.
func TestRefusedKeyIsSaidPlainly(t *testing.T) {
	a4Env(t)
	installProviderFile(t, "tensorlake", "https://api.tensorlake.ai")
	installProviderFile(t, "daytona", "https://app.daytona.io/api")
	denied := errors.New("sandbox-53t13lfs never answered: 53t13lfs@sandbox.tensorlake.ai: Permission denied (publickey). (run `conch machine add` in a terminal once to answer ssh prompts, or load your key with ssh-add)")
	tl, err := sandbox.Open("tensorlake", config.SandboxCfg{})
	if err != nil {
		t.Fatal(err)
	}
	err = refusedKey(tl, denied)
	for _, want := range []string{"Tensorlake refused your ssh key", "tl login", "env -u TENSORLAKE_API_KEY tl sbx ssh keys add"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("no %q in %q", want, err)
		}
	}
	// Anything else is as it was.
	other := errors.New("sandbox-53t13lfs never answered: connection timed out")
	if got := refusedKey(tl, other); got != other {
		t.Fatalf("another failure was reworded: %v", got)
	}
	// And a provider that hands out its own credential is not one to
	// register a key with: ssh's words stand.
	d, _ := sandbox.Open("daytona", config.SandboxCfg{})
	if got := refusedKey(d, denied); got != denied {
		t.Fatalf("a provider that authorizes its key was told to register one: %v", got)
	}
}

// Daytona deletes in the background, and for some seconds after rm says
// "deleted" its list still has the sandbox as started (#199). ls shows it
// as deleting, and not as a stray sandbox that costs until somebody
// deletes it; once the provider stops listing it, so does conch.
func TestA4SandboxListJustDeleted(t *testing.T) {
	a4Env(t)
	d := newA4Daytona(t)
	d.set("sb-live", "started")
	d.set("sb-other", "started")
	if _, err := remote.SaveMachine(remote.Machine{Label: "live", Target: "daytona:sb-live"}); err != nil {
		t.Fatal(err)
	}
	var err error
	a4Capture(t, "", func() { err = runSandbox([]string{"-provider", "daytona", "rm", "-y", "live"}) })
	if err != nil || d.state("sb-live") != "" {
		t.Fatalf("rm: %v", err)
	}
	// Also an id given straight, with no machine.
	a4Capture(t, "", func() { err = runSandbox([]string{"-provider", "daytona", "rm", "-y", "sb-other"}) })
	if err != nil {
		t.Fatalf("rm by id: %v", err)
	}
	d.set("sb-live", "started") // still listed, as Daytona does for a while
	d.set("sb-other", "started")
	out, errOut := a4Capture(t, "", func() { err = runSandbox([]string{"-provider", "daytona", "ls"}) })
	if err != nil {
		t.Fatal(err)
	}
	flat := func(s string) string { return strings.Join(strings.Fields(s), " ") }
	rows := strings.Split(strings.TrimSpace(out), "\n")
	slices.Sort(rows[1:]) // the provider lists in no particular order
	if len(rows) != 3 || flat(rows[1]) != "- - sb-live deleting 1 vCPU, 1 GiB, 3 GiB disk" || flat(rows[2]) != "- - sb-other deleting 1 vCPU, 1 GiB, 3 GiB disk" {
		t.Fatalf("ls:\n%s", out)
	}
	if strings.Contains(errOut, "no machine here") {
		t.Fatalf("a sandbox just deleted was called a stray:\n%s", errOut)
	}
	// Gone from the provider's list: forgotten here too, and a sandbox of
	// that id seen later is listed as it is.
	d.mu.Lock()
	delete(d.boxes, "sb-live")
	delete(d.boxes, "sb-other")
	d.mu.Unlock()
	a4Capture(t, "", func() { err = runSandbox([]string{"-provider", "daytona", "ls"}) })
	d.set("sb-other", "started")
	out, errOut = a4Capture(t, "", func() { err = runSandbox([]string{"-provider", "daytona", "ls"}) })
	if err != nil || !strings.Contains(flat(out), "sb-other started") || !strings.Contains(errOut, "1 with no machine here") {
		t.Fatalf("after the provider let it go: %v\n%s\n%s", err, out, errOut)
	}
}

// What conch deleted is kept for a while only, and a damaged record is
// ignored rather than failing ls.
func TestDeletedSandboxesRecord(t *testing.T) {
	a4Env(t)
	now := time.Now()
	noteDeletedSandbox("daytona", "a", now.Add(-2*deletingFor))
	noteDeletedSandbox("daytona", "b", now)
	noteDeletedSandbox("boat", "c", now)
	got := deletedSandboxes("daytona", now)
	if len(got) != 1 || !got["b"] {
		t.Fatalf("recent: %v", got)
	}
	os.WriteFile(deletedSandboxesFile(), []byte("{not json"), 0o600)
	if got := deletedSandboxes("daytona", now); len(got) != 0 {
		t.Fatalf("damaged: %v", got)
	}
	noteDeletedSandbox("daytona", "d", now) // writing over a damaged one
	if got := deletedSandboxes("daytona", now); !got["d"] {
		t.Fatalf("after damage: %v", got)
	}
}

// conch sandbox -provider P settings says what the provider's file lets be
// chosen, each setting's choices read live where the file says to (a
// failure said beside the setting, not instead of the rest), the sizes,
// and what config.toml chose — for Settings and the New Sandbox sheet.
func TestSandboxSettings(t *testing.T) {
	a4Env(t)
	d := newA4Daytona(t)
	_ = d
	os.WriteFile(filepath.Join(os.Getenv("CONCH_HOME"), "config.toml"),
		[]byte("[sandbox.daytona]\ntarget = \"eu\"\nsnapshot = \"conch-dev\"\ncpu = 2\n"), 0o600)
	out, _, err := a4Out(t, func() error { return runSandbox([]string{"-provider", "daytona", "settings", "-json"}) })
	if err != nil {
		t.Fatal(err)
	}
	var got sandboxSettingsJSON
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("%q: %v", out, err)
	}
	if got.Name != "daytona" || got.Label != "Daytona" || !got.Ready || got.KeyEnv != "DAYTONA_API_KEY" {
		t.Fatalf("head: %+v", got)
	}
	if len(got.Settings) != 2 || got.Settings[0].Key != "region" || len(got.Settings[0].Choices) != 2 || got.Settings[1].Key != "image" || !got.Settings[1].Free {
		t.Fatalf("settings: %+v", got.Settings)
	}
	// The image's choices come from the API; this fake has no snapshot
	// list, which is said beside it.
	if got.Settings[1].Error == "" && len(got.Settings[1].Choices) == 0 {
		t.Fatalf("image choices: %+v", got.Settings[1])
	}
	// No sizes: a snapshot sets a Daytona sandbox's, so none is offered.
	if len(got.Size.CPU) != 0 || len(got.Size.Names) != 0 {
		t.Fatalf("size: %+v", got.Size)
	}
	if got.Chosen.Region != "eu" || got.Chosen.Image != "conch-dev" || got.Chosen.CPU != 2 {
		t.Fatalf("chosen from the older keys: %+v", got.Chosen)
	}
	// A table for people, too.
	out, _, err = a4Out(t, func() error { return runSandbox([]string{"-provider", "daytona", "settings"}) })
	if err != nil || !strings.Contains(out, "Region") || !strings.Contains(out, "us, eu") || !strings.Contains(out, "eu (chosen)") {
		t.Fatalf("table: %q %v", out, err)
	}
	if _, _, err := a4Out(t, func() error { return runSandbox([]string{"-provider", "daytona", "settings", "extra"}) }); err == nil {
		t.Fatal("extra arguments were taken")
	}
}

// A sandbox's region, image and size can be chosen for it alone, over what
// config.toml chose for the provider; one the file does not offer is
// refused before anything is made.
func TestA4SandboxCreateChoosesRegionImageSize(t *testing.T) {
	a4Env(t)
	d := newA4Daytona(t)
	a4SandboxMachine(t)
	os.WriteFile(filepath.Join(os.Getenv("CONCH_HOME"), "config.toml"), []byte("[sandbox.daytona]\nregion = \"us\"\nimage = \"base\"\n"), 0o600)
	var err error
	_, errOut := a4Capture(t, "", func() {
		err = runSandbox([]string{"-provider", "daytona", "create", "-label", "eu-box", "-region", "eu", "-image", "conch-dev", "-yes"})
	})
	if err != nil {
		t.Fatalf("create: %v\n%s", err, errOut)
	}
	if body := d.created[0]; body["target"] != "eu" || body["snapshot"] != "conch-dev" || body["cpu"] != nil {
		t.Fatalf("create body %v", body)
	}
	before := len(d.created)
	a4Capture(t, "", func() { err = runSandbox([]string{"-provider", "daytona", "create", "-region", "mars"}) })
	if err == nil || !strings.Contains(err.Error(), "us, eu") || len(d.created) != before {
		t.Fatalf("a region Daytona has not: %v (%d made)", err, len(d.created)-before)
	}
	a4Capture(t, "", func() { err = runSandbox([]string{"-provider", "daytona", "create", "-size", "large"}) })
	if err == nil || !strings.Contains(err.Error(), "no named sizes") || len(d.created) != before {
		t.Fatalf("a named size on Daytona: %v", err)
	}
	a4Capture(t, "", func() { err = runSandbox([]string{"-provider", "daytona", "create", "-image", "a", "-snapshot", "b"}) })
	if err == nil || !strings.Contains(err.Error(), "-image or -snapshot") {
		t.Fatalf("both: %v", err)
	}
}

// InstaBox's settings: the sizes its plan allows, read live; its
// templates; and which parts of a size it takes (no disk). create takes a
// template and a size for that sandbox alone.
func TestSandboxSettingsInstabox(t *testing.T) {
	a4Env(t)
	var mu sync.Mutex
	var created []map[string]any
	templates := `{"templates":[{"id":"agent-browser","creatable":true},{"id":"ci","creatable":true}]}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch {
		case r.URL.Path == "/v1/orgs":
			fmt.Fprint(w, `{"orgs":[{"allowedSpecs":[{"vcpus":2,"memMiB":4096},{"vcpus":4,"memMiB":8192}]}]}`)
		case r.URL.Path == "/v1/templates":
			fmt.Fprint(w, templates)
		case r.URL.Path == "/v1/snapshots":
			fmt.Fprint(w, `{"snapshots":[]}`)
		case r.Method == "POST" && r.URL.Path == "/v1/machines":
			var b map[string]any
			_ = json.NewDecoder(r.Body).Decode(&b)
			created = append(created, b)
			fmt.Fprint(w, `{"machineId":"m_1"}`)
		case r.URL.Path == "/v1/machines/m_1":
			fmt.Fprint(w, `{"id":"m_1","name":"conch-x","state":"failed","lastError":{"message":"no capacity"}}`)
		default:
			w.WriteHeader(404)
		}
	}))
	t.Cleanup(srv.Close)
	t.Setenv("INSTABOX_API_KEY", "ibk_test")
	installProviderFile(t, "instabox", srv.URL)
	os.WriteFile(filepath.Join(os.Getenv("CONCH_HOME"), "config.toml"), []byte("[sandbox.instabox]\ntemplate = \"ci\"\n"), 0o600)
	out, _, err := a4Out(t, func() error { return runSandbox([]string{"-provider", "instabox", "settings", "-json"}) })
	var got sandboxSettingsJSON
	if err != nil || json.Unmarshal([]byte(out), &got) != nil {
		t.Fatalf("%q %v", out, err)
	}
	if len(got.Sizes) != 2 || got.Sizes[1] != (sandbox.SizeOption{CPU: 4, Memory: 8}) || got.SizeError != "" {
		t.Fatalf("sizes %+v %q", got.Sizes, got.SizeError)
	}
	if strings.Join(got.Takes, ",") != "cpu,memory" || got.Chosen.Template != "ci" {
		t.Fatalf("takes %v, template %q", got.Takes, got.Chosen.Template)
	}
	if s := got.Settings; len(s) != 2 || s[0].Key != "template" || len(s[0].Choices) != 2 {
		t.Fatalf("settings %+v", s)
	}
	out, _, _ = a4Out(t, func() error { return runSandbox([]string{"-provider", "instabox", "settings"}) })
	if !strings.Contains(out, "2 vCPU · 4 GiB, 4 vCPU · 8 GiB") {
		t.Fatalf("table: %q", out)
	}
	a4Capture(t, "", func() {
		err = runSandbox([]string{"-provider", "instabox", "create", "-template", "agent-browser", "-cpu", "2", "-memory", "4", "-yes"})
	})
	mu.Lock()
	defer mu.Unlock()
	if len(created) != 1 || created[0]["templateId"] != "agent-browser" || created[0]["vcpus"] != 2.0 || created[0]["memMiB"] != 4096.0 {
		t.Fatalf("create: %v %v", created, err)
	}
	// No templates at all: an empty list, never null, which Conch.app
	// cannot read.
	templates = `{"templates":[]}`
	mu.Unlock()
	out, _, err = a4Out(t, func() error { return runSandbox([]string{"-provider", "instabox", "settings", "-json"}) })
	mu.Lock()
	if err != nil || strings.Contains(strings.ReplaceAll(out, " ", ""), `"choices":null`) || !strings.Contains(strings.ReplaceAll(out, " ", ""), `"choices":[]`) {
		t.Fatalf("no templates: %q %v", out, err)
	}
}
