package pane

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

// logLines is n lines of plain output, as `cat` of a log prints them.
func logLines(n int) string {
	var b strings.Builder
	for i := range n {
		fmt.Fprintf(&b, "2026-12-04T01:30:%02d INFO request %d handled in 3.2ms path=/api/v1/items\r\n", i%60, i)
	}
	return b.String()
}

// styledLines is n lines with colours, as a test run or a diff prints them.
func styledLines(n int) string {
	var b strings.Builder
	for i := range n {
		fmt.Fprintf(&b, "\x1b[32m+\x1b[0m \x1b[1;34mfunc\x1b[0m handler%d(\x1b[33mw\x1b[0m http.ResponseWriter) { \x1b[2m// %d\x1b[0m }\r\n", i, i)
	}
	return b.String()
}

// repaints is a full-screen program redrawing every row, frame after
// frame, each frame a synchronized update, as an agent's interface does.
func repaints(frames, cols, rows int) string {
	var b strings.Builder
	b.WriteString("\x1b[?1049h")
	for f := range frames {
		b.WriteString("\x1b[?2026h")
		for y := range rows {
			fmt.Fprintf(&b, "\x1b[%d;1H\x1b[38;2;217;119;87m●\x1b[0m frame %d row %d %s\x1b[K", y+1, f, y, strings.Repeat("·", cols-30))
		}
		b.WriteString("\x1b[?2026l")
	}
	return b.String()
}

// fastest feeds out to a fresh pane of the size given a few times and
// returns the quickest, which is the one least disturbed by whatever
// else the machine is doing.
func fastest(cols, rows int, out string) time.Duration {
	best := time.Duration(1<<63 - 1)
	for range 3 {
		p := textPane(cols, rows)
		start := time.Now()
		p.feed(out)
		best = min(best, time.Since(start))
	}
	return best
}

// A line scrolling off the bottom of the screen used to cost the whole
// screen: the emulator moved every cell up a row, over a hundred bytes
// each, so a log printed into a tall pane went at a couple of megabytes a
// second and took the server's processor while it did (a profile put 80%
// of the time in that copy). charmbracelet/x/vt v0.1.1 moves the rows
// instead. Scrolling the same lines through a screen twenty times taller
// should therefore cost about the same, not twenty times more; the bound
// leaves room for a busy machine.
func TestScrollCostDoesNotGrowWithHeight(t *testing.T) {
	out := logLines(4000)
	short := fastest(160, 20, out)
	tall := fastest(160, 400, out)
	t.Logf("4000 lines: 20 rows %v, 400 rows %v (%.1f×)", short, tall, float64(tall)/float64(short))
	if tall > 6*short {
		t.Fatalf("scrolling through 400 rows took %v, %.1f× the %v through 20: each line is copying the screen", tall, float64(tall)/float64(short), short)
	}
}

// How fast output goes into a pane, for comparing emulators:
//
//	go test -run '^$' -bench PaneOutput -benchmem ./internal/pane/
func BenchmarkPaneOutput(b *testing.B) {
	for _, c := range []struct {
		name string
		out  string
	}{
		{"log", logLines(20000)},
		{"styled", styledLines(20000)},
		{"repaint", repaints(200, 160, 48)},
	} {
		b.Run(c.name, func(b *testing.B) {
			b.SetBytes(int64(len(c.out)))
			for b.Loop() {
				textPane(160, 48).feed(c.out)
			}
		})
	}
}
