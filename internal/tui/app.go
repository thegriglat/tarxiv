package tui

import (
	"context"
	"fmt"
	"os"
	"sort"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/muesli/termenv"
	"github.com/thegriglat/tarxiv/internal/i18n"
	"github.com/thegriglat/tarxiv/internal/model"
	"github.com/thegriglat/tarxiv/internal/pipeline"
)

// App is the root Bubble Tea model: layout, view history, prompt line and
// key dispatch (docs/TUI.md §10).
type App struct {
	sh     *shared
	cancel context.CancelFunc

	w, h int
	disp Display
	hist []Display

	tabs   []*tab
	cur    int
	feedsV *feedsView
	tagsV  *tagsView
	queueV *queueView
	helpV  *helpView
	views  map[int]View

	prompt *prompt
	msg    messageLine
	op     string

	lastSearch string

	followSeq     int
	followPending bool
	// baseTotal is the number of papers in "all" at the first feeds load
	// and at the last fetch report (+N new); -1 before the first load.
	baseTotal int
	// manualRefresh: R was pressed, the next fetch report is always shown.
	manualRefresh bool
	// moved: the key being handled is a cursor movement; only movements
	// mark papers seen (docs/TUI.md §2.4).
	moved bool

	askCtx    context.Context
	askCancel context.CancelFunc
	askReq    int

	spinning bool
	clocking bool

	stageStart  map[model.Stage]time.Time
	stageCur    map[model.Stage]string
	lastFetchOK time.Time
	warnedLLM   bool
	gotEvent    bool

	quitting bool
}

// New builds the App. It fails on invalid colours or key overrides.
func New(deps Deps, cfg Config) (*App, error) {
	cfg.normalize()
	prof, err := parseProfile(cfg.Profile, func() termenv.Profile {
		return termenv.NewOutput(os.Stdout).EnvColorProfile()
	})
	if err != nil {
		return nil, err
	}
	if cfg.NoColor || os.Getenv("NO_COLOR") != "" || cfg.Colors["*"] == "none" {
		prof = termenv.Ascii
	}
	colors := map[string]string{}
	for k, v := range cfg.Colors {
		if k != "*" {
			colors[k] = v
		}
	}
	th, err := newTheme(prof, colors)
	if err != nil {
		return nil, err
	}
	km, err := NewKeymap(cfg.Keys)
	if err != nil {
		return nil, err
	}
	lang, err := i18n.Parse(cfg.Language)
	if err != nil {
		return nil, fmt.Errorf("ui.language: %w", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	sh := &shared{deps: deps, cfg: cfg, th: th, tr: i18n.For(lang), km: km, ctx: ctx}
	a := &App{sh: sh, cancel: cancel, views: map[int]View{}, prompt: newPrompt(), baseTotal: -1,
		stageStart: map[model.Stage]time.Time{}, stageCur: map[model.Stage]string{}}
	a.tabs = []*tab{tabOfFeed(FeedInfo{Kind: FeedAll}, a.sh)}
	a.ensureList(a.tabs[0])
	a.disp = Display{Parent: a.tabs[0].list}
	return a, nil
}

func (a *App) register(v View) View {
	a.views[v.Key()] = v
	return v
}

// Init implements tea.Model.
func (a *App) Init() tea.Cmd {
	cmds := []tea.Cmd{a.tabs[0].list.Init(), a.loadFeeds(), loadHistoryCmd(a.sh.cfg.HistoryPath, a.sh.tr), a.refreshTimer()}
	if p := a.sh.deps.Pipeline; p != nil {
		cmds = append(cmds, func() tea.Msg { return pipelineMsg{Snap: p.Snapshot(), initial: true} }, waitPipeline(p.Events()))
	}
	return tea.Batch(cmds...)
}

// waitPipeline blocks on the events channel, then drains it for 100 ms and
// coalesces everything into one pipelineMsg (§10.2).
func waitPipeline(ch <-chan pipeline.Event) tea.Cmd {
	if ch == nil {
		return nil
	}
	return func() tea.Msg {
		ev, ok := <-ch
		if !ok {
			return pipelineMsg{closed: true}
		}
		m := pipelineMsg{Snap: ev.Snap}
		seen := map[string]bool{}
		merge := func(ev pipeline.Event) {
			m.Snap = ev.Snap
			for _, id := range ev.PaperIDs {
				if !seen[id] {
					seen[id] = true
					m.Changed = append(m.Changed, id)
				}
			}
			if ev.Message != "" {
				m.Messages = append(m.Messages, ev.Message)
			}
		}
		merge(ev)
		timer := time.NewTimer(100 * time.Millisecond)
		defer timer.Stop()
		for {
			select {
			case ev, ok := <-ch:
				if !ok {
					m.closed = true
					return m
				}
				merge(ev)
			case <-timer.C:
				return m
			}
		}
	}
}

func (a *App) loadFeeds() tea.Cmd { return a.loadFeedsFor(false) }

// loadFeedsFor reloads the feeds; report: the load follows a finished
// fetch and reports its outcome (+N new, M errors).
func (a *App) loadFeedsFor(report bool) tea.Cmd {
	st, ctx := a.sh.deps.Store, a.sh.ctx
	return func() tea.Msg {
		f, err := st.ListFeeds(ctx)
		return feedsLoadedMsg{feeds: f, err: err, report: report}
	}
}

func (a *App) focused() View { return a.disp.focused() }

// ---- tea.Model ----

// Update implements tea.Model.
func (a *App) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	pl, _ := a.disp.Parent.(*paperList)
	var before string
	if pl != nil {
		before, _ = pl.Selected()
	}
	a.moved = false
	cmd := a.update(msg)
	card := a.syncCard()
	a.layout()
	return a, tea.Batch(cmd, card, a.markMovedSeen(pl, before), a.tickers())
}

// refreshTimer schedules the next automatic refetch (Config.RefreshInterval).
func (a *App) refreshTimer() tea.Cmd {
	if a.sh.cfg.RefreshInterval <= 0 || a.sh.deps.Pipeline == nil {
		return nil
	}
	return tea.Tick(a.sh.cfg.RefreshInterval, func(time.Time) tea.Msg { return refreshTick{} })
}

// refetch asks the pipeline to fetch all feeds (R and the refresh timer).
func (a *App) refetch() tea.Cmd {
	p := a.sh.deps.Pipeline
	if p == nil {
		return nil
	}
	return func() tea.Msg { p.Refetch(); return nil }
}

// cardMode reports whether the current tab list keeps a paper card next
// to it (ui.split on a screen of at least cardSplitMinW, docs/TUI.md §1.2).
func (a *App) cardMode() bool {
	pl, ok := a.disp.Parent.(*paperList)
	return ok && a.sh.cfg.Split && a.w >= cardSplitMinW && !a.disp.Maximized && pl == a.curTab().list
}

// syncCard opens the card of a list in card mode and keeps it on the
// paper under the cursor (cursor moves by keys are debounced in forward).
func (a *App) syncCard() tea.Cmd {
	if !a.cardMode() {
		return nil
	}
	if a.disp.Child == nil {
		pv := newPaperView(a.sh)
		a.register(pv)
		a.disp.Child = pv
		a.disp.Focus = 0
	}
	pv, ok := a.disp.Child.(*paperView)
	if !ok || a.followPending {
		return nil
	}
	id, ok := a.disp.Parent.Selected()
	if !ok || id == pv.id {
		return nil
	}
	return a.showChild()
}

// markMovedSeen marks papers seen after a cursor movement by the user in
// list pl (docs/TUI.md §2.4): showing a tab, loading a list or the initial
// "first new" position mark nothing.
func (a *App) markMovedSeen(pl *paperList, before string) tea.Cmd {
	moved := a.moved
	a.moved = false
	if !moved || pl == nil || a.disp.Parent != pl || !pl.loaded {
		return nil
	}
	id, ok := pl.Selected()
	if !ok || id == before {
		return nil
	}
	return a.seenMove(pl, before, id)
}

// seenMove marks the paper the cursor moved to (to, may be "") seen, and
// the one it left (from) when the cursor had been put there by the
// program (initial position, next-new across tabs): the user has looked
// at it before moving on. A paper turned back to new with s is not
// touched again until the cursor leaves it and comes back.
func (a *App) seenMove(pl *paperList, from, to string) tea.Cmd {
	var ids []string
	add := func(id string) {
		if row, ok := pl.rowByID(id); ok && isNew(&row) {
			ids = append(ids, id)
		}
	}
	if from != "" && from != to && from != pl.seenID {
		add(from)
	}
	if to != "" {
		pl.seenID = to
		add(to)
	}
	if len(ids) == 0 {
		return nil
	}
	return a.setStatus(ids, model.StatusSeen)
}

// moveActions move a list cursor; after them the paper under the cursor
// becomes seen.
var moveActions = map[Action]bool{
	AMoveDown: true, AMoveUp: true, ANext: true, APrevious: true, APageDown: true, APageUp: true,
	AHalfDown: true, AHalfUp: true, AFirst: true, ALast: true, AScrollDown: true, AScrollUp: true,
	AFindNext: true, AFindPrev: true, ACite: true,
}

func (a *App) update(msg tea.Msg) tea.Cmd {
	switch m := msg.(type) {
	case tea.WindowSizeMsg:
		a.w, a.h = m.Width, m.Height
		return nil
	case tea.KeyMsg:
		return a.handleKey(m)
	case pipelineMsg:
		return a.onPipeline(m)
	case statusMsg:
		return a.msg.set(m.text, m.level)
	case clearMsgTick:
		if m.seq == a.msg.seq {
			a.msg.clear()
		}
		return nil
	case spinnerTick:
		a.spinning = false
		a.sh.frame++
		for _, p := range a.panes() {
			if t, ok := p.v.(interface{ tick() }); ok {
				t.tick()
			}
		}
		return nil
	case clockTick:
		a.clocking = false
		var cmds []tea.Cmd
		for _, p := range a.panes() {
			if pv, ok := p.v.(*paperView); ok {
				pv.tick()
			}
			if _, ok := p.v.(*queueView); ok {
				_, c := p.v.Update(m)
				cmds = append(cmds, c)
			}
		}
		a.updateOp()
		return tea.Batch(cmds...)
	case followTick:
		if m.seq != a.followSeq {
			return nil
		}
		a.followPending = false
		return a.showChild()
	case refreshTick:
		return tea.Batch(a.refetch(), a.refreshTimer())
	case openPaperMsg:
		return a.openPaper(m)
	case selectFeedMsg:
		return a.selectFeed(m.feed)
	case openTagMsg:
		return a.openTag(m)
	case startPromptMsg:
		a.startPrompt(m)
		return nil
	case writeFailedMsg:
		for _, r := range m.prev {
			prev := r
			a.patchAll(r.ID, func(x *PaperRow) {
				x.Status, x.Favorite, x.InLibrary, x.Analysis = prev.Status, prev.Favorite, prev.InLibrary, prev.Analysis
			})
		}
		return a.msg.set(m.err.Error(), LevelError)
	case feedsLoadedMsg:
		if m.err != nil {
			return a.msg.set(a.sh.tr.F(i18n.FeedsErrorF, m.err.Error()), LevelError)
		}
		a.sh.feeds, a.sh.feedsOK = m.feeds, true
		a.syncTabs()
		if a.feedsV != nil {
			a.feedsV.refresh()
		}
		return a.fetchReport(m.report)
	case feedsDirtyMsg:
		return a.loadFeeds()
	case feedSavedMsg:
		return tea.Batch(a.loadFeeds(), a.msg.set(a.sh.tr.F(i18n.FeedSaved, m.name), LevelInfo))
	case tagsChangedMsg:
		cmds := []tea.Cmd{a.msg.set(m.text, LevelInfo), a.reloadLists()}
		if a.tagsV != nil {
			cmds = append(cmds, a.tagsV.load())
		}
		return tea.Batch(cmds...)
	case historyLoadedMsg:
		for k, v := range m.h {
			if _, ok := a.prompt.hist[k]; !ok {
				a.prompt.hist[k] = v
			}
		}
		return nil
	case rowsUpdatedMsg:
		for _, v := range a.views {
			if rv, ok := v.(rowsView); ok {
				rv.Update(m)
			}
		}
		return nil
	case paperLoadedMsg:
		pv, ok := a.views[m.key].(*paperView)
		if !ok {
			return nil
		}
		_, cmd := pv.Update(m)
		// The list rows are the in-memory truth (optimistic writes may not
		// have reached the store when the detail was read).
		if pv.d != nil {
			if r, ok := a.listRow(pv.d.Row.ID); ok {
				pv.patch(r.ID, func(x *PaperRow) { x.Status, x.Favorite = r.Status, r.Favorite })
			}
		}
		return cmd
	case ragRowsMsg:
		return a.onRagRows(m)
	case answerStartMsg:
		return a.onAnswerStart(m)
	case answerChunkMsg:
		v, ok := a.views[m.key].(*answerView)
		if !ok || m.req != a.askReq {
			return nil
		}
		v.Update(m)
		if m.eof || m.chunk.Done || m.chunk.Err != nil {
			return nil
		}
		return readChunk(m.key, m.req, m.ch)
	}
	// Keyed data messages.
	if key, ok := msgKey(msg); ok {
		if v, ok := a.views[key]; ok {
			_, cmd := v.Update(msg)
			return cmd
		}
	}
	return nil
}

func msgKey(msg tea.Msg) (int, bool) {
	switch m := msg.(type) {
	case papersLoadedMsg:
		return m.key, true
	case paperLoadedMsg:
		return m.key, true
	case textLoadedMsg:
		return m.key, true
	case arxivLoadedMsg:
		return m.key, true
	case tagsLoadedMsg:
		return m.key, true
	case jobsLoadedMsg:
		return m.key, true
	case queueReloadTick:
		return m.key, true
	}
	return 0, false
}

// tickers starts the spinner/clock ticks when something needs them.
func (a *App) tickers() tea.Cmd {
	var cmds []tea.Cmd
	if !a.spinning && !a.sh.cfg.NoAnimation {
		for _, p := range a.panes() {
			if s, ok := p.v.(spinnerView); ok && s.spinning() {
				a.spinning = true
				cmds = append(cmds, tea.Tick(100*time.Millisecond, func(time.Time) tea.Msg { return spinnerTick{} }))
				break
			}
		}
	}
	if !a.clocking && a.pipelineActive() {
		a.clocking = true
		cmds = append(cmds, tea.Tick(time.Second, func(time.Time) tea.Msg { return clockTick{} }))
	}
	return tea.Batch(cmds...)
}

func (a *App) pipelineActive() bool {
	for _, s := range a.sh.snap.Stages {
		if s.State == model.StageActive || s.State == model.StageCreating {
			return true
		}
	}
	return false
}

// ---- layout ----

func (a *App) panes() []pane {
	if a.w < minW || a.h < minH {
		return nil
	}
	return computePanes(a.disp, a.w, a.sh.cfg.SplitRatio, a.sh.cfg.Split)
}

// splitShown reports whether the child is shown next to the parent.
func (a *App) splitShown() bool { return len(a.panes()) == 2 }

// Screen rows: the tab bar, the views (content + status line), the prompt.
const chromeH = 3

// layout sets the sizes of visible views; every pane keeps a one-cell
// margin on both sides (docs/TUI.md §1.1).
func (a *App) layout() {
	ps := a.panes()
	for _, p := range ps {
		p.v.SetSize(max(1, p.w-2), a.h-chromeH)
	}
}

// statusOf is the status line of a pane; the paper view shows the
// position of its paper in the parent list.
func (a *App) statusOf(v View) StatusLine {
	sl := v.Status()
	if pv, ok := v.(*paperView); ok && v == a.disp.Child {
		if pl, ok := a.disp.Parent.(*paperList); ok && pl.loaded {
			ps := pl.Status()
			sl.Left = ps.Short + " · " + pv.idText()
			sl.Short = ps.Short
			sl.ShowPipeline = !a.splitShown() // in a split the list shows it
		}
	}
	return sl
}

// View implements tea.Model.
func (a *App) View() string {
	if a.w == 0 || a.h == 0 {
		return ""
	}
	if a.quitting {
		return ""
	}
	if a.w < minW || a.h < minH {
		lines := make([]string, a.h)
		lines[0] = fit(a.sh.tr.F(i18n.MsgTooSmall, minW, minH), a.w)
		for i := 1; i < a.h; i++ {
			lines[i] = strings.Repeat(" ", a.w)
		}
		return strings.Join(lines, "\n")
	}
	items := progressItems(a.sh.snap, a.sh.th.g, a.sh.tr, a.sh.frame)
	block := []string{" " + a.tabsLine(a.w-2) + " "}
	var panes []string
	for i, p := range a.panes() {
		iw := max(1, p.w-2)
		lines := splitLines(p.v.View())
		if len(lines) > a.h-chromeH {
			lines = lines[:a.h-chromeH]
		}
		var its []progItem
		sl := a.statusOf(p.v)
		if sl.ShowPipeline {
			its = items
		}
		lines = append(lines, renderStatus(a.sh.th, iw, sl, p.focused || len(a.panes()) == 1, its))
		for j := range lines {
			lines[j] = " " + lines[j] + " "
		}
		if i == 0 {
			panes = lines
		} else {
			panes = joinColumns(panes, lines, a.sh.th.S(cSeparator, "│"))
		}
	}
	block = append(block, panes...)
	block = append(block, " "+a.promptLine(a.w-2)+" ")
	return strings.Join(block, "\n")
}

func (a *App) promptLine(w int) string {
	if a.prompt.active {
		return fit(a.prompt.view(w), w)
	}
	switch {
	case a.msg.text != "" && a.msg.level == LevelError:
		return render(a.sh.th, segs{{a.msg.text, cError}}, w, "", matcher{})
	case a.msg.text != "":
		return fit(a.msg.text, w)
	case a.op != "":
		return render(a.sh.th, segs{{a.op, cDim}}, w, "", matcher{})
	}
	return strings.Repeat(" ", w)
}

// ---- history ----

func (a *App) push() {
	a.hist = append(a.hist, a.disp)
	if len(a.hist) > historyLimit {
		a.hist = a.hist[len(a.hist)-historyLimit:]
		a.gc()
	}
}

// gc forgets views that are neither displayed, in history nor singletons.
func (a *App) gc() {
	keep := map[int]bool{}
	for _, v := range a.liveViews() {
		keep[v.Key()] = true
	}
	for _, v := range []View{a.feedsV, a.tagsV, a.queueV, a.helpV} {
		if v != nil && !isNilView(v) {
			keep[v.Key()] = true
		}
	}
	for k := range a.views {
		if !keep[k] {
			delete(a.views, k)
		}
	}
}

func isNilView(v View) bool {
	switch x := v.(type) {
	case *feedsView:
		return x == nil
	case *tagsView:
		return x == nil
	case *queueView:
		return x == nil
	case *helpView:
		return x == nil
	}
	return false
}

func (a *App) pop() bool {
	if len(a.hist) == 0 {
		return false
	}
	a.disp = a.hist[len(a.hist)-1]
	a.hist = a.hist[:len(a.hist)-1]
	return true
}

func (a *App) quit() tea.Cmd {
	a.quitting = true
	if a.askCancel != nil {
		a.askCancel()
	}
	p := a.sh.deps.Pipeline
	cancel := a.cancel
	return tea.Sequence(func() tea.Msg {
		if p != nil {
			_ = p.Stop(2 * time.Second)
		}
		cancel()
		return nil
	}, tea.Quit)
}

// switchTo shows v full screen, pushing the current display.
func (a *App) switchTo(v View, init bool) tea.Cmd {
	if a.focused() == v && a.disp.Child == nil {
		return nil
	}
	a.push()
	a.disp = Display{Parent: v}
	if init {
		return v.Init()
	}
	return nil
}

// ---- keys ----

func (a *App) handleKey(k tea.KeyMsg) tea.Cmd {
	key := k.String()
	if a.w < minW || a.h < minH {
		if key == "Q" || key == "ctrl+c" {
			return a.quit()
		}
		return nil
	}
	if !a.prompt.active && k.Type == tea.KeyRunes && len(k.Runes) > 1 {
		// Several keys read at once (fast typing, tmux send-keys): handle
		// them one by one so that e.g. ":query" opens the prompt.
		var cmds []tea.Cmd
		for i, r := range k.Runes {
			if a.prompt.active {
				cmds = append(cmds, a.handleKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: k.Runes[i:], Paste: k.Paste}))
				break
			}
			cmds = append(cmds, a.handleKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}, Alt: k.Alt}))
		}
		return tea.Batch(cmds...)
	}
	if a.prompt.active {
		res, done, cmd := a.prompt.key(k)
		if !done {
			return cmd
		}
		return tea.Batch(cmd, a.onPrompt(res))
	}
	if a.msg.text != "" {
		a.msg.clear()
	}
	v := a.focused()
	act := a.sh.km.Lookup(v.ID(), key)
	if act == actionNone {
		return nil
	}
	return a.do(act, key)
}

var articleActions = map[Action]bool{
	ALater: true, AToggleSeen: true, ASeenDay: true, AFavorite: true, AOpenPDF: true,
	AOpenAbs: true, AAnalyzeNow: true, ARetry: true, AAdd: true,
}

func (a *App) do(act Action, key string) tea.Cmd {
	v := a.focused()
	if moveActions[act] {
		a.moved = true
	}
	switch act {
	case AQuit:
		return a.quit()
	case AViewMain:
		return a.gotoTab(a.cur)
	case ATabNext:
		return a.gotoTab((a.cur + 1) % len(a.tabs))
	case ATabPrev:
		return a.gotoTab((a.cur + len(a.tabs) - 1) % len(a.tabs))
	case ATabGoto:
		n := int(key[0] - '0')
		if n > len(a.tabs) {
			return a.msg.set(a.sh.tr.F(i18n.MsgNoTab, n), LevelInfo)
		}
		return a.gotoTab(n - 1)
	case AViewFeeds:
		init := a.feedsV == nil
		if init {
			a.feedsV = newFeedsView(a.sh, func() string { return a.curTab().label })
			a.register(a.feedsV)
		}
		a.feedsV.placeOnCurrent()
		return a.switchTo(a.feedsV, false)
	case AViewTags:
		if a.tagsV == nil {
			a.tagsV = newTagsView(a.sh)
			a.register(a.tagsV)
			return a.switchTo(a.tagsV, true)
		}
		return tea.Batch(a.switchTo(a.tagsV, false), a.tagsV.load())
	case AViewQueue:
		if a.queueV == nil {
			a.queueV = newQueueView(a.sh)
			a.register(a.queueV)
			return a.switchTo(a.queueV, true)
		}
		return tea.Batch(a.switchTo(a.queueV, false), a.queueV.load())
	case AViewHelp:
		if a.helpV == nil {
			a.helpV = newHelpView(a.sh)
			a.register(a.helpV)
		}
		return a.switchTo(a.helpV, false)
	case ABack:
		if !a.pop() {
			return a.msg.set(a.sh.tr.T(i18n.MsgNoPrevView), LevelInfo)
		}
		return nil
	case AViewNext:
		if a.disp.Child != nil {
			a.disp.Focus = 1 - a.disp.Focus
		}
		return nil
	case AMaximize:
		if a.disp.Child == nil {
			return nil
		}
		if a.disp.Focus == 1 {
			a.disp = Display{Parent: a.disp.Child, Maximized: true}
		} else {
			a.disp.Child = nil
			a.disp.Maximized = true
		}
		return nil
	case AViewClose:
		return a.closeView()
	case ARedraw:
		return tea.ClearScreen
	case ASearch:
		a.startPrompt(startPromptMsg{kind: pSearch, label: "/"})
		return nil
	case AFindNext, AFindPrev:
		dir := 1
		if act == AFindPrev {
			dir = -1
		}
		return a.find(a.lastSearch, dir, false)
	case AClear:
		if h, ok := v.(interface{ highlighted() bool }); ok && h.highlighted() {
			v.SetHighlight(matcher{})
			return nil
		}
		if pl, ok := v.(*paperList); ok && pl == a.curTab().list {
			return nil // Esc in a tab list only hides the message
		}
		return a.closeView() // the card, feeds/tags/queue/help: back

	case AArxivQuery:
		a.startPrompt(startPromptMsg{kind: pArxiv, label: ":"})
		return nil
	case AAsk:
		a.startPrompt(startPromptMsg{kind: pAsk, label: "?"})
		return nil
	case ARefetch:
		a.manualRefresh = a.sh.deps.Pipeline != nil
		return tea.Batch(a.refetch(), a.msg.set(a.sh.tr.T(i18n.MsgRefreshing), LevelInfo))
	case ANextNew:
		return a.nextNew(v)
	case ANext, APrevious:
		d := 1
		if act == APrevious {
			d = -1
		}
		if a.disp.Child != nil && v == a.disp.Child {
			return a.moveParent(d)
		}
		if d > 0 {
			act = AMoveDown
		} else {
			act = AMoveUp
		}
	case ACite:
		n := int(key[0] - '0')
		if n == 0 {
			n = 10
		}
		return a.cite(n)
	case AEnter:
		if _, ok := v.(*paperView); ok {
			return a.forward(v, actionMsg{a: act, key: key})
		}
		if av, ok := v.(*answerView); ok {
			if n, ok := av.firstCite(); ok {
				return a.cite(n)
			}
			return nil
		}
		if e, ok := v.(interface{ enter() tea.Msg }); ok {
			if m := e.enter(); m != nil {
				return a.update(m)
			}
		}
		return nil
	case ASaveFeed:
		if pl, ok := v.(*paperList); ok && pl.kind == VArxiv {
			a.startPrompt(startPromptMsg{kind: pSaveFeed, label: a.sh.tr.T(i18n.FeedNameAsk), data: pl.query})
		}
		return nil
	}
	if articleActions[act] {
		if h, ok := v.(actionHandler); !ok || !h.handles(act) {
			return a.paperAction(act, v)
		}
	}
	return a.forward(v, actionMsg{a: act, key: key})
}

// forward sends an action to a view; when the parent's selection changes
// while a paper child is open, the child follows (debounced).
func (a *App) forward(v View, m actionMsg) tea.Cmd {
	before, _ := a.disp.Parent.Selected()
	_, cmd := v.Update(m)
	if v == a.disp.Parent && a.disp.Child != nil {
		if after, ok := v.Selected(); ok && after != before {
			if _, isPaper := a.disp.Child.(*paperView); isPaper {
				a.followSeq++
				a.followPending = true
				seq := a.followSeq
				return tea.Batch(cmd, tea.Tick(80*time.Millisecond, func(time.Time) tea.Msg { return followTick{seq: seq} }))
			}
		}
	}
	return cmd
}

func (a *App) moveParent(d int) tea.Cmd {
	act := AMoveDown
	if d < 0 {
		act = AMoveUp
	}
	before, _ := a.disp.Parent.Selected()
	_, cmd := a.disp.Parent.Update(actionMsg{a: act})
	after, _ := a.disp.Parent.Selected()
	if after == before {
		return cmd
	}
	if _, ok := a.disp.Child.(*paperView); ok {
		return tea.Batch(cmd, a.showChild())
	}
	return cmd
}

// cite moves the rag list cursor to [n].
func (a *App) cite(n int) tea.Cmd {
	rl, ok := a.disp.Parent.(*paperList)
	if !ok || rl.kind != VRag {
		return nil
	}
	if !rl.setCursorRank(n) {
		return a.msg.set(a.sh.tr.F(i18n.MsgNoSource, n), LevelInfo)
	}
	return nil
}

// closeView implements q (docs/TUI.md §1.3).
func (a *App) closeView() tea.Cmd {
	d := &a.disp
	if d.Child != nil && d.Focus == 1 {
		// A paper opened over a RAG answer: bring the answer back.
		if n := len(a.hist); n > 0 && a.hist[n-1].Parent == d.Parent && a.hist[n-1].Child != nil {
			a.pop()
			a.disp.Focus = 0
			return nil
		}
		if _, isPaper := d.Child.(*paperView); isPaper && a.splitShown() {
			d.Focus = 0 // split: return the focus, keep the card
			return nil
		}
		d.Child = nil
		d.Focus = 0
		return nil
	}
	if _, isPaper := d.Child.(*paperView); isPaper && !a.cardMode() {
		d.Child = nil
		return nil
	}
	if a.pop() {
		return nil
	}
	t := a.curTab()
	if d.Parent != t.list {
		return a.gotoTab(a.cur)
	}
	if t.temp {
		return a.closeTab(a.cur)
	}
	return a.quit()
}

// ---- child paper ----

// showChild loads the parent's selected paper into the child paper view.
func (a *App) showChild() tea.Cmd {
	pv, ok := a.disp.Child.(*paperView)
	if !ok {
		return nil
	}
	id, ok := a.disp.Parent.Selected()
	if !ok {
		return nil
	}
	var detail *PaperDetail
	if pl, ok := a.disp.Parent.(*paperList); ok {
		detail, _ = pl.detailFor(id)
	}
	return pv.show(id, detail)
}

// fetchReport reports the outcome of a fetch (R or the refresh timer)
// when the feeds reloaded after it: "+N new, M errors", where N is the
// growth of "all" since the previous report and M the number of feeds
// whose last fetch failed. A fetch started by R is always reported, an
// automatic one (start, refresh timer) only when it brought papers.
func (a *App) fetchReport(report bool) tea.Cmd {
	total, failed := -1, 0
	for _, f := range a.sh.feeds {
		switch {
		case f.Kind == FeedAll:
			total = f.Total
		case f.Kind == FeedArxiv && f.LastErr != "":
			failed++
		}
	}
	if total < 0 {
		return nil
	}
	if a.baseTotal < 0 {
		a.baseTotal = total
	}
	if !report {
		return nil
	}
	added := max(0, total-a.baseTotal)
	a.baseTotal = total
	manual := a.manualRefresh
	a.manualRefresh = false
	if !manual && added == 0 {
		return nil
	}
	return a.msg.set(refreshReport(a.sh.tr, added, failed), LevelInfo)
}

// markSeen marks a new library paper seen (Enter outside a paper list,
// e.g. in the queue). Later stays later.
func (a *App) markSeen(id string) tea.Cmd {
	row, ok := a.lookupRow(id)
	if !ok || !row.InLibrary || row.Status != model.StatusNew {
		return nil
	}
	return a.setStatus([]string{id}, model.StatusSeen)
}

// openPaper handles Enter on a list: in a split the card gets the focus,
// on a narrow screen it opens full screen.
func (a *App) openPaper(m openPaperMsg) tea.Cmd {
	if pl, ok := a.disp.Parent.(*paperList); ok {
		if id, _ := pl.Selected(); id == m.id {
			pl.seenID = m.id // opened: s may turn it back to new
		}
	}
	pv, ok := a.disp.Child.(*paperView)
	if ok && pv.id == m.id {
		a.disp.Focus = 1
		a.disp.Maximized = false
		return a.markSeen(m.id)
	}
	if !ok {
		if _, isAnswer := a.disp.Child.(*answerView); isAnswer {
			a.push()
		}
		pv = newPaperView(a.sh)
		a.register(pv)
		a.disp.Child = pv
	}
	a.disp.Focus = 1
	a.disp.Maximized = false
	a.followPending = false
	a.layout()
	if m.detail == nil {
		if pl, ok := a.disp.Parent.(*paperList); ok {
			m.detail, _ = pl.detailFor(m.id)
		}
	}
	return tea.Batch(pv.show(m.id, m.detail), a.markSeen(m.id))
}

// ---- next new paper (Space) ----

// nextNew moves the cursor to the next new paper of the current tab (after
// the cursor, then from the top); when the tab has none left it goes to
// the next tab with new papers (wrapping around, «✶»/«◷» and temporary
// tabs skipped). Outside a tab list in the card Space pages down.
func (a *App) nextNew(v View) tea.Cmd {
	t := a.curTab()
	pl := t.list
	_, inCard := v.(*paperView)
	if pl == nil || a.disp.Parent != pl || pl.kind != VMain {
		if inCard {
			return a.forward(v, actionMsg{a: APageDown})
		}
		return nil
	}
	from, _ := pl.Selected()
	if i := pl.nextNewLine(); i >= 0 {
		cmd := a.forwardCursor(pl, i)
		to, _ := pl.Selected()
		return tea.Batch(cmd, a.seenMove(pl, from, to))
	}
	n := len(a.tabs)
	for k := 1; k < n; k++ {
		i := (a.cur + k) % n
		nt := a.tabs[i]
		if nt.temp || nt.pseudo() {
			continue
		}
		if nt.list != nil && nt.list.loaded {
			if nt.list.firstNewLine() < 0 {
				continue
			}
		} else if nt.feed.New == 0 {
			continue
		}
		cmds := []tea.Cmd{a.seenMove(pl, from, ""), a.gotoTab(i)}
		if nl := nt.list; nl.loaded && a.disp.Parent == nl {
			nl.lc.set(nl.firstNewLine())
			to, _ := nl.Selected()
			cmds = append(cmds, a.seenMove(nl, "", to))
			if inCard && !a.cardMode() {
				// Reading cards full screen: stay in the card.
				cmds = append(cmds, a.openPaper(openPaperMsg{id: to}))
			}
		}
		return tea.Batch(append(cmds, a.msg.flash(a.sh.tr.F(i18n.MsgNextTab, nt.label)))...)
	}
	return a.msg.flash(a.sh.tr.T(i18n.MsgNoNew))
}

// ---- feeds / tags ----

func (a *App) selectFeed(f FeedInfo) tea.Cmd {
	i := a.tabIndexOfFeed(f)
	if i < 0 {
		return a.msg.set(a.sh.tr.F(i18n.FeedNoTab, feedName(f, a.sh.tr)), LevelInfo)
	}
	return a.gotoTab(i)
}

// openTag opens a temporary tab with the papers of a tag.
func (a *App) openTag(m openTagMsg) tea.Cmd {
	q := PaperQuery{Tag: m.name}
	label := "#" + m.name
	if m.suggested {
		q = PaperQuery{SuggestedTag: m.name}
		label = "#" + m.name + "?"
	}
	for i, t := range a.tabs {
		if t.temp && t.label == label {
			return a.gotoTab(i)
		}
	}
	v := newMainList(a.sh, q, label)
	return tea.Batch(a.openTemp(&tab{kind: tabTag, name: m.name, label: label, list: v}), v.Init())
}

// reloadLists reloads all main-like lists that come from the store.
func (a *App) reloadLists() tea.Cmd {
	var cmds []tea.Cmd
	for _, v := range a.liveViews() {
		if pl, ok := v.(*paperList); ok && pl.kind == VMain && pl.loaded {
			cmds = append(cmds, pl.load(false))
		}
	}
	return tea.Batch(cmds...)
}

// liveViews are views in the current display or in history.
func (a *App) liveViews() []View {
	seen := map[int]bool{}
	var out []View
	add := func(v View) {
		if v != nil && !seen[v.Key()] {
			seen[v.Key()] = true
			out = append(out, v)
		}
	}
	add(a.disp.Parent)
	add(a.disp.Child)
	for _, d := range a.hist {
		add(d.Parent)
		add(d.Child)
	}
	for _, t := range a.tabs {
		if t.list != nil {
			add(t.list)
		}
		add(t.disp.Parent)
		add(t.disp.Child)
	}
	return out
}

// ---- prompt ----

func (a *App) startPrompt(m startPromptMsg) {
	var comp func(string) []string
	switch m.kind {
	case pArxiv:
		items := append(append([]string{}, arxivFields...), a.sh.cfg.Categories...)
		comp = completer(items)
	case pRename:
		if a.tagsV != nil {
			comp = completer(a.tagsV.accepted())
		}
	}
	a.prompt.start(m, comp)
}

func (a *App) onPrompt(r promptResult) tea.Cmd {
	if r.cancel {
		return nil
	}
	save := saveHistoryCmd(a.sh.cfg.HistoryPath, a.prompt.hist, a.sh.tr)
	switch r.kind {
	case pSearch:
		pat := r.value
		if pat == "" {
			pat = a.lastSearch
		}
		a.moved = true
		return tea.Batch(save, a.find(pat, 1, true))
	case pArxiv:
		if r.value == "" {
			return nil
		}
		v := newPaperList(a.sh, VArxiv)
		v.query, v.label = r.value, ":"+r.value
		return tea.Batch(save, a.openTemp(&tab{kind: tabArxiv, name: r.value, label: v.label, list: v}), v.Init())
	case pAsk:
		if r.value == "" {
			return nil
		}
		return tea.Batch(save, a.ask(r.value))
	case pRename:
		if a.tagsV == nil || r.value == "" {
			return nil
		}
		return tea.Batch(save, a.tagsV.renameCmd(r.data, r.value))
	case pConfirm:
		if r.value == "y" && a.tagsV != nil {
			return a.tagsV.doRename(r.data, r.data2)
		}
		return a.msg.set(a.sh.tr.T(i18n.MsgCancelled), LevelInfo)
	case pSaveFeed:
		if r.value == "" {
			return nil
		}
		env, name, query, tr := a.sh.deps.Env, r.value, arxivQuery(r.data), a.sh.tr
		return tea.Batch(save, func() tea.Msg {
			if err := env.SaveFeed(name, query); err != nil {
				return statusMsg{text: tr.F(i18n.FeedErrorF, err.Error()), level: LevelError}
			}
			return feedSavedMsg{name: name}
		})
	}
	return nil
}

// find searches the focused view (§4.2). fromCursor includes the cursor
// line (new search); otherwise n/N move strictly past it.
func (a *App) find(pat string, dir int, fromCursor bool) tea.Cmd {
	if pat == "" {
		return a.msg.set("No previous search", LevelInfo)
	}
	a.lastSearch = pat
	v := a.focused()
	m := newMatcher(pat)
	matches := v.Search(m)
	v.SetHighlight(m)
	if len(matches) == 0 {
		return a.msg.set(fmt.Sprintf("No match found for '%s'", pat), LevelInfo)
	}
	cur := v.CursorLine()
	idx := -1
	if dir > 0 {
		start := cur + 1
		if fromCursor {
			start = cur
		}
		idx = sort.SearchInts(matches, start)
		if idx >= len(matches) {
			idx = 0
		}
	} else {
		idx = sort.SearchInts(matches, cur) - 1
		if idx < 0 {
			idx = len(matches) - 1
		}
	}
	line := matches[idx]
	cmd := a.forwardCursor(v, line)
	return tea.Batch(cmd, a.msg.set(fmt.Sprintf("Line %d matches '%s' (%d of %d)", line+1, pat, idx+1, len(matches)), LevelInfo))
}

// forwardCursor moves a view's cursor and lets a paper child follow.
func (a *App) forwardCursor(v View, line int) tea.Cmd {
	before, _ := a.disp.Parent.Selected()
	v.SetCursorLine(line)
	if v == a.disp.Parent && a.disp.Child != nil {
		if after, ok := v.Selected(); ok && after != before {
			return a.showChild()
		}
	}
	return nil
}

// ---- RAG ----

func (a *App) ask(q string) tea.Cmd {
	if a.askCancel != nil {
		a.askCancel()
	}
	ctx, cancel := context.WithCancel(a.sh.ctx)
	a.askCtx, a.askCancel = ctx, cancel
	a.askReq++
	rag := newPaperList(a.sh, VRag)
	rag.query, rag.label = q, "?"+q
	t := &tab{kind: tabRag, name: q, label: rag.label, list: rag, disp: Display{Parent: rag}}
	if a.sh.cfg.RAGAnswer {
		ans := newAnswerView(a.sh, q, rag.key)
		ans.req = a.askReq
		a.register(ans)
		t.disp.Child = ans
	}
	rag.loading = true
	key, s := rag.key, a.sh.deps.Search
	return tea.Batch(a.openTemp(t), func() tea.Msg {
		rows, fts, err := s.Retrieve(ctx, q)
		return ragRowsMsg{key: key, rows: rows, ftsOnly: fts, err: err}
	})
}

func (a *App) answerFor(ragKey int) *answerView {
	for _, v := range a.views {
		if av, ok := v.(*answerView); ok && av.ragKey == ragKey {
			return av
		}
	}
	return nil
}

func (a *App) onRagRows(m ragRowsMsg) tea.Cmd {
	rv, ok := a.views[m.key].(*paperList)
	if !ok {
		return nil
	}
	_, cmd := rv.Update(m)
	av := a.answerFor(m.key)
	if av == nil || av.req != a.askReq || m.err != nil {
		if av != nil && m.err != nil {
			av.setNotice(a.sh.tr.F(i18n.MsgSearchFailed, m.err.Error()), cError)
		}
		return cmd
	}
	switch {
	case len(m.rows) == 0:
		av.setNotice(a.sh.tr.T(i18n.RagNone), cDim)
		return cmd
	case m.ftsOnly:
		av.setNotice(a.sh.tr.T(i18n.MsgRagOllama), cDim)
		return cmd
	}
	av.sources = len(m.rows)
	av.started = a.sh.now()
	ctx := a.askCtx
	s, q, rows, key, req := a.sh.deps.Search, rv.query, m.rows, av.key, av.req
	return tea.Batch(cmd, func() tea.Msg {
		ch, err := s.Answer(ctx, q, rows)
		return answerStartMsg{key: key, req: req, ch: ch, err: err}
	})
}

func (a *App) onAnswerStart(m answerStartMsg) tea.Cmd {
	av, ok := a.views[m.key].(*answerView)
	if !ok || m.req != a.askReq {
		return nil
	}
	if m.err != nil {
		av.Update(answerChunkMsg{key: m.key, req: m.req, chunk: AnswerChunk{Err: m.err, Done: true}})
		return nil
	}
	return readChunk(m.key, m.req, m.ch)
}

func readChunk(key, req int, ch <-chan AnswerChunk) tea.Cmd {
	return func() tea.Msg {
		c, ok := <-ch
		return answerChunkMsg{key: key, req: req, ch: ch, chunk: c, eof: !ok}
	}
}

// ---- article actions ----

// lookupRow finds the current row of a paper in any live view.
func (a *App) lookupRow(id string) (PaperRow, bool) {
	for _, v := range a.liveViews() {
		if rv, ok := v.(rowsView); ok {
			if r, ok := rv.rowByID(id); ok {
				return r, true
			}
		}
		if pv, ok := v.(*paperView); ok && pv.d != nil && pv.d.Row.ID == id {
			return pv.d.Row, true
		}
	}
	return PaperRow{}, false
}

// listRow finds the row of a paper in the live list views.
func (a *App) listRow(id string) (PaperRow, bool) {
	for _, v := range a.liveViews() {
		if rv, ok := v.(rowsView); ok {
			if r, ok := rv.rowByID(id); ok {
				return r, true
			}
		}
	}
	return PaperRow{}, false
}

// patchAll applies fn to the row of id in every view, returning the first
// previous value.
func (a *App) patchAll(id string, fn func(*PaperRow)) (PaperRow, bool) {
	var prev PaperRow
	found := false
	for _, v := range a.views {
		switch x := v.(type) {
		case rowsView:
			if p, ok := x.patchRow(id, fn); ok && !found {
				prev, found = p, true
			}
		case *paperView:
			if x.d != nil && x.d.Row.ID == id {
				if !found {
					prev, found = x.d.Row, true
				}
				x.patch(id, fn)
			}
		}
	}
	return prev, found
}

// setStatus changes statuses optimistically and writes them to the store.
func (a *App) setStatus(ids []string, s model.Status) tea.Cmd {
	var prev []PaperRow
	for _, id := range ids {
		if p, ok := a.patchAll(id, func(r *PaperRow) { r.Status = s }); ok {
			prev = append(prev, p)
		}
	}
	st, ctx, msg := a.sh.deps.Store, a.sh.ctx, a.sh.tr.T(i18n.MsgStatusFailed)
	return func() tea.Msg {
		if err := st.SetStatus(ctx, ids, s); err != nil {
			return writeFailedMsg{prev: prev, err: fmt.Errorf("%s: %w", msg, err)}
		}
		return feedsDirtyMsg{} // the tab counters
	}
}

func (a *App) paperAction(act Action, v View) tea.Cmd {
	id, ok := v.Selected()
	if !ok {
		return nil
	}
	row, ok := a.lookupRow(id)
	if !ok {
		row = PaperRow{ID: id, InLibrary: true}
	}
	p, st, env, ctx := a.sh.deps.Pipeline, a.sh.deps.Store, a.sh.deps.Env, a.sh.ctx
	g, tr := a.sh.th.g, a.sh.tr
	if !row.InLibrary && act != AOpenAbs && act != AAdd {
		return a.msg.set(tr.T(i18n.MsgNotInLib), LevelInfo)
	}
	switch act {
	case ALater:
		s, text := model.StatusLater, g.Later+" "+tr.T(i18n.MsgLaterOn)
		if row.Status == model.StatusLater {
			s, text = model.StatusNew, g.Later+" "+tr.T(i18n.MsgLaterOff)
		}
		return tea.Batch(a.setStatus([]string{id}, s), a.msg.flash(text))
	case AToggleSeen:
		s, text := model.StatusSeen, tr.T(i18n.MsgSeenOn)
		if row.Status == model.StatusSeen {
			s, text = model.StatusNew, tr.T(i18n.MsgSeenOff)
		}
		return tea.Batch(a.setStatus([]string{id}, s), a.msg.flash(text))
	case ASeenDay:
		pl, ok := v.(*paperList)
		if !ok {
			return nil
		}
		day, ids := pl.dayIDs()
		if len(ids) == 0 {
			return a.msg.set(tr.F(i18n.MsgDayAllSeen, day), LevelInfo)
		}
		return tea.Batch(a.setStatus(ids, model.StatusSeen),
			a.msg.set(tr.F(i18n.MsgDayMarked, len(ids), day), LevelInfo))
	case AFavorite:
		on := !row.Favorite
		text := g.Fav + " " + tr.T(i18n.MsgFavOn)
		if !on {
			text = g.Fav + " " + tr.T(i18n.MsgFavOff)
		}
		prev, _ := a.patchAll(id, func(r *PaperRow) { r.Favorite = on })
		return tea.Batch(a.msg.flash(text), func() tea.Msg {
			if err := st.SetFavorite(ctx, id, on); err != nil {
				return writeFailedMsg{prev: []PaperRow{prev}, err: fmt.Errorf("%s: %w", tr.T(i18n.MsgFavFailed), err)}
			}
			return feedsDirtyMsg{} // the ✶ counter
		})
	case AOpenPDF:
		return tea.Batch(a.msg.set(tr.F(i18n.MsgPDFOpening, id), LevelInfo), func() tea.Msg {
			path, err := p.EnsurePDF(ctx, id)
			if err == nil {
				err = env.Open(path)
			}
			if err != nil {
				return statusMsg{text: "PDF " + id + ": " + err.Error(), level: LevelError}
			}
			return statusMsg{text: "PDF " + id + ": " + tr.T(i18n.MsgPDFOpened)}
		})
	case AOpenAbs:
		return tea.Batch(a.msg.flash(tr.T(i18n.MsgOpenAbs)+id), func() tea.Msg {
			if err := env.Open("https://arxiv.org/abs/" + id); err != nil {
				return statusMsg{text: tr.F(i18n.MsgOpenErrF, err.Error()), level: LevelError}
			}
			return nil
		})
	case AAnalyzeNow:
		return tea.Batch(func() tea.Msg { p.Prioritize(id); return nil },
			a.msg.set(tr.F(i18n.QBumped, id), LevelInfo))
	case ARetry:
		return tea.Batch(func() tea.Msg { p.RetryPaper(id); return nil },
			a.msg.set(tr.F(i18n.MsgRetrying, id), LevelInfo))
	case AAdd:
		if row.InLibrary {
			return a.msg.set(tr.T(i18n.MsgInLibrary), LevelInfo)
		}
		paper := model.Paper{ID: id, Version: row.Version, Title: row.Title, PrimaryCat: row.PrimaryCat,
			Published: row.Published, Status: model.StatusNew}
		if pl, ok := v.(*paperList); ok {
			if d, ok := pl.details[id]; ok {
				paper.Authors, paper.Abstract, paper.Cats, paper.Updated = d.Authors, d.Abstract, d.Cats, d.Updated
			}
		}
		prev, _ := a.patchAll(id, func(r *PaperRow) {
			r.InLibrary, r.Status, r.Analysis, r.Cache = true, model.StatusNew, model.JobPending, CacheNone
		})
		return tea.Batch(a.msg.set(tr.F(i18n.MsgAdded, id), LevelInfo), func() tea.Msg {
			if err := p.AddPaper(ctx, paper); err != nil {
				return writeFailedMsg{prev: []PaperRow{prev}, err: fmt.Errorf("%s: %w", tr.T(i18n.MsgNotAdded), err)}
			}
			return nil
		})
	}
	return nil
}

// ---- pipeline ----

func (a *App) onPipeline(m pipelineMsg) tea.Cmd {
	var cmds []tea.Cmd
	if m.initial {
		if a.gotEvent {
			return nil
		}
	} else {
		a.gotEvent = true
		if !m.closed && a.sh.deps.Pipeline != nil && !a.quitting {
			cmds = append(cmds, waitPipeline(a.sh.deps.Pipeline.Events()))
		}
	}
	prevAPI := a.sh.snap.Get(model.StageFetch)
	a.sh.snap = m.Snap
	for _, t := range m.Messages {
		cmds = append(cmds, a.msg.set(t, LevelInfo))
	}
	if sum := m.Snap.Get(model.StageSummarize); sum.State == model.StageOffline && !a.warnedLLM {
		a.warnedLLM = true
		cmds = append(cmds, a.msg.set(ollamaDownMsg(a.sh.tr, sum.Err), LevelError))
	}
	if len(m.Changed) > 0 {
		ids := m.Changed
		st, ctx, tr := a.sh.deps.Store, a.sh.ctx, a.sh.tr
		cmds = append(cmds, func() tea.Msg {
			rows, err := st.PapersByIDs(ctx, ids)
			if err != nil {
				return statusMsg{text: tr.F(i18n.MsgRowsErrF, err.Error()), level: LevelError}
			}
			return rowsUpdatedMsg{rows: rows}
		})
		changed := map[string]bool{}
		for _, id := range ids {
			changed[id] = true
		}
		for _, v := range a.views {
			if pv, ok := v.(*paperView); ok && changed[pv.id] {
				cmds = append(cmds, pv.reload())
			}
		}
	}
	api := m.Snap.Get(model.StageFetch)
	fetchDone := (prevAPI.State == model.StageActive && api.State != model.StageActive) ||
		(!api.LastOK.IsZero() && !api.LastOK.Equal(a.lastFetchOK))
	if fetchDone {
		// The first snapshot only tells when the last fetch (cron, a
		// previous session) finished: nothing to report.
		report := prevAPI.State == model.StageActive || !a.lastFetchOK.IsZero()
		a.lastFetchOK = api.LastOK
		cmds = append(cmds, a.loadFeedsFor(report))
		if prevAPI.State == model.StageActive || len(a.curTab().list.rows) == 0 {
			cmds = append(cmds, a.reloadLists())
		}
	}
	if a.queueV != nil {
		cmds = append(cmds, a.queueV.onPipeline())
	}
	a.updateOp()
	return tea.Batch(cmds...)
}

// updateOp recomputes the "current operation" line.
func (a *App) updateOp() {
	now := a.sh.now()
	for _, sp := range a.sh.snap.Stages {
		if sp.Current != a.stageCur[sp.Stage] {
			a.stageCur[sp.Stage] = sp.Current
			a.stageStart[sp.Stage] = now
		}
	}
	a.op = opLine(a.sh.snap, a.sh.tr, func(id string) string {
		if r, ok := a.lookupRow(id); ok {
			return trunc(r.Title, 40)
		}
		return ""
	}, a.stageStart, now)
}

// ---- introspection for tests and the integration ----

// Focused returns the id of the focused view.
func (a *App) Focused() ViewID { return a.focused().ID() }

// Split reports whether a child view is open.
func (a *App) Split() bool { return a.disp.Child != nil }

// StatusLeft returns the left part of the focused view's status line.
func (a *App) StatusLeft() string { return a.statusOf(a.focused()).Left }

// Selected returns the paper under the cursor of the focused view.
func (a *App) Selected() (PaperRow, bool) {
	id, ok := a.focused().Selected()
	if !ok {
		return PaperRow{}, false
	}
	return a.lookupRow(id)
}

// Tabs returns the labels of the tabs and the index of the active one.
func (a *App) Tabs() (labels []string, active int) {
	for _, t := range a.tabs {
		labels = append(labels, t.label)
	}
	return labels, a.cur
}
