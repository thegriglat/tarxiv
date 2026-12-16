package tui

import (
	"fmt"
	"strings"
	"time"
	"unicode"

	"github.com/charmbracelet/x/ansi"
)

// Cell-width helpers. Everything is measured in terminal cells with the
// grapheme-aware functions of x/ansi (the same ones lipgloss.Width uses).

func sw(s string) int { return ansi.StringWidth(s) }

// trunc cuts s to at most w cells, ending with "…" if it was cut.
func trunc(s string, w int) string {
	if w <= 0 {
		return ""
	}
	if sw(s) <= w {
		return s
	}
	return ansi.Truncate(s, w, "…")
}

// fit truncates and pads s to exactly w cells.
func fit(s string, w int) string {
	s = trunc(s, w)
	return pad(s, w)
}

func pad(s string, w int) string {
	if n := w - sw(s); n > 0 {
		return s + strings.Repeat(" ", n)
	}
	return s
}

func padLeft(s string, w int) string {
	if n := w - sw(s); n > 0 {
		return strings.Repeat(" ", n) + s
	}
	return s
}

// cutLeft drops the first n cells of a plain string.
func cutLeft(s string, n int) string {
	if n <= 0 {
		return s
	}
	return ansi.TruncateLeft(s, n, "")
}

// seg is a piece of a line with a colour element ("" = default).
type seg struct {
	text, elem string
}

type segs []seg

func (l segs) plain() string {
	var b strings.Builder
	for _, s := range l {
		b.WriteString(s.text)
	}
	return b.String()
}

// matcher implements smartcase substring search (docs/TUI.md §4.2).
type matcher struct {
	pat   string
	lower bool
}

func newMatcher(pat string) matcher {
	m := matcher{pat: pat, lower: true}
	for _, r := range pat {
		if unicode.IsUpper(r) {
			m.lower = false
			break
		}
	}
	if m.lower {
		m.pat = strings.ToLower(pat)
	}
	return m
}

func (m matcher) empty() bool { return m.pat == "" }

// match reports whether hay (original case) contains the pattern.
func (m matcher) match(hay string) bool {
	if m.pat == "" {
		return false
	}
	if m.lower {
		return strings.Contains(strings.ToLower(hay), m.pat)
	}
	return strings.Contains(hay, m.pat)
}

// matchLower is match for a haystack that is already lower-cased in lowHay.
func (m matcher) matchPre(hay, lowHay string) bool {
	if m.pat == "" {
		return false
	}
	if m.lower {
		return strings.Contains(lowHay, m.pat)
	}
	return strings.Contains(hay, m.pat)
}

// ranges returns byte ranges of matches in s.
func (m matcher) ranges(s string) [][2]int {
	if m.pat == "" {
		return nil
	}
	h := s
	if m.lower {
		h = strings.ToLower(s)
		if len(h) != len(s) {
			return nil
		}
	}
	var out [][2]int
	for off := 0; off < len(h); {
		i := strings.Index(h[off:], m.pat)
		if i < 0 {
			break
		}
		out = append(out, [2]int{off + i, off + i + len(m.pat)})
		off += i + len(m.pat)
	}
	return out
}

// render turns segments into a styled string of exactly w cells. base is
// the row style (cursor) that replaces the colours of the segments; hl
// highlights matches with the search style on top of everything.
func render(th *Theme, l segs, w int, base string, hl matcher) string {
	// Truncate/pad the plain text first, then re-split into segments.
	total := 0
	var cut segs
	for _, s := range l {
		if total >= w {
			break
		}
		t := s.text
		if tw := sw(t); total+tw > w {
			t = ansi.Truncate(t, w-total, "…")
		}
		total += sw(t)
		cut = append(cut, seg{t, s.elem})
	}
	if total < w {
		cut = append(cut, seg{strings.Repeat(" ", w-total), ""})
	}
	var rs [][2]int
	if !hl.empty() {
		rs = hl.ranges(cut.plain())
	}
	var b strings.Builder
	open := func(e string) {
		if base != "" {
			b.WriteString(th.pairSeq(e, base))
			return
		}
		b.WriteString(th.Seq(e))
	}
	pos := 0
	ri := 0
	for _, s := range cut {
		t := s.text
		for len(t) > 0 {
			// Skip ranges that end before pos.
			for ri < len(rs) && rs[ri][1] <= pos {
				ri++
			}
			var chunk string
			inHL := false
			switch {
			case ri < len(rs) && rs[ri][0] <= pos:
				n := min(rs[ri][1]-pos, len(t))
				chunk, inHL = t[:n], true
			case ri < len(rs) && rs[ri][0] < pos+len(t):
				chunk = t[:rs[ri][0]-pos]
			default:
				chunk = t
			}
			if inHL {
				b.WriteString(sgrReset)
				b.WriteString(th.Seq(cSearch))
				b.WriteString(chunk)
				b.WriteString(sgrReset)
			} else {
				open(s.elem)
				b.WriteString(chunk)
				b.WriteString(sgrReset)
			}
			pos += len(chunk)
			t = t[len(chunk):]
		}
	}
	return compactSGR(b.String())
}

// compactSGR removes empty "reset+reset" noise produced by render for
// unstyled segments.
func compactSGR(s string) string {
	return strings.ReplaceAll(s, sgrReset+sgrReset, sgrReset)
}

// ---- formatting ----

func dayKey(t time.Time) string { return t.UTC().Format("2006-01-02") }

// clock formats an elapsed duration as m:ss (h:mm:ss above an hour).
func clock(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	s := int(d.Seconds())
	if s >= 3600 {
		return fmt.Sprintf("%d:%02d:%02d", s/3600, s/60%60, s%60)
	}
	return fmt.Sprintf("%d:%02d", s/60, s%60)
}

// short formats a duration compactly: 45s, 6m, 1m20s, 1h20m.
func short(d time.Duration, withSeconds bool) string {
	if d < 0 {
		d = 0
	}
	s := int(d.Round(time.Second).Seconds())
	switch {
	case s < 60:
		return fmt.Sprintf("%ds", s)
	case s < 3600:
		if withSeconds && s%60 != 0 {
			return fmt.Sprintf("%dm%02ds", s/60, s%60)
		}
		return fmt.Sprintf("%dm", (s+30)/60)
	}
	m := (s + 30) / 60
	if m%60 == 0 {
		return fmt.Sprintf("%dh", m/60)
	}
	return fmt.Sprintf("%dh%dm", m/60, m%60)
}

func megabytes(b int64) string {
	return fmt.Sprintf("%.1f", float64(b)/(1<<20))
}

// firstSentence returns the first sentence of an abstract.
func firstSentence(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	for i := 0; i+1 < len(s); i++ {
		if s[i] == '.' && s[i+1] == ' ' {
			return s[:i+1]
		}
	}
	return s
}
