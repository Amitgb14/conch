package pane

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Amitgb14/conch/internal/latency"
)

type traceLine struct {
	T    int64  `json:"t"`
	At   string `json:"at"`
	B    string `json:"b"`
	Pane string `json:"pane"`
}

func readTrace(t *testing.T, path string) []traceLine {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	var out []traceLine
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		var l traceLine
		if err := json.Unmarshal(sc.Bytes(), &l); err != nil {
			t.Fatalf("bad trace line %q: %v", sc.Text(), err)
		}
		out = append(out, l)
	}
	return out
}

// A pane created with the trace variable writes down a key's way through
// it — typed, written to the pty, its echo read back and handed to a raw
// client — in that order, all marked as this pane's.
func TestTraceMarksTypingAndEcho(t *testing.T) {
	path := filepath.Join(t.TempDir(), "probe"+latency.Suffix)
	// The terminal's own echo, with nothing of a program's in between:
	// what the measurement's probe pane runs.
	p, err := Start(Options{
		ID:      "lat1",
		Command: []string{"/bin/sh", "-c", "stty raw echo; echo ready-$((1+1)); exec cat >/dev/null"},
		Env:     []string{latency.Env + "=" + path},
		Cols:    40,
		Rows:    5,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.Close)
	waitScreen(t, p, "ready-2")
	_, _, _, sub := p.SubscribeRaw()
	defer p.UnsubscribeRaw(sub)

	if err := p.SendText("Q", false); err != nil {
		t.Fatal(err)
	}
	rawUntil(t, sub, "Q")

	want := []string{"pane.typed", "pane.write", "pane.read", "pane.raw"}
	var got []traceLine
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		got = nil
		for _, l := range readTrace(t, path) {
			if strings.Contains(l.B, "Q") {
				got = append(got, l)
			}
		}
		if len(got) >= len(want) {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if len(got) < len(want) {
		t.Fatalf("steps for the key = %+v, want %v", got, want)
	}
	for i, at := range want {
		if got[i].At != at {
			t.Fatalf("step %d = %q, want %q (all: %+v)", i, got[i].At, at, got)
		}
		if got[i].Pane != "lat1" {
			t.Errorf("step %s marked for pane %q", at, got[i].Pane)
		}
		if i > 0 && got[i].T < got[i-1].T {
			t.Errorf("step %s at %d is before %s at %d", at, got[i].T, got[i-1].At, got[i-1].T)
		}
	}
}

// A pane created without it, which is every pane but the probe's,
// writes nothing — and neither does one asked to write to a file that is
// not a trace.
func TestNoTraceWithoutTheVariable(t *testing.T) {
	dir := t.TempDir()
	victim := filepath.Join(dir, "notes.txt")
	os.WriteFile(victim, []byte("keep\n"), 0o600)
	p, err := Start(Options{
		ID:      "lat2",
		Command: []string{"/bin/sh"},
		Env:     []string{"PS1=$ ", "ENV=", latency.Env + "=" + victim},
		Cols:    40,
		Rows:    5,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.Close)
	if p.trace != nil {
		t.Fatal("a pane traced into a file that is not a trace")
	}
	_ = p.SendText("echo hi-$((2+2))\n", false)
	waitScreen(t, p, "hi-4")
	if b, _ := os.ReadFile(victim); string(b) != "keep\n" {
		t.Errorf("file changed: %q", b)
	}
	q := startShell(t)
	if q.trace != nil {
		t.Error("a plain pane has a tracer")
	}
}
