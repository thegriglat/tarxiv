package tui

import (
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"
	"github.com/mattn/go-runewidth"
	"github.com/muesli/termenv"
	"github.com/thegriglat/tarxiv/internal/config"
	"github.com/thegriglat/tarxiv/internal/i18n"
	"github.com/thegriglat/tarxiv/internal/model"
	"github.com/thegriglat/tarxiv/internal/pipeline"
)

func TestComputeLayoutWidthRules(t *testing.T) {
	st := listStats{maxTags: 22, library: true}
	tests := []struct {
		w                  int
		level, tags, glyph int
	}{
		{160, 2, 22, 3},
		{150, 2, 22, 3},
		{149, 2, 18, 3},
		{100, 2, 18, 3},
		{99, 2, 0, 3},
		{80, 2, 0, 3},
		{60, 2, 0, 3},
		{50, 2, 0, 3},
		{49, 0, 0, 3},
		{40, 0, 0, 3},
		{39, 0, 0, 0},
	}
	for _, tt := range tests {
		lay := computeLayout(tt.w, st, false, ruTr)
		if lay.level != tt.level || lay.tags != tt.tags || lay.glyph != tt.glyph {
			t.Errorf("w=%d: got level=%d tags=%d glyph=%d, want %d %d %d", tt.w,
				lay.level, lay.tags, lay.glyph, tt.level, tt.tags, tt.glyph)
		}
		used := prefixW + lay.title
		for _, c := range []int{lay.level, lay.tags, lay.glyph} {
			if c > 0 {
				used += colGap + c
			}
		}
		if used != tt.w {
			t.Errorf("w=%d: columns use %d cells", tt.w, used)
		}
	}
	// A list without tags has no tags column; ":" results (nothing in the
	// library) have no level column.
	if lay := computeLayout(160, listStats{library: true}, false, ruTr); lay.tags != 0 || lay.level != levelW {
		t.Errorf("no tags: %+v", lay)
	}
	if lay := computeLayout(160, listStats{}, false, ruTr); lay.level != 0 {
		t.Errorf("arxiv results: %+v", lay)
	}
	// The title keeps ≥ 45%% of the width; the level digit stays from 80
	// columns on.
	wide := listStats{maxTags: 28, library: true}
	for w := 60; w <= 200; w++ {
		for _, rank := range []bool{false, true} {
			lay := computeLayout(w, wide, rank, ruTr)
			if float64(lay.title+lay.rank) < 0.45*float64(w)-float64(prefixW) {
				t.Errorf("w=%d rank=%v: title %d", w, rank, lay.title)
			}
			if w >= 80 && lay.level == 0 {
				t.Errorf("w=%d rank=%v: no level", w, rank)
			}
		}
	}
}

func row(title, ol string) PaperRow {
	return PaperRow{ID: "2612.11873", InLibrary: true, Status: model.StatusNew, Title: title, OneLiner: ol,
		Analysis: model.JobDone, PrimaryCat: "cs.CL", Published: time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC),
		AbstractLead: "We study late chunking.", Cache: CacheOK}
}

func TestItemLines(t *testing.T) {
	g := &unicodeGlyphs
	r := row("Late-Chunking Retrieval", "чанкинг после энкодера даёт +4.1 nDCG на BEIR без дообучения")
	r.Tags = []string{"rag"}
	r.Favorite = true
	lay := computeLayout(80, listStats{maxTags: 5, library: true}, false, ruTr)
	l1 := itemLine(&r, lay, 0, true, 0, g, 0).plain()
	// No topic column (it lives in the card); no level digit yet.
	want := "▐✶ Late-Chunking Retrieval" + strings.Repeat(" ", 80-26)
	if l1 != want {
		t.Errorf("line 1:\n got %q\nwant %q", l1, want)
	}
	if l2 := itemLine(&r, lay, 1, false, 0, g, 0).plain(); l2 != "     чанкинг после энкодера даёт +4.1 nDCG на BEIR без дообучения" {
		t.Errorf("line 2: %q", l2)
	}
	// The title is cut two cells before the right-hand columns.
	r.Title = strings.Repeat("Long title ", 10)
	l1 = itemLine(&r, lay, 0, false, 0, g, 0).plain()
	if !strings.Contains(l1, "…      ") || sw(l1) != 80 {
		t.Errorf("long title: %q (%d)", l1, sw(l1))
	}
	// A v2 summary: the level digit; the topic is not shown in the list.
	r.Topic, r.Level = "late chunking for dense retrieval", 3
	lay = computeLayout(80, statsOf([]PaperRow{r}), false, ruTr)
	l1 = itemLine(&r, lay, 0, false, 0, g, 0).plain()
	if !strings.Contains(l1, "…  3   ") || strings.Contains(l1, "late chunking") || sw(l1) != 80 {
		t.Errorf("level: %q (%d)", l1, sw(l1))
	}
	r.Topic, r.Level = "", 0
	// Analysis states: glyphs in the right column, abstract lead on line 2.
	r.Analysis, r.Cache = model.JobPending, CacheBusy
	if got := itemLine(&r, lay, 0, false, 0, g, 0).plain(); !strings.HasSuffix(got, "⇣ ◌") {
		t.Errorf("pending: %q", got)
	}
	if s := oneLinerSeg(&r); s.text != "We study late chunking." || s.elem != cDim {
		t.Errorf("pending line 2: %+v", s)
	}
	r.Analysis, r.Cache = model.JobRunning, CacheOK
	if got := itemLine(&r, lay, 0, false, 0, g, 3).plain(); !strings.HasSuffix(got, "  "+g.spin(3)) {
		t.Errorf("running: %q", got)
	}
	r.Analysis = model.JobFailed
	if s := analysisGlyph(&r, g, 0); s.text != "✗" || s.elem != cError {
		t.Errorf("failed: %+v", s)
	}
	if s := analysisGlyph(&r, &asciiGlyphs, 0); s.text != "x" {
		t.Errorf("ascii failed: %+v", s)
	}
	// New titles are bright; seen papers are unmarked and their title is
	// quieter but never dim like the one-liner; later papers get ◷.
	if l := itemLine(&r, lay, 0, false, 0, g, 0); l[3].elem != cTitleNew {
		t.Errorf("new: %+v", l)
	}
	r.Status, r.Favorite = model.StatusSeen, false
	if l := itemLine(&r, lay, 0, false, 0, g, 0); l[1].text != " " || l[3].elem != cTitleSeen {
		t.Errorf("seen: %+v", l)
	}
	r.Status = model.StatusLater
	if s := markerSeg(&r, g); s.text != "◷" {
		t.Errorf("later: %+v", s)
	}
}

// cellIndex is the cell column of sub in s (-1 if absent).
func cellIndex(s, sub string) int {
	i := strings.Index(s, sub)
	if i < 0 {
		return -1
	}
	return sw(s[:i])
}

func TestHeaderAligned(t *testing.T) {
	st := listStats{maxTags: 12, library: true}
	for _, w := range []int{60, 80, 120, 160} {
		lay := computeLayout(w, st, false, ruTr)
		h := headerSegs(lay, false, ruTr).plain()
		r := row("T", "")
		r.Tags, r.Level = []string{"rag", "eval"}, 4
		l := itemLine(&r, lay, 0, false, 0, &unicodeGlyphs, 0).plain()
		if lay.level > 0 && cellIndex(h, ruTr.T(i18n.HdrLevel)) != cellIndex(l, "4") {
			t.Errorf("w=%d: level header not aligned:\n%q\n%q", w, h, l)
		}
		if lay.tags > 0 && cellIndex(h, ruTr.T(i18n.HdrTags)) != cellIndex(l, "[rag]") {
			t.Errorf("w=%d: tags header not aligned:\n%q\n%q", w, h, l)
		}
		if lay.tags == 0 && strings.Contains(h, ruTr.T(i18n.HdrTags)) {
			t.Errorf("w=%d: hidden column in header", w)
		}
	}
	if h := headerSegs(computeLayout(80, st, false, ruTr), true, ruTr).plain(); !strings.HasPrefix(h, "   "+ruTr.T(i18n.HdrTitle1)+" ") {
		t.Errorf("compact header %q", h)
	}
}

func TestTagsOverflow(t *testing.T) {
	if got := tagsText([]string{"rag", "agents", "long-context"}, 18); got != "[rag] [agents] +1" {
		t.Errorf("got %q", got)
	}
	if got := tagsText([]string{"retrieval-augmented-generation"}, 10); got != "+1" {
		t.Errorf("got %q", got)
	}
	if got := tagsText([]string{"rag", "eval"}, 12); got != "[rag] [eval]" {
		t.Errorf("got %q", got)
	}
}

// Every glyph is one cell wide and not East-Asian ambiguous.
func TestGlyphWidths(t *testing.T) {
	for _, g := range []*glyphSet{&unicodeGlyphs, &asciiGlyphs} {
		for _, s := range g.all() {
			if w := ansi.StringWidth(s); w != 1 {
				t.Errorf("glyph %q has width %d", s, w)
			}
			for _, r := range s {
				if runewidth.IsAmbiguousWidth(r) {
					t.Errorf("glyph %q is East-Asian ambiguous", s)
				}
			}
		}
	}
	for _, s := range asciiGlyphs.all() {
		if s[0] > 127 {
			t.Errorf("ascii glyph %q", s)
		}
	}
}

// Progress from the mockups.
func mockSnap() model.Progress {
	return model.Progress{Stages: []model.StageProgress{
		{Stage: model.StageFetch, State: model.StageIdle, LastOK: time.Date(2026, 12, 15, 12, 4, 0, 0, time.Local)},
		{Stage: model.StageDownload, State: model.StageActive, Done: 18, Total: 30, Current: "2612.11790"},
		{Stage: model.StageSummarize, State: model.StageActive, Done: 7, Total: 30, Current: "2612.11744", ETA: 6 * time.Minute},
		{Stage: model.StageEmbed, State: model.StageActive, Done: 0, Total: 30},
	}}
}

func TestProgressLevels(t *testing.T) {
	g := &unicodeGlyphs
	items := progressItems(mockSnap(), g, ruTr, 0)
	want := []string{
		"⇣ 18/30  ⠋ 7/30 ~6m",
		"⠋ 7/30 ~6m",
		"",
	}
	for lvl := 1; lvl <= 3; lvl++ {
		if got := progressSegs(items, lvl, g).plain(); got != want[lvl-1] {
			t.Errorf("level %d:\n got %q\nwant %q", lvl, got, want[lvl-1])
		}
	}
	// Idle pipeline: nothing.
	if items := progressItems(model.Progress{Stages: mockSnap().Stages[:1]}, g, ruTr, 0); len(items) != 0 {
		t.Errorf("idle: %+v", items)
	}
}

func TestStatusDegradation(t *testing.T) {
	th, _ := newTheme(termenv.Ascii, nil)
	th.g = &unicodeGlyphs
	items := progressItems(mockSnap(), th.g, ruTr, 0)
	sl := StatusLine{Left: "[rag] 11/47 · скрыто просмотренных: 12", Short: "[rag] 11/47", ShowPipeline: true}
	tests := []struct {
		w    int
		want string
	}{
		{80, "[rag] 11/47 · скрыто просмотренных: 12" + strings.Repeat(" ", 23) + "⇣ 18/30  ⠋ 7/30 ~6m"},
		{55, "[rag] 11/47 · скрыто просмотренных: 12       ⠋ 7/30 ~6m"},
		{40, "[rag] 11/47          ⇣ 18/30  ⠋ 7/30 ~6m"},
		{30, "[rag] 11/47         ⠋ 7/30 ~6m"},
		{14, "[rag] 11/47   "},
	}
	for _, tt := range tests {
		got := ansi.Strip(renderStatus(th, tt.w, sl, false, items))
		if got != tt.want {
			t.Errorf("w=%d:\n got %q\nwant %q", tt.w, got, tt.want)
		}
		if sw(got) != tt.w {
			t.Errorf("w=%d: width %d", tt.w, sw(got))
		}
	}
	// Errors survive as ✗.
	snap := mockSnap()
	snap.Stages = append(snap.Stages, model.StageProgress{Stage: model.StageExtract, State: model.StageOffline, Err: "pdftotext"})
	got := ansi.Strip(renderStatus(th, 30, sl, false, progressItems(snap, th.g, ruTr, 0)))
	if !strings.Contains(got, "✗") {
		t.Errorf("error lost: %q", got)
	}
}

func TestOllamaDownMsg(t *testing.T) {
	for err, want := range map[string]string{
		"":                   "Ollama недоступна — сводки появятся позже",
		"ollama":             "Ollama недоступна — сводки появятся позже",
		"ollama: refused":    "ollama: refused — сводки появятся позже",
		"connection refused": "Ollama: connection refused — сводки появятся позже",
	} {
		if got := ollamaDownMsg(ruTr, err); got != want {
			t.Errorf("%q: %q, want %q", err, got, want)
		}
	}
}

func TestProgressStates(t *testing.T) {
	g := &unicodeGlyphs
	p := model.Progress{Stages: []model.StageProgress{
		{Stage: model.StageFetch, State: model.StageOffline},
		{Stage: model.StageSummarize, State: model.StageOffline, Err: "ollama"},
		{Stage: model.StageEmbed, State: model.StageActive, Done: 1, Total: 3},
	}}
	if got := progressSegs(progressItems(p, g, ruTr, 0), 1, g).plain(); got != "✗ "+ruTr.T(i18n.Offline)+"  ✗ ollama" {
		t.Errorf("offline: %q", got)
	}
	p = model.Progress{Stages: []model.StageProgress{
		{Stage: model.StageSummarize, State: model.StagePaused, Done: 7, Total: 30},
		{Stage: model.StageModel, State: model.StageCreating, Percent: 45},
	}}
	if got := progressSegs(progressItems(p, g, ruTr, 0), 1, g).plain(); got != "⠋ модель 45%" {
		t.Errorf("creating: %q", got)
	}
	p.Stages = p.Stages[:1]
	if got := progressSegs(progressItems(p, g, ruTr, 0), 1, g).plain(); got != "⋯ 7/30" {
		t.Errorf("paused: %q", got)
	}
	p = model.Progress{Stages: []model.StageProgress{
		{Stage: model.StageDownload, State: model.StageActive, Done: 15, Total: 30, Failed: 2, Current: "x"},
		{Stage: model.StageEmbed, State: model.StageActive, Done: 2, Total: 30, Current: "y"},
		{Stage: model.StageFetch, State: model.StageActive, Done: 1, Total: 3},
	}}
	if got := progressSegs(progressItems(p, g, ruTr, 0), 1, g).plain(); got != "⟳ 1/3  ⇣ 15/30 ✗2  ⋄ 2/30" {
		t.Errorf("failed: %q", got)
	}
}

func TestCursorListSkipsSeparators(t *testing.T) {
	sep := map[int]bool{0: true, 4: true, 8: true}
	l := cursorList{n: 12, skip: func(i int) bool { return sep[i] }}
	l.setH(5)
	l.fix(1)
	if l.cur != 1 {
		t.Fatalf("first selectable: %d", l.cur)
	}
	l.move(3) // 2, 3, 5
	if l.cur != 5 {
		t.Errorf("move over separator: cur=%d", l.cur)
	}
	if l.top != 1 {
		t.Errorf("window follows by one line: top=%d", l.top)
	}
	l.last()
	if l.cur != 11 || l.top != 7 {
		t.Errorf("last: cur=%d top=%d", l.cur, l.top)
	}
	l.first()
	if l.cur != 1 || l.top != 0 {
		t.Errorf("first: cur=%d top=%d (header must stay visible)", l.cur, l.top)
	}
	l.page(5)
	if l.top != 5 || l.cur != 6 {
		t.Errorf("page: cur=%d top=%d", l.cur, l.top)
	}
	l.move(-1) // 5
	l.move(-1) // 3 (4 is a separator) -> window shows separator line 4? cur=3
	if l.cur != 3 {
		t.Errorf("up over separator: %d", l.cur)
	}
}

func TestKeymapConflictsAndOverrides(t *testing.T) {
	if _, err := NewKeymap(nil); err != nil {
		t.Fatalf("default keymap: %v", err)
	}
	if _, err := NewKeymap(map[string][]string{"view-main": {"f"}}); err == nil {
		t.Error("expected duplicate key error")
	}
	if _, err := NewKeymap(map[string][]string{"no-such-action": {"x"}}); err == nil {
		t.Error("expected unknown action error")
	}
	km, err := NewKeymap(map[string][]string{"view-main": {"M"}})
	if err != nil {
		t.Fatal(err)
	}
	if km.Lookup(VMain, "M") != AViewMain || km.Lookup(VMain, "m") != actionNone {
		t.Error("override not applied")
	}
	km, _ = NewKeymap(nil)
	// Arrows work everywhere next to the vim keys: ↓ moves the cursor in
	// lists and scrolls the card; ←/→ switch tabs in paper lists.
	for _, v := range []ViewID{VMain, VRag, VArxiv, VFeeds, VTags, VQueue, VHelp, VPaper, VAnswer} {
		if km.Lookup(v, "down") != AMoveDown || km.Lookup(v, "up") != AMoveUp {
			t.Errorf("%s: arrows up/down", v)
		}
		for _, k := range []string{"pgdown", "pgup", "home", "end", "esc"} {
			if km.Lookup(v, k) == actionNone {
				t.Errorf("%s: %s unbound", v, k)
			}
		}
	}
	for _, v := range paperLists {
		if km.Lookup(v, "right") != ATabNext || km.Lookup(v, "left") != ATabPrev {
			t.Errorf("%s: left/right", v)
		}
	}
	if keysLabel([]string{"j", "down"}) != "j/↓" {
		t.Errorf("label %q", keysLabel([]string{"j", "down"}))
	}
	if km.Lookup(VPaper, "j") != AMoveDown || km.Lookup(VAnswer, "2") != ACite || km.Lookup(VPaper, "2") != ATabGoto {
		t.Error("child bindings")
	}
	if km.Lookup(VMain, "tab") != ATabNext || km.Lookup(VMain, "shift+tab") != ATabPrev || km.Lookup(VMain, "v") != ACompact {
		t.Error("tab bindings")
	}
	if km.Lookup(VPaper, "e") != AAbstract || km.Lookup(VTags, "e") != ATagRename || km.Lookup(VPaper, "t") != AText {
		t.Error("section bindings")
	}
	if km.Lookup(VFeeds, "A") != actionNone {
		t.Error("tag keys must not leak to feeds")
	}
}

// Every binding appears exactly once in help, inside its own section.
func TestHelpGeneratedFromKeymap(t *testing.T) {
	km, _ := NewKeymap(nil)
	lines, secs := helpLines(km, map[string]bool{}, &unicodeGlyphs, ruTr)
	section := ""
	where := map[string][]string{}
	for i, l := range lines {
		if secs[i] != "" {
			section = secs[i]
			continue
		}
		where[strings.Join(strings.Fields(l.plain()), " ")] = append(where[strings.Join(strings.Fields(l.plain()), " ")], section)
	}
	if lines[0].plain() != ruTr.T(i18n.HelpTitle) {
		t.Errorf("first line %q", lines[0].plain())
	}
	for _, b := range km.Bindings {
		key := strings.Join(strings.Fields(keysLabel(b.Keys)+" "+string(b.Action)+" "+ruTr.T(b.Help)), " ")
		got := where[key]
		if len(got) != 1 || got[0] != b.Section {
			t.Errorf("binding %s %v: found in sections %v, want [%s]", b.Action, b.Keys, got, b.Section)
		}
	}
	// Sections without bindings of their own are not shown.
	for i, sec := range secs {
		if sec == string(VFeeds) || sec == string(VQueue) {
			t.Errorf("empty section %q at line %d", sec, i)
		}
	}
	// Collapsing a section hides its bindings.
	lines2, _ := helpLines(km, map[string]bool{"main": true}, &unicodeGlyphs, ruTr)
	if len(lines2) >= len(lines) {
		t.Error("collapse did not hide lines")
	}
}

func TestThemeNoColorKeepsAttributes(t *testing.T) {
	// Legacy element names of the old palette are accepted and ignored.
	th, err := newTheme(termenv.Ascii, map[string]string{"tag": "bright-cyan", "accent": "magenta"})
	if err != nil {
		t.Fatal(err)
	}
	if got := th.S(cCursor, "x"); !strings.Contains(got, "7") || strings.Contains(got, "42") {
		t.Errorf("cursor in ascii: %q", got)
	}
	if got := th.S(cAccent, "x"); got != "x" {
		t.Errorf("accent in ascii: %q", got)
	}
	if th.g != &asciiGlyphs {
		t.Error("ascii theme must use ascii glyphs")
	}
	// Without colours new titles are told from seen ones by bold.
	if got := th.S(cTitleNew, "x"); got != "\x1b[1mx\x1b[0m" {
		t.Errorf("new title in ascii: %q", got)
	}
	if got := th.S(cTitleSeen, "x"); got != "x" {
		t.Errorf("seen title in ascii: %q", got)
	}
	// Only the current tab and new titles are bold.
	th, _ = newTheme(termenv.ANSI256, nil)
	for name := range defaultColors {
		if st := th.styles[name]; st.bold && name != cTabCur && name != cTitleNew {
			t.Errorf("%s is bold", name)
		}
	}
	// Explicit greys: new 231 bold > seen 248 > one-liner (dim) 245.
	for e, want := range map[string]string{cTitleNew: "\x1b[1;38;5;231m", cTitleSeen: "\x1b[38;5;248m", cDim: "\x1b[38;5;245m"} {
		if got := th.Seq(e); got != want {
			t.Errorf("%s 256: %q, want %q", e, got, want)
		}
	}
	th, _ = newTheme(termenv.ANSI, nil)
	for e, want := range map[string]string{cTitleNew: "\x1b[1;97m", cTitleSeen: "", cDim: "\x1b[90m"} {
		if got := th.Seq(e); got != want {
			t.Errorf("%s 16: %q, want %q", e, got, want)
		}
	}
	if _, err := newTheme(termenv.ANSI, map[string]string{"cursor": "pink"}); err == nil {
		t.Error("bad colour accepted")
	}
	if _, err := newTheme(termenv.ANSI, map[string]string{"nope": "red"}); err == nil {
		t.Error("unknown element accepted")
	}
}

func TestRenderHighlightAndWidth(t *testing.T) {
	th, _ := newTheme(termenv.ANSI, nil)
	l := segs{{"Late-Chunking", cTitle}, {" — ", ""}, {"chunk text", cDim}}
	out := render(th, l, 40, cCursor, newMatcher("chunk"))
	if sw(out) != 40 {
		t.Errorf("width %d", sw(out))
	}
	if strings.Count(out, th.Seq(cSearch)) != 2 {
		t.Errorf("expected 2 highlights (smartcase): %q", out)
	}
	if strings.Count(render(th, l, 40, "", newMatcher("Chunk")), th.Seq(cSearch)) != 1 {
		t.Error("uppercase pattern must be case-sensitive")
	}
}

func TestFormatting(t *testing.T) {
	if ruTr.Thousands(2381) != "2 381" || ruTr.Thousands(50) != "50" || ruTr.Thousands(1234567) != "1 234 567" {
		t.Error("thousands")
	}
	for n, want := range map[int]string{1: "статья", 2: "статьи", 5: "статей", 11: "статей", 21: "статья", 42: "статьи"} {
		if got := ruTr.N(i18n.NPapers, n); got != want {
			t.Errorf("plural %d: %s", n, got)
		}
	}
	if short(80*time.Second, true) != "1m20s" || short(6*time.Minute, false) != "6m" || clock(42*time.Second) != "0:42" {
		t.Error("durations")
	}
	if arxivQuery("late chunking") != `all:"late chunking"` || arxivQuery(`abs:"x"`) != `abs:"x"` {
		t.Error("arxiv query wrapping")
	}
}

func TestPaneLayout(t *testing.T) {
	a, b := &helpView{}, &helpView{}
	ps := computePanes(Display{Parent: a, Child: b, Focus: 1}, 120, 0.5, false)
	if len(ps) != 2 || ps[0].w != 59 || ps[1].w != 60 || !ps[1].focused {
		t.Errorf("wide: %+v", ps)
	}
	ps = computePanes(Display{Parent: a, Child: b, Focus: 0}, 80, 0.5, true)
	if len(ps) != 1 || ps[0].v != a || ps[0].w != 80 {
		t.Errorf("narrow: %+v", ps)
	}
	// The paper view is full screen unless ui.split is on.
	p := &paperView{}
	ps = computePanes(Display{Parent: a, Child: p, Focus: 1}, 160, 0.5, false)
	if len(ps) != 1 || ps[0].v != p {
		t.Errorf("paper full screen: %+v", ps)
	}
	if ps = computePanes(Display{Parent: a, Child: p, Focus: 1}, 160, 0.5, true); len(ps) != 2 {
		t.Errorf("paper split: %+v", ps)
	}
}

// ruTr is the catalogue of the Russian unit expectations below.
var ruTr = i18n.For(i18n.RU)

// TestOfflineLabelTranslated: the pipeline's offline label is a label,
// not text; the TUI shows it in ui.language. Tool names stay as they are.
func TestOfflineLabelTranslated(t *testing.T) {
	g := &unicodeGlyphs
	p := model.Progress{Stages: []model.StageProgress{
		{Stage: model.StageFetch, State: model.StageOffline, Err: pipeline.OfflineNet},
		{Stage: model.StageExtract, State: model.StageOffline, Err: pipeline.OfflinePdftotext},
	}}
	for lang, want := range map[i18n.Lang]string{i18n.EN: "✗ offline  ✗ pdftotext", i18n.RU: "✗ офлайн  ✗ pdftotext"} {
		if got := progressSegs(progressItems(p, g, i18n.For(lang), 0), 1, g).plain(); got != want {
			t.Errorf("%s: %q, want %q", lang, got, want)
		}
	}
	if got := offlineLabel(i18n.For(i18n.EN), "503"); got != "503" {
		t.Errorf("a feed error is shown as is: %q", got)
	}
}

// TestLabelWidthPerLanguage: the summary label column fits the longest
// label of the language plus two spaces.
func TestLabelWidthPerLanguage(t *testing.T) {
	if w := labelWidth(i18n.For(i18n.RU)); w != 14 {
		t.Errorf("ru: %d", w)
	}
	if w := labelWidth(i18n.For(i18n.EN)); w != 10 {
		t.Errorf("en: %d", w)
	}
}

// TestLanguageFromConfig: ui.language reaches the TUI; an unknown value is
// an error, not a silent fallback.
func TestLanguageFromConfig(t *testing.T) {
	c := config.Default()
	c.UI.Language = "ru"
	c.Summary.Language = "en" // independent of the UI language
	if got := FromConfig(c, "").Language; got != "ru" {
		t.Fatalf("Language = %q", got)
	}
	cfg := DefaultConfig()
	cfg.Language = "de"
	if _, err := New(Deps{}, cfg); err == nil || !strings.Contains(err.Error(), "ui.language") {
		t.Errorf("unknown language: %v", err)
	}
	cfg.Language = ""
	a, err := New(Deps{}, cfg)
	if err != nil || a.sh.tr.Lang() != i18n.EN {
		t.Errorf("default language: %v", err)
	}
}
