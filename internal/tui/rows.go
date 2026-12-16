package tui

import (
	"strconv"
	"strings"
	"time"

	"github.com/thegriglat/tarxiv/internal/i18n"
	"github.com/thegriglat/tarxiv/internal/model"
)

// A list item is one paper (docs/TUI.md §2). In the default two-line mode
//
//	▐∙ Title of the paper ……………………………………  3   [rag]  ⇣ ◌
//	▐  one-liner in dim text
//
// and in compact mode only the first line. Column 0 is the cursor bar,
// column 1 the marker (new, favourite, later), the title starts at column 3.
// The right-hand columns are aligned under a fixed header row.

const (
	prefixW = 3 // bar, marker, space
	colGap  = 2 // between the title and every right-hand column
	glyphW  = 3 // PDF glyph, space, analysis glyph (unlabeled column)
)

// The column headers come from the catalogue: i18n.HdrTitle2 ("Title /
// Summary", two-line mode), HdrTitle1 (compact), HdrLevel, HdrTags.

// colLayout are the widths of the item columns; 0 hides a column.
type colLayout struct {
	w     int
	rank  int // RAG rank "[10] " (incl. the space)
	title int
	level int // summary level digit
	tags  int
	glyph int
}

// listStats are the maxima over the whole list that drive column widths.
type listStats struct {
	maxTags int
	library bool // some row is in the library (can have a level)
}

func statsOf(rows []PaperRow) listStats {
	var st listStats
	for i := range rows {
		r := &rows[i]
		st.maxTags = max(st.maxTags, tagsWidth(r.Tags))
		st.library = st.library || r.InLibrary
	}
	return st
}

// levelText is the level cell: the bare digit, blank when unknown.
func levelText(r *PaperRow) string {
	if r.Level < model.MinLevel || r.Level > model.MaxLevel {
		return ""
	}
	return strconv.Itoa(r.Level)
}

// tagsWidth is the width of "[rag] [eval]".
func tagsWidth(tags []string) int {
	n := 0
	for i, t := range tags {
		if i > 0 {
			n++
		}
		n += sw(t) + 2
	}
	return n
}

// Width rules (§2.2): the pane width decides which columns are shown.
// The title keeps at least titleShare of the width; the tags column is
// added while that holds. The level digit is always shown from minWLevel
// on (lists of papers outside the library — ":" results — have none). The
// summary topic is not a list column: it is long, mostly repeats the
// one-liner and lives in the card.
const (
	minWGlyph  = 40
	minWLevel  = 50
	minWTags   = 100
	wideCols   = 150
	levelW     = 2 // a two-cell header ("Lv") over a single digit
	tagsMin    = 8
	titleShare = 0.45
)

func computeLayout(w int, st listStats, rank bool, tr *i18n.Catalog) colLayout {
	hdrTags := tr.T(i18n.HdrTags)
	lay := colLayout{w: w}
	used := prefixW
	if rank {
		lay.rank = 5
		used += lay.rank
	}
	if w >= minWGlyph {
		lay.glyph = glyphW
		used += colGap + lay.glyph
	}
	if w >= minWLevel && st.library {
		lay.level = levelW
		used += colGap + lay.level
	}
	minTitle := int(float64(w)*titleShare + 0.999)
	// fit returns the width of an optional column (want, at least least)
	// that leaves the title its share, or 0.
	fit := func(want, least int) int {
		n := min(want, w-used-colGap-minTitle)
		if n < least {
			return 0
		}
		return n
	}
	tagCap := 18
	if w >= wideCols {
		tagCap = 28
	}
	if w >= minWTags && st.maxTags > 0 {
		lay.tags = fit(max(sw(hdrTags), min(st.maxTags, tagCap)), min(tagsMin, max(sw(hdrTags), st.maxTags)))
		if lay.tags > 0 {
			used += colGap + lay.tags
		}
	}
	lay.title = max(0, w-used)
	return lay
}

func isSeen(r *PaperRow) bool { return r.InLibrary && r.Status == model.StatusSeen }

func isNew(r *PaperRow) bool { return r.InLibrary && r.Status == model.StatusNew }

// titleElem: new titles are the brightest text of the list, seen ones are
// quieter (but brighter than the dim one-liner below them), later and
// non-library rows are plain.
func titleElem(r *PaperRow) string {
	switch {
	case isNew(r):
		return cTitleNew
	case isSeen(r):
		return cTitleSeen
	}
	return cTitle
}

func barSeg(cursor bool, g *glyphSet) seg {
	if cursor {
		return seg{g.Bar, cAccent}
	}
	return seg{" ", ""}
}

// markerSeg: favourite, new or later; blank for seen papers.
func markerSeg(r *PaperRow, g *glyphSet) seg {
	switch {
	case !r.InLibrary:
		return seg{" ", ""}
	case r.Favorite && isSeen(r):
		return seg{g.Fav, cDim}
	case r.Favorite:
		return seg{g.Fav, cAccent}
	case r.Status == model.StatusNew:
		return seg{g.New, cAccent}
	case r.Status == model.StatusLater:
		return seg{g.Later, cDim}
	}
	return seg{" ", ""}
}

// pdfGlyph is the PDF half of the glyph column: shown only when something
// is abnormal.
func pdfGlyph(r *PaperRow, g *glyphSet) seg {
	if !r.InLibrary {
		return seg{" ", ""}
	}
	switch r.Cache {
	case CacheBusy:
		return seg{g.Busy, cDim}
	case CacheFailed:
		return seg{g.Failed, cError}
	case CacheNone:
		return seg{g.NoPDF, cDim}
	}
	return seg{" ", ""}
}

// analysisGlyph: queued, spinner while running, failed; blank when done.
func analysisGlyph(r *PaperRow, g *glyphSet, frame int) seg {
	if !r.InLibrary {
		return seg{" ", ""}
	}
	switch r.Analysis {
	case model.JobPending:
		return seg{g.Queued, cDim}
	case model.JobRunning:
		return seg{g.spin(frame), cAccent}
	case model.JobFailed:
		return seg{g.Failed, cError}
	}
	return seg{" ", ""}
}

// tagsText renders "[rag] [eval] +1" into at most w cells.
func tagsText(tags []string, w int) string {
	var b strings.Builder
	used := 0
	for i, t := range tags {
		s := "[" + t + "]"
		if used > 0 {
			s = " " + s
		}
		need := sw(s)
		if rest := len(tags) - i - 1; rest > 0 && used+need+1+tagsWidth(tags[i+1:]) > w {
			need += len(" +") + len(strconv.Itoa(rest))
		}
		if used+need > w {
			more := "+" + strconv.Itoa(len(tags)-i)
			if used > 0 {
				more = " " + more
			}
			if used+sw(more) <= w {
				b.WriteString(more)
			}
			return b.String()
		}
		b.WriteString(s)
		used += sw(s)
	}
	return b.String()
}

// oneLinerSeg is the second line of an item: the summary one-liner, or
// the first sentence of the abstract until there is one (§2.3).
func oneLinerSeg(r *PaperRow) seg {
	if r.InLibrary && r.OneLiner != "" && (r.Analysis == model.JobDone || r.Analysis == "") {
		return seg{r.OneLiner, cDim}
	}
	if r.OneLiner != "" && r.AbstractLead == "" {
		return seg{r.OneLiner, cDim}
	}
	return seg{r.AbstractLead, cDim}
}

// dropCells removes the first n cells of a plain string (horizontal
// scrolling of the title and the one-liner).
func dropCells(s string, n int) string {
	if n <= 0 {
		return s
	}
	if sw(s) <= n {
		return ""
	}
	return cutLeft(s, n)
}

// oneLinerIndent is the extra indent of an item's second line.
const oneLinerIndent = 2

// itemLine renders line part (0 title, 1 one-liner) of a paper item.
func itemLine(r *PaperRow, lay colLayout, part int, cursor bool, hs int, g *glyphSet, frame int) segs {
	out := make(segs, 0, 12)
	out = append(out, barSeg(cursor, g))
	if part == 1 {
		// The one-liner is indented under the title so the two lines of an
		// item read apart even when their colours are close (seen papers).
		out = append(out, seg{strings.Repeat(" ", prefixW-1+lay.rank+oneLinerIndent), ""})
		ol := oneLinerSeg(r)
		return append(out, seg{trunc(dropCells(ol.text, hs), max(lay.w-prefixW-lay.rank-oneLinerIndent, 0)), ol.elem})
	}
	out = append(out, markerSeg(r, g), seg{" ", ""})
	if lay.rank > 0 {
		rk := ""
		if r.Rank > 0 {
			rk = "[" + strconv.Itoa(r.Rank) + "]"
		}
		out = append(out, seg{pad(rk, lay.rank), cAccent})
	}
	out = append(out, seg{pad(trunc(dropCells(r.Title, hs), lay.title), lay.title), titleElem(r)})
	gap := seg{"  ", ""}
	if lay.level > 0 {
		out = append(out, gap, seg{pad(levelText(r), lay.level), cDim})
	}
	if lay.tags > 0 {
		out = append(out, gap, seg{pad(tagsText(r.Tags, lay.tags), lay.tags), cDim})
	}
	if lay.glyph > 0 {
		out = append(out, gap, pdfGlyph(r, g), seg{" ", ""}, analysisGlyph(r, g, frame))
	}
	return out
}

// headerSegs is the fixed column header of a paper list.
func headerSegs(lay colLayout, compact bool, tr *i18n.Catalog) segs {
	t := tr.T(i18n.HdrTitle2)
	if compact {
		t = tr.T(i18n.HdrTitle1)
	}
	out := segs{{strings.Repeat(" ", prefixW+lay.rank), ""}, {pad(trunc(t, lay.title), lay.title), cDim}}
	if lay.level > 0 {
		out = append(out, seg{"  ", ""}, seg{pad(trunc(tr.T(i18n.HdrLevel), lay.level), lay.level), cDim})
	}
	if lay.tags > 0 {
		out = append(out, seg{"  ", ""}, seg{pad(trunc(tr.T(i18n.HdrTags), lay.tags), lay.tags), cDim})
	}
	if lay.glyph > 0 {
		out = append(out, seg{strings.Repeat(" ", colGap+lay.glyph), ""})
	}
	return out
}

// daySeparator renders "── Wed 16 Dec ──────" across w cells.
func daySeparator(tr *i18n.Catalog, day time.Time, w int) string {
	s := "── " + tr.DayLabel(day) + " "
	if n := w - sw(s); n > 0 {
		s += strings.Repeat("─", n)
	}
	return trunc(s, w)
}
