// Package latency writes down when typing and its echo pass each step on
// their way between Conch.app's terminal and a pane's program, for the
// app's typing measurement (Window → Typing Latency). It is off unless a
// file is named: `conch attach` writes its own steps when
// CONCH_LATENCY_TRACE is in its environment, and a pane writes the
// server's steps when it was created with that variable in its Env — so
// only the probe's pane and its attach are traced, never the person's own.
//
// One JSON object a line, appended: the wall clock in microseconds (every
// process on the machine reads the same one, so the app, attach and the
// server can be put on one time line), the step, and what passed. Lines
// are short and written whole in one write to a file opened for
// appending, so three processes can share one file.
package latency

import (
	"encoding/json"
	"os"
	"strings"
	"sync"
	"time"
)

// Env names the file the steps are written to.
const Env = "CONCH_LATENCY_TRACE"

// Suffix is what a trace file's name must end with. The pane's Env is
// anybody's to fill — an agent can create a pane — so the server appends
// only to a file that is plainly a trace, never to one somebody named to
// spoil it.
const Suffix = ".latency.jsonl"

// keep is how much of what passed is written down: enough to tell the
// probe's keys apart, never a screenful.
const keep = 32

// Tracer appends steps to one file. A nil Tracer writes nothing, so a
// caller marks unconditionally.
type Tracer struct {
	mu sync.Mutex
	f  *os.File
	// pane names whose steps these are, for the server's lines: one file
	// could be named by more than one pane.
	pane string
}

// Open returns a tracer writing to path, or nil when path is empty, is
// not a trace file, or cannot be opened.
func Open(path, pane string) *Tracer {
	if path == "" || !strings.HasSuffix(path, Suffix) {
		return nil
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o600)
	if err != nil {
		return nil
	}
	return &Tracer{f: f, pane: pane}
}

// FromEnv is Open for the file this process's environment names.
func FromEnv() *Tracer { return Open(os.Getenv(Env), "") }

// FromList is Open for the file a KEY=VALUE list names (a pane's Env).
func FromList(env []string, pane string) *Tracer {
	for _, kv := range env {
		if v, ok := strings.CutPrefix(kv, Env+"="); ok {
			return Open(v, pane)
		}
	}
	return nil
}

// line is one step as written.
type line struct {
	T    int64  `json:"t"`              // microseconds since the epoch
	At   string `json:"at"`             // the step, e.g. "attach.in"
	N    int    `json:"n"`              // bytes that passed
	B    string `json:"b,omitempty"`    // the first of them
	Pane string `json:"pane,omitempty"` // the server's steps: which pane
}

// Mark writes down that b passed step at, now.
func (t *Tracer) Mark(at string, b []byte) {
	if t == nil {
		return
	}
	now := time.Now().UnixMicro()
	l := line{T: now, At: at, N: len(b), Pane: t.pane}
	if len(b) > keep {
		b = b[:keep]
	}
	l.B = string(b)
	out, err := json.Marshal(l)
	if err != nil {
		return
	}
	out = append(out, '\n')
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.f != nil {
		t.f.Write(out) //nolint:errcheck // a lost mark is a gap in the report, nothing worse
	}
}

// Close closes the file; marks after it are dropped.
func (t *Tracer) Close() {
	if t == nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.f != nil {
		t.f.Close() //nolint:errcheck
		t.f = nil
	}
}
