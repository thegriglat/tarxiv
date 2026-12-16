package tui

import (
	"fmt"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/thegriglat/tarxiv/internal/i18n"
)

var groupOrder = []i18n.Key{i18n.GroupTabs, i18n.GroupSwitch, i18n.GroupManip, i18n.GroupCursor, i18n.GroupScroll,
	i18n.GroupSearch, i18n.GroupStatus, i18n.GroupAction, i18n.GroupInput}

// helpView is generated from the keymap (docs/TUI.md §6.4).
type helpView struct {
	simpleList
	collapsed map[string]bool
	lineSec   []string // line -> section name if it is a section header
}

func newHelpView(sh *shared) *helpView {
	v := &helpView{simpleList: newSimpleList(sh), collapsed: map[string]bool{}}
	v.rebuild()
	return v
}

func (v *helpView) ID() ViewID    { return VHelp }
func (v *helpView) Init() tea.Cmd { return nil }

func sectionTitle(tr *i18n.Catalog, s string) string {
	if s == sectionGeneric {
		return tr.T(i18n.HelpGeneric)
	}
	return s
}

// hasBindings reports whether a help section has any binding; empty
// sections (feeds and queue only use the generic keys) are not shown.
func hasBindings(km *Keymap, sec string) bool {
	for _, b := range km.Bindings {
		if b.Section == sec {
			return true
		}
	}
	return false
}

// helpLines builds the help text: glyph legend, then section -> group ->
// bindings.
func helpLines(km *Keymap, collapsed map[string]bool, g *glyphSet, tr *i18n.Catalog) (lines []segs, secs []string) {
	add := func(l segs, sec string) {
		lines = append(lines, l)
		secs = append(secs, sec)
	}
	add(segs{{tr.T(i18n.HelpTitle), ""}}, "")
	// The key column is as wide as the widest key label (and the glyphs).
	keyW := 1
	for _, b := range km.Bindings {
		keyW = max(keyW, sw(keysLabel(b.Keys)))
	}
	keyCol := func(s string) string { return padLeft(s, keyW) }
	add(segs{{"", ""}}, "")
	mark := func(sec string) string {
		if collapsed[sec] {
			return "[+] "
		}
		return "[-] "
	}
	add(segs{{mark(sectionLegend) + tr.T(i18n.HelpLegend), cTitle}}, sectionLegend)
	if !collapsed[sectionLegend] {
		for _, l := range g.legend(tr) {
			add(segs{{keyCol(l[0]), cTitle}, {"  ", ""}, {l[1], cDim}}, "")
		}
	}
	for _, sec := range helpSections {
		if !hasBindings(km, sec) {
			continue
		}
		add(segs{{"", ""}}, "")
		add(segs{{mark(sec) + sectionTitle(tr, sec), cTitle}}, sec)
		if collapsed[sec] {
			continue
		}
		for _, gr := range groupOrder {
			first := true
			for _, b := range km.Bindings {
				if b.Section != sec || b.Group != gr {
					continue
				}
				if first {
					add(segs{{tr.T(gr), cDim}}, "")
					first = false
				}
				add(segs{
					{keyCol(keysLabel(b.Keys)), cTitle}, {" ", ""},
					{pad(string(b.Action), 20), cDim}, {" ", ""},
					{tr.T(b.Help), cTitle},
				}, "")
			}
		}
	}
	return lines, secs
}

// sectionLegend is the help section with the glyph legend.
const sectionLegend = "legend"

func (v *helpView) rebuild() {
	lines, secs := helpLines(v.sh.km, v.collapsed, v.sh.th.g, v.sh.tr)
	v.lineSec = secs
	sel := make([]bool, len(lines))
	for i := range sel {
		sel[i] = true
	}
	v.setLines(lines, sel)
}

func (v *helpView) Update(msg tea.Msg) (View, tea.Cmd) {
	if m, ok := msg.(actionMsg); ok {
		v.lc.apply(m.a)
	}
	return v, nil
}

func (v *helpView) enter() tea.Msg {
	if sec := v.lineSec[v.lc.cur]; sec != "" {
		v.collapsed[sec] = !v.collapsed[sec]
		v.rebuild()
	}
	return nil
}

func (v *helpView) View() string { return v.render() }

func (v *helpView) Status() StatusLine {
	s := fmt.Sprintf("[help] %d/%d", v.lc.cur+1, len(v.lines))
	return StatusLine{Left: s, Short: s}
}

func (v *helpView) Selected() (string, bool) { return "", false }
