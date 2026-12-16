package tui

import (
	"time"

	"github.com/thegriglat/tarxiv/internal/config"
)

// Config are the UI settings. config.UI does not (yet) carry every knob of
// docs/TUI.md, so the TUI has its own struct; FromConfig fills it from the
// application config.
type Config struct {
	// DaySeparators is kept for compatibility: day separator rows are
	// always shown in date-ordered lists now.
	DaySeparators bool // ui.day_separators
	// Split keeps the paper card next to the list on screens at least 140
	// columns wide (ui.split); default true. The card follows the cursor.
	Split      bool
	HideSeen   bool    // ui.hide_seen
	SplitRatio float64 // ui.split_ratio: the list's share, default 0.55
	// RefreshInterval re-fetches all feeds while the TUI is open
	// (fetch.refresh_interval); default 1h, 0 disables.
	RefreshInterval time.Duration
	Colors          map[string]string
	// NoColor disables colours (also enabled by a non-empty NO_COLOR or
	// Colors["*"] == "none").
	NoColor bool
	// Profile forces the colour profile: "" (auto), "ascii", "ansi",
	// "ansi256", "truecolor".
	Profile     string
	Keys        map[string][]string // action -> keys overrides (ui.keys)
	HistoryPath string              // prompt history; "" = not persisted
	Categories  []string            // Tab completion for ":"
	RAGAnswer   bool                // rag.answer
	AskModel    string              // name shown in the answer view
	FeedDays    int                 // fetch.initial_days, for the empty-feed text
	// NoAnimation stops spinner ticks (tests: spinner frames stay fixed).
	NoAnimation bool
	// Now is the clock (tests); nil = time.Now.
	Now func() time.Time
	// Language is the UI language (ui.language): "en" (default) or "ru".
	// It is independent of the summary language.
	Language string
}

// DefaultConfig returns the defaults of docs/TUI.md.
func DefaultConfig() Config {
	return Config{
		Split:           true,
		SplitRatio:      0.55,
		RefreshInterval: time.Hour,
		RAGAnswer:       true,
		AskModel:        "tarxiv-ask",
		FeedDays:        3,
	}
}

// FromConfig derives the UI settings from the application config.
// historyPath is usually filepath.Join(paths.StateDir, "history.json").
func FromConfig(c config.Config, historyPath string) Config {
	u := DefaultConfig()
	u.DaySeparators = c.UI.DaySeparators
	u.HideSeen = c.UI.HideSeen
	if c.UI.Split != nil {
		u.Split = *c.UI.Split
	}
	if c.Fetch.RefreshInterval != nil {
		u.RefreshInterval = *c.Fetch.RefreshInterval
	}
	u.Language = c.UI.Language
	u.HistoryPath = historyPath
	u.RAGAnswer = c.RAG.Answer
	if c.Ollama.AskModel != "" {
		u.AskModel = c.Ollama.AskModel
	}
	if c.Fetch.InitialDays > 0 {
		u.FeedDays = c.Fetch.InitialDays
	}
	seen := map[string]bool{}
	for _, f := range c.Feeds {
		for _, cat := range f.Categories {
			if !seen[cat] {
				seen[cat] = true
				u.Categories = append(u.Categories, cat)
			}
		}
	}
	return u
}

func (c *Config) normalize() {
	if c.SplitRatio <= 0.1 || c.SplitRatio >= 0.9 {
		c.SplitRatio = 0.55
	}
	if c.RefreshInterval < 0 {
		c.RefreshInterval = 0
	}
	if c.AskModel == "" {
		c.AskModel = "tarxiv-ask"
	}
	if c.FeedDays <= 0 {
		c.FeedDays = 3
	}
	if c.Now == nil {
		c.Now = time.Now
	}
}
