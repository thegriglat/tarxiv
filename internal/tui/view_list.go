package tui

import (
	"strconv"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/thegriglat/tarxiv/internal/i18n"
	"github.com/thegriglat/tarxiv/internal/model"
)

// lineRef is a screen line of a paper list: a line of an item or a day
// separator.
type lineRef struct {
	row  int // index into rows; -1 = day separator
	part int // 0 title line, 1 one-liner line
	day  time.Time
}

type rowCache struct {
	ok          [2]bool
	ver, w, hs  int
	frame       int // spinner frame of running rows
	cursor      bool
	hlSeq       int
	s           [2]string
	hay, hayLow string // search haystack and its lower-case copy
	hayVer      int
	hayComputed bool
}

// paperList is the main, rag and arxiv view: a virtualised list of paper
// rows (docs/TUI.md §2, §6.5, §6.6).
type paperList struct {
	sh    *shared
	key   int
	kind  ViewID
	q     PaperQuery
	label string // feed label: "all", "✶", "rag", "tag:rag"
	query string // rag question / arxiv query

	rows []PaperRow
	ver  []int
	idx  map[string]int
	rc   []rowCache

	hideSeen bool
	hidden   int
	compact  bool   // v: one line per item
	seenID   string // the paper the cursor last landed on (auto seen)
	lines    []lineRef
	dataPos  []int // line -> 1-based index among data lines, 0 for separators
	nData    int

	lc  cursorList
	w   int
	h   int
	st  listStats
	lay colLayout
	hs  int

	hl    matcher
	hlSeq int

	loaded  bool
	loading bool
	seq     int
	err     error

	// arxiv
	total   int
	details map[string]PaperDetail
	more    bool
	// rag
	ftsOnly bool
}

func newPaperList(sh *shared, kind ViewID) *paperList {
	v := &paperList{sh: sh, key: sh.newKey(), kind: kind, idx: map[string]int{},
		details: map[string]PaperDetail{}}
	v.lc.skip = func(i int) bool { return v.lines[i].row < 0 || v.lines[i].part > 0 }
	v.lc.header = func(i int) bool { return v.lines[i].row < 0 }
	v.lc.tail = func(i int) int {
		if i+1 < len(v.lines) && v.lines[i+1].part > 0 {
			return 1
		}
		return 0
	}
	v.hideSeen = sh.cfg.HideSeen && kind == VMain
	return v
}

func newMainList(sh *shared, q PaperQuery, label string) *paperList {
	v := newPaperList(sh, VMain)
	v.q, v.label = q, label
	return v
}

func feedLabel(f FeedInfo, sh *shared) string {
	switch f.Kind {
	case FeedAll:
		return sh.tr.T(i18n.TabAll)
	case FeedFavorites:
		return sh.th.g.Fav
	case FeedLater:
		return sh.th.g.Later
	}
	return f.Name
}

func feedQuery(f FeedInfo) PaperQuery {
	switch f.Kind {
	case FeedAll:
		return PaperQuery{}
	case FeedFavorites:
		return PaperQuery{Favorites: true}
	case FeedLater:
		return PaperQuery{Later: true}
	}
	return PaperQuery{Feed: f.Name}
}

func (v *paperList) ID() ViewID { return v.kind }
func (v *paperList) Key() int   { return v.key }

func (v *paperList) Init() tea.Cmd {
	if v.kind == VMain {
		return v.load(true) // first show: the cursor on the first new paper
	}
	if v.kind == VArxiv {
		return v.loadArxiv(0)
	}
	return nil
}

func (v *paperList) load(firstNew bool) tea.Cmd {
	v.seq++
	v.loading = true
	seq, key, q, st, ctx := v.seq, v.key, v.q, v.sh.deps.Store, v.sh.ctx
	return func() tea.Msg {
		rows, err := st.ListPapers(ctx, q)
		return papersLoadedMsg{key: key, seq: seq, rows: rows, err: err, firstNew: firstNew}
	}
}

func arxivQuery(q string) string {
	if strings.Contains(q, ":") {
		return q
	}
	return `all:"` + strings.ReplaceAll(q, `"`, "") + `"`
}

const arxivPage = 50

func (v *paperList) loadArxiv(start int) tea.Cmd {
	v.loading = true
	v.more = start > 0
	key, q, s, ctx := v.key, arxivQuery(v.query), v.sh.deps.Search, v.sh.ctx
	return func() tea.Msg {
		ps, total, err := s.Arxiv(ctx, q, start, arxivPage)
		return arxivLoadedMsg{key: key, start: start, papers: ps, total: total, err: err}
	}
}

// ---- data ----

func (v *paperList) setRows(rows []PaperRow, keepID string) {
	v.rows = rows
	v.ver = make([]int, len(rows))
	v.rc = make([]rowCache, len(rows))
	v.idx = make(map[string]int, len(rows))
	for i := range rows {
		v.idx[rows[i].ID] = i
	}
	v.st = statsOf(rows)
	v.relayout()
	v.rebuild(keepID)
}

func (v *paperList) appendRows(rows []PaperRow) {
	keep, _ := v.Selected()
	all := append(v.rows, rows...)
	v.setRows(all, keep)
}

func (v *paperList) relayout() {
	v.lay = computeLayout(v.w, v.st, v.kind == VRag, v.sh.tr)
	for i := range v.rc {
		v.rc[i].ok = [2]bool{}
	}
}

// rebuild recomputes visible lines (filter, separators), keeping the cursor
// on keepID if possible, else on the same line index.
func (v *paperList) rebuild(keepID string) {
	oldCur, oldOff := v.lc.cur, v.lc.cur-v.lc.top
	v.lines = v.lines[:0]
	v.hidden = 0
	daySep := v.kind == VMain // RAG hits are ordered by rank, arXiv results are a search
	two := !v.isCompact()
	lastDay := ""
	for i := range v.rows {
		r := &v.rows[i]
		if v.hideSeen && r.InLibrary && r.Status == model.StatusSeen {
			v.hidden++
			continue
		}
		if daySep && !r.Published.IsZero() {
			if d := dayKey(r.Published); d != lastDay {
				v.lines = append(v.lines, lineRef{row: -1, day: r.Published})
				lastDay = d
			}
		}
		v.lines = append(v.lines, lineRef{row: i})
		if two {
			v.lines = append(v.lines, lineRef{row: i, part: 1})
		}
	}
	v.dataPos = make([]int, len(v.lines))
	v.nData = 0
	for i, l := range v.lines {
		if l.row >= 0 && l.part == 0 {
			v.nData++
			v.dataPos[i] = v.nData
		}
	}
	v.lc.n = len(v.lines)
	target := -1
	if keepID != "" {
		if ri, ok := v.idx[keepID]; ok {
			for i, l := range v.lines {
				if l.row == ri && l.part == 0 {
					target = i
					break
				}
			}
		}
	}
	if target >= 0 {
		// Keep the paper on the same screen row: new papers above it
		// must not make the list jump (refresh, docs/TUI.md §2.3).
		v.lc.cur = target
		v.lc.top = max(0, target-oldOff)
	} else {
		v.lc.cur = oldCur
	}
	v.lc.fix(1)
}

func (v *paperList) isCompact() bool { return v.compact }

func (v *paperList) rowAtLine(i int) *PaperRow {
	if i < 0 || i >= len(v.lines) || v.lines[i].row < 0 {
		return nil
	}
	return &v.rows[v.lines[i].row]
}

func (v *paperList) cursorRow() *PaperRow { return v.rowAtLine(v.lc.cur) }

func (v *paperList) patchRow(id string, fn func(*PaperRow)) (PaperRow, bool) {
	i, ok := v.idx[id]
	if !ok {
		return PaperRow{}, false
	}
	prev := v.rows[i]
	prev.Tags = append([]string(nil), prev.Tags...)
	fn(&v.rows[i])
	v.ver[i]++
	return prev, true
}

func (v *paperList) rowByID(id string) (PaperRow, bool) {
	if i, ok := v.idx[id]; ok {
		return v.rows[i], true
	}
	return PaperRow{}, false
}

func (v *paperList) replaceRows(rows []PaperRow) {
	changed := false
	for _, r := range rows {
		i, ok := v.idx[r.ID]
		if !ok {
			continue
		}
		if r.Rank == 0 {
			r.Rank = v.rows[i].Rank
		}
		if v.kind == VArxiv && !r.InLibrary && v.rows[i].InLibrary {
			continue
		}
		if r.AbstractLead == "" {
			r.AbstractLead = v.rows[i].AbstractLead
		}
		v.rows[i] = r
		v.ver[i]++
		changed = true
	}
	if changed {
		st := statsOf(v.rows)
		if st != v.st {
			v.st = st
			v.relayout()
		}
	}
}

// dayIDs returns the visible library papers of the cursor row's day that
// are not seen yet (key S).
func (v *paperList) dayIDs() (day string, ids []string) {
	r := v.cursorRow()
	if r == nil {
		return "", nil
	}
	day = dayKey(r.Published)
	for _, l := range v.lines {
		if l.row < 0 || l.part > 0 {
			continue
		}
		x := &v.rows[l.row]
		if x.InLibrary && dayKey(x.Published) == day && x.Status != model.StatusSeen {
			ids = append(ids, x.ID)
		}
	}
	return day, ids
}

func (v *paperList) setCursorRank(n int) bool {
	for i, l := range v.lines {
		if l.row >= 0 && l.part == 0 && v.rows[l.row].Rank == n {
			v.lc.set(i)
			return true
		}
	}
	return false
}

func (v *paperList) inLibraryCount() int {
	n := 0
	for i := range v.rows {
		if v.rows[i].InLibrary {
			n++
		}
	}
	return n
}

// ---- View ----

func (v *paperList) SetSize(w, h int) {
	if w != v.w {
		v.w = w
		v.relayout()
	}
	v.h = h
	v.lc.setH(max(1, h-1)) // the first line is the column header
}

func (v *paperList) Update(msg tea.Msg) (View, tea.Cmd) {
	switch m := msg.(type) {
	case actionMsg:
		return v, v.action(m.a)
	case papersLoadedMsg:
		if m.key != v.key || m.seq != v.seq {
			return v, nil
		}
		v.loading = false
		v.loaded = true
		v.err = m.err
		if m.err != nil {
			return v, errCmd(v.sh.tr.F(i18n.LoadErrorF, m.err.Error()))
		}
		keep, _ := v.Selected()
		v.setRows(m.rows, keep)
		if m.firstNew {
			v.cursorFirstNew()
		}
	case arxivLoadedMsg:
		if m.key != v.key {
			return v, nil
		}
		v.loading, v.more = false, false
		v.loaded = true
		if m.err != nil {
			v.err = m.err
			return v, errCmd("arXiv: " + m.err.Error())
		}
		v.total = m.total
		rows := make([]PaperRow, 0, len(m.papers))
		for _, d := range m.papers {
			if d.Row.AbstractLead == "" {
				d.Row.AbstractLead = firstSentence(d.Abstract)
			}
			if _, dup := v.idx[d.Row.ID]; dup {
				continue
			}
			v.details[d.Row.ID] = d
			rows = append(rows, d.Row)
		}
		if m.start == 0 {
			v.setRows(rows, "")
		} else {
			v.appendRows(rows)
		}
		switch {
		case len(v.rows) == 0:
			return v, infoCmd(v.sh.tr.F(i18n.ArxivNone, v.query))
		default:
			return v, infoCmd(v.sh.tr.F(i18n.ArxivLoaded, v.sh.tr.Thousands(len(v.rows)), v.sh.tr.Thousands(v.total)))
		}
	case ragRowsMsg:
		if m.key != v.key {
			return v, nil
		}
		v.loading = false
		v.loaded = true
		v.ftsOnly = m.ftsOnly
		if m.err != nil {
			v.err = m.err
			return v, errCmd(v.sh.tr.F(i18n.SearchErrorF, m.err.Error()))
		}
		v.setRows(m.rows, "")
	case rowsUpdatedMsg:
		v.replaceRows(m.rows)
	}
	return v, nil
}

// cursorFirstNew puts the cursor on the first new paper (the first line
// without one). It does not mark the paper seen (docs/TUI.md §2.4).
func (v *paperList) cursorFirstNew() {
	if i := v.firstNewLine(); i >= 0 {
		v.lc.set(i)
		return
	}
	v.lc.first()
}

// isNewLine reports the title line of a new library paper.
func (v *paperList) isNewLine(i int) bool {
	l := v.lines[i]
	return l.row >= 0 && l.part == 0 && isNew(&v.rows[l.row])
}

// firstNewLine is the line of the first new paper, -1 if there is none.
func (v *paperList) firstNewLine() int {
	for i := range v.lines {
		if v.isNewLine(i) {
			return i
		}
	}
	return -1
}

// nextNewLine is the line of the next new paper after the cursor, then
// from the top (wrapping); the cursor row itself does not count. -1 if
// there is none.
func (v *paperList) nextNewLine() int {
	n := len(v.lines)
	cur := v.lc.cur
	for k := 1; k < n; k++ {
		i := (cur + k) % n
		if v.lines[i].row >= 0 && cur < n && v.lines[i].row == v.lines[cur].row {
			continue
		}
		if v.isNewLine(i) {
			return i
		}
	}
	return -1
}

func (v *paperList) action(a Action) tea.Cmd {
	if v.lc.apply(a) {
		return v.maybeMore()
	}
	switch a {
	case AScrollLeft:
		v.hs = max(0, v.hs-8)
	case AScrollRight:
		v.hs += 8
	case AScrollFirst:
		v.hs = 0
	case ACompact:
		v.compact = !v.compact
		keep, _ := v.Selected()
		v.rebuild(keep)
		if v.compact {
			return infoCmd(v.sh.tr.T(i18n.CompactOn))
		}
		return infoCmd(v.sh.tr.T(i18n.CompactOff))
	case AHideSeen:
		v.hideSeen = !v.hideSeen
		keep, _ := v.Selected()
		v.rebuild(keep)
		if v.hideSeen {
			return infoCmd(v.sh.tr.F(i18n.SeenHidden, v.hidden))
		}
		return infoCmd(v.sh.tr.T(i18n.SeenShown))
	}
	return nil
}

// maybeMore loads the next arXiv page when the cursor is near the end.
func (v *paperList) maybeMore() tea.Cmd {
	if v.kind != VArxiv || v.loading || len(v.rows) >= v.total {
		return nil
	}
	if v.lc.cur >= len(v.lines)-10 {
		return v.loadArxiv(len(v.rows))
	}
	return nil
}

func (v *paperList) enter() tea.Msg {
	r := v.cursorRow()
	if r == nil {
		return nil
	}
	m := openPaperMsg{id: r.ID}
	if !r.InLibrary {
		if d, ok := v.details[r.ID]; ok {
			d.Row = *r
			m.detail = &d
		}
	}
	return m
}

// detailFor returns a ready detail for rows that are not in the library.
func (v *paperList) detailFor(id string) (*PaperDetail, bool) {
	i, ok := v.idx[id]
	if !ok || v.rows[i].InLibrary {
		return nil, false
	}
	d, ok := v.details[id]
	if !ok {
		return nil, false
	}
	d.Row = v.rows[i]
	return &d, true
}

func (v *paperList) emptyText() []seg {
	tr := v.sh.tr
	if !v.loaded {
		if v.kind == VArxiv || v.kind == VRag {
			return []seg{{v.sh.spinner() + " " + tr.T(i18n.ListQuerying), cDim}}
		}
		return []seg{{tr.T(i18n.Loading), cDim}}
	}
	if v.err != nil {
		return []seg{{tr.F(i18n.ErrorF, v.err.Error()), cError}}
	}
	if len(v.rows) > 0 && len(v.lines) == 0 {
		return []seg{{tr.F(i18n.ListAllSeen, v.hidden), cDim}}
	}
	switch v.kind {
	case VArxiv:
		return []seg{{tr.F(i18n.ArxivNone, v.query), cDim}}
	case VRag:
		return []seg{{tr.T(i18n.RagNone), cDim}}
	}
	if v.sh.feedsOK {
		real := 0
		for _, f := range v.sh.feeds {
			if f.Kind == FeedArxiv || f.Kind == FeedTag {
				real++
			}
		}
		if real == 0 {
			return []seg{
				{tr.T(i18n.NoFeeds1), cDim},
				{tr.T(i18n.NoFeeds2), cDim},
			}
		}
	}
	api := v.sh.snap.Get(model.StageFetch)
	switch {
	case api.State == model.StageOffline:
		return []seg{{tr.T(i18n.OfflineEmpty), cDim}}
	case api.State == model.StageActive:
		return []seg{{tr.F(i18n.FetchingFeeds, api.Done, api.Total), cDim}}
	case v.q.Feed != "":
		d := v.sh.cfg.FeedDays
		return []seg{{tr.F(i18n.FeedEmpty, v.q.Feed, d, tr.N(i18n.NDays, d)), cDim}}
	case v.q.Favorites:
		return []seg{{tr.T(i18n.FavEmpty), cDim}}
	case v.q.Later:
		return []seg{{tr.T(i18n.LaterEmpty), cDim}}
	}
	return []seg{{tr.T(i18n.ListEmpty), cDim}}
}

func (v *paperList) View() string {
	th := v.sh.th
	out := make([]string, 0, v.h)
	if v.h > 0 {
		out = append(out, render(th, headerSegs(v.lay, v.isCompact(), v.sh.tr), v.w, "", matcher{}))
	}
	if len(v.lines) == 0 {
		for _, s := range v.emptyText() {
			if len(out) < v.h {
				out = append(out, render(th, segs{{strings.Repeat(" ", prefixW), ""}, s}, v.w, "", matcher{}))
			}
		}
	} else {
		end := min(len(v.lines), v.lc.top+v.h-1)
		for i := v.lc.top; i < end; i++ {
			out = append(out, v.renderLine(i))
		}
	}
	blank := strings.Repeat(" ", v.w)
	for len(out) < v.h {
		out = append(out, blank)
	}
	return strings.Join(out, "\n")
}

func (v *paperList) renderLine(i int) string {
	l := v.lines[i]
	if l.row < 0 {
		return render(v.sh.th, segs{{daySeparator(v.sh.tr, l.day, v.w), cDim}}, v.w, "", matcher{})
	}
	cursor := i-l.part == v.lc.cur
	c := &v.rc[l.row]
	r := &v.rows[l.row]
	frame := 0
	if r.Analysis == model.JobRunning {
		frame = v.sh.frame
	}
	if !(c.ver == v.ver[l.row] && c.w == v.w && c.cursor == cursor && c.hlSeq == v.hlSeq && c.hs == v.hs && c.frame == frame) {
		c.ok = [2]bool{}
		c.ver, c.w, c.cursor, c.hlSeq, c.hs, c.frame = v.ver[l.row], v.w, cursor, v.hlSeq, v.hs, frame
	}
	if c.ok[l.part] {
		return c.s[l.part]
	}
	base := ""
	if cursor {
		base = cCursor
	}
	s := render(v.sh.th, itemLine(r, v.lay, l.part, cursor, v.hs, v.sh.th.g, frame), v.w, base, v.hl)
	c.ok[l.part], c.s[l.part] = true, s
	return s
}

func (v *paperList) Status() StatusLine {
	head := "[" + v.label + "]"
	sl := StatusLine{ShowPipeline: true}
	r := v.cursorRow()
	n := 0
	if r != nil {
		n = v.dataPos[v.lc.cur]
	}
	total := v.nData
	if v.kind == VArxiv && v.total > total {
		total = v.total
	}
	switch {
	case r == nil && !v.loaded:
		sl.Left = head + " " + v.sh.tr.T(i18n.LoadingSuffix)
	case r == nil:
		sl.Left = head + " 0/0"
	default:
		sl.Left = head + " " + strconv.Itoa(n) + "/" + strconv.Itoa(total)
	}
	sl.Short = sl.Left
	switch v.kind {
	case VMain:
		if v.hidden > 0 && v.hideSeen {
			sl.Left += v.sh.tr.F(i18n.StHiddenSeen, v.hidden)
		}
	case VArxiv:
		if v.loaded && r != nil {
			sl.Left += v.sh.tr.F(i18n.StInLibrary, v.inLibraryCount())
		}
		if v.loading {
			sl.Left += " " + v.sh.spinner() + " " + v.sh.tr.T(i18n.ListQuerying)
		}
	case VRag:
		if v.ftsOnly {
			sl.Left += v.sh.tr.T(i18n.StFTSOnly)
		}
		if v.loading {
			sl.Left += " " + v.sh.spinner() + " " + v.sh.tr.T(i18n.ListSearching)
		}
	}
	return sl
}

// spinning: a query is running, or a visible paper is being analysed.
func (v *paperList) spinning() bool {
	if v.loading && (v.kind == VArxiv || v.kind == VRag) {
		return true
	}
	end := min(len(v.lines), v.lc.top+v.h-1)
	for i := v.lc.top; i < end; i++ {
		if l := v.lines[i]; l.row >= 0 && l.part == 0 && v.rows[l.row].Analysis == model.JobRunning {
			return true
		}
	}
	return false
}

func (v *paperList) haystack(ri int) (string, string) {
	c := &v.rc[ri]
	if c.hayComputed && c.hayVer == v.ver[ri] {
		return c.hay, c.hayLow
	}
	r := &v.rows[ri]
	var b strings.Builder
	b.WriteString(r.ID)
	b.WriteString(" {")
	b.WriteString(r.PrimaryCat)
	b.WriteString("} ")
	for _, t := range r.Tags {
		b.WriteString("[" + t + "]")
	}
	b.WriteString(" ")
	b.WriteString(r.Title)
	b.WriteString(" — ")
	if r.InLibrary {
		b.WriteString(r.OneLiner)
	} else {
		b.WriteString(r.AbstractLead)
	}
	c.hay = b.String()
	c.hayLow = strings.ToLower(c.hay)
	c.hayVer, c.hayComputed = v.ver[ri], true
	return c.hay, c.hayLow
}

func (v *paperList) Search(m matcher) []int {
	var out []int
	for i, l := range v.lines {
		if l.row < 0 || l.part > 0 {
			continue
		}
		h, low := v.haystack(l.row)
		if m.matchPre(h, low) {
			out = append(out, i)
		}
	}
	return out
}

func (v *paperList) highlighted() bool { return !v.hl.empty() }

func (v *paperList) SetHighlight(m matcher) {
	v.hl = m
	v.hlSeq++
}

func (v *paperList) CursorLine() int     { return v.lc.cur }
func (v *paperList) SetCursorLine(i int) { v.lc.set(i) }

func (v *paperList) Selected() (string, bool) {
	if r := v.cursorRow(); r != nil {
		return r.ID, true
	}
	return "", false
}
