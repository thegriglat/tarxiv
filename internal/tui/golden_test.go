package tui_test

import (
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/thegriglat/tarxiv/internal/i18n"
	"github.com/thegriglat/tarxiv/internal/tui"
	"github.com/thegriglat/tarxiv/internal/tui/fake"
)

// manyFeeds is the demo library with the seven feeds of a real config: on
// 80 columns the tab bar shortens inactive labels instead of scrolling.
func manyFeeds() *fake.Options {
	o := demoLib()
	for _, n := range []string{"rag", "ml", "llm-agents", "ai4code", "llm-systems", "llm-security", "se-pl"} {
		o.Feeds = append(o.Feeds, fake.FeedDef{Name: n, Def: "cs.AI", LastFetch: testNow})
	}
	return &o
}

// updating reports whether -update was given (the flag is registered by
// teatest's golden package).
func updating() bool {
	f := flag.Lookup("update")
	return f != nil && f.Value.String() == "true"
}

// golden compares the screen with testdata/name.golden.
func golden(t *testing.T, name, screen string) {
	t.Helper()
	path := filepath.Join("testdata", name+".golden")
	if updating() {
		if err := os.MkdirAll("testdata", 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(screen), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("%v (run go test -update)", err)
	}
	if string(want) != screen {
		t.Errorf("%s differs from golden:\n--- got\n%s\n--- want\n%s", name, screen, want)
	}
}

func TestGoldenScreens(t *testing.T) {
	type tc struct {
		name  string
		w, h  int
		cfg   func(*tui.Config)
		opts  *fake.Options
		keys  []string
		ready string    // text that must be on screen before the capture
		lang  i18n.Lang // default ru (the original set); *_en cases are English
	}
	nosplit := func(c *tui.Config) { c.Split = false }
	cases := []tc{
		{name: "main_160", w: 160, h: 30, ready: "Abstract ▸"},
		{name: "main_120", w: 120, h: 30, ready: "[все] 1/50"},
		{name: "card_120", w: 120, h: 30, keys: []string{"enter"}, ready: "Abstract ▸"},
		{name: "main_80x24_tabs", w: 80, h: 24, opts: manyFeeds(), keys: []string{"4", "right"}, ready: "[ml] "},
		{name: "later_160", w: 160, h: 16, keys: []string{"3"}, ready: "[◷] 1/"},
		{name: "main_80", w: 80, h: 24, ready: "[все] 1/50"},
		{name: "main_60", w: 60, h: 24, ready: "[все] 1/50"},
		{name: "nosplit_120", w: 120, h: 24, cfg: nosplit, ready: "[все] 1/50"},
		{name: "compact_120", w: 120, h: 24, keys: []string{"v"}, ready: "Компактный режим"},
		{name: "card_160", w: 160, h: 30, keys: []string{"j", "enter"}, ready: "[все] 2/50 · "},
		{name: "paper_80", w: 80, h: 30, keys: []string{"enter"}, ready: "Abstract ▸"},
		{name: "paper_open_120", w: 120, h: 40, cfg: nosplit, keys: []string{"enter", "e"}, ready: "Abstract ▾"},
		{name: "feeds_120", w: 120, h: 10, keys: []string{"f"}, ready: "nlp-ru"},
		{name: "tags_120", w: 120, h: 24, keys: []string{"T"}, ready: "── Принятые"},
		{name: "queue_120", w: 120, h: 30, keys: []string{"p"}, ready: "── LLM"},
		{name: "help_80", w: 80, h: 30, keys: []string{"h"}, ready: "Клавиши tarxiv"},
		{name: "rag_120", w: 120, h: 16, keys: []string{"?", "type:late chunking", "enter"}, ready: "[answer] tarxiv-ask · 10"},
		{name: "arxiv_120", w: 120, h: 16, keys: []string{":", `type:abs:"late chunking"`, "enter"}, ready: "загружено 50 из 214"},

		// English UI (ui.language: en) with English demo content.
		{name: "main_160_en", w: 160, h: 30, ready: "Abstract ▸", lang: i18n.EN},
		{name: "card_120_en", w: 120, h: 30, keys: []string{"enter"}, ready: "Abstract ▸", lang: i18n.EN},
		{name: "help_80_en", w: 80, h: 30, keys: []string{"h"}, ready: "tarxiv keys", lang: i18n.EN},
		{name: "main_80_en", w: 80, h: 24, ready: "[all] 1/50", lang: i18n.EN},
		{name: "tags_120_en", w: 120, h: 24, keys: []string{"T"}, ready: "── Accepted", lang: i18n.EN},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			opts := demoLib()
			if c.opts != nil {
				opts = *c.opts
			}
			h := start(t, setup{opts: opts, w: c.w, h: c.h, cfg: c.cfg, lang: c.lang})
			if c.lang == i18n.EN {
				h.waitStatus("[all] 1/50")
			} else {
				h.waitStatus("[все] 1/50")
			}
			h.keys(c.keys...)
			h.waitText(c.ready)
			s := h.stable()
			for _, l := range strings.Split(s, "\n") {
				if w := ansiWidth(l); w != c.w {
					t.Errorf("line of %d cells, want %d: %q", w, c.w, l)
				}
			}
			golden(t, c.name, s)
			h.checkViews()
		})
	}
}
