# tarxiv — architecture

Requirement sources: [REQUIREMENTS.md](REQUIREMENTS.md), [PLAN.md](PLAN.md), [TUI.md](TUI.md).
This document fixes the packages, the contracts between them and the rules for wave B agents.
The contracts (interfaces and types below) change only through the orchestrator.

## 1. Packages and responsibilities

| Package | Responsible for | Depends on | Owner (wave B) |
|---|---|---|---|
| `cmd/tarxiv` | flags (`--init`, `--config`, `--version`), dependency wiring, TUI startup | everything | integrate (C) |
| `internal/model` | domain types: `Paper`, `PaperItem`, `Summary`, `Feed`, `FeedState`, `Files`, `Tag*`, `Job`, `Stage`, `Progress` | — | scaffold; changes via the orchestrator |
| `internal/config` | YAML config (F10), defaults, validation, `--init`, XDG paths and cache paths | `model` | scaffold |
| `internal/store` | SQLite: migrations, papers/feeds/files/summaries/tags/jobs, FTS5, sqlite-vec | `model` | scaffold; tags — **tags** |
| `internal/arxiv` | Atom API: query, pagination, 3 s limiter, retries, parsing | `model` | **arxiv** |
| `internal/fetch` | incremental feed fetch based on `feed_state`, dedup, linking to feeds | `arxiv`, `store`, `config` | **arxiv** |
| `internal/pdf` | PDF download (atomic), `pdftotext`, cleanup, trimming for the LLM | `model` | **pipeline-pdf** |
| `internal/pipeline` | job queue, stage workers, VRAM phases, progress | `store`, `fetch`, `pdf`, `summary`, `llm`, `config` | **pipeline-pdf** |
| `internal/llm` | Ollama HTTP client: chat (JSON Schema, streaming), embed, create, show | — | **llm** |
| `internal/summary` | prompt, JSON Schema, validation, retry, fallback to the abstract | `llm`, `model`, `prompts`, `ollama` | **llm** |
| `internal/search` | hybrid RAG: kNN + FTS5 + RRF, `tarxiv-ask` answer | `store`, `llm`, `summary` | **llm** |
| `internal/tui` | Bubble Tea per `docs/TUI.md`; its own Store/Pipeline/Search/Env ports + fakes | `model`, `config` (+ `pipeline` types) | **tui** |
| `ollama/` | `go:embed` of the Modelfiles (`summarizer.Modelfile`, `ask.Modelfile`) | — | **llm** (`DRAFT` drafts) |
| `prompts/` | `go:embed` of the `summary.tmpl`, `ask.tmpl` templates | — | **llm** (`DRAFT` drafts) |
| `testdata/` | shared fixtures (Atom responses, a small PDF, Ollama responses) | — | each in its own subdirectory |

`ollama/` and `prompts/` are Go packages at the root because `go:embed` cannot see parent directories.

## 2. Contracts

Principle: **the interface is declared in the provider package** next to its implementation (`arxiv.Client`, `llm.Client`, …).
The consumer depends on the interface and is tested with a fake. In M0 each provider has a stub
(`Stub` or `HTTPClient`/`Runner`) returning `errors.New("not implemented")` — the code compiles and
wave B replaces the bodies. Exceptions:
- `store` — the concrete `*store.Store` (tests use a temporary file; no fake needed);
- `tui` — consumer ports from `docs/TUI.md` §10.4 (its own row types); integrate writes the adapters to the backend.

### 2.1 arxiv

```go
type Query struct {
    Categories     []string  // OR: cat:cs.CL OR cat:cs.IR
    Expr           string    // raw arXiv expression, ANDed with the categories
    IDs            []string  // id_list
    SubmittedAfter time.Time // submittedDate > …; zero — no bound
    Start, MaxResults int    // sorting is always submittedDate desc
}
type Page struct { Papers []model.Paper; Total, Start int }

type Client interface {
    Query(ctx context.Context, q Query) (Page, error) // one page; pagination via q.Start
}
var ErrUnavailable, ErrBadQuery error
func New(opts Options) *HTTPClient // Options{BaseURL, UserAgent, MinInterval}
```
The "≥ 3 s between requests" limit is enforced inside the client for all callers.

### 2.2 fetch

```go
type Result struct { Feed string; Fetched int; Added []string }
type Fetcher interface {
    FetchFeed(ctx context.Context, feed model.Feed) (Result, error) // arXiv feeds only
}
```
Window: `LastSubmittedAt − 1 day` (or `now − initial_days` on first run), up to `max_results_per_feed`.
On success — `store.SetFeedState`. `Added` — ids that entered the library for the first time.

### 2.3 pdf

```go
type Downloader interface {
    Download(ctx context.Context, p model.Paper, dst string) error // dst.part → fsync → rename
}
type Extractor interface {
    Extract(ctx context.Context, pdfPath, textPath string) error  // pdftotext + cleanup, atomic write
}
func TrimForLLM(text string, tokenBudget int) string // without References/Appendix, trimmed to budget
var ErrUnavailable, ErrNoPdftotext error
```
Cache paths: `config.Paths.PDFPath(id, ver)`, `config.Paths.TextPath(id, ver)`.

### 2.4 llm

```go
type Message struct { Role, Content string }
type ChatRequest struct {
    Model string; Messages []Message
    Format json.RawMessage     // JSON Schema → Ollama "format"
    Options map[string]any     // temperature, num_ctx, …
    KeepAlive *time.Duration   // 0 — unload after the response
}
type ChatResponse struct { Content string; PromptTokens, EvalTokens int; Duration time.Duration }
type CreateProgress struct { Status string; Percent int }
type ModelInfo struct { Name, Modelfile, System, Parameters, Hash string }

type Client interface {
    Chat(ctx context.Context, req ChatRequest, onChunk func(delta string)) (ChatResponse, error)
    Embed(ctx context.Context, model string, inputs []string) ([][]float32, error)
    EnsureModel(ctx context.Context, name, modelfile string, onProgress func(CreateProgress)) (created bool, err error)
    Show(ctx context.Context, name string) (ModelInfo, error)
    Unload(ctx context.Context, model string) error
}
var ErrUnavailable, ErrModelNotFound error
```
`onChunk == nil` — no streaming. `EnsureModel` recreates the model if it is missing or the Modelfile hash differs
(where to store the hash is up to the llm agent, e.g. in a `SYSTEM` comment or the `LICENSE` field).

### 2.5 summary

```go
type Input struct { Paper model.Paper; Text string; AcceptedTags []string } // Text == "" → abstract only
type Summarizer interface {
    Summarize(ctx context.Context, in Input) (model.Summary, error) // valid summary with Source/Model/PromptHash
    PromptHash() string
}
func EmbedText(p model.Paper, s model.Summary) string // implemented: title+one_liner+problem+approach+results+tags
var ErrInvalid error
```

### 2.6 search

```go
type Result struct { PaperID string; Rank int; Score float64; VecRank, FTSRank int }
type AnswerChunk struct { Text string; Done bool; Err error }
type Searcher interface {
    Hybrid(ctx context.Context, query string, k int) (results []Result, ftsOnly bool, err error)
    Answer(ctx context.Context, query string, paperIDs []string) (<-chan AnswerChunk, error)
}
```
Building blocks in store: `SearchFTS(ctx, text, limit) []store.Hit`, `NearestPapers(ctx, vec, k) []store.Hit`
(`Hit{PaperID, Score}`, lower is better). Without Ollama, `Hybrid` uses FTS only and returns `ftsOnly = true`.

### 2.7 pipeline

```go
type Progress = model.Progress // Stages []StageProgress{Stage, State, Done, Total, Failed, Current, ETA, Percent, Err, LastOK}
type Event struct { Snap Progress; PaperIDs []string; Message string }

type Pipeline interface {
    Start(ctx context.Context) error
    Events() <-chan Event
    Snapshot() Progress
    Refetch(feeds ...string)       // R
    Prioritize(paperID string)     // a
    Retry(jobID int64)             // r in view p
    RetryPaper(paperID string)     // r on a paper
    EnsurePDF(ctx context.Context, paperID string) (path string, err error) // Ctrl-O
    AddPaper(ctx context.Context, p model.Paper) error                      // + from : results
    Stop(timeout time.Duration) error
}
type Deps struct {
    Config config.Config; Paths config.Paths; Store *store.Store
    Fetcher fetch.Fetcher; Downloader pdf.Downloader; Extractor pdf.Extractor
    Summarizer summary.Summarizer; LLM llm.Client; Now func() time.Time
}
func New(deps Deps) *Runner
```
The signatures match the `Pipeline` port from `docs/TUI.md` §10.4, so the TUI uses `pipeline.Pipeline`
directly. Commands without `ctx` are asynchronous and do not block the UI; their errors arrive via `Events`.

### 2.8 store (concrete type)

| Group | Methods |
|---|---|
| Lifecycle | `Open(ctx, path, ...Option)`, `Close`, `VecVersion`, `SchemaVersion`; options `WithClock`, `WithRetryPolicy` |
| Papers | `UpsertPapers(ctx, feed, []Paper) (added []string)`, `GetPaper`, `ListPapers(ctx, PaperFilter) []PaperItem`, `CountPapers`, `SetStatus(ctx, status, ids...)`, `SetFavorite` |
| Feeds | `GetFeedState`, `SetFeedState` |
| Files | `GetFiles`, `SetPDF`, `SetText` |
| Summaries | `SaveSummary` (summary + tag suggestions + FTS atomically), `GetSummary`, `StaleSummaries(promptHash)` |
| Tags | `TagSuggestions`, `AcceptedTags`, `PaperTags`, `AcceptTag`, `RejectTag`, `AliasTag(name, target)` |
| Jobs | `EnqueueJob`, `RequeueJob`, `ClaimJobs(ctx, stage, n)`, `ClaimNext`, `CompleteJob`, `FailJob`, `RetryJob`, `PrioritizePaper`, `ResetRunningJobs`, `GetJob`, `ListJobs(JobFilter)`, `JobCounts` |
| Search | `SearchFTS`, `FTSQuery`, `UpsertEmbedding`, `NearestPapers` |

`PaperFilter{Feed, Tag, HideSeen, FavoritesOnly, IDs, Limit, Offset}`: "All" is an empty filter, "Favourites" is
`FavoritesOnly`, a tag feed is `Tag`, search results are `IDs`. Sorting — `published_at desc`.

## 3. DB schema

Migrations live in `internal/store/migrations/NNNN_name.sql` (embedded via `embed`); the version is `PRAGMA user_version`,
each migration runs in its own transaction. New migrations are only appended; old ones are never edited.
Differences from the draft in PLAN.md:
- `papers.num INTEGER PRIMARY KEY` + `id TEXT UNIQUE`: a stable rowid for `papers_fts` (the rowid of tables with a TEXT PK
  may change after `VACUUM`);
- all times are `INTEGER` unix seconds UTC, `0` means unknown;
- `files`: separate `pdf_error`/`text_error`; `jobs`: `priority`, `created_at`, `UNIQUE(paper_id, stage)`;
- `papers_fts` stores content (not `content=''`): the data is small, and in exchange `UPDATE`, `snippet()` and `highlight()` work;
- `tags.alias_of`: an alias is a `state='accepted'` row pointing to the canonical tag; chains are flattened.
  A paper's accepted tags = `tag_suggestions ⋈ tags(state='accepted')` with `coalesce(alias_of, name)`.

Indexes: `papers(published_at desc, id desc)`, `papers(status)`, partial `papers(favorite)`,
`jobs(stage, state, priority desc, next_run_at)`, `tag_suggestions(tag)`, `feed_papers(paper_id)`.

## 4. Pipeline data flow

```
start: ResetRunningJobs → EnsureModel(summarizer, ask) → fetch arXiv feeds
       (tarxiv fetch: all feeds; TUI: only "stale" ones, see below)

fetch   ─ Fetcher.FetchFeed ─▶ store.UpsertPapers ─▶ EnqueueJob(id, download)
download─ ClaimJobs(download) ─▶ Downloader.Download(PDFPath) ─▶ SetPDF(ready) ─▶ Enqueue(extract)
extract ─ ClaimJobs(extract)  ─▶ Extractor.Extract(TextPath)  ─▶ SetText(ready) ─▶ Enqueue(summarize)
summarize─ ClaimJobs(summarize, 1) ─▶ TrimForLLM ─▶ Summarizer.Summarize ─▶ SaveSummary ─▶ Enqueue(embed)
embed   ─ ClaimJobs(embed, embed_batch) ─▶ LLM.Unload(summarizer) ─▶ LLM.Embed(EmbedText…) ─▶ UpsertEmbedding
```
- A download/extract error does not block analysis: once attempts are exhausted (or on `ErrNoPdftotext`) the pipeline enqueues
  `summarize`, and the summary is made from the abstract (`source: abstract`).
- The next stage is enqueued with the finished job's priority (`job.Priority`), so `a` "pulls" a paper
  through all stages.
- VRAM phases: `embed` runs when the `summarize` queue is empty or `embed_batch` jobs have accumulated;
  before that gemma is unloaded (`Unload`), and the LLM stage is `StagePaused` meanwhile.
- Recomputing summaries (`tarxiv resummarize`): `StaleSummaries(hash)` → `RequeueJob(id, summarize)`.
- **Auto refresh in the TUI** (`Deps.AutoRefresh`, `pipeline/refresh.go`): on startup the TUI fetches only those
  arXiv feeds whose last successful fetch (`feed_state.last_fetch_at`, by any process, e.g. a cron
  `tarxiv fetch`) was longer ago than `fetch.refresh_interval` (`nil` → 1 h). After that each feed
  is fetched again one interval after its last fetch (`DueFeeds`). `0` disables periodic
  refresh, but not the startup fetch. `R` (`Refetch`) always fetches. The TUI's own timer is disabled
  (`cli/tui.go` zeroes `tui.Config.RefreshInterval`).
- **No PDF on arXiv** (`pdf.ErrNoPDF`: withdrawn paper, HTTP 404/410) is not an error: the download job
  becomes `done` with the reason in `error` (`store.SkipJob`, `model.Job.Skipped`), `pdf_state = error`,
  and the summary is made from the abstract. `tarxiv fetch` lists such papers as `skipped` and does not exit with code 2;
  `r` in the TUI (`RetryPaper`) also retries skipped jobs.
- **Idempotent enqueueing:** there is exactly one job per `(paper_id, stage)` (`UNIQUE`).
  `EnqueueJob` does nothing if the job already exists; `RequeueJob` keeps a pending job single
  (its priority only increases) and does not touch a running one but marks it `rerun = 1`: when the attempt
  ends (`CompleteJob`/`SkipJob`/`FailJob*`), the job goes back to `pending` instead of running twice
  concurrently. Extraction that finds no PDF enqueues download only if it is not already queued or running
  (`ensureDownload`).

## 5. Concurrency model

- **One process, no daemon.** Queue state lives only in SQLite (`jobs`); after `kill -9`,
  `ResetRunningJobs` on startup is enough.
- **DB:** `database/sql` with a connection pool, WAL, `busy_timeout=10s`, `_txlock=immediate` (a write transaction
  takes the lock immediately — no deadlock on upgrade). Readers (TUI) are not blocked by writers.
  `ClaimJobs` is a single `UPDATE … RETURNING` transaction; a job is handed to exactly one worker.
- **Workers** (in `pipeline`): API — 1 goroutine with the limiter in the client; download — `download_workers` (≤ 2);
  extract — 1; summarize — 1; embed — 1 (in batches). A worker waits on a "wake up" channel + a timer until the nearest
  `next_run_at` instead of polling the DB in a loop.
- **Progress:** workers never block on sending to `Events()`: the channel is buffered and events are coalesced
  (latest `Snap` + union of `PaperIDs`). The TUI throttles redraws itself.
- **Cancellation:** all I/O methods take a `context.Context`; `Stop`/context cancellation interrupts HTTP and `pdftotext`
  (`exec.CommandContext`). An interrupted job stays `running` and returns to the queue on the next start
  (or the worker returns it to `pending` itself on a graceful stop).
- **No global state:** dependencies are passed through constructors (`Deps`, `Options`). The exception is
  `sqlite3.Binary`, which is set by importing `sqlite-vec-go-bindings/ncruces` (do not import
  `github.com/ncruces/go-sqlite3/embed` alongside it).

## 6. Errors

- Wrap with context: `fmt.Errorf("download %s: %w", id, err)`; check with `errors.Is/As`.
- Contract sentinels: `store.ErrNotFound`, `arxiv.ErrUnavailable`, `arxiv.ErrBadQuery`, `llm.ErrUnavailable`,
  `llm.ErrModelNotFound`, `pdf.ErrUnavailable`, `pdf.ErrNoPdftotext`, `summary.ErrInvalid`.
  `*ErrUnavailable`/`ErrNoPdftotext` → stage `StageOffline` (`API ✗ offline`, `LLM ✗ ollama`, `PDF ✗ pdftotext`;
  the labels are `pipeline.Offline*` constants); the app keeps running. A sentinel that repeats the label
  is omitted from the message text: `LLM ✗ ollama: dial tcp …: connection refused`, not
  `LLM ✗ ollama: llm: ollama unavailable: …` (`offlineCause`).
- Pipeline messages (`Event.Message`: the TUI hint line and the `note:` lines of `tarxiv fetch`) are English
  `pipeline.Msg*` constants in `pipeline/messages.go`, so they can be localised in one place.
- A job error → `store.FailJob(id, err.Error())`: retry with exponential backoff (30 s, 60 s, …, up to 1 h);
  after 3 attempts — `failed` with the error text (visible in the card and in view `p`). Offline errors do not
  consume an attempt: the job comes back via `RequeueJob`/`RetryJob` once things recover.
- Do not panic on input data; `log/slog` goes to `~/.local/state/tarxiv/tarxiv.log`, not stdout (the TUI is there).
- Config validation collects all errors at once, with the field path: `feeds[1].name: duplicate feed "rag"`.

## 7. Testing

- `make test` = `go test -race ./...`; `make lint` = golangci-lint if installed, otherwise `go vet` + `gofmt -l`.
- Table-driven tests, `t.TempDir()`, no outbound network calls.
- **DB:** real SQLite on a temporary file (`store.Open(ctx, filepath.Join(t.TempDir(), "x.db"), store.WithClock(...))`).
  The first open compiles the wasm (≈ 1 s, ≈ 10 s under `-race`) — once per test process.
- **arXiv:** recorded Atom responses in `testdata/arxiv/*.xml`, served via `httptest.Server`; the limiter
  is tested with a replaceable clock/`MinInterval`. Live requests only to record fixtures (≥ 3 s apart).
- **Ollama:** only a fake HTTP server (`httptest.Server`), recorded responses in `testdata/ollama/` (incl. the NDJSON stream of
  `/api/chat`, `/api/embed`, 404/500 errors). Real Ollama is forbidden in tests — there is one GPU.
- **PDF:** a small PDF in `testdata/pdf/`; tests using `pdftotext` are skipped (`t.Skip`) if the binary is missing.
- **Pipeline:** fakes of `fetch.Fetcher`, `pdf.Downloader/Extractor`, `summary.Summarizer`, `llm.Client` in `_test.go`
  + a real store on a temporary file.
- **TUI:** `teatest` following the scenarios in `docs/TUI.md` §12, in-memory port fakes.

## 8. Rules for wave B agents

1. Write only to your own packages (table in §1) and your own `testdata/<package>/` subdirectory. Other packages only
   via their interfaces and fakes in your own `_test.go`.
2. The §2 contracts are not changed silently. If you need a new method/field, add it to your implementation and describe
   the contract change in the commit message and the report to the orchestrator; breaking signature changes go only through it.
3. `internal/model` and `internal/store` are shared. Need a new store query — add a **new** file
   `internal/store/<topic>.go` + a test and, if the schema needs changing, a **new** migration with the next number; do not
   change existing methods and migrations. The **tags** agent owns `internal/store/tags.go`.
4. `go.mod`/`go.sum`: add dependencies via `go get`; do not change the versions of existing ones
   (especially `ncruces/go-sqlite3` — see §9).
5. Before committing: `make build test lint` green; the orchestrator resolves `go.sum` conflicts.
6. Modelfiles and prompts are drafts marked `DRAFT`; the final text is written by hand.

## 9. Dependencies

| Module | Version | Note |
|---|---|---|
| `github.com/ncruces/go-sqlite3` | v0.21.3 | **do not upgrade** without checking: the wasm from `sqlite-vec-go-bindings` v0.1.6 is built for the go-sqlite3 v0.19–v0.21 ABI (v0.17 has a different `go_busy_timeout` signature, v0.22+ needs `RuntimeConfig` with threads, v0.24+ lacks `go_final`) |
| `github.com/asg017/sqlite-vec-go-bindings` | v0.1.6 | sqlite-vec v0.1.6, SQLite 3.47.0 with FTS5 |
| `github.com/tetratelabs/wazero` | v1.8.2 | indirect |
| `gopkg.in/yaml.v3` | v3.0.1 | config |

Compatibility checks — `TestOpenMigratesAndReopens` (vec_version, WAL) and `TestVectorSearch`.
