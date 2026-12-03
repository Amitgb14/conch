package pane

import (
	"strings"
	"testing"
)

// The screen-first replay is the screen alone, taken at the same moment as
// the full one: no history, but the same screen, cursor and modes, and the
// full one still carries all of it.
func TestSubscribeRawScreenFirst(t *testing.T) {
	p, err := Start(Options{
		ID:      "sf",
		Command: []string{"/bin/sh", "-c", `i=0; while [ $i -lt 40 ]; do echo old-line-$i; i=$((i+1)); done; printf '\033[?1049h'; echo on-alt-$((1+1)); exec cat >/dev/null`},
		Cols:    40,
		Rows:    6,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.Close)
	waitScreen(t, p, "on-alt-2")

	screen, full, cols, rows, sub := p.SubscribeRawScreenFirst()
	defer p.UnsubscribeRaw(sub)
	if cols != 40 || rows != 6 {
		t.Fatalf("size %dx%d", cols, rows)
	}
	if !strings.Contains(full, "old-line-0") || !strings.Contains(full, "on-alt-2") {
		t.Fatalf("the full replay lacks history or screen: %q", full)
	}
	if strings.Contains(screen, "old-line-") {
		t.Fatalf("the screen replay carries history: %q", screen)
	}
	if !strings.Contains(screen, "on-alt-2") || !strings.Contains(screen, "\x1b[?1049h") {
		t.Fatalf("the screen replay lacks the screen or the alternate screen: %q", screen)
	}
	// The same as before for everyone else.
	again, _, _, sub2 := p.SubscribeRaw()
	defer p.UnsubscribeRaw(sub2)
	if again != full {
		t.Fatalf("SubscribeRaw's replay differs from the full one")
	}
	if len(screen) >= len(full) {
		t.Fatalf("screen %d bytes, full %d", len(screen), len(full))
	}
}

// A pane with no history: the two are the same screen.
func TestSubscribeRawScreenFirstNoHistory(t *testing.T) {
	p := startShell(t)
	if err := p.SendText("echo fresh-$((2+3))\n", false); err != nil {
		t.Fatal(err)
	}
	waitScreen(t, p, "fresh-5")
	screen, full, _, _, sub := p.SubscribeRawScreenFirst()
	defer p.UnsubscribeRaw(sub)
	if screen != full {
		t.Fatalf("no history, yet they differ:\n%q\n%q", screen, full)
	}
}

// On the main screen the full replay is the history leading into the
// screen's rows, byte for byte what SubscribeRaw gives.
func TestSubscribeRawScreenFirstMainScreen(t *testing.T) {
	p, err := Start(Options{
		ID:      "sm",
		Command: []string{"/bin/sh", "-c", `i=0; while [ $i -lt 40 ]; do printf '\033[3%dmmain-%d\033[0m\n' $((i%7+1)) $i; i=$((i+1)); done; echo main-done-$((1+1)); exec cat >/dev/null`},
		Cols:    30,
		Rows:    5,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.Close)
	waitScreen(t, p, "main-done-2")
	screen, full, _, _, sub := p.SubscribeRawScreenFirst()
	defer p.UnsubscribeRaw(sub)
	whole, _, _, sub2 := p.SubscribeRaw()
	defer p.UnsubscribeRaw(sub2)
	if full != whole {
		t.Fatalf("full replay differs from SubscribeRaw's:\n%q\n%q", full, whole)
	}
	if strings.Contains(screen, "main-0\x1b") || !strings.HasSuffix(full, screen) {
		t.Fatalf("screen %q is not the end of full", screen)
	}
}

func TestHistoryPrefixEmpty(t *testing.T) {
	if got := historyPrefix(nil, nil, true, 10, 3); got != "" {
		t.Fatalf("got %q", got)
	}
	if got := historyPrefix([]string{"a"}, nil, false, 10, 3); got != "" {
		t.Fatalf("alternate lines on the main screen: %q", got)
	}
}
