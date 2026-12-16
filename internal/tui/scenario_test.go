package tui_test

import (
	"bytes"
	"context"
	"errors"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/exp/teatest"
	"github.com/thegriglat/tarxiv/internal/model"
	"github.com/thegriglat/tarxiv/internal/pipeline"
	"github.com/thegriglat/tarxiv/internal/tui"
)

// body drops the tab bar (its separators look like the split divider).
func body(s string) string {
	_, b, _ := strings.Cut(s, "\n")
	return b
}

// head is the start of a title that is never truncated on screen.
func head(title string) string {
	r := []rune(title)
	return string(r[:min(len(r), 24)])
}

// statusN parses "[label] N/M" from the status line.
func (h *harness) statusN() int {
	m := regexp.MustCompile(`\] (\d+)/`).FindStringSubmatch(h.status())
	if m == nil {
		return -1
	}
	n, _ := strconv.Atoi(m[1])
	return n
}

// §12.1 Start.
func TestScenarioStart(t *testing.T) {
	t0 := time.Now()
	h := start(t, setup{opts: lib10k()})
	teatest.WaitFor(t, h.tm.Output(), func(b []byte) bool {
		return bytes.Contains(b, []byte("[все] 1/10000"))
	}, teatest.WithDuration(5*time.Second), teatest.WithCheckInterval(5*time.Millisecond))
	elapsed := time.Since(t0)
	limit := 300 * time.Millisecond
	if raceEnabled {
		limit *= 5 // the race detector slows generation and rendering
	}
	if elapsed > limit {
		t.Errorf("first frame with rows after %v (limit %v)", elapsed, limit)
	}
	s := h.screen()
	if !regexp.MustCompile(`(?m)^ [ ▐]∙ \S`).MatchString(s) {
		t.Errorf("no new item:\n%s", s)
	}
	if !strings.Contains(s, "Название / Кратко") || !strings.Contains(s, "── ") {
		t.Errorf("no header or day separator:\n%s", s)
	}
	h.checkViews()
}

// §12.2 Navigation.
func TestScenarioNavigation(t *testing.T) {
	h := start(t, setup{opts: lib10k()})
	h.waitStatus("[все] 1/10000")
	h.keys("j", "j", "j")
	h.waitStatus("[все] 4/10000")
	h.keys("end")
	h.waitStatus("[все] 10000/10000")
	h.keys("home")
	h.waitStatus("[все] 1/10000")
	h.keys("pgdown")
	h.waitScreen("page down", func(string) bool { return h.statusN() > 10 })
	page := h.statusN()
	h.keys("ctrl+d")
	h.waitScreen("half page", func(string) bool { return h.statusN() > page })
	h.keys("pgup", "ctrl+u", "ctrl+u")
	h.waitStatus("[все] 1/10000")
	h.checkViews()
}

func (h *harness) focus() tui.ViewID {
	var v tui.ViewID
	h.peek(func(p *probe) { v = p.app.Focused() })
	return v
}

// §12.3 Narrow screen: Enter opens the card full screen, J/K move through
// the list, Esc/q go back.
func TestScenarioPaper(t *testing.T) {
	h := start(t, setup{opts: lib10k(), w: 80})
	rows, _ := h.deps.Store.ListPapers(context.Background(), tui.PaperQuery{})
	n := 3
	h.waitStatus("[все] 1/10000")
	if s := h.screen(); strings.Contains(body(s), "│") || strings.Contains(s, "Abstract") {
		t.Fatalf("narrow: list only, no card:\n%s", s)
	}
	for i := 0; i < n; i++ {
		h.keys("j")
	}
	h.waitStatus("[все] " + strconv.Itoa(n+1) + "/10000")
	h.keys("enter")
	h.waitStatus(rows[n].ID)
	s := h.waitText("Abstract ▸")
	if strings.Contains(body(s), "│") || strings.Contains(s, "Название / Кратко") {
		t.Fatalf("paper must be full screen:\n%s", s)
	}
	if !strings.Contains(s, "Проблема") {
		t.Errorf("summary missing:\n%s", s)
	}
	h.keys("K")
	h.waitStatus(rows[n-1].ID)
	h.keys("J", "J")
	h.waitStatus(rows[n+1].ID)
	h.waitCall(h.deps.Store.Calls, "SetStatus "+rows[n+1].ID+" seen")
	h.keys("esc")
	h.waitScreen("back to the list", func(string) bool { return strings.HasPrefix(h.status(), "[все] "+strconv.Itoa(n+2)+"/") })
	h.keys("enter", "q")
	h.waitText("Название / Кратко")
	h.keys("q")
	h.tm.WaitFinished(t, teatest.WithFinalTimeout(5*time.Second))
	if !hasCall(h.deps.Pipeline.Calls(), "Stop") {
		t.Error("pipeline not stopped on exit")
	}
}

// Split (default on wide screens): the card follows the cursor without
// Enter, Enter focuses it, Esc/q return the focus, O maximises.
func TestScenarioSplit(t *testing.T) {
	h := start(t, setup{opts: lib10k(), w: 160})
	rows, _ := h.deps.Store.ListPapers(context.Background(), tui.PaperQuery{})
	h.waitStatus("[все] 1/10000")
	s := h.waitText("Abstract ▸")
	if !strings.Contains(body(s), "│") || h.focus() != tui.VMain {
		t.Fatalf("split with focus on the list expected:\n%s", s)
	}
	if !strings.Contains(s, "Название / Кратко") {
		t.Errorf("list in a split stays two-line:\n%s", s)
	}
	h.keys("j")
	h.waitScreen("card follows", func(s string) bool { return strings.Contains(s, rows[1].ID) })
	h.keys("enter")
	h.waitScreen("focus on paper", func(string) bool { return h.focus() == tui.VPaper })
	h.keys("q")
	h.waitScreen("focus back", func(string) bool { return h.focus() == tui.VMain })
	h.keys("enter", "esc")
	h.waitScreen("focus back", func(string) bool { return h.focus() == tui.VMain })
	if !strings.Contains(body(h.screen()), "│") {
		t.Error("q in the card must keep the split")
	}
	h.keys("enter", "O")
	h.waitScreen("maximised", func(s string) bool { return !strings.Contains(body(s), "│") && strings.Contains(s, "Abstract") })
	h.keys("q")
	h.waitScreen("split again", func(s string) bool { return strings.Contains(body(s), "│") })
	h.keys("q") // the list of a permanent tab: q quits
	h.tm.WaitFinished(t, teatest.WithFinalTimeout(5*time.Second))
}

// ui.split: false keeps the list alone on wide screens.
func TestScenarioNoSplit(t *testing.T) {
	h := start(t, setup{opts: lib10k(), cfg: func(c *tui.Config) { c.Split = false }})
	h.waitStatus("[все] 1/10000")
	if s := h.screen(); strings.Contains(body(s), "│") {
		t.Fatalf("no card expected:\n%s", s)
	}
	h.keys("enter")
	s := h.waitText("Abstract ▸")
	if strings.Contains(body(s), "│") {
		t.Errorf("Enter opens the card full screen:\n%s", s)
	}
}

// §12.4 Narrow fallback: below 140 columns only the list; growing the
// window brings the card back.
func TestScenarioNarrow(t *testing.T) {
	h := start(t, setup{opts: lib10k(), w: 80, h: 24})
	h.waitStatus("[все] 1/10000")
	h.keys("enter")
	s := h.waitText("Abstract ▸")
	if strings.Contains(s, "Название") || strings.Contains(body(s), "│") {
		t.Errorf("narrow: list must be hidden:\n%s", s)
	}
	h.keys("ctrl+w")
	h.waitText("Название")
	h.tm.Send(tea.WindowSizeMsg{Width: 160, Height: 24})
	h.waitScreen("both views", func(s string) bool {
		return strings.Contains(s, "Название") && strings.Contains(s, "Проблема") && strings.Contains(body(s), "│")
	})
	h.tm.Send(tea.WindowSizeMsg{Width: 120, Height: 24})
	h.waitScreen("list only", func(s string) bool {
		return !strings.Contains(body(s), "│") && strings.Contains(s, "Название")
	})
	h.checkViews()
}

// §12.6 Search.
func TestScenarioSearch(t *testing.T) {
	h := start(t, setup{opts: lib10k()})
	h.waitStatus("[все] 1/10000")
	h.keys("/", "type:chunk", "enter")
	s := h.waitText("matches 'chunk' (1 of ")
	m := regexp.MustCompile(`Line (\d+) matches 'chunk' \(1 of (\d+)\)`).FindStringSubmatch(s)
	if m == nil {
		t.Fatalf("message:\n%s", s)
	}
	h.keys("n")
	h.waitText("matches 'chunk' (2 of " + m[2] + ")")
	h.keys("N")
	h.waitText("matches 'chunk' (1 of " + m[2] + ")")
	h.keys("/", "type:zzz", "enter")
	h.waitText("No match found for 'zzz'")
}

// §12.7 Statuses with optimistic updates and rollback.
func TestScenarioStatuses(t *testing.T) {
	h := start(t, setup{opts: lib10k()})
	h.waitStatus("[все] 1/10000")
	rows, _ := h.deps.Store.ListPapers(context.Background(), tui.PaperQuery{})
	n := 0
	for rows[n].Favorite || rows[n].Status != model.StatusNew {
		n++
	}
	for i := 0; i < n; i++ {
		h.keys("j")
	}
	h.waitStatus("[все] " + strconv.Itoa(n+1) + "/")
	id, title := rows[n].ID, head(rows[n].Title)
	mark := func(s string) string { return marker(lineWith(s, title)) }
	h.keys("l")
	h.waitScreen("◷ on item", func(s string) bool { return mark(s) == "◷" })
	h.waitCall(h.deps.Store.Calls, "SetStatus "+id+" later")
	h.keys("s")
	h.waitScreen("seen: no marker", func(s string) bool { return mark(s) == " " })
	h.waitCall(h.deps.Store.Calls, "SetStatus "+id+" seen")
	h.keys("*")
	h.waitScreen("✶ on item", func(s string) bool { return mark(s) == "✶" })
	h.waitCall(h.deps.Store.Calls, "SetFavorite "+id)
	h.keys("*")
	h.waitScreen("✶ off", func(s string) bool { return mark(s) == " " })
	h.keys("S")
	h.waitText("Помечено просмотренными:")
	// Rollback on a store error.
	h.deps.Store.FailWrites(errors.New("disk full"))
	h.keys("s") // seen -> new, fails
	h.waitText("Статус не сохранён: disk full")
	h.waitScreen("rolled back", func(s string) bool { return mark(s) == " " })
}

func snapPDF(done, total int) model.Progress {
	return model.Progress{Stages: []model.StageProgress{
		{Stage: model.StageDownload, State: model.StageActive, Done: done, Total: total, Current: "x"},
		{Stage: model.StageSummarize, State: model.StageActive, Done: 7, Total: 30, Current: "y", ETA: 6 * time.Minute},
		{Stage: model.StageEmbed, State: model.StageActive, Done: 0, Total: 30},
	}}
}

// §12.8 Progress: plain text, no bars, no percentage.
func TestScenarioProgress(t *testing.T) {
	h := start(t, setup{opts: lib10k(), w: 160, cfg: func(c *tui.Config) { c.Split = false }})
	h.waitStatus("[все] 1/10000")
	if s := lineWith(h.screen(), "[все] 1/10000"); strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(s), "[все] 1/10000")) != "" {
		t.Errorf("idle pipeline must leave the right part empty: %q", s)
	}
	for i := 1; i <= 15; i++ {
		h.deps.Pipeline.Send(pipeline.Event{Snap: snapPDF(i, 30)})
	}
	s := h.waitText("⇣ 15/30  ⠋ 7/30 ~6m")
	if l := lineWith(s, "⇣ 15/30"); strings.Contains(l, "%") || strings.Contains(l, "▕") {
		t.Errorf("bars or percentage: %q", l)
	}
	h.tm.Send(tea.WindowSizeMsg{Width: 60, Height: 30})
	h.waitText("⇣ 15/30")
	snap := snapPDF(15, 30)
	snap.Stages[1] = model.StageProgress{Stage: model.StageSummarize, State: model.StageOffline, Err: "ollama"}
	h.deps.Pipeline.Send(pipeline.Event{Snap: snap})
	h.waitText("✗ ollama")
}

// §12.9 Live update of an item.
func TestScenarioLiveUpdate(t *testing.T) {
	h := start(t, setup{opts: lib10k(), cfg: func(c *tui.Config) { c.Split = false }})
	h.waitStatus("[все] 1/10000")
	rows, _ := h.deps.Store.ListPapers(context.Background(), tui.PaperQuery{})
	var r tui.PaperRow
	for _, x := range rows[:12] {
		if x.Analysis == model.JobPending {
			r = x
			break
		}
	}
	if r.ID == "" {
		t.Fatal("no pending row on screen")
	}
	s := h.screen()
	if l := lineWith(s, head(r.Title)); !strings.HasSuffix(strings.TrimRight(l, " "), "◌") {
		t.Fatalf("item is not pending: %q", l)
	}
	h.deps.Store.Mutate(r.ID, func(p *fakePaper) {
		p.Analysis, p.OneLiner, p.PDF = model.JobDone, "свежий однострочник", model.FileReady
	})
	h.deps.Pipeline.Send(pipeline.Event{Snap: snapPDF(1, 2), PaperIDs: []string{r.ID}})
	h.waitScreen("one-liner", func(s string) bool {
		return strings.Contains(lineAfter(s, head(r.Title)), "свежий однострочник")
	})
}

// §12.10 Feeds management view: Enter switches the tab.
func TestScenarioFeeds(t *testing.T) {
	h := start(t, setup{opts: lib10k()})
	h.waitStatus("[все] 1/10000")
	h.keys("f")
	h.waitStatus("[feeds] все 1/3")
	s := h.waitText("Обновлено")
	if !strings.Contains(s, "Лента") || !strings.Contains(s, "Новых") {
		t.Errorf("feeds header:\n%s", s)
	}
	h.keys("j", "enter")
	h.waitStatus("[ml] ")
	_, active := h.tabs()
	if active != 1 {
		t.Errorf("active tab %d", active)
	}
}

func (h *harness) tabs() ([]string, int) {
	var ls []string
	var cur int
	h.peek(func(p *probe) { ls, cur = p.app.Tabs() })
	return ls, cur
}

// Tabs: counters, Tab/Shift-Tab/digits, the cursor is kept per tab.
func TestScenarioTabs(t *testing.T) {
	h := start(t, setup{opts: lib10k()})
	h.waitStatus("[все] 1/10000")
	h.waitText("ml ")
	bar := h.stable()
	feeds, _ := h.deps.Store.ListFeeds(context.Background())
	for _, f := range feeds {
		label := f.Name
		if f.Kind == tui.FeedAll {
			label = "все"
		}
		want := label
		if f.New > 0 {
			want += " " + strconv.Itoa(f.New)
		}
		if first := strings.Split(bar, "\n")[0]; !strings.Contains(first, want) {
			t.Errorf("tab bar %q lacks %q", first, want)
		}
	}
	h.keys("j", "j")
	h.waitStatus("[все] 3/10000")
	h.keys("tab")
	h.waitStatus("[ml] 1/")
	h.keys("j")
	h.waitStatus("[ml] 2/")
	h.keys("tab")
	h.waitStatus("[rag] ")
	h.keys("shift+tab")
	h.waitStatus("[ml] 2/")
	h.keys("1")
	h.waitStatus("[все] 3/10000")
	h.keys("9")
	h.waitText("Нет вкладки 9")
	h.keys("tab", "tab", "tab")
	h.waitStatus("[все] 3/10000")
	h.checkViews()
}

// Showing a tab marks nothing seen: only cursor movements do (§2.4).
func TestTabSwitchKeepsNew(t *testing.T) {
	h := start(t, setup{opts: lib10k()})
	h.waitStatus("[все] 1/10000")
	h.keys("tab")
	h.waitStatus("[ml] ")
	h.keys("tab")
	h.waitStatus("[rag] ")
	h.keys("tab")
	h.waitStatus("[все] 1/10000")
	time.Sleep(100 * time.Millisecond)
	for _, c := range h.deps.Store.Calls() {
		if strings.HasPrefix(c, "SetStatus") {
			t.Errorf("tab switching marked papers: %s", c)
		}
	}
}

// Seven feeds on 80 columns: every tab stays visible (inactive labels are
// shortened, numbers kept), no scrolling markers.
func TestTabBarNarrow(t *testing.T) {
	h := start(t, setup{opts: *manyFeeds(), w: 80, h: 24})
	h.waitStatus("[все] 1/50")
	s := h.waitText("se-")
	first := strings.Split(s, "\n")[0]
	for _, want := range []string{"все 12", "✶ 7", "◷ 4", "rag", " ml ", "llm", "ai4", "se-"} {
		if !strings.Contains(first, want) {
			t.Errorf("tab bar %q lacks %q", first, want)
		}
	}
	if strings.ContainsAny(first, "‹›") {
		t.Errorf("tab bar must not scroll: %q", first)
	}
}

// Temporary tabs: many of them scroll the tab bar; q closes one.
func TestScenarioTempTabs(t *testing.T) {
	h := start(t, setup{opts: demoLib(), w: 80})
	h.waitStatus("[все] 1/50")
	for _, q := range []string{"alpha", "beta", "gamma", "delta"} {
		h.keys(":", "type:"+q, "enter")
		h.waitStatus("[:" + q + "] ")
	}
	s := h.waitText(":delta ✕")
	if first := strings.Split(s, "\n")[0]; !strings.Contains(first, "‹") {
		t.Errorf("tab bar must scroll: %q", first)
	}
	h.keys("q")
	h.waitStatus("[:gamma] ")
	ls, _ := h.tabs()
	for _, l := range ls {
		if l == ":delta" {
			t.Error("tab not closed")
		}
	}
	h.keys("1")
	h.waitStatus("[все] ")
	h.keys("q") // a permanent tab: q quits
	h.tm.WaitFinished(t, teatest.WithFinalTimeout(5*time.Second))
}

// v toggles compact rows; the header follows.
func TestScenarioCompact(t *testing.T) {
	h := start(t, setup{opts: demoLib(), cfg: func(c *tui.Config) { c.Split = false }})
	h.waitStatus("[все] 1/50")
	rows, _ := h.deps.Store.ListPapers(context.Background(), tui.PaperQuery{})
	s := h.waitText("Название / Кратко")
	if !strings.Contains(lineAfter(s, head(rows[0].Title)), rows[0].OneLiner) {
		t.Fatalf("two-line item expected:\n%s", s)
	}
	h.keys("v")
	s = h.waitNoText("Название / Кратко")
	if strings.Contains(s, rows[0].OneLiner) || !strings.Contains(s, "Название") {
		t.Errorf("compact mode:\n%s", s)
	}
	h.keys("j")
	h.waitStatus("[все] 2/50")
	h.keys("v")
	h.waitText("Название / Кратко")
	h.checkViews()
}

// Collapsed sections of the paper view.
func TestScenarioSections(t *testing.T) {
	h := start(t, setup{opts: demoLib(), w: 120, h: 48})
	h.waitStatus("[все] 1/50")
	h.keys("enter")
	s := h.waitText("Abstract ▸")
	if strings.Contains(s, "Existing approaches") || strings.Contains(s, "1 Section 1") {
		t.Fatalf("sections must start collapsed:\n%s", s)
	}
	h.keys("e")
	h.waitText("Existing approaches")
	h.waitText("Abstract ▾")
	h.keys("t")
	h.waitText("1 Section 1")
	h.keys("e", "t")
	h.waitNoText("Existing approaches")
	h.keys("enter") // progressive: abstract, text, collapse
	h.waitText("Abstract ▾")
	h.keys("enter")
	h.waitText("Текст (")
	h.waitScreen("text open", func(s string) bool { return strings.Contains(s, "▾") && strings.Contains(s, "Section") })
	h.keys("enter")
	h.waitNoText("▾")
}

// §12.11 Tags.
func TestScenarioTags(t *testing.T) {
	h := start(t, setup{opts: lib10k()})
	h.waitStatus("[все] 1/10000")
	h.keys("T")
	h.waitText("── Предложенные")
	first := strings.Fields(strings.TrimPrefix(h.status(), "[tags] "))[0]
	h.keys("A")
	h.waitCall(h.deps.Store.Calls, "AcceptTag "+first)
	h.waitText("Тег «" + first + "» принят:")
	// The cursor is now on the next suggested tag: merge it into rag.
	h.waitScreen("reloaded", func(string) bool { return !strings.Contains(h.status(), "[tags] "+first+" ") })
	next := strings.Fields(strings.TrimPrefix(h.status(), "[tags] "))[0]
	h.keys("e")
	h.waitText("Переименовать «" + next + "» в: ")
	h.keys("type:rag", "enter")
	h.waitText("Слить «" + next + "»")
	h.keys("y")
	h.waitCall(h.deps.Store.Calls, "RenameTag "+next+" rag")
	h.waitText("«" + next + "» → «rag»: затронуто")
	h.keys("e", "type:Bad_Name", "enter")
	h.waitText("Тег должен быть в kebab-case")
	// Enter on a tag opens a temporary tab.
	h.keys("j", "enter")
	h.waitScreen("tag tab", func(string) bool { return strings.HasPrefix(h.status(), "[#") })
	h.keys("q")
	h.waitStatus("[все] ")
}

// §12.12 Queue.
func TestScenarioQueue(t *testing.T) {
	h := start(t, setup{opts: lib10k()})
	h.waitStatus("[все] 1/10000")
	jobs, _ := h.deps.Store.Jobs(context.Background())
	var failed tui.JobRow
	for _, j := range jobs {
		if j.State == model.JobFailed {
			failed = j
			break
		}
	}
	h.keys("p")
	h.waitText("── PDF")
	h.keys("/", "type:"+failed.Err, "enter")
	h.waitStatus("[queue] " + string(failed.Stage) + " " + failed.PaperID)
	h.keys("r")
	h.waitCall(h.deps.Pipeline.Calls, "Retry "+strconv.FormatInt(failed.ID, 10))
}

// §12.13 RAG in a temporary tab.
func TestScenarioRAG(t *testing.T) {
	h := start(t, setup{opts: lib10k()})
	h.deps.Search.Delay = 300 * time.Millisecond
	h.waitStatus("[все] 1/10000")
	h.keys("?", "type:late chunking", "enter")
	s := h.waitText("[1] ")
	if !strings.Contains(s, "думает") {
		t.Errorf("list must appear before the first chunk:\n%s", s)
	}
	if !strings.Contains(strings.Split(s, "\n")[0], "?late chunking ✕") {
		t.Errorf("no temporary tab:\n%s", s)
	}
	h.waitText("[answer] tarxiv-ask · 10 сводок")
	s = h.screen()
	if !regexp.MustCompile(`│.*\[1\]`).MatchString(body(s)) {
		t.Errorf("answer without [1]:\n%s", s)
	}
	h.keys("ctrl+w", "2")
	h.waitText("[?late chunking] 2/10")
	h.keys("q", "q")
	h.waitStatus("[все] 1/10000")
}

// §12.14 arXiv in a temporary tab; W saves it as a feed.
func TestScenarioArxiv(t *testing.T) {
	h := start(t, setup{opts: lib10k()})
	h.waitStatus("[все] 1/10000")
	h.keys(":", `type:abs:"late chunking"`, "enter")
	h.waitStatus(`[:abs:"late chunking"] `)
	h.waitText("arXiv: загружено 50 из 214")
	h.keys("j")
	h.waitStatus("2/214")
	r := h.selected()
	if r.InLibrary {
		t.Fatalf("row 2 must be outside the library: %+v", r)
	}
	h.keys("+")
	h.waitCall(h.deps.Pipeline.Calls, "AddPaper "+r.ID)
	h.waitScreen("new marker on the added item", func(s string) bool { return marker(lineWith(s, head(r.Title))) == "∙" })
	h.keys("+")
	h.waitText("Уже в библиотеке")
	h.keys("W")
	h.waitText("Имя ленты: ")
	h.keys("type:late-chunk", "enter")
	h.waitCall(h.deps.Env.Calls, `SaveFeed late-chunk abs:"late chunking"`)
	h.waitText("Лента «late-chunk» сохранена в config.yml; R — загрузить")
	h.waitScreen("permanent tab", func(string) bool {
		ls, _ := h.tabs()
		for _, l := range ls {
			if l == "late-chunk" {
				return true
			}
		}
		return false
	})
}

// §12.15 NO_COLOR.
func TestScenarioNoColor(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	h := start(t, setup{opts: lib10k(), cfg: func(c *tui.Config) { c.Profile = "ansi256" }})
	h.waitStatus("[все] 1/10000")
	h.deps.Pipeline.Send(pipeline.Event{Snap: snapPDF(3, 30)})
	h.waitText("v 3/30")
	h.keys("q")
	h.tm.WaitFinished(t, teatest.WithFinalTimeout(5*time.Second))
	out := h.tm.FinalOutput(t)
	b, _ := readAll(out)
	sgr := regexp.MustCompile(`\x1b\[([0-9;]*)m`)
	reverse := false
	for _, m := range sgr.FindAllSubmatch(b, -1) {
		params := strings.Split(string(m[1]), ";")
		for i, p := range params {
			n, _ := strconv.Atoi(p)
			switch {
			case n >= 30 && n <= 37, n >= 90 && n <= 97, n >= 40 && n <= 47, n >= 100 && n <= 107:
				t.Fatalf("colour SGR %q in NO_COLOR output", m[0])
			case (n == 38 || n == 48) && i+1 < len(params) && params[i+1] == "5":
				t.Fatalf("256-colour SGR %q in NO_COLOR output", m[0])
			case n == 7:
				reverse = true
			}
		}
	}
	if !reverse {
		t.Error("no reverse attribute for the cursor")
	}
}

// §12.16 Help.
func TestScenarioHelp(t *testing.T) {
	h := start(t, setup{opts: lib10k(), w: 120, h: 50})
	h.waitStatus("[все] 1/10000")
	h.keys("h")
	s := h.waitText("Клавиши tarxiv:")
	for _, want := range []string{"[-] символы", "◌  в очереди", "[-] общие", "Вкладки", "tab-next", "move-down"} {
		if !strings.Contains(s, want) {
			t.Errorf("help lacks %q", want)
		}
	}
	h.waitStatus("[help] 1/")
	h.keys("j", "j", "enter") // collapse the legend
	h.waitText("[+] символы")
}

// Too small terminal.
func TestTooSmall(t *testing.T) {
	h := start(t, setup{opts: demoLib(), w: 40, h: 8})
	h.waitText("Окно слишком маленькое (нужно ≥ 50×10)")
	h.keys("j", "Q")
	h.tm.WaitFinished(t, teatest.WithFinalTimeout(5*time.Second))
}

// Day separators: always shown, the cursor skips them and "N/M" ignores them.
func TestDaySeparators(t *testing.T) {
	h := start(t, setup{opts: demoLib()})
	h.waitText("── ср 16 дек ──")
	h.waitStatus("[все] 1/50")
	for i := 0; i < 12; i++ {
		h.keys("j")
	}
	h.waitStatus("[все] 13/50")
	h.waitText("── вт 15 дек ──")
}

// Hide seen (H) and the empty "all seen" state.
func TestHideSeen(t *testing.T) {
	h := start(t, setup{opts: demoLib()})
	h.waitStatus("[все] 1/50")
	h.keys("H")
	h.waitStatus("скрыто просмотренных: ")
	h.keys("H")
	h.waitScreen("shown", func(string) bool { return !strings.Contains(h.status(), "скрыто") })
}

// Enter in the RAG list opens the paper over the answer; q returns it.
func TestRAGPaperAndBack(t *testing.T) {
	h := start(t, setup{opts: demoLib()})
	h.waitStatus("[все] 1/50")
	h.keys("?", "type:chunk", "enter")
	h.waitText("[answer] tarxiv-ask · 10 сводок")
	h.keys("enter")
	h.waitText("Abstract ▸")
	h.keys("q")
	h.waitText("[answer] tarxiv-ask")
	h.keys("enter")
	h.waitText("Abstract ▸")
	h.keys("<")
	h.waitText("[answer] tarxiv-ask")
}

// Every frame is exactly W×H cells: no line wraps or scrolls the terminal
// (a too wide line would shift the whole screen in tmux).
func TestFrameSize(t *testing.T) {
	for _, w := range []int{80, 120, 160, 190} {
		h := start(t, setup{opts: demoLib(), w: w, h: 50})
		h.waitStatus("[все] 1/50")
		for _, k := range [][]string{nil, {"enter"}, {"q", "f"}, {"T"}, {"p"}, {"h"}} {
			h.keys(k...)
			time.Sleep(50 * time.Millisecond)
			for i, l := range strings.Split(h.screen(), "\n") {
				if sw := ansiWidth(l); sw != w {
					t.Errorf("w=%d keys=%v line %d has %d cells: %q", w, k, i, sw, l)
				}
			}
		}
		h.checkViews()
	}
}

// §10.3 performance targets (checked with a 5x margin; skipped under -race).
func TestPerformance(t *testing.T) {
	if raceEnabled || testing.Short() {
		t.Skip("timing test")
	}
	h := start(t, setup{opts: lib10k(), w: 160, h: 50})
	h.waitStatus("[все] 1/10000")
	var view, key time.Duration
	h.peek(func(p *probe) {
		t0 := time.Now()
		for i := 0; i < 20; i++ {
			p.app.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'j'}})
		}
		key = time.Since(t0) / 20
		t0 = time.Now()
		for i := 0; i < 20; i++ {
			p.app.Update(tea.KeyMsg{Type: tea.KeyPgDown})
			_ = p.app.View()
		}
		view = time.Since(t0) / 20
	})
	t.Logf("navigation key %v, PgDn+View %v", key, view)
	if key > 10*time.Millisecond {
		t.Errorf("navigation key takes %v (target < 2ms)", key)
	}
	if view > 20*time.Millisecond {
		t.Errorf("View() takes %v (target < 4ms)", view)
	}
}

// allNew reads the "all" counter of the tab bar.
func allNew(screen string) int {
	m := regexp.MustCompile(`все (\d+)`).FindStringSubmatch(strings.Split(screen, "\n")[0])
	if m == nil {
		return 0
	}
	n, _ := strconv.Atoi(m[1])
	return n
}

// Seen = the cursor moved onto the row: no Enter, no delay; the initial
// position counts once the user moves on; s brings a paper back.
func TestSeenOnCursor(t *testing.T) {
	h := start(t, setup{opts: lib10k(), cfg: func(c *tui.Config) { c.Split = false }})
	rows, _ := h.deps.Store.ListPapers(context.Background(), tui.PaperQuery{})
	h.waitStatus("[все] 1/10000")
	if rows[0].Status != model.StatusNew {
		t.Fatal("the first row of the fixture must be new")
	}
	n := 1
	for rows[n].Status != model.StatusNew {
		n++
	}
	before := allNew(h.waitText("все "))
	time.Sleep(100 * time.Millisecond)
	if hasCall(h.deps.Store.Calls(), "SetStatus") {
		t.Fatal("the initial cursor position must not mark the paper seen")
	}
	for i := 0; i < n; i++ {
		h.keys("j")
	}
	h.waitSeen(rows[n].ID)
	if !seenCall(h.deps.Store.Calls(), rows[0].ID) {
		t.Error("moving on marks the initial row seen")
	}
	title := head(rows[n].Title)
	h.waitScreen("dim marker gone", func(s string) bool { return marker(lineWith(s, title)) == " " })
	h.waitScreen("tab counter decreased", func(s string) bool { return allNew(s) < before })
	h.keys("s")
	h.waitScreen("new again", func(s string) bool { return marker(lineWith(s, title)) == "∙" })
	h.waitText("снова новая")
	h.waitCall(h.deps.Store.Calls, "SetStatus "+rows[n].ID+" new")
	time.Sleep(100 * time.Millisecond)
	if marker(lineWith(h.screen(), title)) != "∙" {
		t.Error("s must not be undone by the cursor rule")
	}
}

// Space: the next new paper of the tab, then the next tab with new papers,
// then a message when nothing is left.
func TestNextNew(t *testing.T) {
	h := start(t, setup{opts: demoLib(), w: 160})
	h.waitStatus("[все] 1/50")
	all, _ := h.deps.Store.ListPapers(context.Background(), tui.PaperQuery{})
	var newIdx []int
	for i, r := range all {
		if r.InLibrary && r.Status == model.StatusNew {
			newIdx = append(newIdx, i)
		}
	}
	if len(newIdx) < 3 || newIdx[0] != 0 {
		t.Fatalf("fixture: new rows %v", newIdx)
	}
	h.keys(" ")
	h.waitStatus("[все] " + strconv.Itoa(newIdx[1]+1) + "/50")
	h.waitSeen(all[newIdx[1]].ID)
	if !seenCall(h.deps.Store.Calls(), all[0].ID) {
		t.Error("Space marks the left initial row seen")
	}
	// Drain "all" with Space: then every feed is drained too.
	for i := 2; i < len(newIdx); i++ {
		h.keys(" ")
		h.waitStatus("[все] " + strconv.Itoa(newIdx[i]+1) + "/50")
	}
	h.waitScreen("counters updated", func(s string) bool { return allNew(s) == 0 })
	h.keys(" ")
	h.waitText("Новых статей нет")
}

// Space at the end of a tab goes to the next tab with new papers.
func TestNextNewNextTab(t *testing.T) {
	h := start(t, setup{opts: demoLib(), w: 160})
	h.waitStatus("[все] 1/50")
	labels, _ := h.tabs()
	ml := -1
	for i, l := range labels {
		if l == "ml" {
			ml = i
		}
	}
	if ml < 0 || ml > 8 {
		t.Fatalf("tabs %v", labels)
	}
	h.keys(strconv.Itoa(ml + 1))
	h.waitScreen("ml loaded", func(string) bool { return strings.HasPrefix(h.status(), "[ml] ") && h.statusN() > 0 })
	rows, _ := h.deps.Store.ListPapers(context.Background(), tui.PaperQuery{Feed: "ml"})
	fresh := 0
	for _, r := range rows {
		if r.Status == model.StatusNew {
			fresh++
		}
	}
	for i := 1; i < fresh; i++ {
		n := h.statusN()
		h.keys(" ")
		h.waitScreen("next new in ml", func(string) bool { return h.statusN() > n })
	}
	h.keys(" ")
	h.waitText("Новые статьи: вкладка")
	if _, cur := h.tabs(); cur == ml {
		t.Errorf("still on ml: %s", h.status())
	}
}

// Refresh: new papers appear without moving the cursor's paper on screen;
// the bottom line reports them.
func TestRefreshAnchor(t *testing.T) {
	h := start(t, setup{opts: lib10k(), cfg: func(c *tui.Config) { c.Split = false }})
	h.waitStatus("[все] 1/10000")
	for i := 0; i < 5; i++ {
		h.keys("j")
	}
	h.waitStatus("[все] 6/10000")
	id := h.selected().ID
	rowOf := func(s string) int {
		for i, l := range strings.Split(s, "\n") {
			if strings.Contains(l, "▐") && !strings.Contains(l, "──") {
				return i
			}
		}
		return -1
	}
	y := rowOf(h.screen())
	h.keys("R")
	h.waitCall(h.deps.Pipeline.Calls, "Refetch")
	active := snapPDF(0, 0)
	active.Stages = []model.StageProgress{{Stage: model.StageFetch, State: model.StageActive, Done: 1, Total: 2}}
	h.deps.Pipeline.Send(pipeline.Event{Snap: active})
	h.waitText("⟳ 1/2")
	added := h.deps.Store.AddNew(7)
	done := model.Progress{Stages: []model.StageProgress{{Stage: model.StageFetch, State: model.StageIdle, LastOK: testNow.Add(time.Minute)}}}
	h.deps.Pipeline.Send(pipeline.Event{Snap: done})
	h.waitText("+7 новых")
	h.waitStatus("[все] 13/10007")
	if got := h.selected().ID; got != id {
		t.Errorf("cursor moved to %s, want %s", got, id)
	}
	if got := rowOf(h.screen()); got != y {
		t.Errorf("cursor row %d on screen, want %d", got, y)
	}
	h.keys("home")
	h.waitStatus("[все] 1/10007")
	if h.selected().ID != added[len(added)-1] {
		t.Errorf("new papers must be on top: %s", h.selected().ID)
	}
}

// The refresh timer calls Refetch while the TUI is open.
func TestAutoRefresh(t *testing.T) {
	h := start(t, setup{opts: demoLib(), cfg: func(c *tui.Config) { c.RefreshInterval = 30 * time.Millisecond }})
	h.waitStatus("[все] 1/50")
	h.waitScreen("two refetches", func(string) bool {
		n := 0
		for _, c := range h.deps.Pipeline.Calls() {
			if strings.HasPrefix(c, "Refetch") {
				n++
			}
		}
		return n >= 2
	})
}

// The morning flow with arrow keys only: move, switch tabs, read the
// card, come back; every view answers to arrows, PgUp/PgDn, Home/End,
// Enter and Esc; the prompt recalls history with ↑.
func TestArrowFlow(t *testing.T) {
	h := start(t, setup{opts: lib10k(), w: 160, h: 40})
	rows, _ := h.deps.Store.ListPapers(context.Background(), tui.PaperQuery{})
	h.waitStatus("[все] 1/10000")
	h.keys("down", "down")
	h.waitStatus("[все] 3/10000")
	h.waitScreen("card follows", func(s string) bool { return strings.Contains(s, rows[2].ID) })
	h.keys("up")
	h.waitStatus("[все] 2/10000")
	h.keys("right")
	h.waitStatus("[ml] 1/")
	h.keys("down")
	h.waitStatus("[ml] 2/")
	h.keys("left")
	h.waitStatus("[все] 2/10000")
	h.keys("pgdown")
	h.waitScreen("page down", func(string) bool { return h.statusN() > 2 })
	h.keys("end")
	h.waitStatus("[все] 10000/10000")
	h.keys("home")
	h.waitStatus("[все] 1/10000")
	// The card: Enter focuses it, ↓/PgDn scroll it, Esc gives the focus back.
	h.keys("enter")
	h.waitScreen("card focused", func(string) bool { return h.focus() == tui.VPaper })
	h.keys("down", "pgdown", "home")
	time.Sleep(50 * time.Millisecond)
	if h.focus() != tui.VPaper || !strings.HasPrefix(h.status(), "[все] 1/10000") {
		t.Errorf("arrows in the card must scroll it: focus %s, status %q", h.focus(), h.status())
	}
	h.keys("esc")
	h.waitScreen("list focused", func(string) bool { return h.focus() == tui.VMain })
	// Every other view: arrows, Enter, Esc back to the list.
	for _, v := range []struct{ key, status string }{{"f", "[feeds] "}, {"T", "[tags] "}, {"p", "[queue] "}, {"h", "[help] "}} {
		h.keys(v.key)
		h.waitStatus(v.status)
		h.keys("down", "down", "up", "pgdown", "pgup", "end", "home")
		h.waitStatus(v.status)
		h.keys("esc")
		h.waitStatus("[все] ")
	}
	// Temporary tabs answer to arrows too; ↑ in the prompt recalls history.
	h.keys(":", "type:late chunking", "enter")
	h.waitStatus("[:late chunking] ")
	h.waitText("загружено")
	h.keys("down")
	h.waitStatus("[:late chunking] 2/")
	h.keys("left")
	h.waitStatus("[rag] ")
	h.keys("right")
	h.waitStatus("[:late chunking] 2/")
	h.keys(":", "up")
	h.waitText(":late chunking")
	h.keys("esc", "?", "type:chunk", "enter")
	h.waitText("[answer] tarxiv-ask · 10 сводок")
	h.keys("down")
	h.waitText("[?chunk] 2/10")
	h.keys("enter") // paper over the answer
	h.waitText("Abstract ")
	h.keys("esc")
	h.waitText("[answer] tarxiv-ask")
}
