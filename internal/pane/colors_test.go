package pane

import (
	"image/color"
	"strconv"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
)

var (
	paper = color.RGBA{R: 0xfa, G: 0xfb, B: 0xfd, A: 0xff}
	ink   = color.RGBA{R: 0x0f, G: 0x13, B: 0x19, A: 0xff}
)

// ask runs a command in the shell that puts its terminal in raw mode,
// writes a query, reads n bytes of the answer and prints them with ESC as
// E, then END: the answer as the program got it. The marker is printed by
// the program, never typed, so the typed line cannot match it.
func ask(t *testing.T, p *Pane, query string, n int) string {
	t.Helper()
	asked++
	mark := "GOT" + strconv.Itoa(asked) + "["
	cmd := `stty raw -echo; printf '` + query + `'; r=$(dd bs=1 count=` + strconv.Itoa(n) +
		` 2>/dev/null); stty sane; printf '` + mark + `%s]\n' "$(printf '%s' "$r" | tr '\033' E)"` + "\n"
	if err := p.SendText(cmd, false); err != nil {
		t.Fatal(err)
	}
	// The answer begins with E (ESC); the typed line has % there.
	waitScreen(t, p, mark+"E")
	for _, l := range p.PlainLines() {
		if i := strings.Index(l, mark+"E"); i >= 0 {
			return "GOT[" + strings.TrimSpace(l[i+len(mark):])
		}
	}
	return ""
}

// asked numbers each ask, so an answer is never an earlier one's.
var asked int

func startColoured(t *testing.T, fg, bg color.Color) *Pane {
	t.Helper()
	p, err := Start(Options{
		ID: "t1", Command: []string{"/bin/sh"}, Env: []string{"PS1=$ ", "ENV="},
		Cols: 80, Rows: 10, Foreground: fg, Background: bg,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.Close)
	return p
}

// A pane started with colours answers a program asking the background
// with them — the question Claude Code chooses its theme by.
func TestBackgroundAnswerIsTheClients(t *testing.T) {
	p := startColoured(t, ink, paper)
	if got := ask(t, p, `\033]11;?\033\\`, 24); got != "GOT[E]11;rgb:fafa/fbfb/fdfd]" {
		t.Errorf("background answer: %s", got)
	}
	if got := ask(t, p, `\033]10;?\033\\`, 24); got != "GOT[E]10;rgb:0f0f/1313/1919]" {
		t.Errorf("foreground answer: %s", got)
	}
}

// Without colours a program hears what it always did: black.
func TestBackgroundAnswerWithoutColoursIsBlack(t *testing.T) {
	p := startShell(t)
	if got := ask(t, p, `\033]11;?\033\\`, 24); got != "GOT[E]11;rgb:0000/0000/0000]" {
		t.Errorf("background answer: %s", got)
	}
}

// Set after the program started, the colours are the next answer.
func TestSetColorsChangesTheAnswer(t *testing.T) {
	p := startShell(t)
	p.SetColors(nil, paper)
	if got := ask(t, p, `\033]11;?\033\\`, 24); got != "GOT[E]11;rgb:fafa/fbfb/fdfd]" {
		t.Errorf("after SetColors: %s", got)
	}
	// nil leaves a colour alone.
	p.SetColors(ink, nil)
	if fg, bg := p.Colors(); fg != color.Color(ink) || bg != color.Color(paper) {
		t.Errorf("colours now %v %v", fg, bg)
	}
}

// A program's own OSC 11 still wins over the client's, as on any terminal.
func TestProgramsOwnBackgroundWins(t *testing.T) {
	p := startColoured(t, nil, paper)
	if got := ask(t, p, `\033]11;#102030\033\\\033]11;?\033\\`, 24); got != "GOT[E]11;rgb:1010/2020/3030]" {
		t.Errorf("after the program set its own: %s", got)
	}
}

// Whether the terminal is light or dark (CSI ? 996 n), answered once the
// colours are known.
func TestSchemeQuery(t *testing.T) {
	light := startColoured(t, nil, paper)
	if got := ask(t, light, `\033[?996n`, 9); got != "GOT[E[?997;2n]" {
		t.Errorf("light: %s", got)
	}
	dark := startColoured(t, nil, ink)
	if got := ask(t, dark, `\033[?996n`, 9); got != "GOT[E[?997;1n]" {
		t.Errorf("dark: %s", got)
	}
}

// A program that asked to hear of changes (mode 2031) is told when the
// background turns from light to dark, and only then.
func TestSchemeChangeIsReported(t *testing.T) {
	p := startColoured(t, nil, paper)
	cmd := `stty raw -echo; printf '\033[?2031h'; r=$(dd bs=1 count=9 2>/dev/null); stty sane; printf 'GOT[%s]\n' "$(printf '%s' "$r" | tr '\033' E)"` + "\n"
	if err := p.SendText(cmd, false); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "mode 2031", func() bool {
		p.mu.Lock()
		defer p.mu.Unlock()
		return p.modes[ansi.ModeLightDark]
	})
	p.SetColors(nil, paper) // the same: nothing to tell
	p.SetColors(nil, ink)
	waitScreen(t, p, "GOT[E[?997;1n]")
}

// The colours survive a reload; a snapshot from an older server has none,
// and one that is not a colour is dropped.
func TestColorsSurviveReload(t *testing.T) {
	p := startColoured(t, ink, paper)
	snap, ptmx, err := p.Detach()
	if err != nil {
		t.Fatal(err)
	}
	if snap.Foreground != "#0f1319" || snap.Background != "#fafbfd" {
		t.Fatalf("snapshot: %q %q", snap.Foreground, snap.Background)
	}
	q, err := Adopt(snap, a5Dup(t, p, ptmx))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(q.Close)
	if got := ask(t, q, `\033]11;?\033\\`, 24); got != "GOT[E]11;rgb:fafa/fbfb/fdfd]" {
		t.Errorf("after reload: %s", got)
	}

	r := startShell(t)
	snap, ptmx, err = r.Detach()
	if err != nil {
		t.Fatal(err)
	}
	snap.Foreground, snap.Background = "", "not a colour"
	o, err := Adopt(snap, a5Dup(t, r, ptmx))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(o.Close)
	if fg, bg := o.Colors(); fg != nil || bg != nil {
		t.Errorf("older snapshot gave %v %v", fg, bg)
	}
}

func TestParseColor(t *testing.T) {
	c, err := ParseColor("#FAfb0D")
	if err != nil || HexColor(c) != "#fafb0d" {
		t.Errorf("%v %v", HexColor(c), err)
	}
	for _, bad := range []string{"", "#fff", "fafbfd", "#fafbfdx", "#zzzzzz", "#12345g"} {
		if _, err := ParseColor(bad); err == nil {
			t.Errorf("%q was taken for a colour", bad)
		}
	}
	if HexColor(nil) != "" {
		t.Error("nil is not empty")
	}
}

func TestIsDark(t *testing.T) {
	for _, c := range []struct {
		c    color.Color
		dark bool
	}{{paper, false}, {ink, true}, {color.Black, true}, {color.White, false}, {color.RGBA{0x60, 0x60, 0x60, 0xff}, true}, {color.RGBA{0xa0, 0xa0, 0xa0, 0xff}, false}} {
		if isDark(c.c) != c.dark {
			t.Errorf("%v dark=%v", c.c, !c.dark)
		}
	}
}
