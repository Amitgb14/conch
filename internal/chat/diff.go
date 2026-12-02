package chat

import (
	"fmt"
	"strings"

	"github.com/Amitgb14/conch/internal/proto"
)

// Diff is an edit to path as a diff card: the lines added and removed,
// and its hunks in unified form with three lines of context. Protocols
// that report an edit as the old and new text (ACP, Claude Code's Edit)
// are made into one here, so every client draws the same card.
func Diff(path, old, new string, created bool) proto.ChatFileDiff {
	a, b := splitLines(old), splitLines(new)
	ops := lineOps(a, b)
	d := proto.ChatFileDiff{Path: path, Created: created}
	for _, o := range ops {
		switch o.kind {
		case '-':
			d.Removed++
		case '+':
			d.Added++
		}
	}
	d.Hunks = hunks(ops, 3)
	return d
}

func splitLines(s string) []string {
	if s == "" {
		return nil
	}
	return strings.Split(strings.TrimSuffix(s, "\n"), "\n")
}

type op struct {
	kind byte // ' ', '-', '+'
	text string
	a, b int // line numbers, from 1, in each side
}

// maxLCS bounds the table a diff's middle may take; past it the middle is
// all removed and all added, which is still true.
const maxLCS = 4_000_000

// lineOps is a line diff: what the two share at the start and the end
// kept, and the longest common subsequence of the rest.
func lineOps(a, b []string) []op {
	pre := 0
	for pre < len(a) && pre < len(b) && a[pre] == b[pre] {
		pre++
	}
	suf := 0
	for suf < len(a)-pre && suf < len(b)-pre && a[len(a)-1-suf] == b[len(b)-1-suf] {
		suf++
	}
	var ops []op
	for i := 0; i < pre; i++ {
		ops = append(ops, op{' ', a[i], i + 1, i + 1})
	}
	ma, mb := a[pre:len(a)-suf], b[pre:len(b)-suf]
	if len(ma)*len(mb) > maxLCS {
		for i, l := range ma {
			ops = append(ops, op{'-', l, pre + i + 1, 0})
		}
		for i, l := range mb {
			ops = append(ops, op{'+', l, 0, pre + i + 1})
		}
	} else {
		// lcs[i][j] is the common length of ma[i:] and mb[j:].
		w := len(mb) + 1
		lcs := make([]int32, (len(ma)+1)*w)
		for i := len(ma) - 1; i >= 0; i-- {
			for j := len(mb) - 1; j >= 0; j-- {
				if ma[i] == mb[j] {
					lcs[i*w+j] = lcs[(i+1)*w+j+1] + 1
				} else {
					lcs[i*w+j] = max(lcs[(i+1)*w+j], lcs[i*w+j+1])
				}
			}
		}
		i, j := 0, 0
		for i < len(ma) || j < len(mb) {
			switch {
			case i < len(ma) && j < len(mb) && ma[i] == mb[j]:
				ops = append(ops, op{' ', ma[i], pre + i + 1, pre + j + 1})
				i++
				j++
			case i < len(ma) && (j == len(mb) || lcs[(i+1)*w+j] >= lcs[i*w+j+1]):
				ops = append(ops, op{'-', ma[i], pre + i + 1, 0})
				i++
			default:
				ops = append(ops, op{'+', mb[j], 0, pre + j + 1})
				j++
			}
		}
	}
	for k := 0; k < suf; k++ {
		ia, ib := len(a)-suf+k, len(b)-suf+k
		ops = append(ops, op{' ', a[ia], ia + 1, ib + 1})
	}
	return ops
}

// hunks groups changes with ctx lines of context around each, joining
// those whose context meets.
func hunks(ops []op, ctx int) []string {
	var out []string
	i := 0
	for i < len(ops) {
		if ops[i].kind == ' ' {
			i++
			continue
		}
		start := max(0, i-ctx)
		end := i
		for end < len(ops) {
			if ops[end].kind != ' ' {
				end++
				continue
			}
			run := end
			for run < len(ops) && ops[run].kind == ' ' {
				run++
			}
			if run == len(ops) || run-end > 2*ctx {
				end = min(len(ops), end+ctx)
				break
			}
			end = run
		}
		out = append(out, hunk(ops[start:end]))
		i = end
	}
	return out
}

func hunk(ops []op) string {
	var aStart, bStart, aN, bN int
	for _, o := range ops {
		if o.kind != '+' {
			if aStart == 0 {
				aStart = o.a
			}
			aN++
		}
		if o.kind != '-' {
			if bStart == 0 {
				bStart = o.b
			}
			bN++
		}
	}
	var s strings.Builder
	fmt.Fprintf(&s, "@@ -%d,%d +%d,%d @@\n", aStart, aN, bStart, bN)
	for _, o := range ops {
		s.WriteByte(o.kind)
		s.WriteString(o.text)
		s.WriteByte('\n')
	}
	return s.String()
}
