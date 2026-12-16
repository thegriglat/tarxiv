package tui

import "strings"

// simpleList is the base of small list views (feeds, tags, queue, help):
// pre-built segment lines with a cursor.
type simpleList struct {
	sh    *shared
	key   int
	lines []segs
	sel   []bool
	lc    cursorList
	w, h  int
	hl    matcher
	empty string // text shown when there are no lines
	// header is the fixed dim column header (first line); nil = none.
	header segs
}

func newSimpleList(sh *shared) simpleList {
	s := simpleList{sh: sh, key: sh.newKey()}
	return s
}

// setLines replaces the content, keeping the cursor index.
func (s *simpleList) setLines(lines []segs, sel []bool) {
	s.lines, s.sel = lines, sel
	s.lc.skip = func(i int) bool { return !s.sel[i] }
	s.lc.setN(len(lines))
}

func (s *simpleList) Key() int { return s.key }

func (s *simpleList) SetSize(w, h int) {
	s.w, s.h = w, h
	s.lc.setH(s.bodyH())
}

func (s *simpleList) bodyH() int {
	if s.header != nil {
		return max(1, s.h-1)
	}
	return s.h
}

func (s *simpleList) setHeader(h segs) {
	s.header = h
	s.lc.setH(s.bodyH())
}

func (s *simpleList) render() string {
	out := make([]string, 0, s.h)
	if s.header != nil && s.h > 0 {
		out = append(out, render(s.sh.th, s.header, s.w, "", matcher{}))
	}
	if len(s.lines) == 0 && s.empty != "" {
		out = append(out, render(s.sh.th, segs{{"  " + s.empty, cDim}}, s.w, "", matcher{}))
	}
	end := min(len(s.lines), s.lc.top+s.bodyH())
	g := s.sh.th.g
	for i := s.lc.top; i < end; i++ {
		base := ""
		cur := i == s.lc.cur && s.sel[i]
		if cur {
			base = cCursor
		}
		out = append(out, render(s.sh.th, append(segs{barSeg(cur, g), {" ", ""}}, s.lines[i]...), s.w, base, s.hl))
	}
	blank := strings.Repeat(" ", s.w)
	for len(out) < s.h {
		out = append(out, blank)
	}
	return strings.Join(out, "\n")
}

func (s *simpleList) Search(m matcher) []int {
	var out []int
	for i, l := range s.lines {
		if s.sel[i] && m.match(l.plain()) {
			out = append(out, i)
		}
	}
	return out
}

func (s *simpleList) SetHighlight(m matcher) { s.hl = m }
func (s *simpleList) highlighted() bool      { return !s.hl.empty() }
func (s *simpleList) CursorLine() int        { return s.lc.cur }
func (s *simpleList) SetCursorLine(i int)    { s.lc.set(i) }

// ordinal returns the 1-based index of the cursor among selectable lines
// and their number.
func (s *simpleList) ordinal() (n, total int) {
	for i := range s.lines {
		if s.sel[i] {
			total++
			if i <= s.lc.cur {
				n = total
			}
		}
	}
	return n, total
}

// sectionLine is a dim group rule "── title ─────" (w = list width).
func sectionLine(title string, w int) segs {
	s := "── " + title + " "
	if n := w - 2 - sw(s); n > 0 {
		s += strings.Repeat("─", n)
	}
	return segs{{s, cDim}}
}
