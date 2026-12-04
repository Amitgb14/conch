package pane

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Amitgb14/conch/internal/proto"
)

func TestReadHistoryWhole(t *testing.T) {
	p := startPrinter(t, forty, "Mark-End")
	want, history := p.textLines()
	r := p.ReadHistory(0, 0)
	if !slices.Equal(r.Lines, want) || r.Start != 0 || r.Total != len(want) || r.History != history || r.Alt {
		t.Fatalf("got start %d total %d history %d alt %v, %d lines; want %d lines, history %d", r.Start, r.Total, r.History, r.Alt, len(r.Lines), len(want), history)
	}
	if history == 0 || r.Lines[0] != "line-1" {
		t.Fatalf("history %d, first %q", history, r.Lines[0])
	}
	// The cursor is on the screen, below Mark-End.
	if r.Cursor == nil || r.Lines[r.History+r.Cursor.Row-1] != "Mark-End" {
		t.Fatalf("cursor %+v", r.Cursor)
	}
}

func TestReadHistoryPages(t *testing.T) {
	p := startPrinter(t, forty, "Mark-End")
	want, _ := p.textLines()
	n := len(want)

	// Exactly as many as there are: all of them, from 0.
	if r := p.ReadHistory(0, n); r.Start != 0 || len(r.Lines) != n {
		t.Fatalf("limit = total: start %d, %d lines", r.Start, len(r.Lines))
	}
	// One fewer: the first line is left for the next part.
	r := p.ReadHistory(0, n-1)
	if r.Start != 1 || len(r.Lines) != n-1 || r.Lines[0] != want[1] {
		t.Fatalf("limit = total-1: start %d, %d lines", r.Start, len(r.Lines))
	}
	if r = p.ReadHistory(r.Start, n-1); r.Start != 0 || len(r.Lines) != 1 || r.Lines[0] != want[0] {
		t.Fatalf("the part before: start %d %q", r.Start, r.Lines)
	}

	// Paging back seven at a time puts the whole together again.
	var got []string
	before := 0
	for i := 0; ; i++ {
		part := p.ReadHistory(before, 7)
		if len(part.Lines) > 7 || part.Total != n {
			t.Fatalf("part %d: %d lines of %d", i, len(part.Lines), part.Total)
		}
		got = append(slices.Clone(part.Lines), got...)
		if part.Start == 0 {
			break
		}
		before = part.Start
	}
	if !slices.Equal(got, want) {
		t.Fatalf("paged:\n%q\nwant\n%q", got, want)
	}

	// Before past the end is the end; a limit past the most is the most.
	if r := p.ReadHistory(n+50, 3); r.Start != n-3 || len(r.Lines) != 3 {
		t.Fatalf("before past the end: start %d", r.Start)
	}
	if r := p.ReadHistory(0, proto.PaneReadMax*3); len(r.Lines) != n {
		t.Fatalf("big limit: %d lines", len(r.Lines))
	}
}

func TestReadHistoryEmpty(t *testing.T) {
	p := startPrinter(t, `echo Mark-End`, "Mark-End")
	r := p.ReadHistory(0, 0)
	if r.History != 0 || r.Start != 0 || len(r.Lines) != 8 || r.Total != 8 || r.Lines[0] != "Mark-End" {
		t.Fatalf("got %+v", r)
	}
}

func TestReadHistoryWideAndWrapped(t *testing.T) {
	// A line longer than the 40-column pane comes back as the rows it took.
	long := strings.Repeat("ab", 25)
	p := startPrinter(t, `echo "日本 wide"; echo `+long+`; echo Mark-End`, "Mark-End")
	r := p.ReadHistory(0, 0)
	if r.Lines[0] != "日本 wide" {
		t.Fatalf("wide line %q", r.Lines[0])
	}
	if r.Lines[1] != long[:40] || r.Lines[2] != long[40:] {
		t.Fatalf("wrapped rows %q %q", r.Lines[1], r.Lines[2])
	}
}

func TestReadHistoryAlternateScreen(t *testing.T) {
	p := startPrinter(t, `echo main-before; printf '\033[?1049h'; sleep 0.3; i=1; while [ $i -le 30 ]; do echo "alt-$i"; i=$((i+1)); done; echo Alt-End`, "Alt-End")
	deadline := time.Now().Add(5 * time.Second)
	for p.History() == 0 && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	r := p.ReadHistory(0, 0)
	if !r.Alt || r.History == 0 || r.Lines[0] != "alt-1" {
		t.Fatalf("alt %v history %d first %q", r.Alt, r.History, r.Lines)
	}
	if slices.Contains(r.Lines, "main-before") {
		t.Fatal("the main screen's lines are not the alternate screen's history")
	}
}

func TestReadHistoryAfterExit(t *testing.T) {
	p, err := Start(Options{ID: "s1", Command: []string{"/bin/sh", "-c", forty}, Env: []string{"ENV="}, Cols: 40, Rows: 8})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.Close)
	select {
	case <-p.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("program never ended")
	}
	waitScreen(t, p, "Mark-End")
	r := p.ReadHistory(0, 0)
	if r.History == 0 || r.Lines[0] != "line-1" {
		t.Fatalf("after exit: history %d, %q", r.History, r.Lines[:1])
	}
}

// A pane made shorter with its cursor on the last row keeps the rows above
// the cursor, as xterm, tmux and Ghostty do: the top rows go into history
// and the cursor's line stays on screen. conch's emulator keeps the top
// and drops the bottom instead — the prompt and the rows above it are
// gone from the screen and never reach history, so copy mode and search
// cannot find them. Seen when Conch.app resized a pane from 40 rows to 35.
func TestShrinkingKeepsTheCursorsRows(t *testing.T) {
	t.Skip("bug: charmbracelet/x/vt's Resize drops the bottom rows on a shrink rather than scrolling the top into history (internal/pane resize)")
	p := textPane(40, 10)
	var b strings.Builder
	for i := 0; i < 9; i++ {
		fmt.Fprintf(&b, "row %d\r\n", i)
	}
	b.WriteString("$ ")
	p.feed(b.String())
	if err := p.Resize(40, 5); err != nil {
		t.Fatal(err)
	}
	if got, want := p.PlainLines(), []string{"row 5", "row 6", "row 7", "row 8", "$"}; !slices.Equal(got, want) {
		t.Fatalf("screen after the shrink = %q, want %q", got, want)
	}
	all := p.ReadHistory(0, 100).Lines
	for i := 0; i < 9; i++ {
		if !slices.Contains(all, fmt.Sprintf("row %d", i)) {
			t.Fatalf("row %d is in neither history nor the screen: %q", i, all)
		}
	}
}
