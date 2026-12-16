package tui

import "strings"

// Display is the layout state: a parent list and an optional child
// (docs/TUI.md §1.3).
type Display struct {
	Parent    View
	Child     View // nil without split
	Focus     int  // 0 parent, 1 child
	Maximized bool
}

func (d Display) focused() View {
	if d.Focus == 1 && d.Child != nil {
		return d.Child
	}
	return d.Parent
}

const (
	minW      = 50
	minH      = 10
	splitMinW = 100 // the RAG answer next to its list
	// cardSplitMinW is the narrowest screen that keeps the paper card next
	// to the list: below it the two-line list needs the whole width (the
	// one-liner is the main reading surface), Enter opens the card full screen.
	cardSplitMinW = 140
	historyLimit  = 32
)

// pane is a visible view with its rectangle.
type pane struct {
	v       View
	x, w    int
	focused bool
}

// computePanes returns the visible panes for a W-wide screen. The paper
// view is full screen unless split (ui.split) is on and the screen is at
// least cardSplitMinW wide; the RAG answer is shown next to its list from
// splitMinW on.
func computePanes(d Display, W int, ratio float64, split bool) []pane {
	if d.Parent == nil {
		return nil
	}
	if d.Child == nil {
		return []pane{{v: d.Parent, w: W, focused: true}}
	}
	if _, isPaper := d.Child.(*paperView); W < splitMinW || (isPaper && (!split || W < cardSplitMinW)) {
		// Narrow mode: only the focused view, full screen.
		return []pane{{v: d.focused(), w: W, focused: true}}
	}
	lw := int(float64(W-1) * ratio)
	return []pane{
		{v: d.Parent, x: 0, w: lw, focused: d.Focus == 0},
		{v: d.Child, x: lw + 1, w: W - 1 - lw, focused: d.Focus == 1},
	}
}

// joinColumns puts two blocks of lines side by side with a separator.
func joinColumns(left, right []string, sep string) []string {
	out := make([]string, len(left))
	for i := range left {
		r := ""
		if i < len(right) {
			r = right[i]
		}
		out[i] = left[i] + sep + r
	}
	return out
}

func splitLines(s string) []string { return strings.Split(s, "\n") }
