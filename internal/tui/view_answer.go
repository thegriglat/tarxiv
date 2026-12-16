package tui

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/thegriglat/tarxiv/internal/i18n"
)

var citeRe = regexp.MustCompile(`\[(\d+)\]`)

// answerView streams the RAG answer (docs/TUI.md §6.5).
type answerView struct {
	sh       *shared
	key      int
	ragKey   int // the rag list this answer belongs to
	question string

	req      int
	text     strings.Builder
	started  time.Time
	elapsed  time.Duration
	sources  int
	waiting  bool // before the first chunk
	done     bool
	err      error
	notice   string // warning instead of an answer
	noticeEl string

	w, h  int
	sc    scroller
	lines []segs
	hl    matcher
}

func newAnswerView(sh *shared, question string, ragKey int) *answerView {
	return &answerView{sh: sh, key: sh.newKey(), question: question, ragKey: ragKey, waiting: true}
}

func (v *answerView) ID() ViewID    { return VAnswer }
func (v *answerView) Key() int      { return v.key }
func (v *answerView) Init() tea.Cmd { return nil }

func (v *answerView) SetSize(w, h int) {
	if w != v.w {
		v.w = w
		defer v.build()
	}
	v.h = h
	v.sc.h = h
	v.sc.setTop(v.sc.top)
}

func (v *answerView) setNotice(text, elem string) {
	v.notice, v.noticeEl = text, elem
	v.waiting = false
	v.done = true
	v.build()
}

func (v *answerView) build() {
	v.lines = v.lines[:0]
	if v.w <= 0 {
		return
	}
	if v.notice != "" {
		for _, l := range wrapText(v.notice, v.w) {
			v.lines = append(v.lines, segs{{l, v.noticeEl}})
		}
	}
	if v.waiting && v.notice == "" {
		v.lines = append(v.lines, segs{{v.sh.spinner() + " " + v.sh.tr.F(i18n.AnsThinking, v.sh.cfg.AskModel), cDim}})
	}
	for _, para := range strings.Split(v.text.String(), "\n") {
		if v.text.Len() == 0 {
			break
		}
		for _, l := range wrapText(para, v.w) {
			v.lines = append(v.lines, citeSegs(l))
		}
	}
	if v.err != nil {
		v.lines = append(v.lines, segs{{v.sh.th.g.Failed + " " + v.err.Error(), cError}})
	}
	if v.done && v.notice == "" {
		v.lines = append(v.lines, segs{{"", ""}}, segs{{v.sh.tr.F(i18n.AnsFooter, v.sh.cfg.AskModel,
			v.sources, v.sh.tr.N(i18n.NSummariesAfter, v.sources), v.elapsed.Seconds()), cDim}})
	} else if !v.waiting && !v.done {
		v.lines = append(v.lines, segs{{v.sh.spinner(), cAccent}})
	}
	v.sc.n = len(v.lines)
	v.sc.setTop(v.sc.top)
}

// citeSegs highlights [n] references.
func citeSegs(l string) segs {
	var out segs
	last := 0
	for _, m := range citeRe.FindAllStringIndex(l, -1) {
		if m[0] > last {
			out = append(out, seg{l[last:m[0]], ""})
		}
		out = append(out, seg{l[m[0]:m[1]], cAccent})
		last = m[1]
	}
	if last < len(l) {
		out = append(out, seg{l[last:], ""})
	}
	return out
}

func (v *answerView) Update(msg tea.Msg) (View, tea.Cmd) {
	switch m := msg.(type) {
	case actionMsg:
		v.sc.apply(m.a)
	case answerChunkMsg:
		if m.key != v.key || m.req != v.req {
			return v, nil
		}
		v.waiting = false
		v.text.WriteString(m.chunk.Text)
		if m.chunk.Err != nil {
			v.err = m.chunk.Err
		}
		if m.eof || m.chunk.Done || m.chunk.Err != nil {
			v.done = true
			v.elapsed = v.sh.now().Sub(v.started)
		}
		v.build()
	}
	return v, nil
}

// firstCite returns the first [n] on the top visible lines.
func (v *answerView) firstCite() (int, bool) {
	for i := v.sc.top; i < min(len(v.lines), v.sc.top+v.h); i++ {
		if m := citeRe.FindStringSubmatch(v.lines[i].plain()); m != nil {
			n, _ := strconv.Atoi(m[1])
			return n, true
		}
	}
	return 0, false
}

func (v *answerView) View() string {
	out := make([]string, 0, v.h)
	end := min(len(v.lines), v.sc.top+v.h)
	for i := v.sc.top; i < end; i++ {
		out = append(out, render(v.sh.th, v.lines[i], v.w, "", v.hl))
	}
	blank := strings.Repeat(" ", v.w)
	for len(out) < v.h {
		out = append(out, blank)
	}
	return strings.Join(out, "\n")
}

func (v *answerView) Status() StatusLine {
	sl := StatusLine{Short: "[answer]"}
	switch {
	case v.notice != "":
		sl.Left = "[answer] " + v.sh.tr.T(i18n.AnsNone)
	case v.waiting:
		sl.Left = "[answer] " + v.sh.tr.F(i18n.AnsThinking, v.sh.cfg.AskModel)
	case !v.done:
		sl.Left = "[answer] " + v.sh.tr.F(i18n.AnsWriting, v.sh.cfg.AskModel)
	case v.err != nil:
		sl.Left = "[answer] " + v.sh.tr.T(i18n.ErrorWord)
	default:
		sl.Left = fmt.Sprintf("[answer] %s · %d %s · %.1fs", v.sh.cfg.AskModel, v.sources,
			v.sh.tr.N(i18n.NSummaries, v.sources), v.elapsed.Seconds())
	}
	return sl
}

func (v *answerView) spinning() bool { return !v.done && !v.sh.cfg.NoAnimation }

func (v *answerView) tick() {
	if !v.done {
		v.build()
	}
}

func (v *answerView) Search(m matcher) []int {
	var out []int
	for i, l := range v.lines {
		if m.match(l.plain()) {
			out = append(out, i)
		}
	}
	return out
}

func (v *answerView) SetHighlight(m matcher)   { v.hl = m }
func (v *answerView) highlighted() bool        { return !v.hl.empty() }
func (v *answerView) CursorLine() int          { return v.sc.top }
func (v *answerView) SetCursorLine(i int)      { v.sc.setTop(i) }
func (v *answerView) Selected() (string, bool) { return "", false }
