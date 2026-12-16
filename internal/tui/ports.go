package tui

import (
	"context"
	"time"

	"github.com/thegriglat/tarxiv/internal/model"
	"github.com/thegriglat/tarxiv/internal/pipeline"
)

// This file declares the data ports of the TUI (docs/TUI.md §10.4). The TUI
// depends only on these interfaces; adapters from the backend packages are
// written by the integration step, tests and the demo use package fake.

// CacheState is the cache column of a row (○ ↓ ● ✗).
type CacheState int

// Cache states.
const (
	CacheNone   CacheState = iota // no PDF
	CacheBusy                     // downloading or extracting
	CacheOK                       // PDF and text are ready
	CacheFailed                   // download or extraction failed
)

// PaperRow is a light-weight list row (no abstract, no summary body).
type PaperRow struct {
	ID        string // arXiv id without version
	Version   int
	Published time.Time

	Status    model.Status // new | later | seen
	Favorite  bool
	InLibrary bool // false for ":" results that are not stored yet

	Cache    CacheState
	Analysis model.JobState // "" none, pending (queued), running, done, failed

	PrimaryCat string
	Tags       []string // accepted tags, aliases resolved, sorted

	Title        string
	OneLiner     string // summary one-liner, empty until analysed
	Topic        string // summary topic ("what it is about"); empty until analysed or for a pre-v2 summary
	Kind         string // summary kind (model.Kinds); empty like Topic
	Level        int    // summary level 1–5; 0 unknown
	AbstractLead string // first sentence of the abstract (for non-library rows)

	Rank int // RAG rank 1..k; 0 otherwise
}

// FileInfo describes a cached PDF or text file.
type FileInfo struct {
	State     model.FileState
	Path      string
	SizeBytes int64 // final size (or expected size while downloading)
	DoneBytes int64 // downloaded so far (FileDownloading)
	Pages     int   // text only: number of \f-separated pages
	Err       string
	Attempts  int
}

// JobRow is a pipeline job as shown in the queue and paper views.
type JobRow struct {
	ID          int64
	PaperID     string
	Title       string
	Stage       model.Stage
	State       model.JobState
	Attempts    int
	MaxAttempts int // usually 3
	Priority    int
	NextRunAt   time.Time // pending jobs waiting for a retry have NextRunAt > now
	StartedAt   time.Time // running jobs
	UpdatedAt   time.Time
	Err         string
	Position    int           // 1-based position in the stage queue (pending only)
	QueueLen    int           // number of queued jobs of the stage
	Typical     time.Duration // typical duration of the stage (paper view "usually ~1m10s"), 0 unknown
}

// PaperDetail is everything the paper view shows.
type PaperDetail struct {
	Row       PaperRow
	Authors   []string
	Cats      []string // all categories, primary first
	Updated   time.Time
	Abstract  string
	Summary   *model.Summary // nil if there is none
	Suggested []string       // suggested tags that are neither accepted nor rejected
	PDF       FileInfo
	Text      FileInfo
	Jobs      []JobRow // unfinished/failed jobs of the paper
}

// FeedKind is the kind of a feeds view row.
type FeedKind int

// Feed kinds. The pseudo feeds "All", "Favorites" and "Later" come first.
const (
	FeedAll FeedKind = iota
	FeedFavorites
	FeedArxiv
	FeedTag
	// FeedLater is the pseudo feed of papers marked read-later (status
	// later); its Total is their number, New is 0.
	FeedLater
)

// FeedInfo is a row of the feeds view.
type FeedInfo struct {
	Name      string // "" for the pseudo feeds (labels are fixed by the UI)
	Kind      FeedKind
	Def       string // human readable definition: `cs.CL cs.IR + abs:RAG` or `#moe (tag)`
	New       int
	Total     int
	LastFetch time.Time
	LastErr   string // e.g. "503"; empty if the last fetch succeeded
}

// PaperQuery selects the papers of a list (published desc, id desc).
// Zero value = all papers.
type PaperQuery struct {
	Feed         string // arXiv or tag feed name
	Favorites    bool
	Later        bool   // status later only
	Tag          string // accepted tag
	SuggestedTag string // papers where the tag is suggested
}

// TagState of a TagStat.
type TagState int

// Tag states as shown in the tags view.
const (
	TagSuggested TagState = iota
	TagAccepted
	TagRejected
	TagAlias
)

// TagStat is a row of the tags view.
type TagStat struct {
	Name         string
	State        TagState
	AliasOf      string // for TagAlias
	Count        int    // number of papers with the tag (suggested or accepted)
	RecentTitles []string
}

// Store is the read/write port to the library.
type Store interface {
	ListFeeds(ctx context.Context) ([]FeedInfo, error)
	ListPapers(ctx context.Context, q PaperQuery) ([]PaperRow, error)
	PapersByIDs(ctx context.Context, ids []string) ([]PaperRow, error)
	Paper(ctx context.Context, id string) (PaperDetail, error)
	PaperText(ctx context.Context, id string) (string, error)
	SetStatus(ctx context.Context, ids []string, s model.Status) error
	SetFavorite(ctx context.Context, id string, on bool) error
	TagStats(ctx context.Context) ([]TagStat, error)
	AcceptTag(ctx context.Context, name string) (affected int, err error)
	RejectTag(ctx context.Context, name string) error
	// RenameTag merges from into an existing accepted tag, or accepts from
	// under the new name (from becomes an alias of to).
	RenameTag(ctx context.Context, from, to string) (affected int, err error)
	Jobs(ctx context.Context) ([]JobRow, error)
}

// Pipeline is the port to the background pipeline. It is the method set of
// pipeline.Pipeline without Start, so *pipeline.Runner satisfies it as is.
type Pipeline interface {
	Events() <-chan pipeline.Event
	Snapshot() model.Progress
	Refetch(feeds ...string)
	Prioritize(paperID string)
	Retry(jobID int64)
	RetryPaper(paperID string)
	EnsurePDF(ctx context.Context, paperID string) (path string, err error)
	AddPaper(ctx context.Context, p model.Paper) error
	Stop(timeout time.Duration) error
}

// AnswerChunk is a piece of a streamed RAG answer; the last one has Done.
type AnswerChunk struct {
	Text string
	Done bool
	Err  error
}

// Search is the port to arXiv search and RAG.
type Search interface {
	// Arxiv runs a raw arXiv query (submittedDate desc). Rows of papers that
	// are already in the library carry their library state (InLibrary,
	// Status, Cache, OneLiner, …).
	Arxiv(ctx context.Context, query string, start, n int) (papers []PaperDetail, total int, err error)
	// Retrieve returns the RAG hits with Rank 1..k; ftsOnly when embeddings
	// are unavailable.
	Retrieve(ctx context.Context, question string) (rows []PaperRow, ftsOnly bool, err error)
	// Answer streams an answer over rows (citation order [1], [2], …).
	Answer(ctx context.Context, question string, rows []PaperRow) (<-chan AnswerChunk, error)
}

// Env is the port to the config file and the OS.
type Env interface {
	SaveFeed(name, query string) error // append {name, query} to config.yml
	Open(target string) error          // ui.open_cmd for PDFs and URLs
}

// Deps are the collaborators of the App.
type Deps struct {
	Store    Store
	Pipeline Pipeline
	Search   Search
	Env      Env
}
