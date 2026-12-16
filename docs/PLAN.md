# tarxiv — implementation plan

Requirements: [REQUIREMENTS.md](REQUIREMENTS.md). Code is written by agents in milestones; each milestone
ends with a working binary, green tests and a check of the acceptance criteria.

## Repository layout

```
cmd/tarxiv/main.go          # flags, config loading, TUI startup
internal/config/            # YAML, XDG paths, defaults, validation
internal/store/             # SQLite: migrations, repositories, FTS5, sqlite-vec
internal/arxiv/             # Atom API client, rate limiter, parsing, query building
internal/fetch/             # feed logic: "what's new since last time"
internal/pipeline/          # job queue, stage workers, progress events
internal/pdf/               # download to cache, pdftotext, text cleanup, trimming to budget
internal/llm/               # Ollama client: chat(format), embed, create, show
internal/summary/           # prompt, JSON Schema, response validation, tags
internal/search/            # local filter, hybrid RAG (kNN + FTS5 + RRF)
internal/tui/               # tig-style Bubble Tea: views (main, paper, feeds, tags, queue, help),
                            # split manager, per-view status line, bottom prompt line, keymap
ollama/summarizer.Modelfile # FROM gemma4:12b + SYSTEM + PARAMETER → tarxiv-summarizer
ollama/ask.Modelfile        # FROM gemma4:12b + SYSTEM + PARAMETER → tarxiv-ask
prompts/summary.tmpl        # user part of the summary prompt (text/template)
prompts/ask.tmpl            # user part of the RAG answer prompt
testdata/                   # Atom fixtures, a small PDF, recorded Ollama responses
```

## DB schema (draft)

```sql
papers(id TEXT PK,            -- 2412.01234 (without version)
       version INT, title, authors_json, abstract, primary_cat, cats_json,
       published_at, updated_at, pdf_url, fetched_at,
       status TEXT CHECK(status IN ('new','later','seen')) DEFAULT 'new',
       favorite INT DEFAULT 0)
feed_papers(feed TEXT, paper_id TEXT, PRIMARY KEY(feed, paper_id))
feed_state(feed TEXT PK, last_fetch_at, last_submitted_at)
files(paper_id PK, pdf_path, pdf_state, text_path, text_state, error)
summaries(paper_id PK, one_liner, topic, kind, level, prerequisites_json, problem, approach,
          results_json, read_if, source TEXT, model, prompt_hash, created_at)
tags(name PK, state TEXT CHECK(state IN ('accepted','rejected')), alias_of TEXT NULL)
tag_suggestions(paper_id, tag, PRIMARY KEY(paper_id, tag))
-- a paper's accepted tags = tag_suggestions ⋈ tags(state='accepted'); no separate table needed
jobs(id PK, paper_id, stage TEXT, state TEXT, attempts INT, next_run_at, error, updated_at)
papers_fts USING fts5(title, abstract, one_liner, summary, content='', ...)
paper_vec USING vec0(paper_id TEXT PRIMARY KEY, embedding float[1024] distance_metric=cosine)
```

## Milestones

### M0. Skeleton (≈0.5 day)
- `go mod`, package layout, Makefile (`build`, `test`, `lint`), golangci-lint.
- `config`: YAML loading, XDG paths, default config generated on first run.
- `store`: open DB, load sqlite-vec, migrations, `PRAGMA journal_mode=WAL`.
- **Acceptance:** `tarxiv --init` creates the config and DB; `SELECT vec_version()` works; tests are green.

### M1. arXiv and the list (≈1.5 days)
- `arxiv`: query building (categories + query), pagination, `submittedDate desc` sorting,
  1 request / 3 s limiter, retries, Atom parsing (id + version, authors, categories, links).
- `fetch`: incremental fetch based on `feed_state`, dedup, linking to feeds.
- `tui`: tig-style skeleton — view stack, split, a status line per view, bottom prompt line,
  keymap as the single source of truth (help is generated from it too).
- Main view: columns (date, status, cache, ★, id, {cat}, [tags], title — one-liner), tig-like navigation,
  `/` + `n/N`, statuses (`l`, `s`, `S`, `*`), `H`, view `f` with the feed list and new-paper counters.
- `N/M` progress of the API stage in the status line (skeleton for all stages).
- **Acceptance:** on startup, fresh papers from 2 feeds in the config are shown, grouped by day;
  a second run neither duplicates nor refetches old papers; statuses persist between runs;
  an offline run shows the cache from the DB.

### M2. Downloads, cache, paper card (≈1 day)
- `pipeline`: `jobs` queue in the DB, workers, retries, progress events → `tea.Msg`.
- `pdf`: download to `~/.cache/tarxiv/pdf` (atomic: `.part` → rename), `pdftotext`, cleanup
  (hyphenation at line breaks, headers/footers), cutting off References/Appendix, trimming to the token budget.
- Cache column in the main view; paper view in a split (Enter / `Tab` / `O` / `q`): metadata, abstract, text;
  auto-`seen` on open; `Ctrl-O`, `o`.
- Queue view `p`; `r` retries a failed job; per-stage `N/M` progress in the status line.
- **Acceptance:** after startup, PDFs of new papers download in 2 threads with progress; `Ctrl-O` opens
  the PDF; after `kill -9` mid-download, the next run resumes without leaving broken files.

### M3. LLM summary (≈1.5 days)
- `llm`: Ollama client; check/create `tarxiv-summarizer` and `tarxiv-ask` from embedded Modelfiles by hash.
- `summary`: prompt (Modelfile SYSTEM + `prompts/summary.tmpl` with title/abstract/text/accepted tags),
  JSON Schema in `format`, validation (one_liner length, enum fields), one retry on an invalid response,
  fallback to the abstract when there is no PDF.
- All new papers are analysed in turn (newest first), with no limits; `a` moves a paper to the front of the queue.
- One-liner in the main view, full summary in the paper view; `LLM N/M ~ETA` in the status line.
- `tarxiv resummarize [--all|--stale]` command — recompute when prompt_hash changes.
- **Acceptance:** on 20 real papers all summaries are valid; time per paper and peak VRAM
  at `num_ctx` 16k are recorded in `docs/BENCH.md`; manual check of 10 summaries: they are enough to decide
  whether to open the paper.

### M4. Embeddings, search, RAG (≈1 day)
- `embed` stage (bge-m3, in batches), runs after the summarize phase (`keep_alive: 0` for gemma).
- FTS5 index over title/abstract/summary.
- `?` in the bottom line: query → kNN + FTS5 → RRF → temporary main view with one-liners;
  on the right, the `tarxiv-ask` answer over the top-N summaries streams in with `[n]` references.
- `:` — arXiv API query into a temporary main view; `+` adds to the library, `W` saves as a feed.
- **Acceptance:** queries like "there was something about speeding up attention on long context" find
  the right paper in the top 5 on one's own library (≥ 8 of 10 prepared queries).

### M5. Tags (≈1 day)
- Store suggested tags; view `T`: frequencies, `A` accept / `X` reject / `e` merge.
- Accepted tags go into the prompt as a vocabulary; filter by tag; tag feeds from the config.
- **Acceptance:** after 50 papers, < 30 % of the vocabulary are synonyms; an accepted tag is immediately visible on papers
  and works as a feed.

### M6. Polish (≈1 day)
- Help view `h` from the keymap, `day_separators` option, tig-like colours (configurable), cache cleanup by `max_age_days`.
- Handle Ollama/network/pdftotext being unavailable with clear messages.
- README: installation, config, Modelfile, key bindings.

## How agents work
- One milestone = one branch/PR; the agent reads REQUIREMENTS.md and this plan and writes tests along with code.
- Interfaces between packages (`store`, `llm.Client`, `arxiv.Client`) are fixed in M0–M1 so that
  M2–M5 can partly run in parallel (M3 and M5 after M2; M4 after M3).
- Prompts and both Modelfiles are written by hand before M3 (summarizer) and M4 (ask); the agent only embeds them and writes validation.

## Risks
| Risk | Mitigation |
|---|---|
| gemma4:12b + 16k context does not fit in 12 GB / is slow | measure in M3; reduce `num_ctx`, cut input down to intro + conclusion |
| Summaries "retell" the paper instead of helping decide | `topic`/`kind`/`level`/`prerequisites`/`read_if` fields + prompt iterations on a reference set of 10 papers |
| Garbage after pdftotext (two-column layout) | no `-layout`, heuristic cleanup; if quality is poor — arXiv HTML version in v2 |
| Synonym explosion in LLM tags | vocabulary of accepted tags in the prompt, alias merging in the UI |
| arXiv API limits | 3 s limiter, incremental fetch, `max_results_per_feed` |

## Agent execution

Work happens on `main`. Agents in a parallel wave work in separate git worktrees and commit to their own branch;
the orchestrator merges branches into `main` and resolves conflicts (usually only `go.mod`/`go.sum`).

### Wave A — design and skeleton (parallel)
| Agent | Output | Writes to |
|---|---|---|
| **tui-design** | `docs/TUI.md`: screen layout, columns and truncation rules for widths 80/120/160+, status lines, prompt line, split, keymap, colours, empty and error states, Bubble Tea model architecture (view stack, messages) | `docs/TUI.md` only |
| **scaffold** (M0) | Go module, `config`, `store` (migrations, FTS5, sqlite-vec), domain types, contract interfaces between packages (`docs/ARCHITECTURE.md`), Makefile, linter | code + `docs/ARCHITECTURE.md` |

### Wave B — per-package implementation (parallel, after A)
| Agent | Milestones | Packages |
|---|---|---|
| **arxiv** | M1 backend | `internal/arxiv`, `internal/fetch` + Atom fixtures |
| **pipeline-pdf** | M2 backend | `internal/pipeline`, `internal/pdf` |
| **llm** | M3–M4 backend | `internal/llm`, `internal/summary`, `internal/search`, draft Modelfiles/prompts (final versions written by hand) |
| **tags** | M5 backend | store queries and tag logic, tag feeds |
| **tui** | M1–M5 UI per `docs/TUI.md` | `internal/tui` on top of the interfaces, with fake implementations for `teatest` |

### Wave C — integration
| Agent | Output |
|---|---|
| **integrate** | `cmd/tarxiv` wires the packages together; end-to-end run against real arXiv and Ollama (a few papers); fixes at the seams; M6 |
| **review** | independent review of `main` for bugs; fixes in a separate pass |

Rules for all agents: tests along with code, `make test lint` green before committing; live
arXiv requests only to record fixtures (≥3 s between requests); Ollama in tests only via a fake server
(there is one GPU and parallel agents must not share it); Modelfiles and prompts are drafts marked `DRAFT`.
