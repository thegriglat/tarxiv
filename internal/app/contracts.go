package app

import (
	"github.com/thegriglat/tarxiv/internal/model"
	"github.com/thegriglat/tarxiv/internal/tui"
)

// The adapters implement the data ports declared by the TUI
// (internal/tui/ports.go, docs/TUI.md §10.4); these aliases keep the
// adapter code short.
type (
	Status      = model.Status
	Summary     = model.Summary
	JobState    = model.JobState
	CacheState  = tui.CacheState
	PaperRow    = tui.PaperRow
	FileInfo    = tui.FileInfo
	JobRow      = tui.JobRow
	PaperDetail = tui.PaperDetail
	FeedKind    = tui.FeedKind
	FeedInfo    = tui.FeedInfo
	PaperQuery  = tui.PaperQuery
	TagState    = tui.TagState
	TagStat     = tui.TagStat
	AnswerChunk = tui.AnswerChunk

	Store    = tui.Store
	Pipeline = tui.Pipeline
	Search   = tui.Search
	Env      = tui.Env
)

// Cache states (column ○ ↓ ● ✗).
const (
	CacheNone   = tui.CacheNone
	CacheBusy   = tui.CacheBusy
	CacheOK     = tui.CacheOK
	CacheFailed = tui.CacheFailed
)

// Analysis / job states as the TUI expects them: "" none, pending is
// "queued".
const (
	JobNone    JobState = ""
	JobQueued           = model.JobPending
	JobRunning          = model.JobRunning
	JobDone             = model.JobDone
	JobFailed           = model.JobFailed
)

// Feed kinds; the pseudo feeds "All", "Favorites" and "Later" have an empty Name.
const (
	FeedAll       = tui.FeedAll
	FeedFavorites = tui.FeedFavorites
	FeedArxiv     = tui.FeedArxiv
	FeedTag       = tui.FeedTag
	FeedLater     = tui.FeedLater
)

// Tag states of the tags view.
const (
	TagSuggested = tui.TagSuggested
	TagAccepted  = tui.TagAccepted
	TagRejected  = tui.TagRejected
	TagAlias     = tui.TagAlias
)
