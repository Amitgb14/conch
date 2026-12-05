package server

import (
	"image/color"
	"sync"

	"github.com/Amitgb14/conch/internal/pane"
	"github.com/Amitgb14/conch/internal/proto"
)

// The colours of the terminal panes are shown in (server.colors): what a
// program hears when it asks for the foreground or background, or whether
// the terminal is light or dark (internal/pane/colors.go). A client that
// draws panes itself says what it draws with — Calm, whose window is
// light — and every pane answers so from then on. It is the server's
// rather than a pane's because a program asks once, as it starts, before
// any client has shown it. The last client to say wins: there is one
// answer, as there is one pty.
type termColors struct {
	mu     sync.Mutex
	fg, bg color.Color
}

func (t *termColors) get() (fg, bg color.Color) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.fg, t.bg
}

func (t *termColors) set(fg, bg color.Color) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if fg != nil {
		t.fg = fg
	}
	if bg != nil {
		t.bg = bg
	}
}

// setColors takes a client's colours and tells every pane.
func (s *Server) setColors(p proto.ColorsParams) (proto.ColorsParams, *proto.Error) {
	var fg, bg color.Color
	var err error
	if p.Foreground != "" {
		if fg, err = pane.ParseColor(p.Foreground); err != nil {
			return proto.ColorsParams{}, proto.Errorf(proto.ErrBadRequest, "foreground: %v", err)
		}
	}
	if p.Background != "" {
		if bg, err = pane.ParseColor(p.Background); err != nil {
			return proto.ColorsParams{}, proto.Errorf(proto.ErrBadRequest, "background: %v", err)
		}
	}
	s.colors.set(fg, bg)
	if fg == nil && bg == nil {
		return s.colorsNow(), nil
	}
	s.mu.Lock()
	entries := make([]*entry, 0, len(s.panes))
	for _, e := range s.panes {
		entries = append(entries, e)
	}
	s.mu.Unlock()
	for _, e := range entries {
		e.p.SetColors(fg, bg)
	}
	return s.colorsNow(), nil
}

// colorsNow is what panes are told now, "" for a colour nobody has given.
func (s *Server) colorsNow() proto.ColorsParams {
	fg, bg := s.colors.get()
	return proto.ColorsParams{Foreground: pane.HexColor(fg), Background: pane.HexColor(bg)}
}
