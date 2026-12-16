# tarxiv — TUI specification

Requirements: [REQUIREMENTS.md](REQUIREMENTS.md) §4, F2–F9; plan: [PLAN.md](PLAN.md).
This document is the contract for the **tui** agent (`internal/tui`) and for the backend agents (section 10.4: which
operations the TUI expects from store/pipeline/search). Key behaviour follows `tig` 2.5.8; the look is calm:
three levels of text (normal, dim, one accent), no coloured columns (§8).

The mock-ups below are excerpts from the golden files `internal/tui/testdata/*.golden` (demo library `fake`, no escape sequences).
**Note:** the mock-ups show the `ru` UI (`ui.language: ru`); the default `en` UI uses English labels in the same layout.

## 1. Screen and views

### 1.1 Regions

```
 tab bar (1 line)
 view content (column header + rows)   │ content of the second view
 view status line                      │ view status line
 prompt/message line (1 line, last line of the screen)
```

- The first line is the **tab bar** (§1.4), the last is the **prompt line**: input for `/`, `:`, `?`, `e`/`W` and messages (§4).
- Each visible view occupies a rectangle; its last line is the view's **status line** (§3).
- **Margins.** Text never touches the edges: all screen content (tabs, rows, status, prompt) has one empty cell
  on the left and on the right; the split separator has one empty cell on each side. The paper view body is indented by
  one more cell (2 on the left in total), and the wrap width leaves 2 on the right.
- No borders. The vertical split separator is a single `│` column (`separator`, dim) spanning the full height of the views,
  including the status line.
- Minimum size is 50×10. Below that, the whole screen shows `Window too small (need ≥ 50×10)`
  (`Окно слишком маленькое (нужно ≥ 50×10)`); all keys except `Q`/`Ctrl-C` are ignored.
- Every frame is exactly W×H cells (test `TestFrameSize` at 80/120/160/190): no line wraps or
  scrolls the terminal.

### 1.2 Paper card and split

The morning routine — open, page through new papers tab by tab (`Space` jumps to the next new one, §2.4), mark the interesting ones
(`*`, `l`), close — does not need `Enter`: on a wide screen the paper card is always visible next to the list.
There is no auto-advance after `*`/`l`: only the user moves the cursor.

| Mode | Behaviour |
|---|---|
| `W ≥ 140`, `ui.split: true` (default) | **split**: list on the left, `floor((W-1)·ui.split_ratio)` wide (default 0.55), `│`, card on the right. The card **follows the cursor** (updates 80 ms after the last movement). `Enter` moves focus to the card (scroll abstract/text), `Esc`/`q` return focus to the list; `O` maximizes the card, `q` restores |
| `W < 140` or `ui.split: false` | **full-width list only** (the one-liner is the main thing being read and needs the width); `Enter` opens the card full screen, `q`/`Esc` go back, `J`/`K` next/previous paper, `Space` next new |

The threshold is 140, not 100: at 100–130 columns the split truncated the one-liner for almost every paper, and "Read if"
(«Читать, если») fell off screen (evaluation of 16.12.2026).

- The card is shown for tab lists (main, tag tabs, `:` tabs); in a `?` tab the right side holds the answer (§6.5).
- In split the list stays two-line (one-liners are read right in the list); `v` toggles compact mode (§2.3).
- `Ctrl-W` (view-next) focuses the other split view (in narrow mode it shows the other one). `Tab` is taken by tabs.
- The RAG answer (§6.5) sits next to its list from `W ≥ 100`.
- `O` (maximize): the focused view becomes the only visible one.
- In the card, `J`/`K`, `Ctrl-N`/`Ctrl-P` move to the next/previous list row; `j`/`k`, `↓`/`↑` scroll the card.
- Split focus is shown by the status line: the focused view's left part is in normal colour, the other one is dim.

### 1.3 View stack (history)

Layout state is `Display{parent View, child View|nil, focus, maximized}`. The root holds
`history []Display` (at most 32 entries); each tab has its own saved layout.

- `f T p h` push the current `Display` onto `history` and show the view full screen (singleton, with its own cursor).
- Switching tabs (`Tab`, `Shift-Tab`, `1`–`9`, `Enter` in feeds, `m`) clears `history` and restores the tab's layout.
- `q` (view-close): if a child is focused, close it (in split, return focus to the list; a paper opened over an answer
  returns to the answer); otherwise `history.pop()`; otherwise, on a temporary tab, close the tab (return to the one it
  was opened from); on a permanent tab, quit (like `q` in tig's main). The split card is not closed by this.
- `Esc` first clears search highlighting; otherwise in the card, answer, feeds, tags, queue and help it acts as `q`;
  in a tab list it only hides the message.
- `<` (back): restore `history.pop()` in full. Empty history shows `No previous view`.
- `Q`, `Ctrl-C` quit from any state. The pipeline gets `Stop()` with a 2 s timeout.

### 1.4 Tabs

The first screen line is the tab bar; switching feeds via `f` is no longer needed:

```
 все 214 │ ✶ 9 │ ◷ 3 │ llm-agents 48 │ ai4code 17 │ nlp-ru │ ?late chunk ✕ │ :abs:rag ✕
```

- **Permanent tabs** are the pseudo-feeds "all" («все»), "✶" (favourites) and "◷" (saved for later, status `later`) plus the feeds
  from the config (arXiv feeds and tag feeds), in `Store.ListFeeds` order. A feed's number is its count of `new` papers
  (`FeedInfo.New`, reread after status changes and fetches); for "✶" and "◷" it is the **collection size**
  (`FeedInfo.Total`). Tabs without a number are dim. The current tab is `tab.current` (accent, bold).
- The "✶" and "◷" lists are reread every time the tab is shown (`*` and `l` change their contents). `l` on a "◷" row
  returns the paper to `new`; the row stays until the tab is shown again.
- **Temporary tabs** are marked `✕`: `?question` (RAG, §6.5), `:query` (arXiv, §6.6), `#tag` (Enter in tags, §6.2).
  They open at the end of the bar and are activated immediately; `q` on a temporary tab closes it; `W` on a `:` tab
  saves the query as a permanent feed (it appears as a tab once feeds are reread).
- `Tab` / `Shift-Tab` — next/previous (wrapping), `1`–`9` — by number (except in answer, where digits are references).
- Each tab has its own list view: cursor, scroll, `H`, `v` and the open card are preserved across switches.
  A permanent tab's list is loaded the first time it is shown; the cursor is then placed **on the first new paper**
  (no new ones — on the first row), and this does not make it `seen` (§2.4).
- If the bar does not fit, labels of **inactive** tabs are shortened first (to 4 cells with `…`, numbers stay), so at
  80 columns all tabs of seven feeds are visible (§9.8). If that is still not enough, the bar scrolls so the active
  tab is visible; clipped edges are marked `‹` / `›` (dim; accent if feeds with new papers are beyond the edge).
- A temporary tab's label is truncated to 20 cells.

## 2. Paper lists (main, tag tabs, rag, arxiv)

### 2.1 List item

Sorted by `published_at desc, id desc` (rag — by rank). By default an item is **two lines**, with no blank lines between items:

```
 ▐∙ Late-Chunking Retrieval: Encoding Before Splitting Improves Dense Retrieval  3   [rag]   ⇣ ◌
 ▐  чанкинг после энкодера даёт +4.1 nDCG на BEIR без дообучения
```

| Cells | Content |
|---|---|
| 0 | cursor bar `▐` (`accent`) or space |
| 1 | marker: `✶` favourite (accent; dim when seen), `∙` new (accent), `◷` later (dim), otherwise empty |
| 2 | space |
| 3… | line 1: **title**: new papers use `title.new` (bright white bold), seen ones `title.seen` (248: quieter than new, but brighter than the dim one-liner at 245), the rest (later, outside the library) `title`; truncated with `…` only where the right-hand columns begin |
| right | **"Lvl"** («Ур») — the `level` digit 1–5 (dim; empty if unknown) · `[tags]` (accepted, space-separated, `+N` tail, dim) · glyph column (no header): PDF glyph, space, analysis glyph |
| line 2 | indented two cells past the start of the title: the **"Gist" one-liner** («Кратко», dim); until a summary exists, the first sentence of the abstract (dim); empty if there is none |

There are at least 2 spaces between the title and each right-hand column; the title is truncated before it touches a column.
There is no "About" (`topic`) column in the list: the topic is long, was almost always truncated and repeated the one-liner; it is in
the card (§5.1).
No arXiv id, no date, no markers on "normal" rows: glyphs appear only when something is off.

**Glyph column** (3 cells, §8.1): PDF — `⇣` downloading/extracting, `◦` no PDF, `✗` error (red); analysis —
`◌` queued, spinner `⠋⠙⠹…` (accent, ticks every 100 ms, only while the row being analysed is visible), `✗` failed (red),
empty — done. Papers outside the library (`:` results) have no marker or glyphs; line 2 is the first sentence of the abstract.

**RAG:** the title is preceded by rank `[1]`…`[10]` (5 cells, `accent`).

### 2.2 Column header and width rules

Under the tab bar each list has a fixed (non-scrolling) dim header line aligned with the columns:
`Title / Gist … Lvl  Tags` (`Название / Кратко … Ур  Теги`; in compact mode just `Title`). The glyph column has no header.
Widths depend on the **view pane width** `w` (without margins). The title always keeps **at least 45 % of `w`**: the tags
column is added while this rule holds (when space is short it narrows to its minimum rather than disappearing at once):

| `w` | Lvl | tags | glyphs |
|---|---|---|---|
| ≥ 150 | 2 | max(4, min(max in list, 28)), at least 8 | 3 |
| 100–149 | 2 | max(4, min(max, 18)), at least 8 | 3 |
| 50–99 | 2 | — | 3 |
| 40–49 | — | — | 3 |
| < 40 | — | — | — |

The tags column is hidden if no paper in the list has tags; "Lvl" is hidden if the list has no library papers
(`:` results entirely outside the library). Hidden columns are hidden in the header too. The arXiv category and topic are shown in the card (§5.1).
Widths are measured in terminal cells (`x/ansi`), truncation is by cells.

### 2.3 Compact mode and day separators

- `v` toggles two lines ⇄ one line (marker + title + columns, one-liner hidden). Each tab has its own mode.
- Feed and tag lists are always grouped by day with lines like `── вт 16 дек ───…` (dim, abbreviated weekday and
  month, UTC). A separator is not a data row: the cursor skips it, it is not counted in `N/M`,
  and `S` (mark day) works on the day of the row under the cursor. rag (by rank) and arxiv (search) have no separators.
  (`ui.day_separators` no longer has any effect.)

### 2.4 Cursor, seen and refresh

- **Initial position.** When a tab is first shown, the cursor is on the **first new** paper (no new ones — on the first row).
- **seen = the user moved the cursor onto the row.** Only **cursor movement by a key** marks papers (`j/k`, arrows,
  `J/K`, `PgDn/PgUp`, `Ctrl-D/U`, `Home/End`, `Ctrl-E/Y`, `n/N` and `/`, `Space`, reference digits in answer), as does opening
  the card (`Enter`): the paper the cursor lands on becomes `seen` immediately — no delay — in all lists and
  tabs; tab counters decrease. Showing a tab (`Tab`, `1`–`9`, `→`), loading or rereading a list, and the
  initial position mark nothing: **paging through tabs does not lose a tab's first paper**.
- A row the cursor was on without being moved there (initial position, `Space` jumping to another tab) is also
  marked `seen` by the first movement: the user saw it and moved on. Leaving a tab without moving keeps it
  `new`. (The "movement only" option was chosen; there is no marking by delay.)
- `s` returns a paper to `new` (the cursor won't touch it again until it leaves and comes back); the cursor does not change `later`.
- **`Space` — next new.** Moves the cursor to the next `new` paper in the tab (after the cursor, then from the top); if the
  tab has no new papers left, it switches to the next tab with new papers (wrapping; "✶", "◷" and temporary tabs are skipped),
  puts the cursor on its first new paper, and the prompt line shows `New papers: tab "ml"`.
  No new papers anywhere — `No new papers`.
  In a full-screen card `Space` pages through papers the same way, staying in the card; in other views `Space` is page down.
- **Auto refresh.** It is scheduled by the pipeline (`pipeline.Deps.AutoRefresh`, ARCHITECTURE §4), not by a TUI timer:
  at startup only feeds whose last successful fetch (by any process, e.g. cron `tarxiv fetch`)
  was longer than `fetch.refresh_interval` ago (default 1h) are fetched; after that each feed is fetched one interval after
  its last fetch. `0` disables periodic refresh (the startup fetch remains). `R` always fetches. When a fetch finishes, lists are reread: new papers land in their days,
  the cursor stays on the same paper **and on the same screen row**, tab counters go up, and the prompt line shows
  `+7 new, 0 errors` (§4.3).

### 2.5 Highlighting

- The cursor highlights **both lines** of the item: the `▐` bar (accent) in column 0 and a soft `cursor` background
  (color236; bright black in 16 colours); text colours inside (dim, red) are preserved.
- Views without focus still have a cursor.
- `/` matches use `search` (black on accent) over any colour.
- Scrolling is like tig, but an item's second line is always visible together with its first; `PgDn` is one page (`Space` in
  tab lists is next new, §2.4).

## 3. Status lines

Plain text with no background: the `left part` on the left, the `right part` (progress) flush right, at least 2 spaces between them.
No position percentage. The focused view's left part uses `status` (normal colour); the second split view's is dim.

### 3.1 Left part per view

| View | Format | Example |
|---|---|---|
| lists | `[tab] N/M` + notes | `[all] 11/214 · seen hidden: 112` |
| paper | `[tab] N/M · <id>v<ver>` | `[rag] 11/47 · 2612.11873v2` |
| rag | `[?question] N/M` | `[?late chunking] 2/10 · FTS only` |
| arxiv | `[:query] N/M · in library: K` | `[:abs:"late chunking"] 1/214 · in library: 13` |
| feeds | `[feeds] <feed> N/M` | `[feeds] rag 3/6` |
| tags | `[tags] <tag> N/M` | `[tags] chunking 2/64` |
| queue | `[queue] <stage> <id> N/M` | `[queue] summarize 2612.11744 1/23` |
| help | `[help] N/M` | `[help] 1/110` |
| answer | `[answer] <state>` | `[answer] tarxiv-ask · 10 summaries · 8.2s` |

Empty list — `0/0`; before loading — `loading…`.

### 3.2 Pipeline progress (right part)

Shown in the status line of lists, paper (full screen), feeds and queue; in split only on the parent. Text
with glyphs only, dim; errors in red; **empty when the pipeline is idle**:

```
⟳ 1/3  ⇣ 3/10  ⠹ 7/8 ~7s  ⋄ 2/30
```

| Stage | Display |
|---|---|
| feed fetch (API) running | `⟳ 1/3` |
| PDF (download + pdftotext) | `⇣ 3/10` |
| LLM (summarize) | `⠹ 7/8 ~7s` — spinner, ETA (EMA × remaining; `~?` before the first measurement) |
| LLM paused (embed running) | `⋯ 7/30` |
| model creation | `⠹ model 45%` |
| embeddings | `⋄ 2/30` |
| failures in the wave | ` ✗2` after the counter (red) |
| no network / Ollama unavailable / no `pdftotext` | `✗ offline` / `✗ ollama` / `✗ pdftotext` (red) |

A stage with nothing done and nothing running in the wave (`emb 0/30`) is not shown.
`N/M` is done/total in the current wave (a wave ends when the stage has no queued/running jobs).

**Degradation** (the first option that fits): 1) all running stages; 2) only the most important one (error → LLM →
PDF → API → emb) — first with the full left part, then with the short one (`[all] 11/214`); 3) only `✗` if there is
an error, otherwise nothing; the left part is truncated with `…`.

## 4. Prompt line (last line)

### 4.1 Input modes

| Prefix | Purpose | Enter | Empty + Enter |
|---|---|---|---|
| `/` | search in the current view | searches forward from the cursor | repeat the last search |
| `:` | arXiv API query | opens the arxiv view (§6.6) | cancel |
| `?` | question to the library (RAG) | opens the rag view (§6.5) | cancel |
| `Rename "x" to: ` | `e` in tags | §6.2 | cancel |
| `Feed name: ` | `W` in arxiv | §6.6 | cancel |
| `…? y/n` | confirmation (tag merge) | `y` — yes, any other key — no | — |

- Input is `bubbles/textinput`. `Esc` / `Ctrl-G` cancel; `Ctrl-U` clears; `Left/Right/Home/End`,
  `Ctrl-W` work as in readline; `Backspace` on an empty line cancels (as in tig).
- `↑`/`↓` — input history, separate per prefix, 100 entries, stored in
  `~/.local/state/tarxiv/history.json` (consecutive duplicates are not written).
- `Tab` completes: for `:` — field prefixes `ti: au: abs: cat: all:` and categories from the config;
  for `e` — accepted tags; for `W` — nothing.
- While the prompt is active, all keys go to it; pipeline messages do not overwrite input.

### 4.2 Search `/` (as in tig)

- Substring, smartcase (case-sensitive if the pattern contains uppercase). Matching runs over the row's fields
  (id, `{cat}`, tags, title, one-liner; in paper/help — over text lines), not over the truncated
  output: a match in the truncated part counts too.
- Result: cursor on the first match, message `Line 3 matches 'late' (1 of 49)`; `n`/`N` — next/previous
  with wrap-around (wrapping shows a message as in tig); no matches — `No match found for 'late'` (messages as in tig, in English).
- Highlighting stays until a new search starts or `Esc` is pressed in the view. Search runs over in-memory data,
  without database queries.

### 4.3 Messages

When the prompt is inactive, the line shows (by priority):
1. **error** — `error` (red), stays for 15 s or until any key;
2. **info** — default colour, 5 s or until any key (`Marked as seen: 14 (2026-12-15)`); feedback for
   an action — 3 s or until any key (table below);
3. **current pipeline operation** — `dim`, no timeout: `LLM: 2612.11744 "Ring Attention Revisited" 0:42 · PDF: 2612.11790 1.2/3.4 MB`.

**Action feedback** (the strings live in `internal/tui/strings.go` for localization):

| Key | Message |
|---|---|
| `*` | `✶ added` / `✶ removed` (`✶ добавлено` / `✶ снято`) |
| `l` | `◷ later` / `◷ removed` (`◷ потом` / `◷ снято`) |
| `s` | `seen` / `new again` (`просмотрено` / `снова новая`) |
| `o` | `Opening in browser: arxiv.org/abs/<id>`; a launch error shows in red as `Open: …` |
| `Ctrl-O` | `PDF <id>: opening…` → `PDF <id>: opened` or the error `PDF <id>: …` |
| `R` | `Refreshing feeds…`; when the fetch is done — `+N new, M errors` (N — growth of "all", M — feeds whose last fetch failed) |
| `Space` | `New papers: tab "ml"` when moving to another tab; `No new papers` |

Timed and startup fetches report `+N new, M errors` only if papers arrived; after `R` — always.

Errors carry a subsystem prefix: `arXiv: 503 Service Unavailable, retry in 30 s`,
`Ollama: connection refused (http://localhost:11434)`, `PDF 2612.10488: HTTP 404`, `pdftotext not found in PATH`.
Long messages are truncated with `…`; the full text is in the log and in the `p` view.

## 5. Paper view

### 5.1 Layout (top to bottom)

Wrap width `ww = min(w − 2, 100)` (1-cell indent inside the view + screen margin = 2 on the left, ≥ 2 on the right); word wrap.
No coloured labels, no coloured rules, no bold:

1. **Title** in normal colour, wrapped.
2. One dim meta line: state glyphs (`∙` new, `◷` later, `✶` favourite), `id`+version · primary category ·
   submission date (`15 Dec`) · authors (`Hassan, Ivanova and 14 more`).
3. An "about" line in normal colour: `topic · type · Level N` — the type is localized (method, system, benchmark, survey,
   theory, position); `Level` is not shown when `level = 0` (pre-v2 summary).
4. `Prerequisites: a, b, c` ("Нужно знать") — label dim, concepts normal, wrapped with a hanging indent. Lines 3–4 are absent until there is
   a summary, and for old summaries.
5. Tags: `[rag] [eval]` in normal colour, `  suggested: chunking, beir` — dim (rejected and already accepted ones are not shown).
   The line is absent if there is neither.
6. A blank line, the **"Gist" one-liner** in normal colour and **right below it** `Read if` = read_if (label dim) —
   the two fields used to decide "read or not", visible even on a short screen; a blank line.
7. Summary fields with dim labels of fixed width 14 (`Читать, если` + 2 spaces in the `ru` UI), values wrapped with a hanging
   indent: `Problem`, `Approach`, `Results` («Проблема», «Подход», «Результаты»; joined with ` · ` if they fit on one line, otherwise as `- ` bullets). A summary from the abstract shows the dim line `summary from abstract: PDF unavailable`.
8. A blank line and the line of **collapsed sections**: `Abstract ▸   Text (17 pp.) ▸   Ctrl-O: PDF`.
   An expanded section shows `▾`; its text follows below (abstract as a paragraph; pdftotext text as paragraphs, page markers like `p. 12` dim).
   The text is read from file lazily, on first expansion. Outside the library and while there is no summary, the abstract is expanded at once.

```
 все 11 │ ✶ 2 │ rag 8 │ ml 4 │ moe 3 │ nlp-ru
  Late-Chunking Retrieval: Encoding Before Splitting Improves Dense Retrieval
  ✶ 2612.11873v1 · cs.CL · 16 дек · Petrov, Natarajan
  позднее чанкирование для dense-поиска · метод · Уровень 3
  Нужно знать: dense retrieval, эмбеддинги токенов, nDCG
  [rag]  предложено: chunking, beir

  чанкинг после энкодера даёт +4.1 nDCG на BEIR без дообучения
  Читать, если  строите RAG по длинным документам

  Проблема      при обычном подходе теряется контекст документа; качество на
                длинных текстах проседает
  Подход        авторы кодируют документ целиком и переносят агрегацию на
                последний шаг, не меняя индекс
  Результаты    - +4.1 nDCG@10 на BEIR (среднее по 13 задачам)
                - без изменения индекса и дообучения
                - в 1.3 раза медленнее индексирование

  Abstract ▸   Текст (10 стр.) ▸   Ctrl-O: PDF

…
 [все] 1/50 · 2612.11873v1
```

### 5.2 Summary and text states

| State | Instead of the one-liner and fields |
|---|---|
| queued | `◌ queued for analysis: position 12 of 30 · a — analyse now` (dim) |
| running | `⠋ analysing 0:42 (usually ~1m10s)` (spinner accent, text dim) |
| failed | `✗ analysis failed (3/3): ollama: context deadline exceeded` (red) + `r — retry` (dim) |
| Ollama unavailable | `Ollama unavailable — the summary will appear once it is available` (dim) |
| not in library | `Paper is not in the library · + — add and analyse` (dim) |

| PDF state | Instead of `Text (N pp.) ▸` |
|---|---|
| none | `◦ PDF not downloaded` (dim) |
| downloading / extracting | `⇣ PDF downloading 1.2/3.4 MB` / `⇣ extracting text` (dim) |
| error | `✗ PDF: HTTP 404 (2/3) · r — retry` (red) |

When `pipelineMsg.Changed` contains the id of the open paper, the view reloads `PaperDetail`,
keeping the scroll position by section number and offset within it.

### 5.3 Paper view keys

`j/k`, `↓/↑`, `PgUp/PgDn`, `-`, `Ctrl-D/U`, `Home/End`, `Ctrl-E/Y` scroll; `Space` — next new paper
in the tab list (§2.4; for a card opened over rag/arxiv — page down). `Enter` steps through: expand
abstract → expand text → collapse all; `e` — abstract ▸/▾, `t` — text ▸/▾; `@` — to the next section.
`J/K` — next/previous paper in the list (the list cursor moves, the paper becomes `seen`). `q`/`Esc` — back.
Status actions (`l s * a r Ctrl-O o`) apply to the open paper.

## 6. Other views

All list views have a dim column header (§2.2), the `▐` cursor bar and `── … ──` groups (dim).

### 6.1 Feeds (`f`) — feed management

Not needed for switching (tabs do that); shows feed state:

```
 все 12 │ ✶ 3 │ rag 9 │ ml 4 │ moe 3 │ nlp-ru
      Лента         Новых   Всего  Обновлено         Определение
 ▐    Все              12      50  2026-12-16 11:23
      Избранное         3       7  2026-12-16 11:23
      Потом             0       4  2026-12-16 11:23
   ✓  rag               9      37  2026-12-16 11:23  cs.CL cs.IR + abs:"retrieval augmented" OR abs:RAG
   ✓  ml                4      15  2026-12-16 11:23  cs.LG stat.ML
   ✓  moe               3       5  2026-12-16 11:23  #mixture-of-experts (тег)
   ✗  nlp-ru            0       1  2026-12-12 12:00  cs.CL + abs:russian  ✗ 503
 [feeds] все 1/7
```

Columns: state (`✓` fetch succeeded, `✗` error — red, spinner — fetching now, `◌` never loaded;
empty for pseudo-feeds) · `Feed` · `New` · `Total` · `Updated` (local time) · `Definition`; a failed
last fetch shows ` ✗ 503` (red) at the end of the row.
`Enter` — go to the feed's tab. `R` — refetch all feeds; `r` — refetch the feed under the cursor.

### 6.2 Tags (`T`)

Columns `Papers` · glyph (`◌` suggested, `✓` accepted, `↪` alias, `✗` rejected — dim) · `Tag` · `Recent papers`
(for suggested tags — three latest titles; for an alias — `↪ rag`). A suggested tag is shown only once
the LLM has suggested it for at least `tags.min_suggestions` papers (default 3); accepted tags are always visible.
Groups `── Suggested (N) ──` (by descending frequency),
`── Accepted (M) ──` (alphabetically).

```
 все 12 │ ✶ 3 │ rag 9 │ ml 4 │ moe 3 │ nlp-ru
   Статей     Тег                             Недавние статьи
   ── Предложенные (9) ────────────────────────────────────────────────────────────────────────────────────────────────
 ▐      9  ◌  chunking                        Late-Chunking Retrieval: Enco…; Semantic Chunk Boundaries for…; Hierarch…
        7  ◌  retrieval-augmented-generation  Self-Routing Agents for Multi…; Semantic Chunk Boundaries for…; Long-Con…
        5  ◌  beir                            Late-Chunking Retrieval: Enco…; Judging the Judges: LLM Relev…; Sparse-D…
        5  ◌  tokenization                    Tokenizer-Free Language Model…; Robust Embeddings for Long Do…; Scalable…
        2  ◌  benchmark                       Benchmarking Russian Retrieva…; Adaptive Routing for Scientif…
        2  ◌  theory                          On Generalization of Sparse M…; Scaling Laws for Sparse Exper…
        1  ◌  interpretability                Retrieval Heads in Long-Conte…
        1  ◌  physics                         Lattice Field Theory with Nor…
        1  ◌  survey                          A Survey of Agentic Retrieval
…
 [tags] chunking 1/16
```

| Key | Action |
|---|---|
| `A` | accept the tag. Message `Tag "chunking" accepted: 17 papers` |
| `X` | reject permanently (the row disappears). `Tag "paper" rejected` |
| `e` | rename/merge: prompt `Rename "retrieval-augmented-generation" to: `, `Tab` completes accepted tags |
| `H` | show/hide rejected tags (`A` on one restores it) |
| `Enter` | temporary tab `#tag` (accepted) or `#tag?` (papers where the tag is suggested) |

**Merge (`e`).** Given the entered name `to`:
- `to` is an existing accepted tag → `from` becomes an alias of `to` (`tags.alias_of`), and all papers with
  the suggestion `from` get `to`. Confirmation in the prompt line: `Merge "retrieval-augmented-generation" (42) into "rag" (88)? y/n`.
  Message: `"retrieval-augmented-generation" → "rag": 42 papers affected`.
- `to` does not exist → `from` is accepted under the name `to` (`to` is created as accepted, `from` becomes an alias), without confirmation.
- `to` is rejected → error `Tag "to" is rejected; restore it first (H, A)`.
- Validation: kebab-case `^[a-z0-9]+(-[a-z0-9]+)*$`, otherwise the error `Tag must be kebab-case`.
After the operation the list is reread; the cursor stays at the same position.

### 6.3 Queue (`p`)

Groups by stage in pipeline order; the group header is `── PDF 18/30 ✗2 ──` (dim, selectable: `r` on it
retries all failed jobs of the group). Within a group: running first, then failed, then queued (by `next_run_at`).
Columns: glyph (running spinner — accent, `✗` failed — red, `◷` waiting for retry, `◌` queued, `✓` done — dim) ·
`Paper` · `Title` (truncated to 40) · `Attempts` · `Time / error` (running — `0:42`, waiting for retry —
`in 1m20s`, failed — error text in red).

```
 все 12 │ ✶ 3 │ rag 9 │ ml 4 │ moe 3 │ nlp-ru
      Статья      Название                                  Попытки  Время / ошибка
 ▐ ── PDF ✗3 ──────────────────────────────────────────────────────────────────────────────────────────────────────────
   ⠋  2612.11799  RAGBench-2: A Harder Benchmark for Retr…  1/3      0:04
   ✗  2612.11651  Judging the Judges: LLM Relevance Label…  3/3      HTTP 404 Not Found (11:57)
   ✗  2612.11022  Retrieval Heads in Long-Context Transfo…  3/3      HTTP 404 Not Found (11:57)
   ✗  2612.10393  Hierarchical Attention under Distributi…  3/3      HTTP 404 Not Found (11:57)
   ◌  2612.11318  Calibrated Uncertainty for Retrieval-Au…  0/3
   ◌  2612.10837  Adaptive Chunking for Long Documents      0/3
   ◌  2612.10356  Robust Alignment in Mixture-of-Experts    0/3
…
 [queue] download 18
```

`r` — retry a failed job; `a` — move a queued job to the front of the queue; `Enter` — paper view. The list updates on
pipeline events (at most 4 times/s).

### 6.4 Help (`h`)

Generated from the keymap (§7), the single source of truth. The first line is `tarxiv keys:`; then
a collapsible (`Enter`) section `[-] symbols` — the glyph legend from §8.1, and sections `[-] general`, `[-] main`,
`[-] paper`, `[-] tags`, `[-] arxiv`, `[-] rag`. Sections without their own bindings (feeds, queue — only the general
keys work there) are not shown. Inside are groups (dim): `Tabs`, `View switching`, `Layout`, `Cursor`, `Scrolling`,
`Search`, `Statuses`, `Actions`, `Input`; a line consists of the keys, right-aligned to the widest key label
(`Shift-Tab`), the action name (dim, width 20), and a description.

### 6.5 RAG (`?`)

`?<question>` → temporary tab `?question ✕`: parent — the **rag** list, child — **answer** (side by side when `W ≥ 100`).
- The list appears as soon as the results are ready (kNN + FTS5 + RRF), before the LLM answer. Items are as in §2.1, with
  rank `[1]`…`[10]` before the title; sorted by rank, no day separators.
- The answer streams: `⠋ tarxiv-ask is thinking…` → text as chunks arrive; `[n]` in `accent`.
  At the end: the dim line `— tarxiv-ask · from 10 summaries · 8.2s`.
- Keys in answer: `1`…`9` (and `0` = 10) move the list cursor to `[n]`; `Enter` on an answer line with a reference does the same for
  the line's first reference. In the list `Enter` opens the paper instead of the answer (recorded in history); `q` or `<` returns to the answer.
- `rag.answer: false` — the child is not opened. If Ollama is unavailable, the list is built from FTS5 only, and the answer says:
  `Ollama unavailable: no answer generated; full-text search only`.
- A new `?` during streaming cancels the previous one (context cancel); so does closing the tab.

```
 все 11 │ ✶ 2 │ rag 8 │ ml 4 │ moe 3 │ nlp-ru │ ?late chunking ✕
         Название / Кратко                               Ур      │ По вашей библиотеке это, скорее всего, Late-Chunking
 ▐✶ [1]  Late-Chunking Retrieval: Encoding Before Spli…  3       │ Retrieval: Encoding Before Splitting Improves Dense
 ▐       чанкинг после энкодера даёт +4.1 nDCG на BEIR без дооб… │ Retrieval [1]: документ кодируется целиком, а чанки
    [2]  Chunking Matters: A Study of Segmentation for…  1       │ пулятся после энкодера. Сравнение энкодеров для
         систематически сравнивают 9 стратегий чанкинга          │ длинных документов — в [2]; ускорение самого
    [3]  Adaptive Chunking for Long Documents                ◦ ◌ │ attention на длинном контексте — в [3] и [5].
         We study adaptive chunking for long documents.          │
    [4]  Chunk-Level Scalable Chunking via Self-Superv…  4   ◦   │ Если нужно одно чтение — начните с [1].
         сжатие KV-кэша поднимает EM на 4 пунктов на 5 из 6 бен… │
  ✶ [5]  Late Reranking for Long Documents               4       │ — tarxiv-ask · по 10 сводкам · 0.0s
         предобучение на синтетике снижает память на 30% на 5 и… │
    [6]  Chunk-Level Hierarchical Chunking in Mixture-…  5       │
         простая эвристика снижает память на 40% на русском и а… │
 [?late chunking] 1/10                                           │ [answer] tarxiv-ask · 10 сводок · 0.0s
```

### 6.6 arXiv search (`:`)

`:<query>` → temporary tab `:query ✕`; the status shows `⠋ querying…` until the response arrives.
- The query is sent as is (fields `ti:`/`abs:`/`au:`/`cat:`); if it contains no `:`, it is wrapped in `all:"…"`. Order is
  `submittedDate desc`, page size 50; when the cursor gets within 10 rows of the end, the next page is loaded (`arXiv: loaded 100 of 2 381`).
- Library papers show their marker/glyphs/one-liner; the rest have no marker, and line 2 is the first sentence of the abstract.
- `+` — add to the library (sent to the pipeline): the item immediately gets `∙` and `◌`. `+` on an already added paper — `Already in library`.
- `W` — prompt `Feed name: ` → the feed `{name, query}` is written to `config.yml` (`Env.SaveFeed`), feeds are reread,
  and a permanent tab appears; message `Feed "late-chunk" saved to config.yml; R to load`. A taken name is an error.
- `Enter` — paper view (metadata + expanded abstract; summary — "not in library").

```
 все 11 │ ✶ 2 │ rag 8 │ ml 4 │ moe 3 │ nlp-ru │ :abs:"late chunking" ✕
    Название / Кратко                                    Ур      │  Late-Chunking Retrieval: Encoding Before Splitting
 ▐✶ Late-Chunking Retrieval: Encoding Before Splitting…  3       │  Improves Dense Retrieval
 ▐  чанкинг после энкодера даёт +4.1 nDCG на BEIR без дообучения │  ✶ 2612.11873v1 · cs.CL · 16 дек · Petrov,
    Chunking Matters: A Study of Segmentation                    │    Natarajan
    We systematically compare 9 chunking strategies on 6 retrie… │  позднее чанкирование для dense-поиска · метод ·
    Late Interaction Meets Late Chunking                         │  Уровень 3
    We combine late interaction with late chunking for long doc… │  Нужно знать: dense retrieval, эмбеддинги токенов,
    Long-Document Retrieval with Sliding Windows                 │               nDCG
    We revisit sliding windows for dense retrieval over long do… │  [rag]  предложено: chunking, beir
  ∙ Sparse MoE Routing with Entropy Balancing            4       │
    роутинг по энтропии снижает дисбаланс экспертов в 3 раза     │  чанкинг после энкодера даёт +4.1 nDCG на BEIR без
    Chunking Matters: A Study of Segmentation                    │  дообучения
    We systematically compare 9 chunking strategies on 6 retrie… │
 [:abs:"late chunking"] 1/214 · в библиотеке: 13                 │ [:abs:"late chunking"] 1/214 · 2612.11873v1
 arXiv: загружено 50 из 214
```

## 7. Keymap

The keymap is a table `[]Binding{Keys, Action, Help, Group, Views, Section}`; both key handling and help (§6.4) are built from it.
`*` — all views. Navigation keys match tig.

| Keys | Action | Views | Description |
|---|---|---|---|
| `Tab` / `Shift-Tab` | tab-next / tab-prev | * | next / previous tab |
| `→` / `←` | tab-next / tab-prev | main, rag, arxiv | same, in a list |
| `1`–`9` | tab-goto | * except answer | tab by number |
| `m` | view-main | * | back to the current tab's list |
| `f` | view-feeds | * | feed management |
| `T` | view-tags | * | tags |
| `p` | view-queue | * | queue |
| `h` | view-help | * | help |
| `Enter` | enter | lists, paper, answer | open paper / select feed / filter by tag / toggle help section / paper sections |
| `<` | back | * | previous layout state |
| `Ctrl-W` | view-next | * | focus the other split view |
| `O` | maximize | * | maximize the focused view |
| `q` | view-close | * | close view / temporary tab (§1.3) |
| `Q`, `Ctrl-C` | quit | * | quit |
| `Ctrl-L` | screen-redraw | * | redraw |
| `v` | toggle-compact | main, rag, arxiv | two lines ⇄ one line per paper |
| `j`, `↓` | move-down | * | cursor down (scrolls in card and answer) |
| `k`, `↑` | move-up | * | cursor up (scrolls in card and answer) |
| `J`, `Ctrl-N` | next | * | next row (in a child — the parent's row) |
| `K`, `Ctrl-P` | previous | * | previous row (in a child — the parent's row) |
| `PgDn` | move-page-down | * | page down |
| `Space` | move-page-down | feeds, tags, queue, help, rag, answer, arxiv | page down |
| `Space` | next-new | main, paper | next new paper; at the end of a tab — next tab with new papers (§2.4) |
| `PgUp`, `-` | move-page-up | * | page up |
| `Ctrl-D` / `Ctrl-U` | move-half-page-down/up | * | half page |
| `Home` / `End` | move-first/last-line | * | to the top/bottom |
| `Ctrl-E` / `Ctrl-Y` | scroll-line-down/up | * | scroll without moving the cursor |
| `[` / `]` | scroll-left/right | lists | shift title and one-liner by 8 cells |
| `\|` | scroll-first-col | lists | reset the shift |
| `@` | next-section | paper | next section |
| `e` | toggle-abstract | paper | abstract ▸/▾ |
| `t` | toggle-text | paper | paper text ▸/▾ |
| `1`–`9`, `0` | cite | answer | list cursor to `[n]` |
| `/` | search | * | search in view |
| `n` / `N` | find-next / find-prev | * | next / previous match |
| `Esc` | clear | * | clear search highlighting, hide message; in card, answer, feeds, tags, queue, help — back |
| `:` | arxiv-query | * | arXiv query (temporary tab) |
| `?` | ask | * | question to the library (temporary tab) |
| `l` | later | main-like, paper | status `later` (again — back to `new`) |
| `s` | toggle-seen | main-like, paper | `seen` ⇄ `new` |
| `S` | seen-day | main-like | all **visible** papers of the day of the row under the cursor → `seen` |
| `*` | favorite | main-like, paper | favourite on/off |
| `H` | toggle-hide-seen | main, rag, arxiv, tags | hide/show `seen` (in tags — rejected) |
| `Ctrl-O` | open-pdf | main-like, paper | open the PDF (if missing — download, then open) |
| `o` | open-abs | main-like, paper | `https://arxiv.org/abs/<id>` in the browser |
| `a` | analyze-now | main-like, paper, queue | move summarize to the front of the queue |
| `r` | retry | main-like, paper, queue; feeds | retry the paper's failed job; in feeds — refetch the feed |
| `R` | refetch | * | refetch all feeds, always (auto refresh by `fetch.refresh_interval` is scheduled by the pipeline); result — `+N new, M errors` |
| `A` / `X` / `e` | tag-accept / tag-reject / tag-rename | tags | §6.2 |
| `+` | add | arxiv, rag | add to the library |
| `W` | save-feed | arxiv | save the query as a permanent feed |

"main-like" = main, rag, arxiv, queue (actions on the row's paper).

Arrows work everywhere alongside the vim keys (help shows `j/↓`); in the prompt line `↑`/`↓` are input history, `←`/`→` move the cursor.

**Resolved conflicts with tig.** In tig `Tab` is view-next; here it switches tabs (view-next is `Ctrl-W`). In tig `←`/`→` are
horizontal scrolling; here they switch tabs (scrolling is `[`/`]`). In tig `?` is
search-back; here it is RAG (search back with `N`). In tig `:` is the command line; here it is arXiv. `r`, `s`, `l`, `p`, `f`, `o`, `e`,
`t`, `v`, `T`, `H` are other views/actions in tig; here they are assigned per REQUIREMENTS §4.4. `R` is refresh in both.
`e` in tags (rename) and in paper (abstract) do not conflict: their scopes differ.
Keys not in this table are ignored silently.

User overrides: `ui.keys: {<action>: ["key", …]}` in the config; duplicates
within a scope are checked at startup (config error).

## 8. Colours and glyphs

The palette has **three levels**: normal text, dim and one accent; red is for errors only; bold is used for the current tab and
the titles of new papers. Row colours do not depend on the column: level, tags, one-liner and meta are dim. Titles use
explicit shades of grey rather than the terminal's default colour (in dark themes default fg ≈ #c0c0c0, and a seen
paper ended up brighter than a new one): **new 231 bold > seen 248 > one-liner 245**.

| Element | Default (fg bg attrs) | Where |
|---|---|---|
| `title` | default | titles of later and out-of-library papers, field values, RAG answer |
| `title.new` | color231 bold (16 colours: bright white bold; no colours: bold) | titles of new papers in lists |
| `title.seen` | color248 (16 colours and no colours: default) | titles of seen papers: quieter than `title.new`, brighter than `dim` |
| `dim` | 245 (256 colours) / bright black (16) | one-liners, level, tags, meta, headers, labels, day separators, progress |
| `accent` | cyan | cursor bar, `∙ ✶` markers, analysis spinner, ranks and `[n]` references |
| `tab.current` | cyan default bold | current tab |
| `cursor` | default color236 (16 colours: bright black background) | background of both lines of the item under the cursor |
| `error` | red | `✗`, errors in the card and the prompt line |
| `search` | black cyan | `/` matches |
| `separator` | = dim | `│` of split and tabs |
| `status` | default | left part of the focused view's status |

- Config: `ui.colors: {accent: "magenta", cursor: "default color238", …}` — tig format `fg [bg] [attr…]`;
  colours: ANSI names, `bright-*`, `color0`…`color255`, `#rrggbb`. Names from the old palette (`date`, `id`, `tag`, `category`,
  `status.new`, …) are accepted and ignored so old configs still load; `title.new` is in effect again.
- The profile comes from `termenv` (autodetected). `NO_COLOR` (non-empty) or `ui.colors: {"*": none}` → Ascii profile: no colours,
  `cursor` = reverse, `search` = underline, `error` = bold, `tab.current` = bold+underline, `title.new` = bold (new papers
  differ from seen ones), and **ASCII glyphs** (§8.1).

### 8.1 Glyph dictionary

One dictionary (`glyphs.go`) for all views; the legend is in help. All glyphs are one cell wide and not East-Asian ambiguous
(test `TestGlyphWidths`), no emoji.

| Glyph | ASCII | Meaning |
|---|---|---|
| `∙` | `N` | new paper |
| `✶` | `*` | favourite |
| `◷` | `L` | saved for later; in queue — waiting for retry |
| `⇣` | `v` | PDF downloading / text extracting; PDF stage in status |
| `◦` | `o` | no PDF |
| `◌` | `.` | queued (analysis, job), tag suggested, feed never loaded |
| `⠋⠙⠹⠸⠼⠴⠦⠧⠇⠏` | `~` | running (analysis, job, feed fetch); LLM stage in status |
| `✓` | `+` | done / tag accepted / fetch succeeded |
| `✗` | `x` | error (red); tag rejected (dim) |
| `⋯` | `=` | stage paused |
| `⋄` | `e` | embeddings (status) |
| `⟳` | `^` | feed fetch (status) |
| `↪` | `>` | tag alias |
| `▐` | `>` | cursor bar |
| `✕` | `x` | temporary tab (closed with `q`) |

## 9. Mock-ups

Colours are not shown (§8); the cursor is on the first new paper, its lines start with `▐`. It is still `new`: the initial
position does not mark it (§2.4). All mock-ups show the `ru` UI.

### 9.1 Main, 160 columns (split by default)

```
 все 12 │ ✶ 7 │ ◷ 4 │ rag 9 │ ml 4 │ moe 3 │ nlp-ru
    Название / Кратко                                                          Ур      │  Late-Chunking Retrieval: Encoding Before Splitting Improves Dense
 ── ср 16 дек ──────────────────────────────────────────────────────────────────────── │  Retrieval
 ▐✶ Late-Chunking Retrieval: Encoding Before Splitting Improves Dense Retrie…  3       │  ∙ ✶ 2612.11873v1 · cs.CL · 16 дек · Petrov, Natarajan
 ▐  чанкинг после энкодера даёт +4.1 nDCG на BEIR без дообучения                       │  позднее чанкирование для dense-поиска · метод · Уровень 3
  ∙ Sparse MoE Routing with Entropy Balancing                                  4       │  Нужно знать: dense retrieval, эмбеддинги токенов, nDCG
    роутинг по энтропии снижает дисбаланс экспертов в 3 раза                           │  [rag]  предложено: chunking, beir
  ∙ RAGBench-2: A Harder Benchmark for Retrieval-Augmented Generation              ⇣ ◌ │
    We propose a benchmark for ragbench-2: a harder benchmark for retrieval-augmented… │  чанкинг после энкодера даёт +4.1 nDCG на BEIR без дообучения
  ∙ Ring Attention Revisited                                                         ⠋ │  Читать, если  строите RAG по длинным документам
    We study ring attention revisited.                                                 │
  ✶ Self-Routing Agents for Multi-Retriever Question Answering                 3       │  Проблема      при обычном подходе теряется контекст документа;
    агент сам выбирает retriever; +7 EM на HotpotQA                                    │                качество на длинных текстах проседает
  ∙ On Generalization of Sparse Mixture Models                                 5       │  Подход        авторы кодируют документ целиком и переносят агрегацию
    теория; полезно, только если занимаетесь PAC-Bayes                                 │                на последний шаг, не меняя индекс
  ∙ Judging the Judges: LLM Relevance Labels vs Human Assessors                2   ✗   │  Результаты    - +4.1 nDCG@10 на BEIR (среднее по 13 задачам)
    LLM-разметка совпадает с асессорами в 86% случаев                                  │                - без изменения индекса и дообучения
…
```


### 9.2 Main, 120 columns: full-width list (split only from 140)

```
 все 12 │ ✶ 7 │ ◷ 4 │ rag 9 │ ml 4 │ moe 3 │ nlp-ru
    Название / Кратко                                                                       Ур  Теги
 ── ср 16 дек ─────────────────────────────────────────────────────────────────────────────────────────────────────────
 ▐✶ Late-Chunking Retrieval: Encoding Before Splitting Improves Dense Retrieval             3   [rag]
 ▐  чанкинг после энкодера даёт +4.1 nDCG на BEIR без дообучения
  ∙ Sparse MoE Routing with Entropy Balancing                                               4   [moe]
    роутинг по энтропии снижает дисбаланс экспертов в 3 раза
  ∙ RAGBench-2: A Harder Benchmark for Retrieval-Augmented Generation                                               ⇣ ◌
    We propose a benchmark for ragbench-2: a harder benchmark for retrieval-augmented generation.
  ∙ Ring Attention Revisited                                                                    [long-context]        ⠋
    We study ring attention revisited.
  ✶ Self-Routing Agents for Multi-Retriever Question Answering                              3   [agents] +2
…
```

### 9.3 Main, 80 columns

```
 все 12 │ ✶ 7 │ ◷ 4 │ rag 9 │ ml 4 │ moe 3 │ nlp-ru
    Название / Кратко                                                   Ур
 ── ср 16 дек ─────────────────────────────────────────────────────────────────
 ▐✶ Late-Chunking Retrieval: Encoding Before Splitting Improves Dense…  3
 ▐  чанкинг после энкодера даёт +4.1 nDCG на BEIR без дообучения
  ∙ Sparse MoE Routing with Entropy Balancing                           4
    роутинг по энтропии снижает дисбаланс экспертов в 3 раза
  ∙ RAGBench-2: A Harder Benchmark for Retrieval-Augmented Generation       ⇣ ◌
    We propose a benchmark for ragbench-2: a harder benchmark for retrieval-au…
  ∙ Ring Attention Revisited                                                  ⠋
…
 [все] 1/50
```

### 9.4 Focus in the card (`j`, `Enter`), 160 columns

```
 все 10 │ ✶ 7 │ ◷ 4 │ rag 8 │ ml 3 │ moe 2 │ nlp-ru
    Название / Кратко                                                          Ур      │  Sparse MoE Routing with Entropy Balancing
 ── ср 16 дек ──────────────────────────────────────────────────────────────────────── │  2612.11836v2 · cs.LG · 16 дек · Chen, Müller и ещё 5
  ✶ Late-Chunking Retrieval: Encoding Before Splitting Improves Dense Retrie…  3       │  балансировка роутинга в sparse MoE · метод · Уровень 4
    чанкинг после энкодера даёт +4.1 nDCG на BEIR без дообучения                       │  Нужно знать: mixture-of-experts, роутинг, энтропия
 ▐  Sparse MoE Routing with Entropy Balancing                                  4       │  [moe]
 ▐  роутинг по энтропии снижает дисбаланс экспертов в 3 раза                           │
  ∙ RAGBench-2: A Harder Benchmark for Retrieval-Augmented Generation              ⇣ ◌ │  роутинг по энтропии снижает дисбаланс экспертов в 3 раза
    We propose a benchmark for ragbench-2: a harder benchmark for retrieval-augmented… │  Читать, если  строите RAG по длинным документам
  ∙ Ring Attention Revisited                                                         ⠋ │
    We study ring attention revisited.                                                 │  Проблема      при обычном подходе теряется контекст документа;
  ✶ Self-Routing Agents for Multi-Retriever Question Answering                 3       │                качество на длинных текстах проседает
    агент сам выбирает retriever; +7 EM на HotpotQA                                    │  Подход        авторы кодируют документ целиком и переносят агрегацию
  ∙ On Generalization of Sparse Mixture Models                                 5       │                на последний шаг, не меняя индекс
    теория; полезно, только если занимаетесь PAC-Bayes                                 │  Результаты    - +4.1 nDCG@10 на BEIR (среднее по 13 задачам)
  ∙ Judging the Judges: LLM Relevance Labels vs Human Assessors                2   ✗   │                - без изменения индекса и дообучения
    LLM-разметка совпадает с асессорами в 86% случаев                                  │                - в 1.3 раза медленнее индексирование
…
```

### 9.5 Compact mode (`v`), 120 columns

```
 все 12 │ ✶ 7 │ ◷ 4 │ rag 9 │ ml 4 │ moe 3 │ nlp-ru
    Название                                                                                Ур  Теги
 ── ср 16 дек ─────────────────────────────────────────────────────────────────────────────────────────────────────────
 ▐✶ Late-Chunking Retrieval: Encoding Before Splitting Improves Dense Retrieval             3   [rag]
  ∙ Sparse MoE Routing with Entropy Balancing                                               4   [moe]
  ∙ RAGBench-2: A Harder Benchmark for Retrieval-Augmented Generation                                               ⇣ ◌
  ∙ Ring Attention Revisited                                                                    [long-context]        ⠋
  ✶ Self-Routing Agents for Multi-Retriever Question Answering                              3   [agents] +2
  ∙ On Generalization of Sparse Mixture Models                                              5   [moe]
  ∙ Judging the Judges: LLM Relevance Labels vs Human Assessors                             2   [eval]              ✗
…
```

### 9.6 Full-screen card (`Enter` at 120 columns)

```
 все 11 │ ✶ 7 │ ◷ 4 │ rag 8 │ ml 4 │ moe 3 │ nlp-ru
  Late-Chunking Retrieval: Encoding Before Splitting Improves Dense Retrieval
  ✶ 2612.11873v1 · cs.CL · 16 дек · Petrov, Natarajan
  позднее чанкирование для dense-поиска · метод · Уровень 3
  Нужно знать: dense retrieval, эмбеддинги токенов, nDCG
  [rag]  предложено: chunking, beir

  чанкинг после энкодера даёт +4.1 nDCG на BEIR без дообучения
  Читать, если  строите RAG по длинным документам

  Проблема      при обычном подходе теряется контекст документа; качество на длинных текстах проседает
  Подход        авторы кодируют документ целиком и переносят агрегацию на последний шаг, не меняя
                индекс
  Результаты    - +4.1 nDCG@10 на BEIR (среднее по 13 задачам)
                - без изменения индекса и дообучения
                - в 1.3 раза медленнее индексирование

  Abstract ▸   Текст (10 стр.) ▸   Ctrl-O: PDF
…
 [все] 1/50 · 2612.11873v1
```

### 9.7 The "◷" tab, 160 columns

```
 все 12 │ ✶ 7 │ ◷ 4 │ rag 9 │ ml 4 │ moe 3 │ nlp-ru
    Название / Кратко                                                          Ур      │  Self-Routing Agents for Multi-Retriever Question Answering
 ── ср 16 дек ──────────────────────────────────────────────────────────────────────── │  ◷ ✶ 2612.11725v2 · cs.CL · 16 дек · Sato, Rossi и ещё 8
 ▐✶ Self-Routing Agents for Multi-Retriever Question Answering                 3       │  агенты выбирают retriever в QA · метод · Уровень 3
 ▐  агент сам выбирает retriever; +7 EM на HotpotQA                                    │  Нужно знать: RAG, LLM-агенты, HotpotQA
 ── пн 14 дек ──────────────────────────────────────────────────────────────────────── │  [agents] [long-context] [rag]  предложено: retrieval-augmented-gener…
  ◷ Contrastive Decoding for Scientific QA                                           ✗ │
    We present a systematic analysis of contrastive decoding for scientific qa.        │  агент сам выбирает retriever; +7 EM на HotpotQA
 ── вс 13 дек ──────────────────────────────────────────────────────────────────────── │  Читать, если  строите RAG по длинным документам
  ◷ Adaptive Routing for Scientific QA                                         2       │
    роутинг экспертов ускоряет инференс в 5 раза без дообучения                        │  Проблема      при обычном подходе теряется контекст документа;
 ── сб 12 дек ──────────────────────────────────────────────────────────────────────── │                качество на длинных текстах проседает
  ◷ Robust Routing in Mixture-of-Experts                                       5       │  Подход        авторы кодируют документ целиком и переносят агрегацию
```

### 9.8 Seven feeds at 80 columns

```
 все 12 │ ✶ 7 │ ◷ 4 │ rag 9 │ ml 4 │ llm-a… │ ai4co… │ llm-s… │ llm-s… │ se-pl
```

## 10. Bubble Tea architecture

### 10.1 Packages and types

Files in `internal/tui/`: `app.go` (root: layout, history, prompt, key dispatcher), `tabs.go` (tabs, tab
bar), `layout.go` (Display, split, narrow mode), `keymap.go` (bindings + help generation), `theme.go` (palette,
NO_COLOR), `glyphs.go` (glyph dictionary §8.1), `statusline.go` (status + progress degradation), `prompt.go` (input
modes, history, messages), `list.go` (shared virtualized list: cursor, window, tails of two-line items),
`rows.go` (rendering `PaperRow` per §2, columns, header), one `view_*.go` per view, `msgs.go`; fakes live in the package
`internal/tui/fake` (which also feeds the demo `internal/tui/cmd/demo`).

```go
type ViewID string // "main","paper","feeds","tags","queue","help","rag","answer","arxiv"

type View interface {
    ID() ViewID
    Init() tea.Cmd
    Update(tea.Msg) (View, tea.Cmd)   // receives only keys not intercepted by root, and data messages
    SetSize(w, h int)                 // h excludes the status line
    View() string                     // exactly h lines of w cells
    Status() StatusLine               // {Left, Short string; ShowPipeline bool}
    Bindings() []Binding              // view-specific
    Search(pat string) []int          // indices of matching rows (over in-memory data)
    Selected() (paperID string, ok bool) // for the child and paper actions
}

type Display struct { Parent, Child View; Focus int; Maximized bool }
```

**Key dispatch in `App.Update`:** (1) prompt active → to the prompt; (2) global bindings from the keymap
(`Q q < Tab Shift-Tab 1-9 Ctrl-W O m f T p h / n N : ? R Ctrl-L Esc Space`) → root; (3) paper actions (`l s S * Ctrl-O o a r +`) →
root takes `focused.Selected()` and runs the shared logic — only if the binding is allowed for that view per the Views column of §7 (in feeds `r` refetches the feed, in tags `A X e H` are their own); (4) everything else → `focused.Update`.
In a child, root forwards `J/K` to the parent as `j/k`; the card catches up with the cursor (`followTick`, 80 ms).
After every `Update` root (1) opens the card next to the tab list in split and syncs it with the cursor,
(2) if the handled key is a cursor movement (`moveActions`) and the selected row of the same list changed, marks
the new row `seen`, plus the row being left if the cursor was there without having been moved there (§2.4).

### 10.2 Messages

```go
type pipelineMsg struct{ Snap pipeline.Progress; Changed []string } // batch of events, coalesced over 100 ms
type papersLoadedMsg struct{ ViewKey string; Rows []PaperRow; Err error }
type rowsUpdatedMsg struct{ Rows []PaperRow }        // response to PapersByIDs after Changed
type paperLoadedMsg struct{ ID string; D PaperDetail; Err error }
type textLoadedMsg struct{ ID string; Text string; Err error }
type answerChunkMsg struct{ ReqID int; Text string; Done bool; Err error }
type statusMsg struct{ Text string; Level Level }    // info/error in the prompt line
type clearMsgTick struct{ Seq int }
type spinnerTick struct{}                            // 100 ms, only while a spinner is visible
```

- **Progress.** `waitPipeline(ch)` is a `tea.Cmd`: it blocks on `pipeline.Events()`, then drains the channel without
  blocking for 100 ms, merges the events into one `pipelineMsg` and returns it; after handling it root
  issues `waitPipeline` again. Root keeps `Snap` for the status lines, and on `Changed` issues
  `loadRows(Changed)` → `rowsUpdatedMsg`, which is broadcast to all live list views (targeted row replacement by id).
- **Data.** All store/search access happens only in a `tea.Cmd` (goroutine); the result comes back as a message.
  There is no I/O in `Update`/`View`. Writes (status, ✶, tags) are optimistic: the row changes in memory immediately,
  the command writes to the DB; on error the row is rolled back and a `statusMsg{Level: Error}` is sent.
- **Answer stream.** `Search.Answer` returns a channel; the cmd reads one chunk and reissues itself;
  `ReqID` drops chunks of a cancelled request.

### 10.3 Resize and performance

- `tea.WindowSizeMsg` → `layout.Compute(W,H)` → `SetSize` on every visible view; invisible ones get it when shown.
  The line cache is reset only for views whose width changed.
- A list keeps all of a feed's `[]PaperRow` in memory (lightweight fields, no abstract: 10k rows ≈ 4 MB),
  loaded in one query. Only the visible `h` lines are rendered; both lines of an item are cached by the key
  `(id, rowVersion, w, isCursor, searchSeq, hscroll, spinner frame — only for rows being analysed)`. The `H` filter is an index slice `visible []int`,
  recomputed in memory without a query. Search runs over a prebuilt `haystack` string (a lower-case copy for smartcase).
- Targets: first frame < 300 ms (before rows load — an empty main showing `Loading…`), `ListPapers` on 10k < 100 ms,
  handling a navigation key on 10k rows < 2 ms, `View()` < 4 ms at 160×50.
- The paper view wraps text once per width and caches the `[]string` lines; on resize it rewraps in a cmd
  if the text is > 200 KB.

### 10.4 Data interfaces (what the TUI needs from the backend)

```go
type PaperRow struct {
    ID string; Version int; Published time.Time
    Status Status            // new | later | seen
    Favorite, InLibrary bool
    Cache CacheState         // none | busy | ok | failed
    Analysis JobState        // none | queued | running | done | failed
    PrimaryCat string; Tags []string // accepted, aliases resolved
    Title, OneLiner, AbstractLead string // AbstractLead — first sentence (for non-library papers)
    Topic, Kind string; Level int    // summary v2 fields (the list shows only "Lvl"); empty/0 — no summary or a pre-v2 one
    Rank int                 // RAG; 0 otherwise
}
type PaperDetail struct {
    Row PaperRow; Authors []string; Cats []string; Updated time.Time; Abstract string
    Summary *Summary         // nil if none; Summary.Source: "pdf" | "abstract"; Model, CreatedAt
    Suggested []string       // suggested, neither accepted nor rejected
    PDF FileInfo; Text FileInfo // State, Path, SizeBytes, Pages, Err
    Jobs []JobRow            // the paper's current jobs (queue position, attempts, error)
}

type Store interface {
    ListFeeds(ctx context.Context) ([]FeedInfo, error) // Name, Kind(arxiv|tag|all|favorites|later), Def, New, Total, LastFetch, LastErr
    ListPapers(ctx context.Context, q PaperQuery) ([]PaperRow, error) // Feed | Favorites | Later | Tag | SuggestedTag; published desc
    PapersByIDs(ctx context.Context, ids []string) ([]PaperRow, error)
    Paper(ctx context.Context, id string) (PaperDetail, error)
    PaperText(ctx context.Context, id string) (string, error)
    SetStatus(ctx context.Context, ids []string, s Status) error
    SetFavorite(ctx context.Context, id string, on bool) error
    TagStats(ctx context.Context) ([]TagStat, error) // Name, State(suggested|accepted|rejected|alias), AliasOf, Count, RecentTitles[3]
    AcceptTag(ctx context.Context, name string) (affected int, err error)
    RejectTag(ctx context.Context, name string) error
    RenameTag(ctx context.Context, from, to string) (affected int, err error) // merge, or accept under a new name
    Jobs(ctx context.Context) ([]JobRow, error) // ID, PaperID, Title, Stage, State, Attempts, NextRunAt, StartedAt, Err
}

type Pipeline interface {
    Events() <-chan pipeline.Event   // Event{Snap Progress; PaperIDs []string}
    Snapshot() pipeline.Progress     // Stages []StageProgress{Name, Done, Total, Failed, State, Err, ETA}; Current []string
    Refetch(feeds ...string)         // empty = all
    Prioritize(paperID string)
    Retry(jobID int64)
    RetryPaper(paperID string)
    EnsurePDF(ctx context.Context, paperID string) (path string, err error) // Ctrl-O; blocks until ready
    AddPaper(ctx context.Context, p PaperRow) error // from arXiv results into the library
    Stop(timeout time.Duration)
}

type Search interface {
    Arxiv(ctx context.Context, query string, start, n int) (rows []PaperRow, total int, err error) // InLibrary/Status filled from the DB
    Retrieve(ctx context.Context, question string) (rows []PaperRow, ftsOnly bool, err error)    // RRF, Rank 1..top_k
    Answer(ctx context.Context, question string, rows []PaperRow) (<-chan AnswerChunk, error)
}

type Env interface { // config and OS
    SaveFeed(name, query string) error   // append to config.yml
    Open(target string) error            // ui.open_cmd for PDFs and URLs
}
```

`tui.New(deps Deps, cfg config.UI) *App`, where `Deps{Store, Pipeline, Search, Env}` are the interfaces above;
in tests — in-memory fakes.

## 11. Empty and error states

The text is shown below the column header (`dim`, not centred, like tig's empty views); the status line keeps working.

| Situation | Main view shows |
|---|---|
| first run, no feeds | `No feeds. Add a feed to ~/.config/tarxiv/config.yml and press R,` / `or find papers with : and save the query as a feed with W.` |
| feeds exist, DB empty, fetch running | `Loading feeds… (API 1/2)` |
| DB empty, no network | `No network and no papers in the database yet. R to retry.` + `✗ offline` in the status |
| all papers `seen` and `H` hides them | `All seen. H to show seen papers (47).` |
| feed empty after fetch | `Feed "rag" has no papers from the last 3 days yet.` |
| Ollama unavailable at startup | the list works; `✗ ollama` in the status; a single error message in the prompt line |
| `pdftotext` not found | `✗ pdftotext` in the status; summaries are made from the abstract |

An empty `:` response — `arXiv: nothing found for "…"`; an empty RAG — `Nothing found in the library (summaries: 312)`;
an empty queue — `Queue is empty.`; no tags — `The LLM has not suggested any tags yet.`

## 12. teatest scenarios (required)

Fakes (`internal/tui/fake`): a `Store` with feeds and 10,000 generated papers (some without summaries, some failed),
a `Pipeline` with a controllable event channel, a `Search` with fixed results and a 3-chunk stream. Size is 120×30
unless stated otherwise; `Config.NoAnimation` freezes the spinner; checks are made against the screen without escape sequences
and against model state.

1. **Startup:** the first frame contains `[all] 1/10000`, the header `Title / Gist`, a day separator and an item with `∙`; < 300 ms.
2. **Navigation:** `j`×3, `End`, `Home`, `PgDn`, `Ctrl-D` — the `N/M` position is correct; `View()` is always exactly H lines.
3. **Paper (80 columns):** list only; `Enter` → full-screen card (no `│`, `Abstract ▸` and summary fields present); `K`, `J` — neighbouring papers and `SetStatus seen`; `Esc`, `q` — back; `q` in the list — quit.
4. **Split (default, 160):** the card is visible without `Enter` and follows `j`, the list is two-line; `Enter` focuses the card, `q`/`Esc` return focus, the card stays; `O` maximizes, `q` restores. `ui.split: false` — list only. Narrow mode 80×24: `Ctrl-W` switches; resizing to 160 shows both, to 120 — list only.
5. **Widths:** main golden files at 160 (split), 120, 80, 60, nosplit, compact, focused card, card at 120, the "◷" tab, seven feeds at 80, paper, feeds, tags, queue, help, rag, arxiv; every line is exactly W cells; `TestFrameSize` — 80…190.
6. **Search:** `/chunk` → `Line N matches 'chunk' (1 of K)`; `n` → `(2 of K)`; `/zzz` → `No match found for 'zzz'`.
7. **Statuses:** `l`, `s`, `*`, `S` change the marker immediately (`◷`, empty, `✶`) and call the store; a store error rolls back and shows the error.
8. **Progress:** pipeline events → `⇣ 15/30  ⠋ 7/30 ~6m` with no bars or percentages; an idle pipeline — empty; `✗ ollama` on error.
9. **Live update:** an event with `PaperIDs` for an item with `◌` → the second line shows the one-liner.
10. **Feeds:** `f` — header and `[feeds] all 1/3`; `j`, `Enter` → tab `[ml]`.
11. **Tabs:** new counts in the bar; `Tab`/`Shift-Tab`/`1`/`9`; each tab's cursor is preserved; many `:` tabs scroll the bar (`‹`), `q` closes a temporary one.
12. **Compact mode:** `v` hides one-liners and changes the header; again — back.
13. **Paper sections:** collapsed; `e`, `t`, `Enter` expand/collapse abstract and text.
14. **Tags:** `A` → `AcceptTag`; `e` + `rag` + `y` → `RenameTag`; invalid name → error; `Enter` → tab `#tag`, `q` — back.
15. **Queue:** `p`, cursor on a failed job, `r` → `Retry(jobID)`.
16. **RAG:** `?late chunking` → tab `?late chunking ✕`, list `[1]…` before the first chunk; the answer contains `[1]`; `Ctrl-W`, `2` — list cursor on 2; `q`, `q` — tab closed.
17. **arXiv:** `:abs:"late chunking"` → tab; `+` → `AddPaper`, the item gets `∙`; `W` + name → `SaveFeed`, a permanent tab appears.
18. **NO_COLOR:** no SGR colours 30–37/90–97/38;5, reverse (7) for the cursor present; ASCII glyphs.
19. **Help:** glyph legend and all keymap bindings (each `Action` exactly in its section); `Enter` collapses a section.
20. **seen on movement:** the initial position (first new) is not marked; after `j` the row the cursor landed on and the initial row it left get `SetStatus seen`; the `∙` marker disappears, the "all" counter decreases; `s` returns `new` (`new again`) and the cursor does not override it. Switching tabs does not call `SetStatus`.
21. **Refresh:** `R` → `Refetch`; the fetch brings 7 papers → `+7 new, 0 errors`, `[all] 13/10007`, cursor on the same paper and the same screen row, new papers on top. Auto refresh is scheduled by the pipeline (`Deps.AutoRefresh`).
22. **Arrows:** the morning routine with arrows only — `↓/↑` in the list (the card follows), `→/←` between tabs preserving the cursor, `PgDn/End/Home`, `Enter` into the card and `↓/PgDn` there (focus stays), `Esc` back; feeds/tags/queue/help respond to arrows and close with `Esc`; `:` tab, `↑` in the prompt — history; `?` tab, `Enter` on a paper over the answer, `Esc` — answer again.
23. **Next new:** `Space` — cursor to the next `new` (and the initial row left becomes `seen`); after the tab's last new paper —
    the next tab with new papers and `New papers: tab "…"`; everything read — `No new papers`.
24. **Tab bar at 80:** seven feeds — all tabs visible (inactive labels shortened), no `‹`/`›`.
