# tarxiv

**A keyboard-driven terminal reader for arXiv, with local LLM summaries and a searchable memory of everything you've skimmed.**

tarxiv works like an RSS reader in the spirit of [`tig`](https://jonas.github.io/tig/): start it, see what's new in your feeds, and decide what's worth reading from a one-line summary. Each paper gets a short "what is this about" summary from a local model, so you can tell without opening the PDF whether the original is worth your time. The summaries build up into a personal library you can search later with questions like *"where did I read about chunking after the encoder?"*

Everything runs locally: [Ollama](https://ollama.com) for the LLM and embeddings, SQLite for storage. No API keys and no cloud services.

> **Status:** early development. Core features work end to end, but the UI and config format may still change.

<!-- screenshot: added after the UI redesign lands -->

## Features

- **Feeds.** Each feed is a set of arXiv categories plus an optional arXiv query (`cat:cs.CL AND abs:"retrieval augmented"`), or a local filter on one of your tags. New papers are fetched on startup (unless a scheduled fetch ran less than `fetch.refresh_interval` ago) and every `fetch.refresh_interval` after that, and grouped by day. Feeds are shown as tabs with unread counts.
- **One-line summaries.** Every new paper is downloaded, run through `pdftotext`, and summarized by a local model (`gemma4:12b` through a bundled Modelfile). The summary covers the problem, the approach, key results with numbers, the topic in a few words, the kind of paper (method, system, benchmark, survey, theory, position), the background it needs (level 1–5 and the prerequisites to know), and **who should read the original**. The list shows each paper's topic and level next to its title. Summaries can be in any language; tags are always in English.
- **Reading state.** Papers are *new*, *later* or *seen*, plus a favourite flag. Opening a summary marks the paper as seen.
- **Memory search (RAG).** Summaries are embedded with `bge-m3` and stored in [sqlite-vec](https://github.com/asg017/sqlite-vec). Press `?` and ask in plain language. tarxiv combines vector kNN and FTS5 search with reciprocal rank fusion, then streams a short answer that cites papers as `[n]`.
- **LLM-suggested tags.** The model suggests tags for each paper, but none are applied until you accept them. Accept, reject or merge suggestions in the tags view. Accepted tags can then be used as feeds.
- **arXiv search.** Press `:` to run an ad-hoc arXiv API query. Add papers from the results to your library, or save the query as a new feed.
- **Progress for everything.** API requests, downloads, analysis and embedding run in the background, with `N/M` progress and an ETA in the status line. The UI never blocks.
- **Offline-friendly.** PDFs and extracted text are cached, and the library opens without a network connection or Ollama. Unfinished work is queued and resumes on the next start.
- **Polite to arXiv.** At most one API request every 3 seconds, at most 2 concurrent PDF downloads, and incremental fetching.

## How it works

```
arXiv API ──► fetch ──► download PDF ──► pdftotext ──► summarize (gemma4) ──► embed (bge-m3)
                │                                             │                     │
                └──────────────────── SQLite (papers, jobs, summaries, FTS5, sqlite-vec) ◄┘
                                                    ▲
                                           TUI (Bubble Tea)
```

Each stage is a job in a persistent SQLite queue. The LLM stages share one worker, so the summarizer and the embedding model never compete for VRAM.

## Requirements

- **Go 1.24+** to build. No cgo: SQLite and sqlite-vec run through WebAssembly ([ncruces/go-sqlite3](https://github.com/ncruces/go-sqlite3)).
- **[Ollama](https://ollama.com)** running locally, with these models:
  ```sh
  ollama pull gemma4:12b
  ollama pull bge-m3
  ```
  tarxiv creates its own `tarxiv-summarizer` and `tarxiv-ask` models from the embedded Modelfiles on first start, and recreates them only when a Modelfile changes. `ollama.base_model` in the config replaces their `FROM` line.
- **`pdftotext`** from poppler (`apt install poppler-utils`, `brew install poppler`).
- **`xdg-open`** or another opener for PDFs (configurable).
- A GPU with **≥ 12 GB VRAM** is recommended for `gemma4:12b` with a 24k context. On an RTX 4070 SUPER a full-text summary takes about **12 s** per paper; see [docs/BENCH.md](docs/BENCH.md).

## Install

Prebuilt binaries for Linux, macOS and Windows (amd64/arm64) are on the [Releases](https://github.com/thegriglat/tarxiv/releases) page.

With Go:

```sh
go install github.com/thegriglat/tarxiv/cmd/tarxiv@latest
```

or from source:

```sh
git clone https://github.com/thegriglat/tarxiv
cd tarxiv
make build        # → bin/tarxiv
```

## Quick start

```sh
tarxiv init                                   # config, database, Ollama models, pdftotext: checks and fixes
tarxiv init --from config.example.yml --force # optional: ready-made AI/LLM, SE and systems feeds
tarxiv
```

`tarxiv init` writes the default config if it is missing, creates the database, checks that Ollama answers, offers to pull missing base models (`--yes` pulls without asking, `--no-pull` never pulls), builds `tarxiv-summarizer` and `tarxiv-ask`, and checks `pdftotext` and the PDF opener. Anything missing is printed with the command that fixes it. `tarxiv doctor` runs the same checks without changing anything (`--json` for scripts). `tarxiv --init` still works and is the same as `tarxiv init`.

On the first start tarxiv fetches the last `fetch.initial_days` days of every feed and analyses them in the background, at ~11 s per paper on an RTX 4070 SUPER. Startup never waits for the network or Ollama. Press `h` at any time to see all keybindings.

> arXiv lists new submissions with a delay of 1–3 days, so a very small `initial_days` (e.g. `1`) can return nothing on the first run.

Without Ollama, the list and cached papers still work: the status line shows `✗ ollama`, summaries are queued for later, and `?` falls back to full-text search.

## Command line

Without a command `tarxiv` starts the TUI. The commands make the library scriptable: data goes to stdout, messages and progress to stderr, and everything except `fetch`, `add` and `ask` works offline. Exit codes: `0` ok, `1` fatal error, `2` partial failure (some feeds, papers or ids failed; the rest is done). `tarxiv <command> --help` documents every flag.

| Command | What it does |
|---|---|
| `tarxiv init` / `tarxiv doctor` | set up / check config, database, Ollama models, `pdftotext` |
| `tarxiv fetch` | fetch feeds, download, extract, summarize, embed; exit when the queue is drained |
| `tarxiv list` | list papers as TSV (`id date status title one_liner`), `--json` or `--format`; `--level N`, `--kind K` filter by summary |
| `tarxiv show ID...` | print the summary of papers (`--abstract`, `--text`, `--json`) |
| `tarxiv ask "question"` | RAG answer with `[n]` citations, then the papers found |
| `tarxiv add ID...` / `add -` | add papers by arXiv id or URL and queue them |
| `tarxiv mark seen\|later\|new\|fav\|unfav ID...` | set the reading status or favourite flag |
| `tarxiv cache stat` / `cache clean` | cache and per-feed statistics / delete papers outside the configured feeds (favourites and "later" are kept) and PDFs/text older than `cache.max_age_days` |
| `tarxiv resummarize --stale\|--all\|ID...` | summarize again after a prompt or model change |
| `tarxiv completion bash\|zsh\|fish` | shell completion |

IDs can be bare ids (`2412.01234`), versioned ids, `arXiv:` ids or abs/pdf URLs; `-` reads them from stdin, one per line.

```sh
tarxiv fetch --since 3d                 # catch up after a break (the incremental state never moves back)
tarxiv fetch --today --no-analyze       # only the newest day, summaries later
tarxiv fetch --fill-cache --fav         # download PDFs/text again after cache clean
tarxiv fetch --skip-if-locked           # cron: if the TUI or another fetch runs, note it and exit 0
tarxiv list --today --new               # what is new
tarxiv list --feed rag --since 1w --json | jq -r .title
tarxiv list --fav --format '{{.ID}}  {{.Title}}'
tarxiv list --since 1w --level 2 --kind survey   # easy reading: surveys a non-specialist can follow
tarxiv show 2412.01234 --abstract
tarxiv ask "where did I read about chunking after the encoder?"
tarxiv add https://arxiv.org/abs/2412.01234v2
```

`--today` means the latest submission day that has papers, not the calendar day: arXiv lists papers 1–3 days late and not on weekends.

Pick papers with [fzf](https://github.com/junegunn/fzf), read the summaries, then mark them seen:

```sh
tarxiv list --today --new | fzf -m --delimiter '\t' --with-nth 4,5 \
  --preview 'tarxiv show {1}' | cut -f1 | tee /dev/stderr | tarxiv mark seen -
```

### Scheduled fetching

`tarxiv fetch` is meant for cron and systemd timers: without a terminal it prints one plain line per progress change, so logs stay readable, and ends with a summary (papers fetched, per-stage counts, papers skipped because arXiv has no PDF for them, and how often the summarizer needed a retry). It refuses to start while the TUI is open (the TUI runs the same pipeline; exit code 1 then); with `--skip-if-locked` it prints a short note to stderr and exits 0 instead, which suits cron. Papers without a PDF (withdrawn, HTTP 404) are summarized from the abstract and listed as skipped; they do not cause exit code 2. A TUI opened after a scheduled fetch does not fetch again on startup unless the last fetch is older than `fetch.refresh_interval`. If you open the TUI while a scheduled fetch runs, the TUI shows that run's progress read-only and takes over when it exits. Only one pipeline runs at a time because a starting pipeline resumes interrupted jobs and two LLM workers would compete for VRAM; this is enforced with a lock file in `$XDG_STATE_HOME/tarxiv/pipeline.lock`.

A systemd user timer, every morning at 7:00 (`~/.config/systemd/user/tarxiv-fetch.service` and `.timer`):

```ini
# tarxiv-fetch.service
[Unit]
Description=tarxiv: fetch and summarize new arXiv papers
After=network-online.target ollama.service

[Service]
Type=oneshot
ExecStart=%h/go/bin/tarxiv fetch --timeout 2h --skip-if-locked

# tarxiv-fetch.timer
[Unit]
Description=Fetch arXiv feeds every morning

[Timer]
OnCalendar=*-*-* 07:00
Persistent=true

[Install]
WantedBy=timers.target
```

```sh
systemctl --user daemon-reload
systemctl --user enable --now tarxiv-fetch.timer
journalctl --user -u tarxiv-fetch      # progress and results
```

Or with cron:

```cron
0 7 * * *  $HOME/go/bin/tarxiv fetch --timeout 2h --skip-if-locked >> $HOME/.local/state/tarxiv/fetch.log 2>&1
```

If `cache.max_age_days` is set, `tarxiv fetch` also deletes cached PDFs and text older than that (except favourites) when it finishes.

## Configuration

The config lives at `~/.config/tarxiv/config.yml`. [`config.example.yml`](config.example.yml) is a commented example with feeds for AI/LLM, software engineering and systems. The comments include measured weekly volumes per category, which help you size your feeds.

```yaml
feeds:
  - name: rag
    categories: [cs.CL, cs.IR, cs.AI]
    query: 'abs:"retrieval-augmented" OR abs:RAG'
  - name: se-pl
    categories: [cs.SE, cs.PL]
  - name: moe
    tag: mixture-of-experts      # local feed over an accepted tag

summary:
  language: ru                   # language of summaries and answers

ui:
  language: en                   # interface language: en (default) or ru
```

`ui.language` sets the language of the interface; `summary.language` sets the language the model writes summaries in. They are independent: you can read Russian summaries in an English UI, or the other way round. On Linux and the BSDs PDFs open with `xdg-open`, on macOS with `open` and on Windows with `cmd /c start`. Set `ui.open_cmd` to use another program.

> **Sizing tip:** `cs.AI`, `cs.LG` and `cs.CL` together publish ~400 papers a day. The GPU can keep up (~1.3 h a day), but nobody can read that many summaries. Narrow broad categories with a `query`.

## Keys

The navigation is borrowed from `tig` and vim. Press `h` in the app for the full, always-current list.

| Key | Action |
|---|---|
| `j` / `k`, `↑` / `↓` | move |
| `Tab` / `Shift-Tab`, `1`–`9` | switch feed tab |
| `Enter` | open the paper card |
| `q` / `Esc` | back or close |
| `J` / `K` | next or previous paper inside the card |
| `Ctrl-O` | open the PDF (downloads it if missing) |
| `o` | open the arXiv abstract page |
| `*` / `l` / `s` | favourite, read later, toggle seen |
| `/`, `n` / `N` | search in the current view |
| `?` | ask your memory (RAG) |
| `:` | arXiv query |
| `v` | toggle compact rows |
| `T` / `p` / `f` | tags, job queue, feeds |
| `R` | refetch feeds |

## Files

tarxiv follows the XDG base directory spec (`XDG_CONFIG_HOME`, `XDG_DATA_HOME`, `XDG_CACHE_HOME`, `XDG_STATE_HOME`):

| What | Default path |
|---|---|
| Config | `~/.config/tarxiv/config.yml` |
| Database | `~/.local/share/tarxiv/tarxiv.db` |
| PDFs and text | `~/.cache/tarxiv/{pdf,text}/` |
| Log, prompt history, pipeline lock | `~/.local/state/tarxiv/{tarxiv.log,history.json,pipeline.lock}` |

Deleting the cache (or the age-based part of `tarxiv cache clean`) only removes PDFs and extracted text; `tarxiv fetch --fill-cache` brings them back. Summaries and embeddings, which make up your searchable memory, are kept in the database.
`tarxiv cache clean` also deletes papers that came only from feeds you have removed from the config, including their summaries; it asks first (or needs `--yes`), and `--dry-run` lists them.

## Development

```sh
make test     # go test -race ./...
make lint     # golangci-lint if installed, otherwise go vet + gofmt
```

- Tests run offline. arXiv responses come from recorded Atom fixtures, and Ollama is replaced by a fake HTTP server.
- `go run ./internal/tui/cmd/demo` runs the UI on fake data, with no backend (`--lang ru` for the Russian UI).
- Prompts and Modelfiles are in [`ollama/`](ollama) and [`prompts/`](prompts), and are embedded into the binary.

Releases are built by [GoReleaser](https://goreleaser.com) in GitHub Actions. Pushing a `vX.Y.Z` tag publishes binaries, checksums and a changelog.

Design documents are in [`docs/`](docs), currently in Russian: requirements, architecture, the TUI spec, prompt contracts and benchmarks.

## Acknowledgements

Thank you to arXiv for use of its open access interoperability. tarxiv is not affiliated with or endorsed by arXiv.

## License

[MIT](LICENSE)
