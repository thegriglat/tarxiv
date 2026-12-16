package tui

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/thegriglat/tarxiv/internal/i18n"
	"github.com/thegriglat/tarxiv/internal/model"
	"github.com/thegriglat/tarxiv/internal/pipeline"
)

// StatusLine is what a view reports for its status line (docs/TUI.md §3).
type StatusLine struct {
	Left         string // "[rag] 11/47 · seen hidden: 12"
	Short        string // fallback when the line is too narrow: "[rag] 11/47"
	ShowPipeline bool
}

// progItem is one stage in the progress part of the status line.
type progItem struct {
	name   string // API, PDF, LLM, emb
	prio   int    // importance for level 2 (lower = more important)
	isErr  bool
	idle   bool   // a stage waiting for work ("emb 0/30"): not shown
	text   string // replaces "N/M": "✗ ollama", "⏸ 7/30", "model 45%"
	done   int
	total  int
	suffix string // " ~6m"
	failed int
}

// progressItems converts a snapshot into status items in stage order. An
// idle pipeline produces no items: the right part of the status is empty.
//
// Stages are named by glyphs (docs/TUI.md §3.2): ⟳ feeds, ⇣ PDF, the
// spinner for the LLM, ⋄ embeddings; errors are "✗ ollama" in red.
func progressItems(p model.Progress, g *glyphSet, tr *i18n.Catalog, frame int) []progItem {
	var items []progItem
	api := p.Get(model.StageFetch)
	dl, ex := p.Get(model.StageDownload), p.Get(model.StageExtract)
	sum, emb, mdl := p.Get(model.StageSummarize), p.Get(model.StageEmbed), p.Get(model.StageModel)

	switch api.State {
	case model.StageOffline:
		items = append(items, progItem{name: g.Fetch, prio: 0, isErr: true, text: g.Failed + " " + offlineLabel(tr, api.Err)})
	case model.StageActive:
		items = append(items, progItem{name: g.Fetch, prio: 3, done: api.Done, total: api.Total, failed: api.Failed})
	}

	switch {
	case ex.State == model.StageOffline:
		items = append(items, progItem{name: g.Busy, prio: 0, isErr: true, text: g.Failed + " " + orDefault(ex.Err, pipeline.OfflinePdftotext)})
	case dl.State == model.StageOffline:
		items = append(items, progItem{name: g.Busy, prio: 0, isErr: true, text: g.Failed + " " + offlineLabel(tr, dl.Err)})
	case dl.State == model.StageActive || ex.State == model.StageActive:
		sp := dl
		if dl.State != model.StageActive {
			sp = ex
		}
		items = append(items, progItem{name: g.Busy, prio: 2, done: sp.Done, total: sp.Total,
			failed: dl.Failed + ex.Failed, idle: waiting(sp)})
	}

	ollamaDown := sum.State == model.StageOffline
	switch {
	case mdl.State == model.StageCreating:
		items = append(items, progItem{name: g.spin(frame), prio: 1, text: tr.F(i18n.StModel, mdl.Percent)})
	case ollamaDown:
		items = append(items, progItem{name: g.spin(frame), prio: 0, isErr: true, text: g.Failed + " " + orDefault(sum.Err, pipeline.OfflineOllama)})
	case sum.State == model.StagePaused:
		items = append(items, progItem{name: g.Paused, prio: 1, text: fmt.Sprintf("%d/%d", sum.Done, sum.Total), failed: sum.Failed})
	case sum.State == model.StageActive:
		eta := "~?"
		if sum.ETA > 0 {
			eta = "~" + short(sum.ETA, false)
		}
		items = append(items, progItem{name: g.spin(frame), prio: 1, done: sum.Done, total: sum.Total,
			failed: sum.Failed, suffix: " " + eta, idle: waiting(sum) && sum.ETA == 0})
	}

	if !ollamaDown {
		switch emb.State {
		case model.StageOffline:
			items = append(items, progItem{name: g.Embed, prio: 0, isErr: true, text: g.Failed + " " + orDefault(emb.Err, pipeline.OfflineOllama)})
		case model.StageActive, model.StagePaused:
			items = append(items, progItem{name: g.Embed, prio: 4, done: emb.Done, total: emb.Total,
				failed: emb.Failed, idle: waiting(emb) || emb.State == model.StagePaused})
		}
	}
	return items
}

// waiting: the stage has work in its wave but nothing done and nothing
// running yet ("emb 0/30") — not shown.
func waiting(sp model.StageProgress) bool { return sp.Done == 0 && sp.Current == "" }

func orDefault(s, d string) string {
	if s == "" {
		return d
	}
	return s
}

// progressSegs renders the items at a degradation level: 1 every working
// stage, 2 the most important one, 3 only an error marker.
func progressSegs(items []progItem, level int, g *glyphSet) segs {
	if level >= 3 {
		for _, it := range items {
			if it.isErr || it.failed > 0 {
				return segs{{g.Failed, cError}}
			}
		}
		return nil
	}
	var sel []progItem
	for _, it := range items {
		if !it.idle || it.isErr {
			sel = append(sel, it)
		}
	}
	if level == 2 && len(sel) > 0 {
		best := 0
		for i, it := range sel {
			if it.prio < sel[best].prio {
				best = i
			}
		}
		sel = sel[best : best+1]
	}
	var out segs
	for i, it := range sel {
		if i > 0 {
			out = append(out, seg{"  ", ""})
		}
		switch {
		case it.isErr:
			out = append(out, seg{it.text, cError})
		case it.text != "":
			out = append(out, seg{it.name + " " + it.text, cDim})
		default:
			out = append(out, seg{fmt.Sprintf("%s %d/%d%s", it.name, it.done, it.total, it.suffix), cDim})
		}
		if it.failed > 0 && !it.isErr {
			out = append(out, seg{" " + g.Failed + strconv.Itoa(it.failed), cError})
		}
	}
	return out
}

// minLeft is the minimal width the left part keeps before the progress
// gives up its last levels (docs/TUI.md §3.2).
const minLeft = 20

// statusGap separates the left and the right part.
const statusGap = 2

// statusLayout decides the left text and progress segments for width w.
func statusLayout(w int, sl StatusLine, items []progItem, g *glyphSet) (left string, right segs) {
	if !sl.ShowPipeline || len(items) == 0 {
		return trunc(sl.Left, w), nil
	}
	fits := func(r segs, lw int) bool {
		rw := sw(r.plain())
		if rw == 0 {
			return lw <= w
		}
		return lw+statusGap+rw <= w
	}
	lw := sw(sl.Left)
	for lvl := 1; lvl <= 2; lvl++ {
		if r := progressSegs(items, lvl, g); len(r) > 0 && fits(r, lw) {
			return sl.Left, r
		}
	}
	short := sl.Short
	if short == "" {
		short = sl.Left
	}
	// Keep the progress and shorten the left part (its extras first).
	for lvl := 1; lvl <= 3; lvl++ {
		r := progressSegs(items, lvl, g)
		if lvl < 3 && len(r) == 0 {
			continue
		}
		rw := sw(r.plain())
		room := w
		if rw > 0 {
			room -= rw + statusGap
		}
		switch {
		case lw <= room:
			return sl.Left, r
		case sw(short) <= room:
			return short, r
		case room >= minLeft:
			return trunc(sl.Left, room), r
		}
	}
	return trunc(short, w), nil
}

// renderStatus draws a status line of exactly w cells: plain text, the
// left part dim when the view is not focused, the progress dim.
func renderStatus(th *Theme, w int, sl StatusLine, focused bool, items []progItem) string {
	if w <= 0 {
		return ""
	}
	left, right := statusLayout(w, sl, items, th.g)
	le := cStatus
	if !focused {
		le = cDim
	}
	gap := max(0, w-sw(left)-sw(right.plain()))
	l := append(segs{{left, le}, {strings.Repeat(" ", gap), ""}}, right...)
	return render(th, l, w, "", matcher{})
}

// opLine renders the "current pipeline operation" message (§4.3 item 3).
func opLine(p model.Progress, tr *i18n.Catalog, title func(id string) string, started map[model.Stage]time.Time, now time.Time) string {
	var parts []string
	add := func(label string, st model.Stage) {
		sp := p.Get(st)
		if sp.Current == "" || sp.State != model.StageActive {
			return
		}
		s := label + ": " + sp.Current
		if t := title(sp.Current); t != "" {
			s += " " + tr.F(i18n.Quoted, t)
		}
		if t0, ok := started[st]; ok {
			s += " " + clock(now.Sub(t0))
		}
		parts = append(parts, s)
	}
	add("LLM", model.StageSummarize)
	add("PDF", model.StageDownload)
	add(tr.T(i18n.StageText), model.StageExtract)
	add("emb", model.StageEmbed)
	add("API", model.StageFetch)
	return strings.Join(parts, " · ")
}
