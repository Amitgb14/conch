package pane

import (
	"fmt"
	"image/color"
	"io"
	"strconv"

	"github.com/charmbracelet/x/ansi"
)

// The colours of the terminal a pane is shown in. conch's emulator
// answers a program's questions about them (OSC 10 and 11, and the
// colour-scheme report CSI ? 996 n) and keeps those questions from a raw
// client's terminal (queryFilter), so unless it is told, every program
// hears black — and an agent that picks its look by the background (Claude
// Code) draws its dark one into a light window. A client says what it
// draws with (server.colors), and from then on that is the answer.

// SetColors sets the foreground and background a program is told about;
// nil leaves that one as it is. A program that asked to hear when the
// terminal turns light or dark (mode 2031) is told at once.
func (p *Pane) SetColors(fg, bg color.Color) {
	p.emuMu.Lock()
	wasDark, had := p.bg != nil && isDark(p.bg), p.bg != nil
	if fg != nil {
		p.fg = fg
	}
	if bg != nil {
		p.bg = bg
	}
	p.applyColors()
	turned := p.bg != nil && (!had || isDark(p.bg) != wasDark)
	p.emuMu.Unlock()

	p.mu.Lock()
	wants := p.modes[ansi.ModeLightDark]
	p.mu.Unlock()
	if turned && wants && p.running() {
		p.emuMu.Lock()
		_, _ = io.WriteString(p.emu.InputPipe(), schemeReport(p.bg))
		p.emuMu.Unlock()
	}
}

// Colors are those SetColors was given, nil where it was given none.
func (p *Pane) Colors() (fg, bg color.Color) {
	p.emuMu.RLock()
	defer p.emuMu.RUnlock()
	return p.fg, p.bg
}

// applyColors gives the emulator the colours set, as its defaults: what
// it answers with until the program sets its own. emuMu is held.
func (p *Pane) applyColors() {
	if p.fg != nil {
		p.emu.SetDefaultForegroundColor(p.fg)
	}
	if p.bg != nil {
		p.emu.SetDefaultBackgroundColor(p.bg)
	}
}

// registerScheme answers CSI ? 996 n, the question whether the terminal
// is light or dark, once conch knows. Before that it stays unanswered,
// as it always was.
func (p *Pane) registerScheme() {
	p.emu.RegisterCsiHandler(ansi.Command('?', 0, 'n'), func(params ansi.Params) bool {
		n, _, ok := params.Param(0, 0)
		if !ok || n != 996 || p.bg == nil {
			return false
		}
		_, _ = io.WriteString(p.emu.InputPipe(), schemeReport(p.bg))
		return true
	})
}

// schemeReport is CSI ? 997 ; 1 n for a dark background, ; 2 n for a
// light one.
func schemeReport(bg color.Color) string {
	if isDark(bg) {
		return "\x1b[?997;1n"
	}
	return "\x1b[?997;2n"
}

// isDark: a background whose relative luminance is under half.
func isDark(c color.Color) bool {
	r, g, b, _ := c.RGBA()
	l := (0.2126*float64(r) + 0.7152*float64(g) + 0.0722*float64(b)) / 0xffff
	return l < 0.5
}

// ParseColor reads "#rrggbb".
func ParseColor(s string) (color.Color, error) {
	if len(s) != 7 || s[0] != '#' {
		return nil, fmt.Errorf("colour %q is not #rrggbb", s)
	}
	v, err := strconv.ParseUint(s[1:], 16, 32)
	if err != nil {
		return nil, fmt.Errorf("colour %q is not #rrggbb", s)
	}
	return color.RGBA{R: uint8(v >> 16), G: uint8(v >> 8), B: uint8(v), A: 0xff}, nil
}

// HexColor writes c as "#rrggbb"; "" for nil.
func HexColor(c color.Color) string {
	if c == nil {
		return ""
	}
	r, g, b, _ := c.RGBA()
	return fmt.Sprintf("#%02x%02x%02x", r>>8, g>>8, b>>8)
}
