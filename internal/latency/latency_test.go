package latency

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func readLines(t *testing.T, path string) []line {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var out []line
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		var l line
		if err := json.Unmarshal(sc.Bytes(), &l); err != nil {
			t.Fatalf("bad line %q: %v", sc.Text(), err)
		}
		out = append(out, l)
	}
	return out
}

func TestMarkWritesLines(t *testing.T) {
	path := filepath.Join(t.TempDir(), "run"+Suffix)
	tr := Open(path, "p1")
	if tr == nil {
		t.Fatal("no tracer for a trace file")
	}
	tr.Mark("pane.read", []byte("a"))
	tr.Mark("pane.raw", []byte(strings.Repeat("x", 100)))
	tr.Mark("pane.read", nil)
	tr.Close()
	tr.Mark("after", []byte("z")) // dropped, not a panic
	ls := readLines(t, path)
	if len(ls) != 3 {
		t.Fatalf("lines = %d, want 3: %+v", len(ls), ls)
	}
	if ls[0].At != "pane.read" || ls[0].B != "a" || ls[0].N != 1 || ls[0].Pane != "p1" || ls[0].T <= 0 {
		t.Errorf("first = %+v", ls[0])
	}
	if ls[1].N != 100 || len(ls[1].B) != keep {
		t.Errorf("long piece not cut: n=%d len(b)=%d", ls[1].N, len(ls[1].B))
	}
	if ls[2].N != 0 || ls[2].B != "" {
		t.Errorf("empty piece = %+v", ls[2])
	}
	if ls[1].T < ls[0].T || ls[2].T < ls[1].T {
		t.Errorf("times go back: %d %d %d", ls[0].T, ls[1].T, ls[2].T)
	}
}

func TestOpenRefuses(t *testing.T) {
	dir := t.TempDir()
	for _, p := range []string{"", filepath.Join(dir, "notes.txt"), filepath.Join(dir, "missing", "x"+Suffix)} {
		if tr := Open(p, ""); tr != nil {
			tr.Close()
			t.Errorf("Open(%q) gave a tracer", p)
		}
	}
	// A file that is not a trace is never touched.
	victim := filepath.Join(dir, ".zshrc")
	os.WriteFile(victim, []byte("keep\n"), 0o600)
	if tr := Open(victim, ""); tr != nil {
		t.Error("opened a file that is not a trace")
	}
	if b, _ := os.ReadFile(victim); string(b) != "keep\n" {
		t.Errorf("victim changed: %q", b)
	}
}

func TestNilTracer(t *testing.T) {
	var tr *Tracer
	tr.Mark("x", []byte("y"))
	tr.Close()
}

func TestFromListAndEnv(t *testing.T) {
	path := filepath.Join(t.TempDir(), "p"+Suffix)
	if FromList([]string{"A=1", "B=2"}, "p") != nil {
		t.Error("traced without the variable")
	}
	tr := FromList([]string{"A=1", Env + "=" + path}, "p9")
	if tr == nil {
		t.Fatal("no tracer from the list")
	}
	tr.Mark("pane.write", []byte("q"))
	tr.Close()
	if ls := readLines(t, path); len(ls) != 1 || ls[0].Pane != "p9" {
		t.Errorf("lines = %+v", ls)
	}
	t.Setenv(Env, "")
	if FromEnv() != nil {
		t.Error("traced with the variable empty")
	}
	t.Setenv(Env, path)
	if tr := FromEnv(); tr == nil {
		t.Error("no tracer from the environment")
	} else {
		tr.Close()
	}
}

// Several writers, as attach and the server are, never interleave inside
// a line.
func TestConcurrentWritersKeepLinesWhole(t *testing.T) {
	path := filepath.Join(t.TempDir(), "c"+Suffix)
	a, b := Open(path, "a"), Open(path, "b")
	var wg sync.WaitGroup
	for _, tr := range []*Tracer{a, b} {
		wg.Add(1)
		go func(tr *Tracer) {
			defer wg.Done()
			for i := 0; i < 200; i++ {
				tr.Mark("step", []byte(strings.Repeat("k", 20)))
			}
		}(tr)
	}
	wg.Wait()
	a.Close()
	b.Close()
	if ls := readLines(t, path); len(ls) != 400 {
		t.Errorf("lines = %d, want 400", len(ls))
	}
}
