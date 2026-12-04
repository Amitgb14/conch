package pane

import (
	uv "github.com/charmbracelet/ultraviolet"

	"github.com/Amitgb14/conch/internal/proto"
)

// ReadHistory is part of the pane's history and screen as plain text, the
// lines Search counts: at most limit of them ending just before line before
// (0: the end). Only the lines asked for are turned into text, so paging
// back through a long history costs a part's worth each time.
func (p *Pane) ReadHistory(before, limit int) proto.PaneReadResult {
	if limit <= 0 {
		limit = proto.PaneReadLimit
	}
	limit = min(limit, proto.PaneReadMax)

	p.emuMu.RLock()
	defer p.emuMu.RUnlock()
	cols, rows := p.emu.Width(), p.emu.Height()
	alt := p.emu.IsAltScreen()
	history := len(p.hist)
	if alt {
		history = len(p.alt.lines)
	}
	total := history + rows
	end := total
	if before > 0 {
		end = min(before, total)
	}
	start := max(0, end-limit)

	lines := make([]string, 0, end-start)
	for i := start; i < end; i++ {
		switch {
		case i >= history:
			y := i - history
			lines = append(lines, cellText(cols, func(x int) *uv.Cell { return p.emu.CellAt(x, y) }))
		case alt:
			lines = append(lines, p.alt.lines[i])
		default:
			lines = append(lines, historyText(p.hist[i], cols))
		}
	}
	cur := p.emu.CursorPosition()
	return proto.PaneReadResult{
		Lines:   lines,
		Start:   start,
		Total:   total,
		History: history,
		Alt:     alt,
		Cursor:  &proto.FrameCursor{Row: max(0, min(cur.Y, rows-1)), Col: max(0, min(cur.X, cols-1))},
	}
}
