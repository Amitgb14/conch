package pane

import (
	"bytes"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/vt"
)

func TestQueryFilterTakesOutWhatConchAnswers(t *testing.T) {
	for _, tc := range []struct{ name, in, want string }{
		{"plain text", "hello\r\n", "hello\r\n"},
		{"styled text", "\x1b[31mred\x1b[0m", "\x1b[31mred\x1b[0m"},
		{"primary DA", "a\x1b[cb", "ab"},
		{"primary DA with 0", "\x1b[0c", ""},
		{"secondary DA", "\x1b[>c", ""},
		{"tertiary DA", "\x1b[=c", ""},
		{"cursor position report", "x\x1b[6ny", "xy"},
		{"status report", "\x1b[5n", ""},
		{"private DSR", "\x1b[?6n", ""},
		{"DECRQM", "\x1b[?2026$p", ""},
		{"ANSI DECRQM", "\x1b[4$p", ""},
		{"soft reset is not DECRQM", "\x1b[!p", "\x1b[!p"},
		{"background colour, BEL", "\x1b]11;?\x07", ""},
		{"foreground colour, ST", "\x1b]10;?\x1b\\", ""},
		{"cursor colour", "\x1b]12;?\x07", ""},
		{"program status probe", "\x1b]7501;?\x07", ""},
		{"program status report", "\x1b]7501;state=working\x07", "\x1b]7501;state=working\x07"},
		{"setting a colour", "\x1b]11;#000000\x07", "\x1b]11;#000000\x07"},
		{"title", "\x1b]0;✳ claude\x07", "\x1b]0;✳ claude\x07"},
		{"XTVERSION is the client's", "\x1b[>q", "\x1b[>q"},
		{"kitty keyboard query is the client's", "\x1b[?u", "\x1b[?u"},
		{"kitty graphics query is the client's", "\x1b_Gi=1,a=q;AAAA\x1b\\", "\x1b_Gi=1,a=q;AAAA\x1b\\"},
		{"alternate screen", "\x1b[?1049h", "\x1b[?1049h"},
		{"two queries and text", "\x1b[c\x1b[6nok", "ok"},
		{"not a CSI after all", "\x1b[\x01x", "\x1b[\x01x"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var f queryFilter
			if got := string(f.filter([]byte(tc.in))); got != tc.want {
				t.Fatalf("filter(%q) = %q, want %q", tc.in, got, tc.want)
			}
			if len(f.held) != 0 {
				t.Fatalf("held %q after a whole input", f.held)
			}
		})
	}
}

func TestQueryFilterAcrossReads(t *testing.T) {
	var f queryFilter
	var out bytes.Buffer
	for _, piece := range []string{"before", "\x1b", "[", "6", "n", "after", "\x1b]11", ";?", "\x1b", "\\", "end\x1b[3", "1m!"} {
		out.Write(f.filter([]byte(piece)))
	}
	if got := out.String(); got != "beforeafterend\x1b[31m!" {
		t.Fatalf("got %q", got)
	}
}

func TestQueryFilterLetsLongSequencesThrough(t *testing.T) {
	var f queryFilter
	long := "\x1b]0;" + strings.Repeat("t", 3*maxHeld) // a title, not yet ended
	got := string(f.filter([]byte(long)))
	got += string(f.filter([]byte("\x07")))
	if got != long+"\x07" {
		t.Fatalf("a long title came out as %q", got)
	}
}

func TestQueryFilterPlainTextIsNotCopied(t *testing.T) {
	var f queryFilter
	b := []byte("no escapes here")
	if got := f.filter(b); &got[0] != &b[0] {
		t.Fatal("plain text was copied")
	}
}

func TestSendRawMarksSlowSubscriberLost(t *testing.T) {
	p := &Pane{}
	slow := newRawSub(2)
	p.raws = map[*RawSub]struct{}{slow: {}}
	buf := []byte("x")
	p.sendRaw(buf)
	buf[0] = 'y' // the piece sent must be a copy
	if got := <-slow.C; string(got) != "x" {
		t.Fatalf("got %q", got)
	}
	p.sendRaw([]byte("1"))
	p.sendRaw([]byte("2"))
	if slow.Lost() {
		t.Fatal("lost with room left")
	}
	p.sendRaw([]byte("3"))
	select {
	case <-slow.LostC():
	default:
		t.Fatal("LostC not closed")
	}
	if !slow.Lost() || len(p.raws) != 0 {
		t.Fatalf("lost=%v, still subscribed=%d", slow.Lost(), len(p.raws))
	}
	p.sendRaw(nil) // nobody left, and nothing to send: no panic
}

// rawUntil reads raw output until it holds want.
func rawUntil(t *testing.T, sub *RawSub, want string) string {
	t.Helper()
	var got strings.Builder
	deadline := time.After(5 * time.Second)
	for !strings.Contains(got.String(), want) {
		select {
		case b := <-sub.C:
			got.Write(b)
		case <-deadline:
			t.Fatalf("raw output never held %q; got %q", want, got.String())
		}
	}
	return got.String()
}

func TestSubscribeRawReplaysThenStreams(t *testing.T) {
	p := startShell(t)
	_ = p.SendText("echo before-$((1+1))\n", false)
	waitScreen(t, p, "before-2")

	replay, cols, rows, sub := p.SubscribeRaw()
	defer p.UnsubscribeRaw(sub)
	if cols != 60 || rows != 10 {
		t.Fatalf("size %dx%d, want 60x10", cols, rows)
	}
	if !strings.Contains(replay, "before-2") {
		t.Fatalf("replay lacks what was printed: %q", replay)
	}
	// What comes after is streamed, queries taken out. The marker is
	// built by the shell so the typed command line cannot match it.
	// conch's emulator answers the query as if typed: read swallows it.
	_ = p.SendText(`printf 'q\033[cafter-%s\n' $((2+3)); read -r reply`+"\n", false)
	got := rawUntil(t, sub, "after-5")
	time.Sleep(100 * time.Millisecond)
	_ = p.SendText("\n", false)
	if strings.Contains(got, "\x1b[c") {
		t.Fatalf("the device attributes query reached the raw client: %q", got)
	}
	if strings.Contains(got, "before-2\r\n$") {
		t.Fatalf("output before the replay was streamed again: %q", got)
	}

	p.UnsubscribeRaw(sub)
	_ = p.SendText("echo gone-$((3+4))\n", false)
	waitScreen(t, p, "gone-7")
	select {
	case b := <-sub.C:
		if strings.Contains(string(b), "gone-7") {
			t.Fatalf("output after unsubscribing: %q", b)
		}
	default:
	}
}

func TestRawReplayPutsAltHistoryFirst(t *testing.T) {
	p := a5Script(t, `printf '\033[?1049hon the alternate screen'; sleep 30`, 40, 6)
	a5Wait(t, "the alternate screen", func() bool { return strings.Contains(a5Screen(p), "alternate screen") })
	p.emuMu.Lock()
	p.alt.lines = []string{"kept-line-one", "kept-line-two"}
	p.emuMu.Unlock()

	replay, _, _, sub := p.SubscribeRaw()
	p.UnsubscribeRaw(sub)
	one, alt, screen := strings.Index(replay, "kept-line-one"), strings.Index(replay, "\x1b[?1049h"), strings.Index(replay, "alternate screen")
	if one < 0 || alt < 0 || screen < 0 || !(one < alt && alt < screen) {
		t.Fatalf("want kept lines, then the alternate screen, then its text; got %q", replay)
	}
}

func TestRawReplayCarriesTitle(t *testing.T) {
	p := a5Script(t, `printf '\033]0;my-title\007ready'; sleep 30`, 40, 6)
	a5Wait(t, "ready", func() bool { return strings.Contains(a5Screen(p), "ready") })
	a5Wait(t, "the title", func() bool { return p.Title() == "my-title" })
	replay, _, _, sub := p.SubscribeRaw()
	p.UnsubscribeRaw(sub)
	if !strings.Contains(replay, "\x1b]2;my-title\x07") {
		t.Fatalf("replay lacks the title: %q", replay)
	}
}

// A pane that changes size starts its raw subscribers again from a replay
// at the new size: their terminals reflowed what they showed, and conch's
// copy did not. The same size is no change, and starts nothing again.
func TestResizeStartsRawAgain(t *testing.T) {
	p := startShell(t)
	waitScreen(t, p, "$")
	_, cols, rows, sub := p.SubscribeRaw()
	if err := p.Resize(cols, rows); err != nil {
		t.Fatal(err)
	}
	if sub.Lost() {
		t.Fatal("a resize to the same size started the subscriber again")
	}
	if err := p.Resize(cols+10, rows+2); err != nil {
		t.Fatal(err)
	}
	select {
	case <-sub.LostC():
	case <-time.After(time.Second):
		t.Fatal("a resize left the subscriber going on a reflowed screen")
	}
	p.emuMu.Lock()
	n := len(p.raws)
	p.emuMu.Unlock()
	if n != 0 {
		t.Fatalf("%d subscribers still held", n)
	}
	_, c2, r2, again := p.SubscribeRaw()
	defer p.UnsubscribeRaw(again)
	if c2 != cols+10 || r2 != rows+2 {
		t.Fatalf("the new replay is for %dx%d, want %dx%d", c2, r2, cols+10, rows+2)
	}
	// Two subscribers, both started again; one left alone afterwards.
	other := newRawSub(rawBacklog)
	p.emuMu.Lock()
	p.raws[other] = struct{}{}
	p.emuMu.Unlock()
	if err := p.Resize(cols, rows); err != nil {
		t.Fatal(err)
	}
	if !again.Lost() || !other.Lost() {
		t.Fatalf("lost: %v %v, want both", again.Lost(), other.Lost())
	}
}

// A subscriber whose terminal reflows by itself (KeepRawOnResize) goes on
// through a resize — the program's redraw reaches it as output — while one
// beside it that does not is still started again.
func TestResizeKeepsReflowingRaw(t *testing.T) {
	p := startShell(t)
	waitScreen(t, p, "$")
	_, cols, rows, kept := p.SubscribeRaw()
	defer p.UnsubscribeRaw(kept)
	p.KeepRawOnResize(kept)
	_, _, _, other := p.SubscribeRaw()
	if err := p.Resize(cols+10, rows+2); err != nil {
		t.Fatal(err)
	}
	select {
	case <-other.LostC():
	case <-time.After(time.Second):
		t.Fatal("the subscriber that does not reflow went on through a resize")
	}
	if kept.Lost() {
		t.Fatal("a resize started a reflowing subscriber again")
	}
	_ = p.SendText("echo kept-$((40+2))\n", false)
	var got strings.Builder
	deadline := time.After(5 * time.Second)
	for !strings.Contains(got.String(), "kept-42") {
		select {
		case b := <-kept.C:
			got.Write(b)
		case <-deadline:
			t.Fatalf("no output after the resize: %q", got.String())
		}
	}
	if kept.Lost() {
		t.Fatal("lost after the resize")
	}
}

// The moment Repaint holds a pane a column narrower is not a size anybody
// draws at, so it starts nobody again; going back does, once.
func TestRepaintStartsRawAgainOnce(t *testing.T) {
	p := startShell(t)
	waitScreen(t, p, "$")
	_, cols, rows, sub := p.SubscribeRaw()
	defer p.UnsubscribeRaw(sub)
	if err := p.resize(cols-1, rows, false); err != nil {
		t.Fatal(err)
	}
	if sub.Lost() {
		t.Fatal("a passing size started the subscriber again")
	}
	if err := p.Repaint(); err != nil {
		t.Fatal(err)
	}
	if !sub.Lost() {
		t.Fatal("repaint left the subscriber going")
	}
	_, c2, r2, again := p.SubscribeRaw()
	defer p.UnsubscribeRaw(again)
	if c2 != cols-1 || r2 != rows {
		// Repaint started from cols-1 here, and went back to it.
		t.Fatalf("after repaint the pane is %dx%d, want %dx%d", c2, r2, cols-1, rows)
	}
}

// A program that keeps its prompt still and scrolls only the lines above
// it does so with a scroll region (DECSTBM) — Devin's interface does
// (#282). The replay has to set it too: a terminal started from one without
// it scrolls the whole screen at the program's next line, the prompt with
// it, and every line after leaves another copy of the prompt behind.
func TestRawReplayCarriesScrollRegion(t *testing.T) {
	// Rows 1–4 scroll; rows 5 and 6 are the prompt, which stays put.
	p := a5Script(t, `printf '\033[1;4r\033[5;1HPROMPT-TOP\033[6;1HPROMPT-BOTTOM\033[4;1Hline-a\nline-b\nready'; sleep 30`, 40, 6)
	a5Wait(t, "ready", func() bool { return strings.Contains(a5Screen(p), "ready") })

	replay, cols, rows, sub := p.SubscribeRaw()
	p.UnsubscribeRaw(sub)

	// A terminal of the client's, given the replay and then more lines.
	term := vt.NewEmulator(cols, rows)
	term.Write([]byte(replay))                           //nolint:errcheck
	term.Write([]byte("\r\nmore-1\r\nmore-2\r\nmore-3")) //nolint:errcheck
	lines := make([]string, rows)
	for y := range rows {
		var b strings.Builder
		for x := range cols {
			if c := term.CellAt(x, y); c != nil {
				b.WriteString(c.Content)
			}
		}
		lines[y] = strings.TrimRight(b.String(), " ")
	}
	if lines[4] != "PROMPT-TOP" || lines[5] != "PROMPT-BOTTOM" || lines[3] != "more-3" {
		t.Fatalf("the prompt scrolled with the lines above it; the client's screen:\n%s", strings.Join(lines, "\n"))
	}
	if strings.Count(strings.Join(lines, "\n"), "PROMPT-TOP") != 1 {
		t.Fatalf("the prompt was left behind:\n%s", strings.Join(lines, "\n"))
	}
}

// A screen that scrolls whole sets no region, which is a terminal's own
// start: the replay leaves it alone.
func TestRawReplayWithoutScrollRegion(t *testing.T) {
	p := a5Script(t, `printf 'ready'; sleep 30`, 40, 6)
	a5Wait(t, "ready", func() bool { return strings.Contains(a5Screen(p), "ready") })
	replay, _, _, sub := p.SubscribeRaw()
	p.UnsubscribeRaw(sub)
	if regexp.MustCompile(`\x1b\[[0-9;]*r`).MatchString(replay) {
		t.Fatalf("a scroll region set for a whole screen: %q", replay)
	}
}
