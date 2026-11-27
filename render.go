package main

import (
	"fmt"
	"strings"
)

type seg struct{ text, style string }

func sanitize(s string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case r == '\n':
			return '↵'
		case r == '\t':
			return ' '
		case r < 0x20 || r == 0x7f:
			return '·'
		}
		return r
	}, s)
}

// highlight splits text into segments, marking case-insensitive matches of term.
func highlight(text, style, term string) []seg {
	if term == "" {
		return []seg{{text, style}}
	}
	lt, lterm := strings.ToLower(text), strings.ToLower(term)
	if len(lt) != len(text) {
		return []seg{{text, style}}
	}
	var out []seg
	for {
		i := strings.Index(lt, lterm)
		if i < 0 {
			break
		}
		if i > 0 {
			out = append(out, seg{text[:i], style})
		}
		out = append(out, seg{text[i : i+len(term)], stMatch})
		text, lt = text[i+len(term):], lt[i+len(term):]
	}
	if text != "" {
		out = append(out, seg{text, style})
	}
	return out
}

func plural(n int, one, many string) string {
	if n == 1 {
		return fmt.Sprintf("%d %s", n, one)
	}
	return fmt.Sprintf("%d %s", n, many)
}

func (a *App) lineFor(n *Node) []seg {
	segs := []seg{{strings.Repeat("  ", n.Depth), ""}}
	if n.IsContainer() {
		if n.Expanded {
			segs = append(segs, seg{"▾ ", stMarker})
		} else {
			segs = append(segs, seg{"▸ ", stMarker})
		}
	} else {
		segs = append(segs, seg{"  ", ""})
	}

	keyStyle := stKey
	if n.Parent == nil || n.Parent.Kind == Array || n.Parent.Kind == Docs {
		keyStyle = stIdx
	}
	term := a.search
	if n.Parent == nil {
		term = ""
	}
	segs = append(segs, highlight(sanitize(n.Key), keyStyle, term)...)

	switch n.Kind {
	case Object:
		segs = append(segs, seg{"  {" + plural(len(n.Children), "key", "keys") + "}", stDim})
		if !n.Expanded && len(n.Children) > 0 {
			keys := make([]string, 0, 4)
			for i, c := range n.Children {
				if i == 4 {
					keys = append(keys, "…")
					break
				}
				keys = append(keys, c.Key)
			}
			segs = append(segs, seg{"  " + sanitize(strings.Join(keys, ", ")), stDim})
		}
	case Array, Docs:
		segs = append(segs, seg{"  [" + plural(len(n.Children), "item", "items") + "]", stDim})
	default:
		segs = append(segs, seg{": ", stDim})
		switch n.VType {
		case 's':
			if n.Value == "" {
				segs = append(segs, seg{`""`, stDim})
			} else {
				segs = append(segs, highlight(sanitize(n.Value), stStr, a.search)...)
			}
		case 'n':
			segs = append(segs, highlight(n.Value, stNum, a.search)...)
		case 'b':
			segs = append(segs, highlight(n.Value, stBool, a.search)...)
		default:
			segs = append(segs, highlight(n.Value, stNull, a.search)...)
		}
	}
	return segs
}

// renderSegs writes segments into exactly width columns using background bg.
func renderSegs(b *strings.Builder, segs []seg, width int, bg string) {
	used := 0
	for _, s := range segs {
		if used >= width {
			break
		}
		rs := []rune(s.text)
		if used+len(rs) > width {
			rs = append(rs[:width-used-1], '…')
		}
		b.WriteString("\x1b[0m")
		b.WriteString(bg)
		b.WriteString(s.style)
		b.WriteString(string(rs))
		used += len(rs)
	}
	b.WriteString("\x1b[0m")
	b.WriteString(bg)
	if used < width {
		b.WriteString(strings.Repeat(" ", width-used))
	}
	b.WriteString("\x1b[0m")
}

func (a *App) draw() {
	var b strings.Builder
	b.WriteString("\x1b[H")
	th := a.treeHeight()

	if a.mode == modeHelp {
		lines := strings.Split(helpText, "\n")
		for i := 0; i < a.h; i++ {
			var segs []seg
			if i < len(lines) {
				l := lines[i]
				if strings.HasPrefix(l, "    ") && len(l) > 21 {
					segs = []seg{{l[:21], stHelpKey}, {l[21:], ""}}
				} else {
					segs = []seg{{l, "\x1b[1m"}}
				}
			}
			renderSegs(&b, segs, a.w, "")
			if i < a.h-1 {
				b.WriteString("\r\n")
			}
		}
		a.tty.WriteString(b.String())
		return
	}

	// keep cursor on screen with a little context
	ci := a.curIdx()
	so := 2
	if th < 8 {
		so = 0
	}
	if ci < a.off+so {
		a.off = ci - so
	}
	if ci >= a.off+th-so {
		a.off = ci - th + so + 1
	}
	if max := len(a.rows) - th; a.off > max {
		a.off = max
	}
	if a.off < 0 {
		a.off = 0
	}

	for i := 0; i < th; i++ {
		r := a.off + i
		if r < len(a.rows) {
			bg := ""
			if r == ci {
				bg = bgSel
			}
			renderSegs(&b, a.lineFor(a.rows[r]), a.w, bg)
		} else {
			renderSegs(&b, []seg{{"~", stDim}}, a.w, "")
		}
		b.WriteString("\r\n")
	}

	// status bar: [yq badge] command (wrapped) ....... pos
	pos := fmt.Sprintf(" %d/%d ", ci+1, len(a.rows))
	for i, line := range a.statusLines() {
		var status []seg
		room := a.w - a.posWidth()
		if i == 0 && a.query != "" {
			status = append(status, seg{" yq ", stBadge})
			room -= 4
		}
		status = append(status, seg{" " + line, stStatus})
		if pad := room - 1 - len([]rune(line)); pad > 0 {
			status = append(status, seg{strings.Repeat(" ", pad), stStatus})
		}
		p := ""
		if i == 0 {
			p = pos
		}
		status = append(status, seg{fmt.Sprintf("%*s", a.posWidth(), p), stStatus})
		renderSegs(&b, status, a.w, "")
		b.WriteString("\r\n")
	}

	// bottom line: prompt, message or hints
	var bottom []seg
	switch {
	case a.mode == modeSearch:
		bottom = []seg{{"/", stKey}, {string(a.input), ""}, {"█", stDim}}
	case a.mode == modeQuery:
		bottom = []seg{{"yq ", stBadge}, {" " + string(a.input), ""}, {"█", stDim}}
		if a.pendingError != "" {
			bottom = append(bottom, seg{"  " + a.pendingError, stErr})
		}
	case a.message != "":
		st := stOK
		if a.msgErr {
			st = stErr
		}
		bottom = []seg{{a.message, st}}
	default:
		hints := []string{"↑↓", "move", "←→", "fold", "tab/⇧tab", "sibling", "␣", "toggle", "/", "search", ":", "yq", "y", "copy cmd", "s", "select/index", "?", "help", "q", "quit"}
		for i := 0; i < len(hints); i += 2 {
			bottom = append(bottom, seg{hints[i], stHelpKey}, seg{" " + hints[i+1] + "  ", stDim})
		}
	}
	renderSegs(&b, bottom, a.w, "")
	a.tty.WriteString(b.String())
}

func (a *App) posWidth() int {
	return len(fmt.Sprintf(" %d/%d ", len(a.rows), len(a.rows)))
}

// statusLines wraps the yq command for the cursor over at most 4 lines,
// breaking at pipes where possible.
func (a *App) statusLines() []string {
	cmd := sanitize(a.yqCommand(a.exprFor(a.cur)))
	room := a.w - a.posWidth() - 1
	if a.query != "" {
		room -= 4
	}
	if room < 10 {
		room = 10
	}
	var lines []string
	cur := ""
	for _, piece := range strings.SplitAfter(cmd, " | ") {
		if cur != "" && len([]rune(cur))+len([]rune(piece)) > room {
			lines = append(lines, cur)
			cur = ""
		}
		cur += piece
		for len([]rune(cur)) > room {
			r := []rune(cur)
			lines = append(lines, string(r[:room]))
			cur = string(r[room:])
		}
	}
	if cur != "" || len(lines) == 0 {
		lines = append(lines, cur)
	}
	if len(lines) > 4 {
		lines = lines[len(lines)-4:]
		lines[0] = "…" + string([]rune(lines[0])[1:])
	}
	return lines
}
