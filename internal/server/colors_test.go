package server_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/Amitgb14/conch/internal/client"
	"github.com/Amitgb14/conch/internal/proto"
)

// askBackground starts a pane whose program asks the terminal's
// background (OSC 11) and prints the answer it got, then returns it.
func askBackground(t *testing.T, ctx context.Context, c *client.Client, dir string) string {
	t.Helper()
	script := `stty raw -echo; printf '\033]11;?\033\\'; r=$(dd bs=1 count=24 2>/dev/null); stty sane; ` +
		`printf 'ANSWER[%s]\n' "$(printf '%s' "$r" | tr -d '\033\007')"; sleep 30`
	var info proto.PaneInfo
	if err := c.Call(ctx, proto.MethodPaneCreate, proto.PaneCreateParams{
		Command: []string{"/bin/sh", "-c", script}, Cwd: dir, Cols: 60, Rows: 5, NoProject: true,
	}, &info); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		var r proto.PaneReadResult
		if c.Call(ctx, proto.MethodPaneRead, proto.PaneRef{ID: info.ID}, &r) == nil {
			for _, l := range r.Lines {
				if i := strings.Index(l, "ANSWER["); i >= 0 && strings.HasSuffix(strings.TrimSpace(l), "]") {
					return strings.TrimSpace(l[i:])
				}
			}
		}
		time.Sleep(30 * time.Millisecond)
	}
	t.Fatal("the program never printed its answer")
	return ""
}

// A client's colours are what programs hear from then on; before any
// client says, black, as always.
func TestServerColors(t *testing.T) {
	t.Setenv("CONCH_SOCKET", "")
	t.Setenv("CONCH_PANE_ID", "")
	c, dir := startServer(t)
	ctx := t.Context()

	if len(c.MissingCapabilities([]string{proto.CapServerColors})) != 0 {
		t.Fatal("server.colors.v1 is not announced")
	}
	if got := askBackground(t, ctx, c, dir); got != "ANSWER[]11;rgb:0000/0000/0000]" {
		t.Errorf("before any colours: %s", got)
	}

	var now proto.ColorsParams
	if err := c.Call(ctx, proto.MethodServerColors, proto.ColorsParams{Foreground: "#333940", Background: "#FAFBFD"}, &now); err != nil {
		t.Fatal(err)
	}
	if now.Foreground != "#333940" || now.Background != "#fafbfd" {
		t.Errorf("answered %+v", now)
	}
	// A pane started now is told the new background from its first question.
	if got := askBackground(t, ctx, c, dir); got != "ANSWER[]11;rgb:fafa/fbfb/fdfd]" {
		t.Errorf("a new pane: %s", got)
	}

	// Leaving one out keeps it.
	if err := c.Call(ctx, proto.MethodServerColors, proto.ColorsParams{Background: "#0f1319"}, &now); err != nil {
		t.Fatal(err)
	}
	if now.Foreground != "#333940" || now.Background != "#0f1319" {
		t.Errorf("after changing the background alone: %+v", now)
	}
	// Nothing at all changes nothing and says what is set.
	if err := c.Call(ctx, proto.MethodServerColors, proto.ColorsParams{}, &now); err != nil || now.Background != "#0f1319" {
		t.Errorf("empty: %+v %v", now, err)
	}

	for _, bad := range []proto.ColorsParams{{Background: "white"}, {Foreground: "#12"}, {Background: "#gggggg"}} {
		var pe *proto.Error
		if err := c.Call(ctx, proto.MethodServerColors, bad, nil); !errors.As(err, &pe) || pe.Code != proto.ErrBadRequest {
			t.Errorf("%+v: %v", bad, err)
		}
	}
	// A bad one sets nothing, not even the good half.
	if err := c.Call(ctx, proto.MethodServerColors, proto.ColorsParams{Foreground: "#ffffff", Background: "nope"}, nil); err == nil {
		t.Error("half bad was taken")
	}
	if err := c.Call(ctx, proto.MethodServerColors, proto.ColorsParams{}, &now); err != nil || now.Foreground != "#333940" {
		t.Errorf("after a half bad call: %+v %v", now, err)
	}
}

// Colours given while a pane runs are its next answer.
func TestServerColorsReachRunningPanes(t *testing.T) {
	t.Setenv("CONCH_SOCKET", "")
	t.Setenv("CONCH_PANE_ID", "")
	c, dir := startServer(t)
	ctx := t.Context()
	var info proto.PaneInfo
	script := `read go; stty raw -echo; printf '\033]11;?\033\\'; r=$(dd bs=1 count=24 2>/dev/null); stty sane; ` +
		`printf 'ANSWER[%s]\n' "$(printf '%s' "$r" | tr -d '\033\007')"; sleep 30`
	if err := c.Call(ctx, proto.MethodPaneCreate, proto.PaneCreateParams{
		Command: []string{"/bin/sh", "-c", script}, Cwd: dir, Cols: 60, Rows: 5, NoProject: true,
	}, &info); err != nil {
		t.Fatal(err)
	}
	if err := c.Call(ctx, proto.MethodServerColors, proto.ColorsParams{Background: "#fafbfd"}, nil); err != nil {
		t.Fatal(err)
	}
	if err := c.Call(ctx, proto.MethodPaneSendText, proto.PaneSendTextParams{ID: info.ID, Text: "go\r"}, nil); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		var r proto.PaneReadResult
		if c.Call(ctx, proto.MethodPaneRead, proto.PaneRef{ID: info.ID}, &r) == nil {
			s := strings.Join(r.Lines, "\n")
			if strings.Contains(s, "ANSWER[]11;rgb:fafa/fbfb/fdfd]") {
				return
			}
			if strings.Contains(s, "ANSWER[") && strings.Contains(s, "]11;rgb:0000") {
				t.Fatalf("a running pane still heard black:\n%s", s)
			}
		}
		time.Sleep(30 * time.Millisecond)
	}
	t.Fatal("no answer")
}
