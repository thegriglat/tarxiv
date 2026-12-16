# tarxiv — requirements

A TUI arXiv reader in the spirit of `tig` and an RSS reader. Start it and see what is new in your feeds.
Every paper gets a one-line "what it's about" from a local LLM, which is enough to decide whether to open the original.
Over time the summaries build up into a personal memory, used by a "I read somewhere about …" RAG.

For now there is a single user (the author); open source comes later.

## 1. Environment (fixed)

| What | Value |
|---|---|
| GPU | RTX 4070 SUPER, 12 GB VRAM |
| RAM | 31 GB |
| Ollama | 0.40.x, local, `http://localhost:11434` |
| LLM | `gemma4:12b` (8 GB) → two custom models from Modelfiles in the repository: `tarxiv-summarizer` and `tarxiv-ask` |
| Embeddings | `bge-m3` (dimension 1024) via Ollama `/api/embed` |
| PDF → text | `pdftotext` (poppler), external dependency |
| Opening PDFs | `xdg-open` (configurable) |

VRAM consequence: gemma4:12b, its KV cache and bge-m3 barely fit together in 12 GB.
So the pipeline runs in phases: summaries first, then embeddings in a batch.

## 2. Stack

**Go** + Bubble Tea / Bubbles / Lip Gloss.
Why Go: the code is written by agents, and Go builds faster and is simpler for them. Background tasks with progress
map naturally onto goroutines + `tea.Msg`.

- SQLite: `github.com/ncruces/go-sqlite3` (no cgo) + `sqlite-vec` via
  `github.com/asg017/sqlite-vec-go-bindings/ncruces`; FTS5 for full-text search.
- Config: YAML (`gopkg.in/yaml.v3`).
- arXiv: own client on top of the Atom API (`export.arxiv.org/api/query`).
- Ollama: direct HTTP calls (`/api/chat` with `format` = JSON Schema, `/api/embed`, `/api/create`, `/api/show`).

## 3. Paths (XDG)

| What | Path |
|---|---|
| Config | `~/.config/tarxiv/config.yml` |
| DB | `~/.local/share/tarxiv/tarxiv.db` |
| PDF | `~/.cache/tarxiv/pdf/<arxiv_id>v<N>.pdf` |
| Extracted text | `~/.cache/tarxiv/text/<arxiv_id>v<N>.txt` |
| Log | `~/.local/state/tarxiv/tarxiv.log` |

## 4. Interface — modelled on tig

Core principles taken from tig:
- one line per item;
- columns without borders;
- each view on a single key;
- Enter splits the screen, `q` closes a view;
- each view has its own status line;
- the last screen line is for `/`, `:`, `?` input and for messages.

### 4.1 Main view (feed)

The mock-up below shows the `ru` UI with Russian summaries.

```
2026-12-15  N ●   2412.11873 {cs.CL} [rag]        Late-Chunking Retrieval — чанкинг после энкодера даёт +4.1 nDCG на BEIR без дообучения
2026-12-15  N ●★  2412.11802 {cs.LG}              Sparse MoE Routing… — роутинг по энтропии снижает дисбаланс экспертов в 3 раза
2026-12-15  N ↓   2412.11790 {cs.IR} [rag][eval]  RAGBench-2 — …анализ
2026-12-14  · ○   2412.10511 {stat.ML}            On Generalization of… — теория; полезно, только если занимаетесь PAC-Bayes
[rag] 2412.11873 - paper 1 of 47                         API ✓ · PDF ▕██████░░▏ 18/30 · LLM ▕██░░░░░░▏ 7/30 ~6m · emb 0/30
/late chunk
```

- Columns:
  - submission date (also the sort key: newest on top);
  - status: `N` — new, `L` — later, `·` — seen;
  - cache: `●` — PDF cached, `○` — not cached, `↓` — downloading, `✗` — error;
  - `★` — favourite;
  - arXiv id;
  - `{primary category}`;
  - `[accepted tags]`;
  - title (truncated) — the "what it's about" one-liner. Until analysis is done, the one-liner is replaced by `…analysing` (`…анализ`) or `—`.
- Grouping by day is done via the date column, as in tig. Separator lines `── 2026-12-15 (14) ──` are a config option.
- Status line:
  - on the left — `[feed] id - paper N of M` and the position percentage;
  - on the right — progress of background stages as `N/M` with a bar, and an ETA for the LLM.

### 4.2 Split: paper card (paper view)
Enter opens the card on the right (≈50/50). `O` maximises it, `Tab` switches focus, `q` closes it.

Top to bottom:
- title and id;
- authors, `{categories}`, dates;
- accepted `[tags]` and the ones suggested by the LLM;
- summary (F5);
- abstract;
- paper text from pdftotext, scrollable.

Its own status line: `[paper] id - line N of M`.

Opening the card sets the paper's status to `seen` if it was `new`.

### 4.3 Other views
| Key | View | tig equivalent |
|---|---|---|
| `m` | main — current feed | main |
| `f` | feeds — list of feeds with new-paper counts; Enter switches the feed | refs |
| `T` | tags — LLM-suggested tags with frequencies; accept / reject / merge | — |
| `p` | queue — pipeline queue, errors, retry | — |
| `h` | help, generated from the keymap | help |

### 4.4 Keys
- **Navigation** (as in tig): `j/k`, `↑/↓`, `Space`/`-`, `Ctrl-D`/`Ctrl-U`, `Home`/`End`, `Enter`, `Tab`, `O`, `<`, `q`, `Q`.
- **Search in a view:** `/` + `n`/`N` (highlighting, message "Line 3 matches 'x' (1 of 49)").
- **Statuses:** `l` — later, `s` — seen ⇄ new, `S` — mark all visible papers of the day as seen, `*` — favourite.
- **Actions:** `Ctrl-O` — open the PDF (download and open if missing), `o` — abs page in the browser,
  `a` — analyse now (move to the front of the queue), `r` — retry a failed job, `R` — refetch feeds.
- **Bottom-line input:** `:` — arXiv API query, `?` — question to the memory (RAG).
- **Filters:** `H` — hide/show seen papers; the "All" and "Favourites" feeds are available in view `f`.

## 5. Functional requirements

### F1. Feeds
- An arXiv feed = one or more arXiv categories (`cs.CL`, `cs.IR`, …) plus an optional arXiv API expression
  (`abs:"retrieval augmented"`). Defined in `config.yml`.
- A tag feed = a local filter by an accepted LLM tag (F4), with no API requests.
- New papers are fetched on every start and on `R`. There is no daemon.
  "New" = `submittedDate` later than the feed's last successful fetch (with a 1-day margin; duplicates are dropped by id).
  On first run, papers from the last `initial_days` days are fetched (3 by default).
- A paper that belongs to several feeds is stored once.

### F2. Statuses and favourites
- Status: `new` → `later` → `seen`. Favourite is a separate flag.
- `seen` is set automatically when the card is opened (the summary is viewed) or manually.
- No notes.

### F3. Cache
- PDFs and extracted text live in `~/.cache/tarxiv`. Whether a file exists is shown in the list (cache column).
- Everything in the cache and the DB is available offline.
- Cleanup: `cache.max_age_days` (0 = never). Only PDFs and text are removed; summaries and embeddings stay forever, as they are the RAG memory.

### F4. Tags
- arXiv categories come from the API and are used as filters and `{labels}`.
- During analysis the LLM suggests 3–5 tags. They are written to `tag_suggestions` and are **not** attached to the paper.
- View `T`: suggested tags with frequency (number of papers). Keys:
  - `A` — accept into the vocabulary;
  - `X` — reject permanently;
  - `e` — rename or merge into an existing tag (alias).
- An accepted tag immediately appears on all papers where it was suggested. It also applies to future papers.
- Accepted tags are passed to the LLM in the prompt as a preferred vocabulary, to reduce synonyms.
  Rejected tags are no longer shown.

### F5. Paper analysis (LLM summary)
The goal of the summary is to help decide whether to open the original, not to retell the paper.

The `tarxiv-summarizer` model returns strict JSON (Ollama `format` = JSON Schema):

```json
{
  "kind": "method | system | benchmark | survey | theory | position",
  "level": 3,
  "problem": "the problem being solved (one sentence)",
  "approach": "the key idea of the method (one sentence)",
  "results": ["main result with numbers from the paper", "..."],
  "prerequisites": ["concept 1", "concept 2"],
  "topic": "the paper's topic in 3–6 words",
  "read_if": "continuation of the phrase \"Read if …\"",
  "one_liner": "≤ 90 characters: what was done and what came out",
  "tags": ["tag-1", "tag-2", "tag-3"]
}
```

| Field | In the UI | Meaning |
|---|---|---|
| `one_liner` | "Summary" («Кратко») | what was done and what came out, ≤ 90 characters, the key number |
| `topic` | "About" («О чём») | topic in 3–6 words, a noun phrase, without the method name or judgements |
| `kind` | "Kind" («Тип») | what the paper mainly contributes: method, system, benchmark (and datasets/measurements), survey, theory, position |
| `level` | "Level" («Уровень») | background the reader needs: 1 — general reader … 5 — narrow specialist (anchors in docs/PROMPTS.md) |
| `prerequisites` | "Prerequisites" («Нужно знать») | 2–4 concepts to know beforehand; consistent with `level` |
| `problem`, `approach` | "Problem", "Approach" («Проблема», «Подход») | one sentence each |
| `results` | "Results" («Результаты») | 2–4 items, numbers only from the paper text |
| `read_if` | "Read if" («Читать, если») | who should open the original and when |
| `tags` | tags | 3–5 suggested tags (F4) |

Summaries made before these fields existed store `level = 0` and empty `topic`/`kind`/`prerequisites`: the UI simply
does not show them, and `tarxiv resummarize --stale` redoes such summaries. There are no "novelty" or "evidence strength" scores:
they were noisy between runs and duplicated "Kind".

- **All** new papers are analysed, one at a time, in queue order (newest first). No limits: the RAG history builds up by itself.
- Summary in Russian (`summary.language: ru`), tags in English kebab-case.
- Input:
  - title and abstract;
  - `pdftotext` text without the bibliography and appendices (heuristic on `References` / `Bibliography` / `Appendix` headings);
  - the text is trimmed to the token budget.
- If the PDF is unavailable, the summary is made from the abstract only and marked `source: abstract`.
- The DB stores the model, the Modelfile hash and the date together with the summary. There is a command to recompute when the prompt changes.

### F6. Modelfiles and prompts
- Two models based on `gemma4:12b`, each with its own Modelfile (its own SYSTEM and PARAMETER):
  - `ollama/summarizer.Modelfile` → `tarxiv-summarizer`: paper analysis, JSON summary. Low temperature, `num_ctx` ≈ 16k.
  - `ollama/ask.Modelfile` → `tarxiv-ask`: answers over RAG results. Small context, summaries only.
- Prompts are written by hand, kept in the repository and embedded into the binary via `embed`.
- On startup the app checks both models. If a model is missing or its Modelfile hash changed, it is created via `/api/create`; progress is shown in the status bar.

### F7. RAG — "I read somewhere about …"
- Every finished summary (`title + one_liner + problem + approach + results + tags`) is passed through `bge-m3`.
  The vector is stored in a sqlite-vec `vec0` table (float[1024], cosine distance).
- `?` in the bottom line, a free-form query. The search is hybrid:
  - kNN over vectors;
  - FTS5 over title, abstract and summary;
  - results merged via RRF.
- The result is a list of papers with one-liners in main view format; Enter opens the card.
- On top of the results, `tarxiv-ask` writes a short answer over the top-N summaries with `[1] [2]` references.
  The answer streams into a split on the right; the list itself is available immediately.
- Search covers summaries only. Full paper text does not go into RAG (maybe in v2).

### F8. Search
- `/` — search and highlight in the current view (`n`/`N`).
- `:` — arXiv API query; the result opens as a temporary main view. From there:
  - `+` — add the paper to the library (it enters the pipeline);
  - `W` — save the query as a feed in the config.
- `?` — RAG (F7).

### F9. Background pipeline and progress
- Stages: `fetch (API) → download PDF → extract text → summarize (LLM) → embed`.
- The job queue is stored in SQLite (`jobs`), so after a restart work resumes where it stopped.
  Errors are retried with exponential backoff, up to 3 attempts. Then the job becomes `failed` with the error text (visible in the card and in view `p`).
- Concurrency:
  - API — sequential, no more than 1 request per 3 s (arXiv requirement);
  - downloads — 2 threads;
  - LLM — 1 thread;
  - embeddings — in batches.
- VRAM: embeddings are computed when the summarize queue is empty or a batch has accumulated (`embed_batch`).
  Before that, gemma is unloaded (`keep_alive: 0`).
- Progress is always shown as `N/M` per stage in the main view status line: `PDF 18/30 · LLM 7/30 ~6m · emb 0/30`.
  The LLM ETA is a moving average of time per paper. The current operation and errors are written to the bottom line.
- The UI never blocks: the list is read from the DB immediately and rows update as they become ready.

### F10. Config (example)

```yaml
feeds:
  - name: rag
    categories: [cs.CL, cs.IR]
    query: 'abs:"retrieval augmented" OR abs:RAG'
  - name: ml
    categories: [cs.LG, stat.ML]
  - name: moe
    tag: mixture-of-experts      # local tag feed
fetch:
  initial_days: 3
  max_results_per_feed: 200
pipeline:
  download_workers: 2
  embed_batch: 16
ollama:
  url: http://localhost:11434
  base_model: gemma4:12b
  summarizer_model: tarxiv-summarizer
  ask_model: tarxiv-ask
  embed_model: bge-m3
  input_token_budget: 16000
summary:
  language: ru
rag:
  top_k: 10
  answer: true
ui:
  day_separators: false
  hide_seen: false
  open_cmd: xdg-open
cache:
  max_age_days: 0
```

## 6. Non-functional requirements
- A single static binary. External dependencies are only `ollama`, `pdftotext`, `xdg-open`.
- Offline operation: without network or Ollama the app opens and shows everything from the DB.
  Unavailable stages are marked in the status line; the app does not crash.
- Startup to first frame under 300 ms; fetching happens in the background.
- `Q` exits cleanly: unfinished jobs stay in the queue.
- Politeness towards arXiv:
  - at least 3 s between API requests;
  - a User-Agent with the project name;
  - no more than 2 concurrent PDF downloads.
- Tests:
  - arXiv client — on recorded Atom fixtures;
  - Ollama — via a fake HTTP server;
  - DB — on a temporary file;
  - TUI — `teatest` for key scenarios.

## 7. Out of scope (v1)
Not part of v1:
- notes;
- BibTeX and Zotero;
- sync between machines;
- daemon and notifications;
- rendering formulas and images;
- RAG over full text;
- multiple users.

## 8. Open questions (resolved along the way; each has a default)
1. `num_ctx` for the summarizer: start with 16k, measure VRAM and speed on real papers.
   If it can't cope — 8k or an "introduction + conclusions" scheme.
2. One-liner length: check on a real list at your own terminal width.
3. What to do after a month without running: limit to `max_results_per_feed`.
