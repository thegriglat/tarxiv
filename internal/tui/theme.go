package tui

import (
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/muesli/termenv"
)

// Colour elements (docs/TUI.md §8). The palette is deliberately calm:
// normal text, dim text and one accent colour; red is reserved for errors.
const (
	cCursor    = "cursor"      // background of the cursor item (both lines)
	cAccent    = "accent"      // cursor bar, new marker, citations
	cTabCur    = "tab.current" // the active tab: the only bold text
	cDim       = "dim"         // secondary text: one-liners, meta, seen papers
	cError     = "error"       // errors: ✗ glyphs, failed analysis, messages
	cSearch    = "search"      // search matches
	cSeparator = "separator"   // split divider and tab separators
	cTitle     = "title"       // normal text
	cTitleNew  = "title.new"   // titles of new papers: the brightest text of a list
	cTitleSeen = "title.seen"  // titles of seen papers: quieter than title.new, brighter than dim
	cStatus    = "status"      // the left part of a focused status line
)

var defaultColors = map[string]string{
	cCursor:    "default color236",
	cAccent:    "cyan",
	cTabCur:    "cyan default bold",
	cDim:       "", // profile dependent
	cError:     "red",
	cSearch:    "black cyan",
	cSeparator: "", // = dim
	cTitle:     "default",
	cTitleNew:  "", // profile dependent
	cTitleSeen: "", // profile dependent
	cStatus:    "default",
}

// legacyColors are element names of the first, colourful design. They are
// accepted in ui.colors (old configs keep loading) and ignored.
var legacyColors = map[string]bool{
	"date": true, "id": true, "category": true, "tag": true, "oneliner": true,
	"status.new": true, "status.later": true, "status.seen": true, "cache.ok": true, "cache.none": true,
	"cache.busy": true, "cache.err": true, "favorite": true, "section": true, "group": true,
	"help.action": true, "count": true, "citation": true, "progress": true, "pipeline.ok": true,
	"pipeline.active": true, "warning": true, "title.paper": true, "novelty.significant": true, "bold": true,
}

type style struct {
	fg, bg                                  string // termenv colour spec
	fgSet, bgSet                            bool   // false = terminal default
	bold, underline, reverse, italic, blink bool
}

// Theme renders text with SGR sequences precomputed per element. Building
// strings by hand (instead of lipgloss.Style.Render per cell) keeps the row
// renderer fast enough for 10k-row lists.
type Theme struct {
	profile termenv.Profile
	ascii   bool
	styles  map[string]style
	seqs    map[string]string // element -> SGR start sequence ("" = none)
	onCache map[[2]string]string
	g       *glyphSet
}

const sgrReset = "\x1b[0m"

// parseProfile maps Config.Profile to a termenv profile.
func parseProfile(s string, auto func() termenv.Profile) (termenv.Profile, error) {
	switch strings.ToLower(s) {
	case "":
		return auto(), nil
	case "ascii", "none":
		return termenv.Ascii, nil
	case "ansi", "16":
		return termenv.ANSI, nil
	case "ansi256", "256":
		return termenv.ANSI256, nil
	case "truecolor", "24bit":
		return termenv.TrueColor, nil
	}
	return termenv.Ascii, fmt.Errorf("ui: unknown colour profile %q", s)
}

// newTheme builds the theme for a profile with user overrides in tig
// format "fg [bg] [attr…]".
func newTheme(p termenv.Profile, overrides map[string]string) (*Theme, error) {
	t := &Theme{profile: p, ascii: p == termenv.Ascii, styles: map[string]style{},
		seqs: map[string]string{}, onCache: map[[2]string]string{}}
	var errs []string
	for name, spec := range defaultColors {
		st, err := parseStyle(spec)
		if err != nil {
			return nil, err
		}
		t.styles[name] = st
	}
	dim := "color245"
	if p == termenv.ANSI {
		dim = "bright-black"
	}
	dimSt, _ := parseStyle(dim)
	for _, n := range []string{cDim, cSeparator} {
		t.styles[n] = dimSt
	}
	// Explicit greys instead of the terminal default: in common dark themes
	// the default fg is ~#c0c0c0, which made seen titles (252) brighter
	// than new ones. New = bright white bold, seen = 248, one-liner = 245
	// (dim): new > seen > one-liner on any background. 16 colours: bright
	// white bold, plain text, bright black. No colours: bold new titles.
	newT, seen := "color231 bold", "color248"
	switch p {
	case termenv.ANSI:
		newT, seen = "bright-white bold", "default"
	case termenv.Ascii:
		newT, seen = "default bold", "default"
	}
	t.styles[cTitleNew], _ = parseStyle(newT)
	t.styles[cTitleSeen], _ = parseStyle(seen)
	if p == termenv.ANSI {
		// 16 colours: color236 would map to plain black; bright black is
		// the closest subtle background.
		t.styles[cCursor] = style{bg: "8", bgSet: true}
	}
	keys := make([]string, 0, len(overrides))
	for k := range overrides {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if legacyColors[k] {
			continue
		}
		if _, ok := defaultColors[k]; !ok {
			errs = append(errs, fmt.Sprintf("ui.colors.%s: unknown element", k))
			continue
		}
		st, err := parseStyle(overrides[k])
		if err != nil {
			errs = append(errs, fmt.Sprintf("ui.colors.%s: %v", k, err))
			continue
		}
		t.styles[k] = st
	}
	if len(errs) > 0 {
		return nil, fmt.Errorf("%s", strings.Join(errs, "; "))
	}
	t.g = &unicodeGlyphs
	if t.ascii {
		t.g = &asciiGlyphs
		// Without colours keep the structure visible through attributes
		// (docs/TUI.md §8).
		t.styles[cCursor] = style{reverse: true}
		t.styles[cSearch] = style{underline: true}
		t.styles[cError] = style{bold: true}
		t.styles[cTabCur] = style{bold: true, underline: true}
	}
	for name, st := range t.styles {
		t.seqs[name] = t.sgr(st)
	}
	return t, nil
}

var ansiNames = map[string]int{
	"black": 0, "red": 1, "green": 2, "yellow": 3, "blue": 4, "magenta": 5, "cyan": 6, "white": 7,
}

func parseColor(s string) (string, bool, error) {
	s = strings.ToLower(s)
	switch {
	case s == "default":
		return "", false, nil
	case strings.HasPrefix(s, "#"):
		if len(s) != 7 {
			return "", false, fmt.Errorf("bad colour %q", s)
		}
		if _, err := strconv.ParseUint(s[1:], 16, 32); err != nil {
			return "", false, fmt.Errorf("bad colour %q", s)
		}
		return s, true, nil
	case strings.HasPrefix(s, "bright-"):
		n, ok := ansiNames[strings.TrimPrefix(s, "bright-")]
		if !ok {
			return "", false, fmt.Errorf("bad colour %q", s)
		}
		return strconv.Itoa(n + 8), true, nil
	case strings.HasPrefix(s, "color"):
		n, err := strconv.Atoi(strings.TrimPrefix(s, "color"))
		if err != nil || n < 0 || n > 255 {
			return "", false, fmt.Errorf("bad colour %q", s)
		}
		return strconv.Itoa(n), true, nil
	}
	if n, ok := ansiNames[s]; ok {
		return strconv.Itoa(n), true, nil
	}
	return "", false, fmt.Errorf("bad colour %q", s)
}

func isAttr(s string) bool {
	switch strings.ToLower(s) {
	case "bold", "underline", "reverse", "italic", "blink", "normal":
		return true
	}
	return false
}

// parseStyle parses "fg [bg] [attr…]".
func parseStyle(spec string) (style, error) {
	var st style
	n := 0
	for _, f := range strings.Fields(spec) {
		if isAttr(f) {
			switch strings.ToLower(f) {
			case "bold":
				st.bold = true
			case "underline":
				st.underline = true
			case "reverse":
				st.reverse = true
			case "italic":
				st.italic = true
			case "blink":
				st.blink = true
			}
			continue
		}
		c, set, err := parseColor(f)
		if err != nil {
			return st, err
		}
		switch n {
		case 0:
			st.fg, st.fgSet = c, set
		case 1:
			st.bg, st.bgSet = c, set
		default:
			return st, fmt.Errorf("too many colours in %q", spec)
		}
		n++
	}
	return st, nil
}

func (t *Theme) sgr(st style) string {
	var parts []string
	if st.bold {
		parts = append(parts, "1")
	}
	if st.italic {
		parts = append(parts, "3")
	}
	if st.underline {
		parts = append(parts, "4")
	}
	if st.blink {
		parts = append(parts, "5")
	}
	if st.reverse {
		parts = append(parts, "7")
	}
	if !t.ascii {
		if st.fgSet {
			if c := t.profile.Color(st.fg); c != nil {
				if s := c.Sequence(false); s != "" {
					parts = append(parts, s)
				}
			}
		}
		if st.bgSet {
			if c := t.profile.Color(st.bg); c != nil {
				if s := c.Sequence(true); s != "" {
					parts = append(parts, s)
				}
			}
		}
	}
	if len(parts) == 0 {
		return ""
	}
	return "\x1b[" + strings.Join(parts, ";") + "m"
}

// S renders text in the style of element e.
func (t *Theme) S(e, text string) string {
	if text == "" {
		return ""
	}
	seq := t.seqs[e]
	if seq == "" {
		return text
	}
	return seq + text + sgrReset
}

// Seq returns the start sequence of element e.
func (t *Theme) Seq(e string) string { return t.seqs[e] }

// pairSeq is the start sequence for element e drawn over the background
// of base (cursor items keep their dim/accent/error colours).
func (t *Theme) pairSeq(e, base string) string {
	key := [2]string{e, base}
	if seq, ok := t.onCache[key]; ok {
		return seq
	}
	b, s := t.styles[base], t.styles[e]
	st := s
	st.bg, st.bgSet = b.bg, b.bgSet
	st.reverse = st.reverse || b.reverse
	if t.ascii {
		st = b
		st.bold = b.bold || s.bold
		st.underline = b.underline || s.underline
	}
	seq := t.sgr(st)
	t.onCache[key] = seq
	return seq
}

// Ascii reports whether colours are disabled.
func (t *Theme) Ascii() bool { return t.ascii }
