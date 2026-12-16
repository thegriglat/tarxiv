package tui

import (
	"fmt"
	"regexp"
	"sort"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/thegriglat/tarxiv/internal/i18n"
)

var kebabRe = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)

// tagsView is the tag dictionary (docs/TUI.md §6.2).
type tagsView struct {
	simpleList
	stats        []TagStat
	rowStat      []int // line -> index into stats, -1 for headers
	showRejected bool
	loaded       bool
	err          error
}

func newTagsView(sh *shared) *tagsView {
	v := &tagsView{simpleList: newSimpleList(sh)}
	v.empty = sh.tr.T(i18n.Loading)
	v.setHeader(segs{{"  " + padLeft(sh.tr.T(i18n.TagsHdrPapers), 6) + "     " + sh.tr.T(i18n.TagsHdrTag), cDim}})
	return v
}

func (v *tagsView) ID() ViewID    { return VTags }
func (v *tagsView) Init() tea.Cmd { return v.load() }

func (v *tagsView) load() tea.Cmd {
	key, st, ctx := v.key, v.sh.deps.Store, v.sh.ctx
	return func() tea.Msg {
		stats, err := st.TagStats(ctx)
		return tagsLoadedMsg{key: key, stats: stats, err: err}
	}
}

func (v *tagsView) SetSize(w, h int) {
	changed := w != v.w
	v.simpleList.SetSize(w, h)
	if changed {
		v.rebuild()
	}
}

func (v *tagsView) groups() (sugg, acc, rej []int) {
	for i, s := range v.stats {
		switch s.State {
		case TagSuggested:
			sugg = append(sugg, i)
		case TagAccepted, TagAlias:
			acc = append(acc, i)
		case TagRejected:
			rej = append(rej, i)
		}
	}
	sort.SliceStable(sugg, func(a, b int) bool { return v.stats[sugg[a]].Count > v.stats[sugg[b]].Count })
	byName := func(ix []int) {
		sort.SliceStable(ix, func(a, b int) bool { return v.stats[ix[a]].Name < v.stats[ix[b]].Name })
	}
	byName(acc)
	byName(rej)
	return
}

func (v *tagsView) rebuild() {
	if !v.loaded {
		return
	}
	sugg, acc, rej := v.groups()
	nameW := 0
	for _, s := range v.stats {
		nameW = max(nameW, sw(s.Name))
	}
	tr := v.sh.tr
	nameW = max(min(nameW, 32), sw(tr.T(i18n.TagsHdrTag)))
	v.setHeader(segs{{"  " + padLeft(tr.T(i18n.TagsHdrPapers), 6) + "     " + pad(tr.T(i18n.TagsHdrTag), nameW) + "  " +
		tr.T(i18n.TagsHdrRecent), cDim}})
	var lines []segs
	var sel []bool
	v.rowStat = v.rowStat[:0]
	header := func(t string) {
		lines = append(lines, sectionLine(t, v.w))
		sel = append(sel, false)
		v.rowStat = append(v.rowStat, -1)
	}
	row := func(i int) {
		s := v.stats[i]
		g := v.sh.th.g
		marker := map[TagState]string{TagSuggested: g.Queued, TagAccepted: g.Accepted, TagAlias: g.Alias, TagRejected: g.Failed}[s.State]
		l := segs{{fmt.Sprintf("%6d", s.Count), cDim}, {"  ", ""}, {marker, cDim}, {"  ", ""}, {pad(s.Name, nameW), cTitle}}
		switch s.State {
		case TagAlias:
			l = append(l, seg{"  " + g.Alias + " " + s.AliasOf, cDim})
		case TagSuggested, TagRejected:
			if len(s.RecentTitles) > 0 {
				ts := make([]string, len(s.RecentTitles))
				for j, t := range s.RecentTitles {
					ts[j] = trunc(t, 30)
				}
				l = append(l, seg{"  " + strings.Join(ts, "; "), cDim})
			}
		}
		lines = append(lines, l)
		sel = append(sel, true)
		v.rowStat = append(v.rowStat, i)
	}
	if len(sugg) > 0 || len(acc) > 0 {
		header(tr.F(i18n.TagsSuggested, len(sugg)))
		for _, i := range sugg {
			row(i)
		}
		header(tr.F(i18n.TagsAccepted, len(acc)))
		for _, i := range acc {
			row(i)
		}
	}
	if v.showRejected && len(rej) > 0 {
		header(tr.F(i18n.TagsRejected, len(rej)))
		for _, i := range rej {
			row(i)
		}
	}
	v.empty = ""
	if len(lines) == 0 {
		v.empty = tr.T(i18n.TagsEmpty)
	}
	v.setLines(lines, sel)
}

func (v *tagsView) current() (TagStat, bool) {
	if v.lc.cur < 0 || v.lc.cur >= len(v.rowStat) || v.rowStat[v.lc.cur] < 0 {
		return TagStat{}, false
	}
	return v.stats[v.rowStat[v.lc.cur]], true
}

func (v *tagsView) stat(name string) (TagStat, bool) {
	for _, s := range v.stats {
		if s.Name == name {
			return s, true
		}
	}
	return TagStat{}, false
}

func (v *tagsView) accepted() []string {
	var out []string
	for _, s := range v.stats {
		if s.State == TagAccepted {
			out = append(out, s.Name)
		}
	}
	return out
}

func (v *tagsView) handles(a Action) bool { return a == AHideSeen }

func (v *tagsView) Update(msg tea.Msg) (View, tea.Cmd) {
	switch m := msg.(type) {
	case tagsLoadedMsg:
		if m.key != v.key {
			return v, nil
		}
		v.err = m.err
		if m.err != nil {
			v.empty = v.sh.tr.F(i18n.ErrorF, m.err.Error())
			return v, errCmd(v.sh.tr.F(i18n.TagsErrorF, m.err.Error()))
		}
		v.stats = m.stats
		v.loaded = true
		v.rebuild()
	case actionMsg:
		if v.lc.apply(m.a) {
			return v, nil
		}
		return v, v.action(m.a)
	}
	return v, nil
}

func (v *tagsView) action(a Action) tea.Cmd {
	if a == AHideSeen {
		v.showRejected = !v.showRejected
		v.rebuild()
		return nil
	}
	s, ok := v.current()
	if !ok {
		return nil
	}
	st, ctx, tr := v.sh.deps.Store, v.sh.ctx, v.sh.tr
	switch a {
	case ATagAccept:
		if s.State == TagAccepted || s.State == TagAlias {
			return infoCmd(tr.F(i18n.TagAlready, s.Name))
		}
		return func() tea.Msg {
			n, err := st.AcceptTag(ctx, s.Name)
			if err != nil {
				return statusMsg{text: tr.F(i18n.TagsErrorF, err.Error()), level: LevelError}
			}
			return tagsChangedMsg{text: tr.F(i18n.TagAcceptedN, s.Name, n, tr.N(i18n.NPapers, n))}
		}
	case ATagReject:
		return func() tea.Msg {
			if err := st.RejectTag(ctx, s.Name); err != nil {
				return statusMsg{text: tr.F(i18n.TagsErrorF, err.Error()), level: LevelError}
			}
			return tagsChangedMsg{text: tr.F(i18n.TagRejectedMsg, s.Name)}
		}
	case ATagRename:
		return msgCmd(startPromptMsg{kind: pRename, label: tr.F(i18n.TagRenameAsk, s.Name), data: s.Name})
	}
	return nil
}

// renameCmd implements the rename/merge rules of §6.2 for the prompt
// value to; it returns the command to run (maybe a confirmation prompt).
func (v *tagsView) renameCmd(from, to string) tea.Cmd {
	if to == "" || to == from {
		return nil
	}
	tr := v.sh.tr
	if !kebabRe.MatchString(to) {
		return errCmd(tr.T(i18n.TagKebab))
	}
	fs, _ := v.stat(from)
	if ts, ok := v.stat(to); ok {
		switch ts.State {
		case TagRejected:
			return errCmd(tr.F(i18n.TagTargetReject, to))
		case TagAccepted:
			return msgCmd(startPromptMsg{kind: pConfirm,
				label: tr.F(i18n.TagMergeAsk, from, fs.Count, to, ts.Count),
				data:  from, data2: to})
		case TagAlias:
			return errCmd(tr.F(i18n.TagAlias, to, ts.AliasOf, ts.AliasOf))
		}
	}
	return v.doRename(from, to)
}

func (v *tagsView) doRename(from, to string) tea.Cmd {
	st, ctx, tr := v.sh.deps.Store, v.sh.ctx, v.sh.tr
	_, exists := v.stat(to)
	return func() tea.Msg {
		n, err := st.RenameTag(ctx, from, to)
		if err != nil {
			return statusMsg{text: tr.F(i18n.TagsErrorF, err.Error()), level: LevelError}
		}
		if exists {
			return tagsChangedMsg{text: tr.F(i18n.TagMerged, from, to, n, tr.N(i18n.NPapers, n))}
		}
		return tagsChangedMsg{text: tr.F(i18n.TagRenamed, from, to, n, tr.N(i18n.NPapers, n))}
	}
}

func (v *tagsView) enter() tea.Msg {
	s, ok := v.current()
	if !ok {
		return nil
	}
	switch s.State {
	case TagAccepted:
		return openTagMsg{name: s.Name}
	case TagAlias:
		return openTagMsg{name: s.AliasOf}
	}
	return openTagMsg{name: s.Name, suggested: true}
}

func (v *tagsView) View() string { return v.render() }

func (v *tagsView) Status() StatusLine {
	sl := StatusLine{}
	s, ok := v.current()
	if !ok {
		sl.Left = "[tags] 0/0"
		return sl
	}
	n, total := v.ordinal()
	sl.Left = fmt.Sprintf("[tags] %s %d/%d", s.Name, n, total)
	sl.Short = fmt.Sprintf("[tags] %d/%d", n, total)
	return sl
}

func (v *tagsView) Selected() (string, bool) { return "", false }
