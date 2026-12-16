package tui

// cursorList is the cursor/window arithmetic shared by all list views
// (docs/TUI.md §2.4, tig scrolling): the cursor skips non-selectable lines
// (separators, headers), the window follows it one line at a time.
type cursorList struct {
	n    int              // number of lines
	skip func(i int) bool // non-selectable lines; nil = none
	// tail returns the number of lines after i that belong to the item at
	// i (the one-liner of a two-line item); they are kept visible with the
	// cursor. nil = 0.
	tail func(i int) int
	// header reports separator lines that are scrolled into view above the
	// cursor; nil = every non-selectable line.
	header func(i int) bool
	cur    int
	top    int
	h      int // window height (content lines)
}

func (l *cursorList) selectable(i int) bool {
	if i < 0 || i >= l.n {
		return false
	}
	return l.skip == nil || !l.skip(i)
}

// setN updates the number of lines and clamps the cursor.
func (l *cursorList) setN(n int) {
	l.n = n
	l.fix(1)
}

func (l *cursorList) setH(h int) {
	l.h = max(h, 1)
	l.ensureVisible()
}

// fix clamps the cursor and moves it to a selectable line, preferring dir.
func (l *cursorList) fix(dir int) {
	if l.n == 0 {
		l.cur, l.top = 0, 0
		return
	}
	l.cur = clamp(l.cur, 0, l.n-1)
	if !l.selectable(l.cur) {
		if i := l.find(l.cur, dir); i >= 0 {
			l.cur = i
		} else if i := l.find(l.cur, -dir); i >= 0 {
			l.cur = i
		}
	}
	l.ensureVisible()
}

// find returns the first selectable line from i in direction dir (incl. i).
func (l *cursorList) find(i, dir int) int {
	if dir == 0 {
		dir = 1
	}
	for ; i >= 0 && i < l.n; i += dir {
		if l.selectable(i) {
			return i
		}
	}
	return -1
}

func (l *cursorList) ensureVisible() {
	if l.h <= 0 {
		return
	}
	if l.cur < l.top {
		l.top = l.cur
	}
	end := l.cur
	if l.tail != nil && l.n > 0 {
		end = min(l.n-1, l.cur+l.tail(l.cur))
	}
	if end >= l.top+l.h {
		l.top = min(l.cur, end-l.h+1)
	}
	// Show a header directly above the cursor when scrolling up to it.
	for l.top > 0 && l.top == l.cur && l.isHeader(l.top-1) && end-(l.top-1) < l.h {
		l.top--
	}
	l.top = clamp(l.top, 0, max(0, l.n-1))
}

func (l *cursorList) isHeader(i int) bool {
	if l.header != nil {
		return l.header(i)
	}
	return !l.selectable(i)
}

// move moves the cursor by d selectable lines.
func (l *cursorList) move(d int) {
	dir := sign(d)
	for ; d != 0; d -= dir {
		i := l.find(l.cur+dir, dir)
		if i < 0 {
			break
		}
		l.cur = i
	}
	l.ensureVisible()
}

// page moves the cursor and the window by d lines (PgDn, Ctrl-D, …).
func (l *cursorList) page(d int) {
	if l.n == 0 {
		return
	}
	maxTop := max(0, l.n-l.h)
	newTop := clamp(l.top+d, 0, maxTop)
	if newTop == l.top {
		// The window cannot move: move the cursor to the edge.
		if d > 0 {
			l.cur = l.n - 1
		} else {
			l.cur = 0
		}
		l.fix(-sign(d))
		return
	}
	l.cur = clamp(l.cur+(newTop-l.top), 0, l.n-1)
	l.top = newTop
	l.fix(sign(d))
}

// scroll moves the window by d lines, keeping the cursor inside it.
func (l *cursorList) scroll(d int) {
	maxTop := max(0, l.n-l.h)
	l.top = clamp(l.top+d, 0, maxTop)
	if l.cur < l.top {
		l.cur = l.top
		l.fixInWindow(1)
	} else if l.cur >= l.top+l.h {
		l.cur = l.top + l.h - 1
		l.fixInWindow(-1)
	}
}

func (l *cursorList) fixInWindow(dir int) {
	if l.selectable(l.cur) {
		return
	}
	if i := l.find(l.cur, dir); i >= 0 && i >= l.top && i < l.top+l.h {
		l.cur = i
		return
	}
	l.fix(dir)
}

func (l *cursorList) first() {
	l.cur = 0
	l.top = 0
	l.fix(1)
	l.top = 0
}

func (l *cursorList) last() {
	l.cur = l.n - 1
	l.fix(-1)
}

// set moves the cursor to line i (if selectable) and centres nothing: like
// tig the window moves minimally.
func (l *cursorList) set(i int) {
	l.cur = i
	l.fix(1)
}

// apply executes a cursor action; it reports whether it was one.
func (l *cursorList) apply(a Action) bool {
	switch a {
	case AMoveDown:
		l.move(1)
	case AMoveUp:
		l.move(-1)
	case APageDown:
		l.page(l.h)
	case APageUp:
		l.page(-l.h)
	case AHalfDown:
		l.page(max(1, l.h/2))
	case AHalfUp:
		l.page(-max(1, l.h/2))
	case AFirst:
		l.first()
	case ALast:
		l.last()
	case AScrollDown:
		l.scroll(1)
	case AScrollUp:
		l.scroll(-1)
	default:
		return false
	}
	return true
}

// scroller is the window arithmetic of views without a cursor line (paper,
// answer): "line N" is the top line.
type scroller struct {
	n, top, h int
}

func (s *scroller) maxTop() int { return max(0, s.n-s.h) }

func (s *scroller) setTop(t int) { s.top = clamp(t, 0, s.maxTop()) }

func (s *scroller) apply(a Action) bool {
	switch a {
	case AMoveDown, AScrollDown:
		s.setTop(s.top + 1)
	case AMoveUp, AScrollUp:
		s.setTop(s.top - 1)
	case APageDown:
		s.setTop(s.top + s.h)
	case APageUp:
		s.setTop(s.top - s.h)
	case AHalfDown:
		s.setTop(s.top + max(1, s.h/2))
	case AHalfUp:
		s.setTop(s.top - max(1, s.h/2))
	case AFirst:
		s.setTop(0)
	case ALast:
		s.setTop(s.maxTop())
	default:
		return false
	}
	return true
}

func clamp(v, lo, hi int) int {
	if hi < lo {
		return lo
	}
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func sign(d int) int {
	switch {
	case d > 0:
		return 1
	case d < 0:
		return -1
	}
	return 0
}
