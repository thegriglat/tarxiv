package tui

import (
	"context"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/thegriglat/tarxiv/internal/i18n"
	"github.com/thegriglat/tarxiv/internal/model"
)

// View is a pane of the UI (docs/TUI.md §10.1). Views receive actions
// (not raw keys) through actionMsg, plus their data messages.
type View interface {
	ID() ViewID
	Key() int // unique instance key for routing data messages
	Init() tea.Cmd
	Update(tea.Msg) (View, tea.Cmd)
	SetSize(w, h int) // h excludes the status line
	View() string     // exactly h lines of w cells
	Status() StatusLine
	// Search returns the line indices matching m (data in memory).
	Search(m matcher) []int
	SetHighlight(m matcher)
	CursorLine() int
	SetCursorLine(i int)
	Selected() (paperID string, ok bool)
}

// rowsView is implemented by views that hold paper rows; root patches them
// for optimistic updates and live refreshes.
type rowsView interface {
	View
	patchRow(id string, fn func(*PaperRow)) (prev PaperRow, ok bool)
	replaceRows(rows []PaperRow)
	rowByID(id string) (PaperRow, bool)
}

// actionHandler lets a view take over an article action (queue: r/a,
// feeds: r, tags: A X e H).
type actionHandler interface {
	handles(a Action) bool
}

// spinnerView reports whether a visible spinner needs ticks.
type spinnerView interface {
	spinning() bool
}

// Level of a prompt-line message.
type Level int

// Message levels.
const (
	LevelInfo Level = iota
	LevelError
)

// shared is the state every view can read.
type shared struct {
	deps    Deps
	cfg     Config
	th      *Theme
	tr      *i18n.Catalog // ui.language
	km      *Keymap
	ctx     context.Context
	snap    model.Progress
	feeds   []FeedInfo
	feedsOK bool
	frame   int
	nextKey int
}

func (s *shared) now() time.Time { return s.cfg.Now() }

func (s *shared) newKey() int {
	s.nextKey++
	return s.nextKey
}

func (s *shared) spinner() string { return s.th.g.spin(s.frame) }

// ---- messages ----

type actionMsg struct {
	a   Action
	key string
}

type pipelineMsg struct {
	Snap     model.Progress
	Changed  []string
	Messages []string
	closed   bool
	initial  bool // Snapshot() at start, not an event: no re-wait
}

type papersLoadedMsg struct {
	key      int
	seq      int
	rows     []PaperRow
	err      error
	firstNew bool // put the cursor on the first new paper
}

// Requests from views to the root (returned by enter()).
type openPaperMsg struct {
	id     string
	detail *PaperDetail // ready detail for papers outside the library
}

type selectFeedMsg struct{ feed FeedInfo }

type openTagMsg struct {
	name      string
	suggested bool
}

type rowsUpdatedMsg struct{ rows []PaperRow }

type paperLoadedMsg struct {
	key  int
	id   string
	d    PaperDetail
	err  error
	keep bool // reload after a change: keep the scroll position
}

type textLoadedMsg struct {
	key  int
	id   string
	text string
	err  error
}

type ragRowsMsg struct {
	key     int
	rows    []PaperRow
	ftsOnly bool
	err     error
}

type answerStartMsg struct {
	key int
	req int
	ch  <-chan AnswerChunk
	err error
}

type answerChunkMsg struct {
	key   int
	req   int
	ch    <-chan AnswerChunk
	chunk AnswerChunk
	eof   bool
}

type arxivLoadedMsg struct {
	key    int
	start  int
	papers []PaperDetail
	total  int
	err    error
}

type feedsLoadedMsg struct {
	feeds  []FeedInfo
	err    error
	report bool // after a fetch: report its outcome
}

type tagsLoadedMsg struct {
	key   int
	stats []TagStat
	err   error
}

type jobsLoadedMsg struct {
	key  int
	jobs []JobRow
	err  error
}

type statusMsg struct {
	text  string
	level Level
}

// writeFailedMsg rolls back optimistic row changes.
type writeFailedMsg struct {
	prev []PaperRow
	err  error
}

// tagsChangedMsg is sent after a tag operation succeeded.
type tagsChangedMsg struct{ text string }

type clearMsgTick struct{ seq int }
type refreshTick struct{}
type followTick struct{ seq int }
type spinnerTick struct{}
type clockTick struct{}
type queueReloadTick struct{ key int }

// feedsDirtyMsg asks the root to reload the feeds (tab counters).
type feedsDirtyMsg struct{}

// feedSavedMsg: W saved an arXiv query as a feed.
type feedSavedMsg struct{ name string }

type historyLoadedMsg struct{ h map[string][]string }

// ---- command helpers ----

func msgCmd(m tea.Msg) tea.Cmd { return func() tea.Msg { return m } }

func infoCmd(text string) tea.Cmd { return msgCmd(statusMsg{text: text}) }

func errCmd(text string) tea.Cmd { return msgCmd(statusMsg{text: text, level: LevelError}) }
