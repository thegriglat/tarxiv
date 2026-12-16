package tui

import "github.com/thegriglat/tarxiv/internal/i18n"

// The glyph vocabulary (docs/TUI.md §8.1) is the single source of every
// state symbol in the UI. All glyphs are one cell wide and not East-Asian
// ambiguous, so columns stay aligned in any terminal; the NO_COLOR theme
// uses plain ASCII.
type glyphSet struct {
	New, Fav, Later        string // paper state
	Busy, NoPDF, Failed    string // PDF / text (Failed is shared by all errors)
	Queued, Done, Paused   string // jobs and analysis
	Embed, Fetch           string // status line stages (PDF uses Busy, LLM the spinner)
	Accepted, Alias, Never string // tags (Accepted = ✓), feeds never fetched
	Bar, Close             string // cursor bar, close mark of temporary tabs
	Spinner                []string
}

var unicodeGlyphs = glyphSet{
	New: "∙", Fav: "✶", Later: "◷",
	Busy: "⇣", NoPDF: "◦", Failed: "✗",
	Queued: "◌", Done: "✓", Paused: "⋯",
	Embed: "⋄", Fetch: "⟳",
	Accepted: "✓", Alias: "↪", Never: "◌",
	Bar: "▐", Close: "✕",
	Spinner: []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"},
}

var asciiGlyphs = glyphSet{
	New: "N", Fav: "*", Later: "L",
	Busy: "v", NoPDF: "o", Failed: "x",
	Queued: ".", Done: "+", Paused: "=",
	Embed: "e", Fetch: "^",
	Accepted: "+", Alias: ">", Never: "?",
	Bar: ">", Close: "x",
	Spinner: []string{"~"},
}

// spin returns the spinner frame n.
func (g *glyphSet) spin(n int) string { return g.Spinner[n%len(g.Spinner)] }

// all lists every glyph (tests check their width).
func (g *glyphSet) all() []string {
	out := []string{g.New, g.Fav, g.Later, g.Busy, g.NoPDF, g.Failed, g.Queued, g.Done, g.Paused,
		g.Embed, g.Fetch, g.Accepted, g.Alias, g.Never, g.Bar, g.Close}
	return append(out, g.Spinner...)
}

// legend is the glyph legend of the help view and docs/TUI.md.
func (g *glyphSet) legend(tr *i18n.Catalog) [][2]string {
	return [][2]string{
		{g.New, tr.T(i18n.LegNew)},
		{g.Fav, tr.T(i18n.LegFav)},
		{g.Later, tr.T(i18n.LegLater)},
		{g.Busy, tr.T(i18n.LegBusy)},
		{g.NoPDF, tr.T(i18n.LegNoPDF)},
		{g.Queued, tr.T(i18n.LegQueued)},
		{g.spin(0), tr.T(i18n.LegRunning)},
		{g.Done, tr.T(i18n.LegDone)},
		{g.Failed, tr.T(i18n.LegFailed)},
		{g.Paused, tr.T(i18n.LegPaused)},
		{g.Embed, tr.T(i18n.LegEmbed)},
		{g.Fetch, tr.T(i18n.LegFetch)},
		{g.Alias, tr.T(i18n.LegAlias)},
		{g.Never, tr.T(i18n.LegNever)},
	}
}
