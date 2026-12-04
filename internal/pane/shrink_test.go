package pane

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

// rowsAndPrompt prints "row 0" to "row n-1" and leaves the cursor after a
// "$ " prompt on the next line, as a shell does.
func rowsAndPrompt(n int) string {
	var b strings.Builder
	for i := 0; i < n; i++ {
		fmt.Fprintf(&b, "row %d\r\n", i)
	}
	b.WriteString("$ ")
	return b.String()
}

// resizeText resizes a textPane, which has no pty: the emulator takes the
// size first, and telling the pty then fails, which is not this test's.
func resizeText(p *Pane, cols, rows int) {
	_ = p.Resize(cols, rows)
}

func numberedRows(from, to int) []string {
	var out []string
	for i := from; i < to; i++ {
		out = append(out, fmt.Sprintf("row %d", i))
	}
	return out
}

// A pane made shorter with its cursor on the last row keeps the rows above
// the cursor, as xterm, tmux and Ghostty do: the top rows go into history
// and the cursor's line stays on screen. The emulator on its own keeps the
// top and drops the bottom — the prompt and the rows above it went from
// the screen and never reached history, so search and copy mode could not
// find them. Seen when Conch.app resized a pane from 40 rows to 35.
func TestShrinkingKeepsTheCursorsRows(t *testing.T) {
	p := textPane(40, 10)
	p.feed(rowsAndPrompt(9))
	resizeText(p, 40, 5)
	if got, want := p.PlainLines(), append(numberedRows(5, 9), "$"); !slices.Equal(got, want) {
		t.Fatalf("screen = %q, want %q", got, want)
	}
	all, history := p.textLines()
	if history != 5 || !slices.Equal(all[:history], numberedRows(0, 5)) {
		t.Fatalf("history = %q (%d lines), want rows 0 to 4", all[:history], history)
	}
	// The cursor is still after the prompt: what is typed next lands there.
	p.feed("echo hi")
	if got := p.PlainLines()[4]; got != "$ echo hi" {
		t.Fatalf("the prompt's line after typing = %q", got)
	}
}

// Shrinking by more than the rows above the cursor, down to one row.
func TestShrinkingToOneRowKeepsTheCursorsLine(t *testing.T) {
	p := textPane(40, 10)
	p.feed(rowsAndPrompt(9))
	resizeText(p, 40, 1)
	if got := p.PlainLines(); !slices.Equal(got, []string{"$"}) {
		t.Fatalf("screen = %q, want the prompt alone", got)
	}
	all, history := p.textLines()
	if !slices.Equal(all[:history], numberedRows(0, 9)) {
		t.Fatalf("history = %q, want every row", all[:history])
	}
}

// With the cursor high on the screen there is nothing to keep: the rows
// below it are blank, and dropping them is what every terminal does.
func TestShrinkingWithTheCursorHighKeepsTheTop(t *testing.T) {
	p := textPane(40, 10)
	p.feed(rowsAndPrompt(2))
	resizeText(p, 40, 5)
	if got, want := p.PlainLines(), []string{"row 0", "row 1", "$", "", ""}; !slices.Equal(got, want) {
		t.Fatalf("screen = %q, want %q", got, want)
	}
	if p.History() != 0 {
		t.Fatalf("history has %d lines, want none", p.History())
	}
}

// Exactly at the edge: the cursor on the new last row moves nothing.
func TestShrinkingToTheCursorsRowMovesNothing(t *testing.T) {
	p := textPane(40, 10)
	p.feed(rowsAndPrompt(4)) // the prompt on row 4, the fifth
	resizeText(p, 40, 5)
	if got, want := p.PlainLines(), append(numberedRows(0, 4), "$"); !slices.Equal(got, want) {
		t.Fatalf("screen = %q, want %q", got, want)
	}
	if p.History() != 0 {
		t.Fatalf("history has %d lines, want none", p.History())
	}
}

// A full-screen program repaints itself at the new size and its screen
// has no history to keep, so the alternate screen is left to it.
func TestShrinkingTheAlternateScreenKeepsNoHistory(t *testing.T) {
	p := textPane(40, 10)
	p.feed("\x1b[?1049h\x1b[H" + rowsAndPrompt(9))
	resizeText(p, 40, 5)
	if p.History() != 0 {
		t.Fatalf("main history has %d lines after shrinking the alternate screen", p.History())
	}
	if got := len(p.PlainLines()); got != 5 {
		t.Fatalf("%d rows on screen, want 5", got)
	}
}

// Growing and then shrinking back gives the same screen, and taking a row
// away twice keeps each scrolled row once.
func TestShrinkingStepByStep(t *testing.T) {
	p := textPane(40, 10)
	p.feed(rowsAndPrompt(9))
	for _, rows := range []int{12, 10, 8, 6, 5} {
		resizeText(p, 40, rows)
	}
	if got, want := p.PlainLines(), append(numberedRows(5, 9), "$"); !slices.Equal(got, want) {
		t.Fatalf("screen = %q, want %q", got, want)
	}
	all, history := p.textLines()
	if !slices.Equal(all[:history], numberedRows(0, 5)) {
		t.Fatalf("history = %q, want rows 0 to 4 once each", all[:history])
	}
}

// A program with a scroll region of its own: scrolling would move only the
// region, so the shrink is left as the emulator does it rather than
// scrolling the wrong rows. Nothing must be lost that was not before, and
// nothing may panic.
func TestShrinkingWithAScrollRegion(t *testing.T) {
	p := textPane(40, 10)
	p.feed(rowsAndPrompt(9) + "\x1b[2;8r\x1b[10;3H")
	resizeText(p, 40, 5)
	if got := len(p.PlainLines()); got != 5 {
		t.Fatalf("%d rows on screen, want 5", got)
	}
}

// Narrower and shorter at once.
func TestShrinkingBothWays(t *testing.T) {
	p := textPane(40, 10)
	p.feed(rowsAndPrompt(9))
	resizeText(p, 20, 5)
	if got, want := p.PlainLines(), append(numberedRows(5, 9), "$"); !slices.Equal(got, want) {
		t.Fatalf("screen = %q, want %q", got, want)
	}
}
