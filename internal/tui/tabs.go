package tui

import (
	"strconv"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
)

// Tabs replace feed switching through the feeds view (docs/TUI.md §1.4):
//
//	all 214 │ ✶ 9 │ ◷ 3 │ rag 48 │ ml 17 │ ?late chunk ✕ │ :abs:rag ✕
//
// Permanent tabs are the pseudo feeds "all", "✶" and "◷" plus the configured
// feeds; temporary tabs hold RAG answers (?), arXiv results (:) and tag
// filters (#). Every tab owns its list view, so the cursor and scroll
// position survive switching.

type tabKind int

const (
	tabAll tabKind = iota
	tabFav
	tabLater
	tabFeed
	tabRag
	tabArxiv
	tabTag
)

type tab struct {
	kind  tabKind
	name  string // feed name, query or tag
	label string // "all", "✶", "rag", "?late chunk", ":abs:x", "#rag"
	feed  FeedInfo
	list  *paperList
	disp  Display // layout saved while the tab is not active
	temp  bool
	from  *tab // temporary tabs: the tab to return to on close
}

const tabLabelMax = 20

func (t *tab) newCount() int {
	if t.temp {
		return 0
	}
	return t.feed.New
}

// pseudo reports the «✶» and «◷» tabs: collections, not feeds. Their
// number is the size of the collection, and next-new skips them.
func (t *tab) pseudo() bool { return t.kind == tabFav || t.kind == tabLater }

// count is the number shown next to the label: new papers of a feed, the
// size of the favourites or read-later collection.
func (t *tab) count() int {
	if t.pseudo() && !t.temp {
		return t.feed.Total
	}
	return t.newCount()
}

func (t *tab) same(o *tab) bool { return t.kind == o.kind && t.name == o.name }

func tabOfFeed(f FeedInfo, sh *shared) *tab {
	t := &tab{feed: f, name: f.Name, label: feedLabel(f, sh)}
	switch f.Kind {
	case FeedAll:
		t.kind = tabAll
	case FeedFavorites:
		t.kind = tabFav
	case FeedLater:
		t.kind = tabLater
	default:
		t.kind = tabFeed
	}
	return t
}

func (a *App) curTab() *tab { return a.tabs[a.cur] }

// ensureList creates the list of a permanent tab on first use.
func (a *App) ensureList(t *tab) tea.Cmd {
	if t.list != nil {
		return nil
	}
	t.list = newMainList(a.sh, feedQuery(t.feed), t.label)
	a.register(t.list)
	return t.list.Init()
}

// syncTabs rebuilds the permanent tabs from the loaded feeds, keeping the
// existing tab objects (and their views) and the temporary tabs.
func (a *App) syncTabs() {
	cur := a.curTab()
	var perm []*tab
	hasAll := false
	for _, f := range a.sh.feeds {
		nt := tabOfFeed(f, a.sh)
		hasAll = hasAll || nt.kind == tabAll
		for _, old := range a.tabs {
			if !old.temp && old.same(nt) {
				old.feed = f
				nt = old
				break
			}
		}
		perm = append(perm, nt)
	}
	if !hasAll {
		perm = append([]*tab{a.tabs[0]}, perm...)
	}
	tabs := perm
	for _, t := range a.tabs {
		if t.temp {
			tabs = append(tabs, t)
		}
	}
	a.tabs = tabs
	a.cur = 0
	for i, t := range a.tabs {
		if t == cur {
			a.cur = i
		}
	}
	if a.tabs[a.cur] != cur && a.disp.Parent == cur.list {
		a.disp = Display{}
		a.restoreTab()
	}
}

// restoreTab shows the current tab's saved layout.
func (a *App) restoreTab() tea.Cmd {
	t := a.curTab()
	cmd := a.ensureList(t)
	if t.disp.Parent == nil {
		t.disp = Display{Parent: t.list}
	}
	a.disp = t.disp
	return cmd
}

// gotoTab activates tab i; pushed views (feeds, help, …) are dropped.
func (a *App) gotoTab(i int) tea.Cmd {
	if i < 0 || i >= len(a.tabs) {
		return nil
	}
	if old := a.curTab(); a.disp.Parent != nil && a.disp.Parent == old.list {
		old.disp = a.disp
	}
	a.hist = nil
	a.cur = i
	cmd := a.restoreTab()
	if t := a.curTab(); t.pseudo() && t.list.loaded && !t.list.loading {
		// «✶»/«◷» change with every * and l: re-read them when shown.
		cmd = tea.Batch(cmd, t.list.load(false))
	}
	a.gc()
	return cmd
}

// openTemp adds a temporary tab and activates it.
func (a *App) openTemp(t *tab) tea.Cmd {
	t.temp = true
	t.from = a.curTab()
	a.register(t.list)
	if t.disp.Parent == nil {
		t.disp = Display{Parent: t.list}
	}
	a.tabs = append(a.tabs, t)
	return a.gotoTab(len(a.tabs) - 1)
}

// closeTab closes temporary tab i and activates its left neighbour.
func (a *App) closeTab(i int) tea.Cmd {
	t := a.tabs[i]
	if !t.temp {
		return nil
	}
	if t.kind == tabRag && a.askCancel != nil {
		a.askCancel()
	}
	a.tabs = append(a.tabs[:i], a.tabs[i+1:]...)
	switch {
	case i == a.cur:
		a.cur = max(0, i-1)
		for j, x := range a.tabs {
			if x == t.from {
				a.cur = j
			}
		}
		a.hist = nil
		cmd := a.restoreTab()
		a.gc()
		return cmd
	case i < a.cur:
		a.cur--
	}
	a.gc()
	return nil
}

// tabIndexOfFeed finds the permanent tab of a feed.
func (a *App) tabIndexOfFeed(f FeedInfo) int {
	nt := tabOfFeed(f, a.sh)
	for i, t := range a.tabs {
		if !t.temp && t.same(nt) {
			return i
		}
	}
	return -1
}

// tabsLine renders the tab bar into w cells. When the tabs do not fit,
// the labels of inactive tabs are shortened first (numbers stay), so that
// every tab remains visible on an 80-column screen; only if that is not
// enough the bar scrolls to keep the active tab visible, with ‹ › markers
// (accent when the hidden side has new papers).
func (a *App) tabsLine(w int) string {
	const sepW = 3
	type item struct {
		t     *tab
		label string
		n     int
	}
	items := make([]item, len(a.tabs))
	for i, t := range a.tabs {
		items[i] = item{t: t, label: t.label, n: t.count()}
	}
	build := func(i, maxLabel int) segs {
		it := items[i]
		label := trunc(it.label, tabLabelMax)
		if i != a.cur && maxLabel > 0 {
			label = trunc(label, maxLabel)
		}
		text := label
		if it.n > 0 {
			text += " " + strconv.Itoa(it.n)
		}
		el := cDim
		switch {
		case i == a.cur:
			el = cTabCur
		case it.n > 0 || it.t.temp:
			el = cTitle
		}
		l := segs{{text, el}}
		if it.t.temp {
			l = append(l, seg{" " + a.sh.th.g.Close, cDim})
		}
		return l
	}
	widths := func(maxLabel int) ([]segs, int) {
		ls := make([]segs, len(items))
		total := sepW * max(0, len(items)-1)
		for i := range items {
			ls[i] = build(i, maxLabel)
			total += sw(ls[i].plain())
		}
		return ls, total
	}
	ls, total := widths(0)
	// Shorten inactive labels step by step, down to 4 cells ("ai4…").
	for maxLabel := tabLabelMax - 1; total > w && maxLabel >= 4; maxLabel-- {
		ls, total = widths(maxLabel)
	}
	span := func(s, e int) int {
		n := 0
		for i := s; i < e; i++ {
			n += sw(ls[i].plain())
		}
		return n + sepW*max(0, e-s-1)
	}
	s, e := 0, len(items)
	if total > w {
		// Grow a window around the active tab, leaving room for ‹ and ›.
		room := w - 4
		s, e = a.cur, a.cur+1
		for {
			grown := false
			if e < len(items) && span(s, e+1) <= room {
				e++
				grown = true
			}
			if s > 0 && span(s-1, e) <= room {
				s--
				grown = true
			}
			if !grown {
				break
			}
		}
	}
	hiddenNew := func(from, to int) bool {
		for i := from; i < to; i++ {
			if items[i].t.newCount() > 0 && !items[i].t.pseudo() {
				return true
			}
		}
		return false
	}
	marker := func(text string, from, to int) seg {
		if hiddenNew(from, to) {
			return seg{text, cAccent}
		}
		return seg{text, cDim}
	}
	var l segs
	if s > 0 {
		l = append(l, marker("‹ ", 0, s))
	}
	for i := s; i < e; i++ {
		if i > s {
			l = append(l, seg{" │ ", cSeparator})
		}
		l = append(l, ls[i]...)
	}
	if e < len(items) {
		rest := w - sw(l.plain()) - 2
		if rest > 0 {
			l = append(l, seg{strings.Repeat(" ", rest), ""})
		}
		l = append(l, marker(" ›", e, len(items)))
	}
	return render(a.sh.th, l, w, "", matcher{})
}
