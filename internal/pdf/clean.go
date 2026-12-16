package pdf

import (
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

var (
	// arXiv's vertical margin stamp: "arXiv:2412.01234v1 [cs.CL] 15 Dec 2024".
	arxivStampRe = regexp.MustCompile(`^arXiv:\S+\s+\[[^\]]+\]\s+\d{1,2}\s+\p{L}+\s+\d{4}$`)
	// Page number lines: "3", "- 3 -", "Page 3", "3 of 12", "3/12".
	pageNumRe = regexp.MustCompile(`(?i)^[-–—\s]*(?:page\s+)?\d{1,4}(?:\s*(?:/|of)\s*\d{1,4})?[-–—\s]*$`)
	// A bare section number that pdftotext put on its own line: "3", "2.1", "A".
	sectionNumRe = regexp.MustCompile(`^(?:\d{1,2}(?:\.\d{1,2})*|[A-Z])\.?$`)
	// Numbered heading: "3 Results", "2.1. Setup", "IV. Experiments", "A Proofs".
	numberedHeadingRe = regexp.MustCompile(`^(?:\d{1,2}(?:\.\d{1,2})*\.?|[A-Z]\.|[IVX]{1,5}\.)\s+\p{Lu}`)
	// Common unnumbered headings.
	namedHeadingRe = regexp.MustCompile(`(?i)^(?:abstract|introduction|related work|background|methods?|methodology|experiments?|results|discussion|conclusions?|limitations)$`)
	// List items keep their own line: "[12] Doe…", "• item", "– item".
	listItemRe = regexp.MustCompile(`^(?:\[\d{1,3}\]|[•∙◦▪‣*–-])\s`)
	digitsRe   = regexp.MustCompile(`\d+`)
	spacesRe   = regexp.MustCompile(`[ \t\v\x{00a0}\x{2000}-\x{200a}\x{202f}\x{205f}\x{3000}]+`)
)

var ligatures = strings.NewReplacer(
	"­", "", // soft hyphen
	"ﬀ", "ff", "ﬁ", "fi", "ﬂ", "fl", "ﬃ", "ffi", "ﬄ", "ffl", "ﬅ", "st", "ﬆ", "st",
	"\r\n", "\n", "\r", "\n",
)

// Clean turns raw pdftotext output (pages separated by form feeds) into
// readable text:
//   - drops arXiv margin stamps, running headers/footers repeated at page
//     edges and page numbers;
//   - joins section numbers with their heading ("3\n\nResults" → "3 Results");
//   - reflows paragraphs, joining words hyphenated across line breaks;
//   - normalizes ligatures and whitespace.
//
// Headings and list items stay on their own lines; paragraphs are separated
// by a blank line.
func Clean(raw string) string {
	raw = ligatures.Replace(raw)
	if !utf8.ValidString(raw) {
		raw = strings.ToValidUTF8(raw, "�")
	}
	pages := strings.Split(raw, "\f")
	pageLines := make([][]string, 0, len(pages))
	for _, p := range pages {
		lines := strings.Split(p, "\n")
		for i, l := range lines {
			lines[i] = strings.TrimSpace(spacesRe.ReplaceAllString(l, " "))
		}
		pageLines = append(pageLines, lines)
	}
	dropRepeatedEdges(pageLines)

	var all []string
	for _, lines := range pageLines {
		lines = mergeSectionNumbers(lines)
		lines = dropPageNumbers(lines)
		for _, l := range lines {
			if arxivStampRe.MatchString(l) {
				continue
			}
			all = append(all, l)
		}
		all = append(all, "") // page break ends a line, not necessarily a paragraph
	}
	return reflow(all)
}

const edgeLines = 3 // lines at the top and bottom of a page checked for running headers

// edgeIdx returns indexes of up to edgeLines non-empty lines at each end of
// a page. Bare numbers are skipped: they are page or section numbers, left to
// dropPageNumbers.
func edgeIdx(lines []string) []int {
	var idx []int
	seen := map[int]bool{}
	for i, n := 0, 0; i < len(lines) && n < edgeLines; i++ {
		if lines[i] != "" && !pageNumRe.MatchString(lines[i]) {
			idx, seen[i] = append(idx, i), true
			n++
		}
	}
	for i, n := len(lines)-1, 0; i >= 0 && n < edgeLines; i-- {
		if lines[i] != "" && !seen[i] && !pageNumRe.MatchString(lines[i]) {
			idx = append(idx, i)
			n++
		}
	}
	return idx
}

func edgeKey(line string) string {
	return strings.ToLower(digitsRe.ReplaceAllString(line, "#"))
}

// dropRepeatedEdges blanks lines found at the edges of at least half of the
// pages (and at least 2): running titles, author names, "Preprint" notes.
// Digits are ignored when comparing, so "Page 3" and "Page 4" match.
func dropRepeatedEdges(pages [][]string) {
	nonEmpty := 0
	for _, lines := range pages {
		if len(edgeIdx(lines)) > 0 {
			nonEmpty++
		}
	}
	if nonEmpty < 2 {
		return
	}
	threshold := max(2, (nonEmpty+1)/2)
	count := map[string]int{}
	for _, lines := range pages {
		seen := map[string]bool{}
		for _, i := range edgeIdx(lines) {
			k := edgeKey(lines[i])
			if !seen[k] {
				seen[k] = true
				count[k]++
			}
		}
	}
	for _, lines := range pages {
		for _, i := range edgeIdx(lines) {
			if count[edgeKey(lines[i])] >= threshold {
				lines[i] = ""
			}
		}
	}
}

// mergeSectionNumbers joins a bare section number line with the heading
// that follows it.
func mergeSectionNumbers(lines []string) []string {
	out := make([]string, 0, len(lines))
	for i := 0; i < len(lines); i++ {
		l := lines[i]
		if sectionNumRe.MatchString(l) {
			j := i + 1
			for j < len(lines) && lines[j] == "" {
				j++
			}
			if j < len(lines) && headingText(lines[j]) {
				out = append(out, l+" "+lines[j])
				i = j
				continue
			}
		}
		out = append(out, l)
	}
	return out
}

// headingText reports whether s looks like the text of a heading: short,
// capitalized, without sentence punctuation at the end.
func headingText(s string) bool {
	r, _ := utf8.DecodeRuneInString(s)
	if !unicode.IsUpper(r) || utf8.RuneCountInString(s) > 80 || len(strings.Fields(s)) > 8 {
		return false
	}
	return !strings.ContainsAny(s[len(s)-1:], ".,;:")
}

// isHeading reports whether a line is a section heading.
func isHeading(s string) bool {
	if s == "" || !headingText(stripHeadingNumber(s)) {
		return false
	}
	return numberedHeadingRe.MatchString(s) || namedHeadingRe.MatchString(s) || cutHeadingRe.MatchString(s)
}

func stripHeadingNumber(s string) string {
	if loc := numberedHeadingRe.FindStringIndex(s); loc != nil {
		return s[loc[1]-utf8.RuneLen(lastRune(s[:loc[1]])):]
	}
	return s
}

func lastRune(s string) rune {
	r, _ := utf8.DecodeLastRuneInString(s)
	return r
}

// dropPageNumbers removes a page number at the top or bottom of a page.
func dropPageNumbers(lines []string) []string {
	first, last := -1, -1
	for i, l := range lines {
		if l != "" {
			if first < 0 {
				first = i
			}
			last = i
		}
	}
	if last >= 0 && pageNumRe.MatchString(lines[last]) {
		lines[last] = ""
	}
	if first >= 0 && first != last && pageNumRe.MatchString(lines[first]) {
		lines[first] = ""
	}
	return lines
}

// reflow joins lines into paragraphs. Blank lines end paragraphs; headings
// and list items start new lines.
func reflow(lines []string) string {
	var (
		out  strings.Builder
		para strings.Builder
	)
	flushPara := func() {
		if para.Len() == 0 {
			return
		}
		if out.Len() > 0 {
			out.WriteString("\n\n")
		}
		out.WriteString(para.String())
		para.Reset()
	}
	for _, l := range lines {
		switch {
		case l == "":
			flushPara()
		case isHeading(l) && paraEnded(para.String()):
			flushPara()
			para.WriteString(l)
			flushPara()
		case listItemRe.MatchString(l) && para.Len() > 0:
			para.WriteByte('\n')
			para.WriteString(l)
		default:
			appendLine(&para, l)
		}
	}
	flushPara()
	return out.String()
}

// paraEnded reports whether a heading may start after para: headings follow
// a blank line or a finished sentence, never the middle of one.
func paraEnded(para string) bool {
	return para == "" || strings.ContainsAny(para[len(para)-1:], ".!?:")
}

// appendLine adds a line to a paragraph, undoing end-of-line hyphenation
// ("contextu-" + "alization" → "contextualization").
func appendLine(para *strings.Builder, l string) {
	if para.Len() == 0 {
		para.WriteString(l)
		return
	}
	cur := para.String()
	next, _ := utf8.DecodeRuneInString(l)
	if strings.HasSuffix(cur, "-") && len(cur) >= 2 && unicode.IsLetter(lastRune(cur[:len(cur)-1])) && unicode.IsLower(next) {
		para.Reset()
		para.WriteString(cur[:len(cur)-1])
		para.WriteString(l)
		return
	}
	para.WriteByte(' ')
	para.WriteString(l)
}
