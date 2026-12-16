package tui_test

import (
	"fmt"
	"io"
	"os"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
	"github.com/charmbracelet/x/exp/teatest"
	"github.com/thegriglat/tarxiv/internal/i18n"
	"github.com/thegriglat/tarxiv/internal/tui"
	"github.com/thegriglat/tarxiv/internal/tui/fake"
)

// testNow is the fixed clock of the fake library and the UI.
var testNow = time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)

func TestMain(m *testing.M) {
	time.Local = time.UTC // feeds/queue print local times; keep goldens stable
	os.Exit(m.Run())
}

// probe wraps the App: it counts View() lines on every render and lets the
// test read the model state from the program goroutine (no data races).
type probe struct {
	app     *tui.App
	h       int
	badView string
}

type peekMsg struct{ f func(p *probe) }

func (p *probe) Init() tea.Cmd { return p.app.Init() }

func (p *probe) Update(m tea.Msg) (tea.Model, tea.Cmd) {
	switch m := m.(type) {
	case peekMsg:
		m.f(p)
		return p, nil
	case tea.WindowSizeMsg:
		p.h = m.Height
	}
	_, cmd := p.app.Update(m)
	return p, cmd
}

func (p *probe) View() string {
	s := p.app.View()
	if p.h > 0 && s != "" && strings.Count(s, "\n")+1 != p.h && p.badView == "" {
		p.badView = fmt.Sprintf("View() has %d lines, want %d", strings.Count(s, "\n")+1, p.h)
	}
	return s
}

type harness struct {
	t    *testing.T
	tm   *teatest.TestModel
	p    *probe
	deps fake.Deps
}

type setup struct {
	opts fake.Options
	cfg  func(*tui.Config)
	w, h int
	// lang is the UI and demo-content language; the scenario tests and
	// the original goldens are Russian (default), the *_en goldens English.
	lang i18n.Lang
}

func lib10k() fake.Options {
	return fake.Options{N: 10000, Days: 30, Now: testNow, Seed: 7, NoFavoritesFeed: true, NoLaterFeed: true,
		Feeds: []fake.FeedDef{{Name: "ml", Def: "cs.LG stat.ML", LastFetch: testNow}, {Name: "rag", Def: "cs.CL cs.IR", LastFetch: testNow}}}
}

func demoLib() fake.Options { return fake.Options{Now: testNow, Seed: 1} }

func start(t *testing.T, s setup) *harness {
	t.Helper()
	if s.w == 0 {
		s.w = 120
	}
	if s.h == 0 {
		s.h = 30
	}
	if s.lang == "" {
		s.lang = i18n.RU
	}
	if s.opts.Lang == "" {
		s.opts.Lang = s.lang
	}
	deps := fake.New(s.opts)
	deps.Search.Delay = 20 * time.Millisecond
	cfg := tui.DefaultConfig()
	cfg.Profile = "ansi256" // screens are compared without escapes
	cfg.NoAnimation = true  // spinner frames stay fixed
	cfg.Now = func() time.Time { return testNow }
	cfg.Language = string(s.lang)
	if s.cfg != nil {
		s.cfg(&cfg)
	}
	app, err := tui.New(deps.Ports(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	p := &probe{app: app}
	tm := teatest.NewTestModel(t, p, teatest.WithInitialTermSize(s.w, s.h))
	h := &harness{t: t, tm: tm, p: p, deps: deps}
	t.Cleanup(func() {
		_ = tm.Quit()
	})
	return h
}

// peek runs f on the program goroutine.
func (h *harness) peek(f func(p *probe)) {
	h.t.Helper()
	done := make(chan struct{})
	h.tm.Send(peekMsg{f: func(p *probe) { f(p); close(done) }})
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		h.t.Fatal("peek timed out")
	}
}

// screen returns the current View() without escape sequences.
func (h *harness) screen() string {
	var s string
	h.peek(func(p *probe) { s = ansi.Strip(p.app.View()) })
	return s
}

// waitScreen polls until cond holds for the screen.
func (h *harness) waitScreen(what string, cond func(s string) bool) string {
	h.t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	var s string
	for time.Now().Before(deadline) {
		s = h.screen()
		if cond(s) {
			return s
		}
		time.Sleep(15 * time.Millisecond)
	}
	h.t.Fatalf("timeout waiting for %s; screen:\n%s", what, s)
	return s
}

func (h *harness) waitText(sub string) string {
	h.t.Helper()
	return h.waitScreen(fmt.Sprintf("%q", sub), func(s string) bool { return strings.Contains(s, sub) })
}

func (h *harness) waitNoText(sub string) string {
	h.t.Helper()
	return h.waitScreen(fmt.Sprintf("no %q", sub), func(s string) bool { return !strings.Contains(s, sub) })
}

func (h *harness) status() string {
	var s string
	h.peek(func(p *probe) { s = p.app.StatusLeft() })
	return s
}

func (h *harness) waitStatus(sub string) {
	h.t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	var s string
	for time.Now().Before(deadline) {
		if s = h.status(); strings.Contains(s, sub) {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	h.t.Fatalf("status %q does not contain %q", s, sub)
}

// keys sends key names: "j", "enter", "tab", "ctrl+d", " ", "end", …;
// "type:text" types text rune by rune.
func (h *harness) keys(ks ...string) {
	for _, k := range ks {
		if strings.HasPrefix(k, "type:") {
			h.tm.Type(strings.TrimPrefix(k, "type:"))
			continue
		}
		h.tm.Send(keyMsg(k))
	}
}

func keyMsg(k string) tea.KeyMsg {
	named := map[string]tea.KeyType{
		"enter": tea.KeyEnter, "tab": tea.KeyTab, "esc": tea.KeyEsc, "up": tea.KeyUp, "down": tea.KeyDown,
		"home": tea.KeyHome, "end": tea.KeyEnd, "pgdown": tea.KeyPgDown, "pgup": tea.KeyPgUp,
		"ctrl+d": tea.KeyCtrlD, "ctrl+u": tea.KeyCtrlU, "ctrl+c": tea.KeyCtrlC, " ": tea.KeySpace,
		"backspace": tea.KeyBackspace, "left": tea.KeyLeft, "right": tea.KeyRight, "shift+tab": tea.KeyShiftTab,
		"ctrl+w": tea.KeyCtrlW,
	}
	if t, ok := named[k]; ok {
		return tea.KeyMsg{Type: t}
	}
	return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(k)}
}

func (h *harness) checkViews() {
	h.t.Helper()
	h.peek(func(p *probe) {
		if p.badView != "" {
			h.t.Error(p.badView)
		}
	})
}

func hasCall(calls []string, prefix string) bool {
	for _, c := range calls {
		if strings.HasPrefix(c, prefix) {
			return true
		}
	}
	return false
}

// seenCall reports a SetStatus call that marks id seen (alone or in a
// batch: "SetStatus a,b seen").
func seenCall(calls []string, id string) bool {
	for _, c := range calls {
		ids, ok := strings.CutPrefix(c, "SetStatus ")
		if !ok || !strings.HasSuffix(ids, " seen") {
			continue
		}
		for _, x := range strings.Split(strings.TrimSuffix(ids, " seen"), ",") {
			if x == id {
				return true
			}
		}
	}
	return false
}

func (h *harness) waitSeen(id string) {
	h.t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if seenCall(h.deps.Store.Calls(), id) {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	h.t.Fatalf("%s not marked seen: %v", id, h.deps.Store.Calls())
}

func (h *harness) waitCall(get func() []string, prefix string) {
	h.t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if hasCall(get(), prefix) {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	h.t.Fatalf("no call %q in %v", prefix, get())
}

// lineAfter returns the screen line below the first line containing sub
// (the one-liner of a two-line item).
func lineAfter(screen, sub string) string {
	ls := strings.Split(screen, "\n")
	for i, l := range ls {
		if strings.Contains(l, sub) && i+1 < len(ls) {
			return ls[i+1]
		}
	}
	return ""
}

// marker returns the marker cell of an item line (" ▐∙ Title").
func marker(line string) string {
	r := []rune(line)
	if len(r) < 3 {
		return ""
	}
	return string(r[2])
}

// selected returns the paper under the cursor.
func (h *harness) selected() tui.PaperRow {
	var r tui.PaperRow
	h.peek(func(p *probe) { r, _ = p.app.Selected() })
	return r
}

// lineWith returns the first screen line containing sub.
func lineWith(screen, sub string) string {
	for _, l := range strings.Split(screen, "\n") {
		if strings.Contains(l, sub) {
			return l
		}
	}
	return ""
}

type fakePaper = fake.Paper

func readAll(r io.Reader) ([]byte, error) { return io.ReadAll(r) }

func ansiWidth(s string) int { return ansi.StringWidth(s) }

// stable waits until the screen stops changing (async loads such as the
// tab counters have settled) and returns it.
func (h *harness) stable() string {
	h.t.Helper()
	prev := h.screen()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		time.Sleep(60 * time.Millisecond)
		s := h.screen()
		if s == prev {
			return s
		}
		prev = s
	}
	h.t.Fatal("screen does not settle")
	return ""
}
