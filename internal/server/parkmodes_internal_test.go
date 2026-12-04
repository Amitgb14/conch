package server

import (
	"strings"
	"testing"
	"time"

	"github.com/Amitgb14/conch/internal/pane"
)

// TestParkedPlaceholderTurnsOffTheMouseAndEchoesNothing: the agent a
// placeholder replaces had asked for every pointer move (Claude Code
// does); a client drawing the raw stream kept sending them, and the
// placeholder's tty echoed each as ^[[<35;12;34M under the note.
func TestParkedPlaceholderTurnsOffTheMouseAndEchoesNothing(t *testing.T) {
	cmd := parkedCommand()
	// The agent's modes, set before the placeholder runs, as a raw
	// client's terminal still holds them.
	script := `printf '\033[?1003h\033[?1006h\033[?1004h\033[?2004h'; ` + cmd[len(cmd)-1]
	p, err := pane.Start(pane.Options{ID: "parked", Command: []string{"/bin/sh", "-c", script}, Cwd: t.TempDir(),
		Env: []string{parkedScreenEnv + "=LAST-SCREEN"}, Cols: 80, Rows: 10})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.Close)
	screen := func() string { return strings.Join(p.PlainLines(), "\n") }
	waitFor(t, func() bool { return strings.Contains(screen(), parkedNote) })
	if p.Frame().Mouse {
		t.Fatal("the placeholder left the agent's mouse reporting on")
	}
	for _, mode := range []string{"1000", "1002", "1003", "1006", "1004", "2004"} {
		if !strings.Contains(parkedModesOff, "?"+mode+"l") {
			t.Errorf("mode %s is not turned off", mode)
		}
	}
	if err := p.SendText("\x1b[<35;12;34MECHOED", false); err != nil {
		t.Fatal(err)
	}
	// Echo would be back within moments; give it more than enough.
	deadline := time.Now().Add(500 * time.Millisecond)
	for time.Now().Before(deadline) {
		if s := screen(); strings.Contains(s, "ECHOED") || strings.Contains(s, "<35;") {
			t.Fatalf("the placeholder echoed what it was sent:\n%s", s)
		}
		time.Sleep(20 * time.Millisecond)
	}
	if !strings.Contains(screen(), "LAST-SCREEN") {
		t.Fatalf("the last screen is gone:\n%s", screen())
	}
}
