package server

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A crash that empties or cuts the run log must not lose the agents and
// teams it held: the copy kept by the save before is read instead, and the
// broken file is set aside rather than written over.
func TestRunLogSurvivesABrokenWrite(t *testing.T) {
	now := time.Now()
	good, _ := json.Marshal(runLogFile{Active: []agentRun{
		{Pane: "p1", Agent: "claude", Dir: "/a", Session: "s1", Team: "red", Seen: now},
	}})
	for name, broken := range map[string][]byte{
		"empty":     {},
		"truncated": good[:len(good)/2],
		"missing":   nil,
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "agent-runs.json")
			os.WriteFile(path+".bak", good, 0o600)
			if broken != nil {
				os.WriteFile(path, broken, 0o600)
			}
			fresh := loadRunLog(dir, false).takeFresh()
			if len(fresh) != 1 || fresh[0].Session != "s1" || fresh[0].Team != "red" {
				t.Fatalf("fresh from the saved copy: %+v", fresh)
			}
			corrupt, _ := filepath.Glob(path + ".corrupt-*")
			if broken == nil && len(corrupt) != 0 {
				t.Fatalf("nothing to set aside: %v", corrupt)
			}
			if broken != nil {
				if len(corrupt) != 1 {
					t.Fatalf("the broken log is set aside: %v", corrupt)
				}
				if b, _ := os.ReadFile(corrupt[0]); string(b) != string(broken) {
					t.Fatalf("set aside as it was: %q", b)
				}
			}
			// What settle wrote is readable and holds the run, now interrupted.
			var f runLogFile
			if b, _ := os.ReadFile(path); json.Unmarshal(b, &f) != nil || len(f.Interrupted) != 1 {
				t.Fatalf("written back: %s", b)
			}
		})
	}
}

func TestRunLogBrokenWithNoCopy(t *testing.T) {
	for name, bak := range map[string][]byte{"no copy": nil, "copy broken too": []byte("{")} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "agent-runs.json")
			os.WriteFile(path, []byte(`{"active":[`), 0o600)
			if bak != nil {
				os.WriteFile(path+".bak", bak, 0o600)
			}
			l := loadRunLog(dir, false)
			if fresh := l.takeFresh(); len(fresh) != 0 {
				t.Fatalf("nothing to resume: %+v", fresh)
			}
			if corrupt, _ := filepath.Glob(path + ".corrupt-*"); len(corrupt) != 1 {
				t.Fatalf("still set aside: %v", corrupt)
			}
		})
	}
}

// Each save keeps the one before it as .bak, and leaves no temp file.
func TestRunLogSaveKeepsThePrevious(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "agent-runs.json")
	l := loadRunLog(dir, false)
	l.mu.Lock()
	l.active["p1"] = agentRun{Pane: "p1", Agent: "claude", Session: "first", Seen: time.Now()}
	l.saveLocked()
	if _, err := os.Stat(path + ".bak"); !os.IsNotExist(err) {
		t.Fatalf("no previous file, no copy: %v", err)
	}
	l.active["p1"] = agentRun{Pane: "p1", Agent: "claude", Session: "second", Seen: time.Now()}
	l.saveLocked()
	l.mu.Unlock()
	cur, _ := os.ReadFile(path)
	bak, _ := os.ReadFile(path + ".bak")
	if !strings.Contains(string(cur), "second") || !strings.Contains(string(bak), "first") {
		t.Fatalf("current %s\nbak %s", cur, bak)
	}
	if _, err := os.Stat(path + ".tmp"); !os.IsNotExist(err) {
		t.Fatalf("temp file left: %v", err)
	}
}

func TestWriteDurableUnwritableDir(t *testing.T) {
	if err := writeDurable(filepath.Join(t.TempDir(), "no", "such", "f.json"), []byte("{}")); err == nil {
		t.Fatal("a missing folder is an error")
	}
}
