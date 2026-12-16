package tui

import (
	"fmt"
	"strconv"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/thegriglat/tarxiv/internal/i18n"
	"github.com/thegriglat/tarxiv/internal/model"
)

// feedsView lists the feeds (docs/TUI.md §6.1, like refs in tig).
type feedsView struct {
	simpleList
	current func() string // label of the feed shown in main
	placed  bool
}

func newFeedsView(sh *shared, current func() string) *feedsView {
	v := &feedsView{simpleList: newSimpleList(sh), current: current}
	v.refresh()
	return v
}

func (v *feedsView) ID() ViewID    { return VFeeds }
func (v *feedsView) Init() tea.Cmd { return nil }

func feedName(f FeedInfo, tr *i18n.Catalog) string {
	switch f.Kind {
	case FeedAll:
		return tr.T(i18n.FeedAll)
	case FeedFavorites:
		return tr.T(i18n.FeedFav)
	case FeedLater:
		return tr.T(i18n.FeedLater)
	}
	return f.Name
}

const feedNameW = 12

// refresh rebuilds the lines from shared feeds.
func (v *feedsView) refresh() {
	g, tr := v.sh.th.g, v.sh.tr
	v.header = segs{{"  " + "   " + pad(trunc(tr.T(i18n.FeedsHdrName), feedNameW), feedNameW) + "  " +
		padLeft(trunc(tr.T(i18n.FeedsHdrNew), 5), 5) + "  " + padLeft(trunc(tr.T(i18n.FeedsHdrAll), 6), 6) + "  " +
		pad(trunc(tr.T(i18n.FeedsHdrTime), 16), 16) + "  " + tr.T(i18n.FeedsHdrDef), cDim}}
	var lines []segs
	var sel []bool
	cur := v.current()
	curLine := -1
	api := v.sh.snap.Get(model.StageFetch)
	for _, f := range v.sh.feeds {
		date := ""
		if !f.LastFetch.IsZero() {
			date = f.LastFetch.Local().Format("2006-01-02 15:04")
		}
		state := seg{" ", ""}
		if f.Kind == FeedArxiv || f.Kind == FeedTag {
			switch {
			case api.State == model.StageActive && api.Current == f.Name:
				state = seg{v.sh.spinner(), cAccent}
			case f.LastErr != "":
				state = seg{g.Failed, cError}
			case f.LastFetch.IsZero():
				state = seg{g.Never, cDim}
			default:
				state = seg{g.Done, cDim}
			}
		}
		if feedLabel(f, v.sh) == cur {
			curLine = len(lines)
		}
		countEl := cTitle
		if f.New == 0 {
			countEl = cDim
		}
		l := segs{
			state, {"  ", ""},
			{pad(trunc(feedName(f, tr), feedNameW), feedNameW), cTitle}, {"  ", ""},
			{padLeft(strconv.Itoa(f.New), 5), countEl}, {"  ", ""},
			{padLeft(strconv.Itoa(f.Total), 6), cDim}, {"  ", ""},
			{pad(date, 16), cDim},
		}
		if f.Def != "" {
			l = append(l, seg{"  " + f.Def, cDim})
		}
		if f.LastErr != "" {
			l = append(l, seg{"  " + g.Failed + " " + offlineLabel(tr, f.LastErr), cError})
		}
		lines = append(lines, l)
		sel = append(sel, true)
	}
	v.setLines(lines, sel)
	if !v.placed && curLine >= 0 {
		v.lc.set(curLine)
		v.placed = true
	}
	if !v.sh.feedsOK {
		v.empty = tr.T(i18n.Loading)
	} else {
		v.empty = ""
	}
}

// placeOnCurrent moves the cursor to the feed shown in main.
func (v *feedsView) placeOnCurrent() {
	cur := v.current()
	for i, f := range v.sh.feeds {
		if feedLabel(f, v.sh) == cur {
			v.lc.set(i)
			return
		}
	}
}

func (v *feedsView) feedAt() (FeedInfo, bool) {
	i := v.lc.cur
	if i < 0 || i >= len(v.sh.feeds) {
		return FeedInfo{}, false
	}
	return v.sh.feeds[i], true
}

func (v *feedsView) handles(a Action) bool { return a == ARetry }

func (v *feedsView) Update(msg tea.Msg) (View, tea.Cmd) {
	if m, ok := msg.(actionMsg); ok {
		if v.lc.apply(m.a) {
			return v, nil
		}
		if m.a == ARetry {
			f, ok := v.feedAt()
			if !ok {
				return v, nil
			}
			if f.Kind != FeedArxiv {
				return v, infoCmd(v.sh.tr.T(i18n.RefetchOnly))
			}
			p := v.sh.deps.Pipeline
			name := f.Name
			return v, tea.Batch(func() tea.Msg { p.Refetch(name); return nil },
				infoCmd(v.sh.tr.F(i18n.RefetchFeed, name)))
		}
	}
	return v, nil
}

func (v *feedsView) enter() tea.Msg {
	if f, ok := v.feedAt(); ok {
		return selectFeedMsg{feed: f}
	}
	return nil
}

func (v *feedsView) View() string { return v.render() }

func (v *feedsView) Status() StatusLine {
	sl := StatusLine{ShowPipeline: true}
	f, ok := v.feedAt()
	if !ok {
		sl.Left = "[feeds] 0/0"
		return sl
	}
	n, total := v.ordinal()
	sl.Left = fmt.Sprintf("[feeds] %s %d/%d", feedLabel(f, v.sh), n, total)
	sl.Short = fmt.Sprintf("[feeds] %d/%d", n, total)
	return sl
}

func (v *feedsView) Selected() (string, bool) { return "", false }
