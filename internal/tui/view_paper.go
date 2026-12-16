package tui

import (
	"fmt"
	"strconv"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/muesli/reflow/wordwrap"
	"github.com/muesli/reflow/wrap"
	"github.com/thegriglat/tarxiv/internal/i18n"
	"github.com/thegriglat/tarxiv/internal/model"
)

// wrapText word-wraps s to w cells, cutting words longer than w.
func wrapText(s string, w int) []string {
	if w <= 0 {
		return nil
	}
	s = strings.Join(strings.Fields(s), " ")
	if s == "" {
		return []string{""}
	}
	ww := wordwrap.NewWriter(w)
	ww.Breakpoints = nil
	_, _ = ww.Write([]byte(s))
	_ = ww.Close()
	out := wrap.String(ww.String(), w)
	lines := strings.Split(out, "\n")
	for i := range lines {
		lines[i] = strings.TrimRight(lines[i], " ")
	}
	return lines
}

// Paper view sections (key @ jumps between them).
const (
	secHeader   = iota
	secSummary  // one-liner and the summary fields
	secAbstract // the line of collapsed sections
	secText     // the expanded text
	numSections
)

// summaryLabels are the dim labels of the summary fields.
var summaryLabels = []i18n.Key{i18n.CardReadIf, i18n.CardProblem, i18n.CardApproach, i18n.CardResults}

// labelWidth is the dim label column of the summary fields: the longest
// label of the language and two spaces.
func labelWidth(tr *i18n.Catalog) int {
	w := 0
	for _, k := range summaryLabels {
		w = max(w, sw(tr.T(k)))
	}
	return w + 2
}

// kindKeys are the catalogue keys of the display names of model.Kinds.
var kindKeys = map[string]i18n.Key{
	model.KindMethod:    i18n.KindMethod,
	model.KindSystem:    i18n.KindSystem,
	model.KindBenchmark: i18n.KindBenchmark,
	model.KindSurvey:    i18n.KindSurvey,
	model.KindTheory:    i18n.KindTheory,
	model.KindPosition:  i18n.KindPosition,
}

// kindLabel localises a summary kind; unknown values are shown as is.
func kindLabel(tr *i18n.Catalog, k string) string {
	if key, ok := kindKeys[k]; ok {
		return tr.T(key)
	}
	return k
}

// paperView is the child "paper" view (docs/TUI.md §5): full screen by
// default, calm, with the abstract and the extracted text collapsed.
type paperView struct {
	sh  *shared
	key int

	id      string
	d       *PaperDetail
	loading bool
	err     error

	showAbs, showText bool

	text        string
	textID      string
	textLoading bool
	textErr     error
	textCache   []segs
	textCacheW  int

	w, h, ww int
	sc       scroller
	lines    []segs
	sections [numSections]int // start line, -1 if absent

	hl matcher

	spinVisible bool // the running-analysis spinner line exists
	keepSec     int
	keepOff     int
	keepPending bool
}

func newPaperView(sh *shared) *paperView {
	return &paperView{sh: sh, key: sh.newKey()}
}

func (v *paperView) ID() ViewID    { return VPaper }
func (v *paperView) Key() int      { return v.key }
func (v *paperView) Init() tea.Cmd { return nil }

// show displays paper id; detail is a ready detail (non-library papers).
func (v *paperView) show(id string, detail *PaperDetail) tea.Cmd {
	same := id == v.id
	v.id = id
	if !same {
		v.sc.top = 0
		v.text, v.textID, v.textCache, v.textErr, v.textLoading = "", "", nil, nil, false
		v.showAbs, v.showText = detail != nil && !detail.Row.InLibrary, false
	}
	if detail != nil {
		d := *detail
		v.d, v.loading, v.err = &d, false, nil
		v.build()
		return v.maybeLoadText()
	}
	if !same {
		v.d = nil
	}
	return v.load(false)
}

func (v *paperView) load(keep bool) tea.Cmd {
	v.loading = true
	key, id, st, ctx := v.key, v.id, v.sh.deps.Store, v.sh.ctx
	return func() tea.Msg {
		d, err := st.Paper(ctx, id)
		return paperLoadedMsg{key: key, id: id, d: d, err: err, keep: keep}
	}
}

// reload refreshes the detail after a pipeline change, keeping the
// position by section and offset (§5.2).
func (v *paperView) reload() tea.Cmd {
	if v.id == "" || (v.d != nil && !v.d.Row.InLibrary) {
		return nil
	}
	v.keepSec, v.keepOff = v.sectionOf(v.sc.top)
	v.keepPending = true
	return v.load(true)
}

func (v *paperView) sectionOf(line int) (int, int) {
	sec := secHeader
	for s := 0; s < numSections; s++ {
		if v.sections[s] >= 0 && v.sections[s] <= line {
			sec = s
		}
	}
	return sec, line - max(0, v.sections[sec])
}

func (v *paperView) patch(id string, fn func(*PaperRow)) {
	if v.d != nil && v.d.Row.ID == id {
		fn(&v.d.Row)
		v.build()
	}
}

func (v *paperView) SetSize(w, h int) {
	v.w, v.h = w, h
	ww := max(10, min(w-2, 100)) // one cell of padding on both sides
	if ww != v.ww {
		v.ww = ww
		v.textCache = nil
		v.build()
	}
	v.sc.h = h
	v.sc.setTop(v.sc.top)
}

func (v *paperView) Update(msg tea.Msg) (View, tea.Cmd) {
	switch m := msg.(type) {
	case actionMsg:
		switch m.a {
		case ANextSection:
			for s := 0; s < numSections; s++ {
				if v.sections[s] > v.sc.top {
					v.sc.setTop(v.sections[s])
					break
				}
			}
		case AAbstract:
			v.showAbs = !v.showAbs
			v.build()
		case AText:
			if !v.hasText() {
				return v, infoCmd(v.sh.tr.T(i18n.CardNoText))
			}
			v.showText = !v.showText
			v.build()
			if v.showText {
				v.sc.setTop(v.sections[secText])
			}
		case AEnter:
			// Progressive disclosure: abstract, then text, then collapse.
			switch {
			case !v.showAbs:
				v.showAbs = true
			case !v.showText && v.hasText():
				v.showText = true
			default:
				v.showAbs, v.showText = false, false
			}
			v.build()
		default:
			v.sc.apply(m.a)
		}
		return v, v.maybeLoadText()
	case paperLoadedMsg:
		if m.key != v.key || m.id != v.id {
			return v, nil
		}
		v.loading = false
		if m.err != nil {
			v.err = m.err
			v.build()
			return v, nil
		}
		v.err = nil
		d := m.d
		v.d = &d
		if !m.keep && d.Summary == nil {
			v.showAbs = true // no summary yet: the abstract is the best we have
		}
		if d.Text.State != model.FileReady && v.textID == v.id {
			v.text, v.textID, v.textCache = "", "", nil
		}
		v.build()
		if m.keep && v.keepPending {
			v.keepPending = false
			if t := v.sections[v.keepSec]; t >= 0 {
				v.sc.setTop(t + v.keepOff)
			}
		}
		return v, v.maybeLoadText()
	case textLoadedMsg:
		if m.key != v.key || m.id != v.id {
			return v, nil
		}
		v.textLoading = false
		v.textErr = m.err
		v.text, v.textID, v.textCache = m.text, m.id, nil
		v.build()
	}
	return v, nil
}

// maybeLoadText loads the extracted text when its section becomes visible.
func (v *paperView) maybeLoadText() tea.Cmd {
	if v.d == nil || !v.showText || v.textLoading || v.textID == v.id || !v.hasText() {
		return nil
	}
	v.textLoading = true
	key, id, st, ctx := v.key, v.id, v.sh.deps.Store, v.sh.ctx
	return func() tea.Msg {
		text, err := st.PaperText(ctx, id)
		return textLoadedMsg{key: key, id: id, text: text, err: err}
	}
}

// ---- building lines ----

func (v *paperView) hasText() bool {
	return v.d != nil && v.d.Row.InLibrary && v.d.Text.State == model.FileReady
}

func (v *paperView) idText() string {
	id := v.id
	if v.d != nil && v.d.Row.Version > 0 {
		id = v.d.Row.ID + "v" + strconv.Itoa(v.d.Row.Version)
	}
	return id
}

func (v *paperView) add(l segs)             { v.lines = append(v.lines, l) }
func (v *paperView) addText(s, elem string) { v.add(segs{{s, elem}}) }
func (v *paperView) blank()                 { v.add(nil) }

func (v *paperView) addWrapped(s, elem string) {
	for _, l := range wrapText(s, v.ww) {
		v.addText(l, elem)
	}
}

// addLabeled adds "Label       value" with a dim label column and a
// hanging indent.
func (v *paperView) addLabeled(label, value string) {
	if value == "" {
		return
	}
	labelW := labelWidth(v.sh.tr)
	for i, l := range wrapText(value, v.ww-labelW) {
		head := ""
		if i == 0 {
			head = label
		}
		v.add(segs{{pad(head, labelW), cDim}, {l, cTitle}})
	}
}

func (v *paperView) build() {
	v.lines = v.lines[:0]
	for i := range v.sections {
		v.sections[i] = -1
	}
	v.spinVisible = false
	if v.ww <= 0 {
		return
	}
	switch {
	case v.d == nil && v.err != nil:
		v.addText(v.sh.th.g.Failed+" "+v.err.Error(), cError)
	case v.d == nil:
		v.addText(v.sh.tr.T(i18n.Loading), cDim)
	default:
		v.buildDetail()
	}
	v.sc.n = len(v.lines)
	v.sc.setTop(v.sc.top)
}

// authorsShort: "Hassan, Ivanova and 14 more" (last names).
func authorsShort(tr *i18n.Catalog, as []string) string {
	last := func(n string) string {
		f := strings.Fields(n)
		if len(f) == 0 {
			return n
		}
		return f[len(f)-1]
	}
	switch len(as) {
	case 0:
		return ""
	case 1:
		return last(as[0])
	case 2:
		return last(as[0]) + ", " + last(as[1])
	}
	return tr.F(i18n.CardAuthorsMore, last(as[0]), last(as[1]), len(as)-2)
}

func (v *paperView) buildDetail() {
	d := v.d
	r := &d.Row
	g := v.sh.th.g
	v.sections[secHeader] = 0
	v.addWrapped(r.Title, cTitle)

	// Meta line (dim): state glyphs, id, category, date, authors.
	var marks segs
	if r.InLibrary {
		switch r.Status {
		case model.StatusNew:
			marks = append(marks, seg{g.New + " ", cAccent})
		case model.StatusLater:
			marks = append(marks, seg{g.Later + " ", cDim})
		}
		if r.Favorite {
			marks = append(marks, seg{g.Fav + " ", cAccent})
		}
	}
	parts := []string{v.idText()}
	cat := r.PrimaryCat
	if cat == "" && len(d.Cats) > 0 {
		cat = d.Cats[0]
	}
	if cat != "" {
		parts = append(parts, cat)
	}
	if !r.Published.IsZero() {
		parts = append(parts, v.sh.tr.ShortDay(r.Published))
	}
	if a := authorsShort(v.sh.tr, d.Authors); a != "" {
		parts = append(parts, a)
	}
	mw := sw(marks.plain())
	for i, l := range wrapText(strings.Join(parts, " · "), v.ww-mw) {
		head := marks
		if i > 0 {
			head = segs{{strings.Repeat(" ", mw), ""}}
		}
		v.add(append(append(segs{}, head...), seg{l, cDim}))
	}
	v.aboutLines()
	if r.InLibrary {
		if l := v.tagsLine(); l != nil {
			v.add(l)
		}
	}
	v.blank()

	v.sections[secSummary] = len(v.lines)
	v.summary()
	v.blank()

	v.sections[secAbstract] = len(v.lines)
	v.add(v.sectionsLine())
	if v.showAbs {
		v.blank()
		if d.Abstract != "" {
			v.addWrapped(d.Abstract, cTitle)
		} else {
			v.addText(v.sh.tr.T(i18n.CardNoAbstract), cDim)
		}
	}
	if v.showText && v.hasText() {
		v.blank()
		v.sections[secText] = len(v.lines)
		switch {
		case v.textErr != nil:
			v.addText(g.Failed+" "+v.textErr.Error(), cError)
		case v.textID != v.id:
			v.addText(v.sh.tr.T(i18n.CardLoadingText), cDim)
		default:
			if v.textCache == nil || v.textCacheW != v.ww {
				v.textCache = formatText(v.sh.tr, v.text, v.ww)
				v.textCacheW = v.ww
			}
			v.lines = append(v.lines, v.textCache...)
		}
	}
}

// sectionsLine: "Abstract ▸   Text (17 pp.) ▸   Ctrl-O: PDF".
func (v *paperView) sectionsLine() segs {
	arrow := func(open bool) string {
		if open {
			return " ▾"
		}
		return " ▸"
	}
	g, tr := v.sh.th.g, v.sh.tr
	l := segs{{"Abstract", cTitle}, {arrow(v.showAbs), cDim}}
	sp := seg{"   ", ""}
	if !v.d.Row.InLibrary {
		return l
	}
	pdf, txt := v.d.PDF, v.d.Text
	attempts := func(st model.Stage) string {
		if j := v.job(st); j != nil {
			return fmt.Sprintf(" (%d/%d)", j.Attempts, maxAttempts(j))
		}
		return ""
	}
	switch {
	case txt.State == model.FileReady:
		t := tr.T(i18n.CardText)
		if txt.Pages > 0 {
			t += " (" + tr.F(i18n.CardPages, txt.Pages) + ")"
		}
		l = append(l, sp, seg{t, cTitle}, seg{arrow(v.showText), cDim})
	case pdf.State == model.FileDownloading:
		t := g.Busy + " " + tr.T(i18n.CardPDFLoading)
		if pdf.SizeBytes > 0 {
			t += " " + megabytes(pdf.DoneBytes) + "/" + megabytes(pdf.SizeBytes) + " " + tr.T(i18n.CardMB)
		}
		l = append(l, sp, seg{t, cDim})
	case pdf.State == model.FileError:
		l = append(l, sp, seg{g.Failed + " PDF: " + orDefault(pdf.Err, tr.T(i18n.ErrorWord)) + attempts(model.StageDownload) +
			" · " + tr.T(i18n.RetryHint), cError})
	case txt.State == model.FileError:
		l = append(l, sp, seg{g.Failed + " " + tr.T(i18n.StageText) + ": " + orDefault(txt.Err, tr.T(i18n.CardExtractErr)) +
			attempts(model.StageExtract) + " · " + tr.T(i18n.RetryHint), cError})
	case pdf.State == model.FileReady:
		l = append(l, sp, seg{g.Busy + " " + tr.T(i18n.CardExtracting), cDim})
	default:
		l = append(l, sp, seg{g.NoPDF + " " + tr.T(i18n.CardNoPDF), cDim})
	}
	return append(l, sp, seg{"Ctrl-O: PDF", cDim})
}

func (v *paperView) tagsLine() segs {
	var out segs
	accepted := map[string]bool{}
	for i, t := range v.d.Row.Tags {
		accepted[t] = true
		if i > 0 {
			out = append(out, seg{" ", ""})
		}
		out = append(out, seg{"[" + t + "]", cTitle})
	}
	var sugg []string
	for _, t := range v.d.Suggested {
		if !accepted[t] {
			sugg = append(sugg, t)
		}
	}
	if len(sugg) > 0 {
		if out != nil {
			out = append(out, seg{"  ", ""})
		}
		out = append(out, seg{v.sh.tr.T(i18n.CardSuggested) + ": " + strings.Join(sugg, ", "), cDim})
	}
	return out
}

// aboutLines are the summary v2 lines under the meta line:
// "topic · kind · Level N" and "Prerequisites: a, b, c". A summary made
// before v2 has none of them; level 0 is not shown.
func (v *paperView) aboutLines() {
	s := v.d.Summary
	if s == nil || !v.d.Row.InLibrary {
		return
	}
	var parts []string
	if s.Topic != "" {
		parts = append(parts, s.Topic)
	}
	if s.Kind != "" {
		parts = append(parts, kindLabel(v.sh.tr, s.Kind))
	}
	if s.Level >= model.MinLevel && s.Level <= model.MaxLevel {
		parts = append(parts, v.sh.tr.F(i18n.CardLevel, s.Level))
	}
	for _, l := range wrapText(strings.Join(parts, " · "), v.ww) {
		v.addText(l, cTitle)
	}
	if len(s.Prerequisites) > 0 {
		label := v.sh.tr.T(i18n.CardPrereq) + ": "
		for i, l := range wrapText(strings.Join(s.Prerequisites, ", "), v.ww-sw(label)) {
			head := label
			if i > 0 {
				head = strings.Repeat(" ", sw(label))
			}
			v.add(segs{{head, cDim}, {l, cTitle}})
		}
	}
}

func (v *paperView) job(stage model.Stage) *JobRow {
	for i := range v.d.Jobs {
		if v.d.Jobs[i].Stage == stage {
			return &v.d.Jobs[i]
		}
	}
	return nil
}

func (v *paperView) summary() {
	d := v.d
	r := &d.Row
	g, tr := v.sh.th.g, v.sh.tr
	labelW := labelWidth(tr)
	if !r.InLibrary {
		v.addText(tr.T(i18n.CardNotInLib), cDim)
		return
	}
	if s := d.Summary; s != nil {
		// The decision lines first: the one-liner and "Read if" right
		// under it stay visible on short screens.
		v.addWrapped(s.OneLiner, cTitle)
		v.addLabeled(tr.T(i18n.CardReadIf), s.ReadIf)
		v.blank()
		v.addLabeled(tr.T(i18n.CardProblem), s.Problem)
		v.addLabeled(tr.T(i18n.CardApproach), s.Approach)
		if len(s.Results) > 0 {
			joined := strings.Join(s.Results, " · ")
			if sw(joined) <= v.ww-labelW {
				v.addLabeled(tr.T(i18n.CardResults), joined)
			} else {
				for i, res := range s.Results {
					label := ""
					if i == 0 {
						label = tr.T(i18n.CardResults)
					}
					for j, l := range wrapText(res, v.ww-labelW-2) {
						bullet := "  "
						if j == 0 {
							bullet = "- "
						}
						v.add(segs{{pad(label, labelW), cDim}, {bullet + l, cTitle}})
						label = ""
					}
				}
			}
		}
		if s.Source == model.SourceAbstract {
			v.addText(pad("", labelW)+tr.T(i18n.CardAbstractOnly), cDim)
		}
		return
	}
	job := v.job(model.StageSummarize)
	ollamaDown := v.sh.snap.Get(model.StageSummarize).State == model.StageOffline
	switch {
	case r.Analysis == model.JobFailed:
		msg := g.Failed + " " + tr.T(i18n.CardFailed)
		if job != nil {
			msg += fmt.Sprintf(" (%d/%d)", job.Attempts, maxAttempts(job))
			if job.Err != "" {
				msg += ": " + job.Err
			}
		}
		v.addWrapped(msg, cError)
		v.addText(tr.T(i18n.RetryHint), cDim)
	case ollamaDown:
		v.addWrapped(tr.T(i18n.CardOllamaDown), cDim)
	case r.Analysis == model.JobRunning:
		s := " " + tr.T(i18n.CardAnalysing)
		if job != nil && !job.StartedAt.IsZero() {
			s += " " + clock(v.sh.now().Sub(job.StartedAt))
		}
		if job != nil && job.Typical > 0 {
			s += " (" + tr.F(i18n.CardTypical, short(job.Typical, true)) + ")"
		}
		v.add(segs{{v.sh.spinner(), cAccent}, {s, cDim}})
		v.spinVisible = true
	case r.Analysis == model.JobPending:
		s := g.Queued + " " + tr.T(i18n.CardQueued)
		if job != nil && job.Position > 0 {
			s += ": " + tr.F(i18n.CardPosition, job.Position, max(job.QueueLen, job.Position))
		}
		v.addWrapped(s+" · "+tr.T(i18n.CardAnalyseNow), cDim)
	default:
		v.addText(tr.T(i18n.CardNoSummary), cDim)
	}
}

func maxAttempts(j *JobRow) int {
	if j.MaxAttempts > 0 {
		return j.MaxAttempts
	}
	return 3
}

// formatText rewraps pdftotext output: paragraphs are re-flowed to w,
// form feeds become "p. N" markers.
func formatText(tr *i18n.Catalog, text string, w int) []segs {
	var out []segs
	pages := strings.Split(text, "\f")
	for pi, page := range pages {
		if pi > 0 {
			if strings.TrimSpace(page) == "" && pi == len(pages)-1 {
				break
			}
			out = append(out, segs{{tr.F(i18n.CardPage, pi+1), cDim}})
		}
		var para []string
		flush := func() {
			if len(para) == 0 {
				return
			}
			for _, l := range wrapText(strings.Join(para, " "), w) {
				out = append(out, segs{{l, ""}})
			}
			out = append(out, segs{{"", ""}})
			para = para[:0]
		}
		for _, l := range strings.Split(page, "\n") {
			if strings.TrimSpace(l) == "" {
				flush()
				continue
			}
			para = append(para, strings.TrimSpace(l))
		}
		flush()
	}
	return out
}

func (v *paperView) View() string {
	out := make([]string, 0, v.h)
	end := min(len(v.lines), v.sc.top+v.h)
	lead := seg{" ", ""} // the body is indented by one more cell
	for i := v.sc.top; i < end; i++ {
		out = append(out, render(v.sh.th, append(segs{lead}, v.lines[i]...), v.w, "", v.hl))
	}
	blank := strings.Repeat(" ", v.w)
	for len(out) < v.h {
		out = append(out, blank)
	}
	return strings.Join(out, "\n")
}

func (v *paperView) Status() StatusLine {
	sl := StatusLine{Left: "[paper] " + v.idText(), Short: "[paper]"}
	if v.d == nil && v.loading {
		sl.Left += " " + v.sh.tr.T(i18n.LoadingSuffix)
	}
	return sl
}

func (v *paperView) spinning() bool {
	if !v.spinVisible {
		return false
	}
	s := v.sections[secSummary]
	return !v.sh.cfg.NoAnimation && s >= 0 && s < v.sc.top+v.h && v.sections[secAbstract] > v.sc.top
}

// tick rebuilds the spinner line.
func (v *paperView) tick() {
	if v.spinVisible {
		v.build()
	}
}

func (v *paperView) Search(m matcher) []int {
	var out []int
	for i, l := range v.lines {
		if m.match(l.plain()) {
			out = append(out, i)
		}
	}
	return out
}

func (v *paperView) SetHighlight(m matcher) { v.hl = m }
func (v *paperView) highlighted() bool      { return !v.hl.empty() }
func (v *paperView) CursorLine() int        { return v.sc.top }
func (v *paperView) SetCursorLine(i int)    { v.sc.setTop(i) }

func (v *paperView) Selected() (string, bool) {
	if v.id == "" {
		return "", false
	}
	return v.id, true
}
