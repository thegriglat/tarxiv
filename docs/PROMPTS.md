# tarxiv — Modelfiles and prompts: the contract for the Go code

> DRAFT — will be refined from operating experience. Numbers are in [BENCH.md](BENCH.md).

## Files

| File | What it is |
|---|---|
| `ollama/summarizer.Modelfile` | `tarxiv-summarizer`: FROM `gemma4:12b`, SYSTEM with the stable rules, `num_ctx 24576`, `temperature 0.2`, `num_predict 1024` |
| `prompts/summary.tmpl` | summarizer user message (one paper's data + a JSON skeleton of the answer) |
| `prompts/summary.schema.json` | answer contract; Go validates against it, Ollama `format` uses it only on retry |
| `ollama/ask.Modelfile` | `tarxiv-ask`: SYSTEM for the RAG answer, `num_ctx 8192`, `temperature 0.3`, `num_predict 400` |
| `prompts/ask.tmpl` | ask user message (numbered list of summaries + the question) |

Templates are Go `text/template` **without a FuncMap** (lists are joined with `range` + `{{if $i}}`).
They can be parsed with `Option("missingkey=error")`: every field is always present in the structs below.
`prompt_hash` = hash of Modelfile + template + schema (`internal/summary.PromptHash`); any prompt change makes old summaries stale.

## Summary fields (prompt v2)

The summarizer answers with a single JSON object, keys in this order (the order in the template skeleton and in the schema matters):

| Key | In the UI | Contract | Normalisation in Go (`summary.Parse`) |
|---|---|---|---|
| `kind` | "Type" | `method` \| `system` \| `benchmark` \| `survey` \| `theory` \| `position` (`benchmark` includes datasets, measurements and empirical studies) | lowercase; synonyms → enum (`dataset`, `empirical study` → `benchmark`, `review` → `survey`, `software` → `system`, …); otherwise retry |
| `level` | "Level" (digit 1–5) | minimum background a reader needs to follow the main argument (anchors below) | number, `4.0`, `"4"`, `"4/5"` → 4; outside 1–5 or fractional → retry |
| `problem` | — | ONE sentence | LaTeX → text, whitespace |
| `approach` | — | ONE sentence | same |
| `results` | — | 2–4 bullets, numbers only from the paper text | drop empty and duplicate items, at most 4; 0 → retry |
| `prerequisites` | "Need to know" | 2–4 short concepts the reader should know beforehand; consistent with `level` | a string instead of an array is accepted; drop empty/duplicates, at most 4; 0 → retry |
| `topic` | "About" | 3–6 words, a noun phrase: the paper's subject; no numbers, no method/system names, no evaluative words | quotes and trailing period stripped; a leading "Эффективный/Новый/Efficient/Novel…" is removed (the model sometimes breaks the rule) |
| `read_if` | "Read if …" («Читать, если …») | one short clause continuing the phrase "Read if" | a leading «Читать, если»/«Если»/"If" is stripped (and the first letter lowercased), as is a trailing period |
| `one_liner` | "In short" | what was done + what came out of it, ≤ 90 characters, key number, no trailing period | trailing period stripped; > 90 runes → "shorten" request (below) |
| `tags` | tags | 3–5, English kebab-case; not too generic (i.e. not something that would fit most papers in the field) — a specific subfield, object, method or task | as before: lowercase kebab-case, no duplicates or rejected tags, at most 5; < 3 → retry. Then generic tags from the stop list (`summary.genericTags`: `machine-learning`, `deep-learning`, `large-language-models`, `llm`, `ai`, `neural-networks`, …) are dropped unless the user accepted them; they still count towards the "≥ 3" check so they don't trigger a retry, which means fewer than 3 tags may remain |

**Removed:** `novelty` and `evidence` (and the Go rule that downgraded novelty when evidence was weak): novelty was noisy between runs,
and evidence duplicated `kind`. The DB columns stay (SQLite `DROP COLUMN` rebuilds the table) and are written as `''`.
The fields were removed from `model.Summary`. Migration `0003_summary_v2.sql` adds `topic`, `kind`, `level` (0 = pre-v2 summary), `prerequisites_json`;
the prompt hash changed, so `tarxiv resummarize --stale` will redo old summaries.

`EmbedText` (RAG) is now: title, topic, one_liner, problem, approach, results, prerequisites, tags — topic and "need to know"
name the subject in plain words and help with questions not phrased in the paper's own terms. The FTS column `summary`
also includes topic and prerequisites.

### `level`: anchors

Level means **what background the reader needs**, not "how much maths", not the field and not the paper's quality.
The prompt is not tied to CS (arXiv is also physics, maths, biology and economics). Anchors in SYSTEM (variant A, "steps"):

| level | Reader | Typical example |
|---|---|---|
| 1 | general concepts: any educated reader | essays, popular overviews |
| 2 | undergraduate / scientist from another field of the same broad science | surveys, tutorials, position papers |
| 3 | master's student / practitioner in the paper's field | typical "method + experiments" paper, systems, benchmarks |
| 4 | PhD student in this specific line of work | builds on recent methods and baselines of the area without explaining them |
| 5 | PhD / niche expert | the core is the formal machinery of a narrow niche (proofs in pure maths, theoretical physics, theoretical CS) |

Plus a calibration example from the user: "a non-specialist will read a survey on psychology and AI (2), but not a narrow paper for
specialists (4–5)". The end of the template has a short reminder of the scale (recency: for a 12B model it worked better
than any wording in SYSTEM), and `kind` and `level` come **first** in the JSON.

There is no Go-side correction of the level (a "maths density" variant was rejected: level is about background, not formulas).
The UI/CLI simply shows the digit.

### `level` calibration (12 papers, gemma4:12b, `num_ctx 24576`, budget 16000)

9 papers from the earlier benchmark (BENCH.md) + 3 non-CS ones: a q-bio/cond-mat survey of brain dynamics (2612.22750),
econ.GN on scientists' "disruptiveness" (2612.22736), math.AG/GR on arithmeticity of monodromy groups (2612.22838).

| Round | What changed | level (across 12 papers) | Conclusion |
|---|---|---|---|
| r1 | first version, CS wording | 3 ×7, 4 ×2 (9 papers) | survey 3, position paper 3 — no discrimination |
| r2 A/B ×2 | domain-neutral SYSTEM; **A** = steps (general concepts / undergraduate / master's-practitioner / PhD student / PhD), **B** = descriptions of background | A and B **identical** in 2 runs: 4 ×8, 3 ×3, 5 ×1 | anchor wording has no effect; everything drifted to 4 |
| r3 A/B | level before prerequisites + "step 1 from kind, step 2 ±1" | same | the model does not follow a procedure without reasoning |
| r4 A/B | kind+level first in the JSON; example papers for each level from different sciences | A: 4 ×7; B: 4 ×7 | examples did not help |
| r5 | hidden `audience` field before level | 4 ×11, 5 ×1 | worse: "researcher in X" for everything — dropped |
| r6 | anchors "minimum reader", "almost all papers are written for researchers", "when in doubt, go lower" | 3 ×8, 4 ×3, 4 for the maths paper | shifted down, surveys still 3 |
| r7–r9 | **scale reminder at the end of the template** (recency) | surveys 2, 3 ×6–7, 4 ×3–5 | surveys finally 2; maths not 5 |
| r10 | 5 = "proofs using the machinery of a narrow niche (pure maths, theoretical physics, theoretical CS)" | 2 ×2, 3 ×3, 4 ×6, 5 ×1 | **chosen** (+ language fixes → final) |
| final ×2 | + ban on computing its own ratios/percentages; "lossless" example instead of an invented calque | see table below | 10/12 matched between runs |

A/B of steps vs descriptions (r2 ×2, r3, r4 — 12 papers each): A and B levels matched in 41 of 46 paper×run pairs;
stability between the two r2 runs: A 11/11 (in r2 A's maths paper was truncated by Ollama — no answer), B 12/12;
distributions almost identical (A: 3 ×3, 4 ×8, 5 ×1; B: 3 ×2–4, 4 ×7–9, 5 ×1). The difference is within noise; no
wording produced any spread. Steps (A) were kept, supplemented with the background descriptions from B: the model doesn't care, and
steps are clearer to a human. What mattered was not the form of the anchors
but (1) kind and level at the start of the JSON, (2) a short scale reminder in the last line of the template, (3) explicitly tying 5 to
work on the formal machinery of a narrow niche.

Final prompt, 2 runs (level run 1 / run 2):

| arXiv | Paper | kind | level | Expectation (a guess, not a target) |
|---|---|---|---|---|
| 2612.15124 | survey of style in NLP | survey | 2 / 2 | 2 |
| 2612.22750 | survey of brain dynamics models (q-bio) | survey | 2 / 2 | 2 |
| 2612.19200 | Position: RAI | position | 3 / 3 | 1–2 |
| 2612.22794 | PreferTripPlan | benchmark | 3 / 3 | 2–3 |
| 2612.22736 | disruptiveness and scientists' age (econ) | method | 3 / 3 | 2–3 |
| 2612.19021 | DRF-PI | method | 3 / 3 | 4 |
| 2612.21696 | RevANN | method | 4 / 4 | 3 |
| 2612.22688 | Coda | system | 4 / 4 | 3 |
| 2612.20436 | MoE quantization | method | 4 / 4 | 4 |
| 2612.17946 | Semantic Lenia | method | 4 / 4 | 3–4 |
| 2612.09773 | theory of discrete diffusion | theory | 4 / 5 | 5 |
| 2612.22838 | double octic monodromy (math) | theory / method | 5 / 4 | 5 |

Exactly two papers are noisy — both on the 4/5 boundary. The RAI position paper is stubbornly 3 (it is written for people who know
Reflexion/ExpeL — perhaps that's fair).

## `prompts/summary.tmpl` variables

```go
type TemplateData struct {
    Title        string   // no line breaks (Atom has them — collapse whitespace)
    Categories   []string // arXiv categories, may be nil
    Abstract     string   // cleaned: collapse whitespace, LaTeX → text (see "Text preparation")
    Text         string   // cleaned PDF text, truncated to budget; "" → "abstract only" mode
    Truncated    bool     // true if Text was truncated to budget
    AcceptedTags []string // accepted tags (canonical, no aliases); nil — block is omitted
    RejectedTags []string // rejected tags; nil — block is omitted
    Language     string   // language name in English: "Russian", "English" (summary.LanguageName("ru"))
}
```

If the accepted-tag vocabulary grows large (> ~150), pass not all of it but the 100–150 most frequent: each tag ≈ 3–4 tokens.

## `prompts/ask.tmpl` variables

```go
type AskData struct {
    Question string
    Language string     // as above
    Results  []AskPaper // in result order; N matches the row number in the UI
}
type AskPaper struct {
    N        int      // 1-based number for the [N] citation; gaps are allowed
    ID       string   // arXiv id without version
    Title    string
    Topic    string   // "" (pre-v2 summary) — line is omitted
    OneLiner string
    Problem  string   // "" — line is omitted
    Approach string
    Results  []string
    Tags     []string
}
```

One summary ≈ 330 tokens, overhead ≈ 400; top-10 ≈ 4k tokens — fits in `num_ctx 8192` with room for the answer.
Do not pass more than 12 summaries.

## Calling the summarizer

```http
POST /api/chat
{
  "model": "tarxiv-summarizer",
  "messages": [{"role": "user", "content": "<rendered summary.tmpl>"}],
  "stream": false,
  "think": false,
  "keep_alive": "10m"
}
```

- **`think: false` is mandatory**: gemma4 has thinking on by default (`ollama show gemma4:12b`); without the flag the model reasons first — wasted tokens and seconds.
- **The first attempt has no `format`.** Constrained decoding (both schema and `"json"`) in Ollama 0.40 + gemma4 corrupts
  Russian words («разрабатыете», «справзываютляются»), especially in "abstract only" mode (11–28 typos across 9 papers
  vs 0–2 without `format`). Without `format` and with a JSON skeleton at the end of the template the model gave 36/36 valid answers.
  This is what `internal/summary.LLMSummarizer.Summarize` does: attempt 1 without `Format`, attempt 2 (after an invalid
  answer) with `Format: schema` and a corrective message.
- `options` are not needed: everything is in the Modelfile. If the config sets a different `num_ctx`, pass `options.num_ctx`
  (changing `num_ctx` reloads the model, ~7 s).
- `keep_alive`: keep the model loaded during the summarize phase; after the last paper, unload it
  (`POST /api/generate {"model":"tarxiv-summarizer","keep_alive":0}`) before the embed phase (`bge-m3`).
- Request timeout: 120 s (normally 5–17 s, up to 25 s including model load).
- Time per paper: ≈ 12 s with PDF, ≈ 5.5 s abstract only (RTX 4070 SUPER).

### Parsing the answer (in order)

1. `content` → `strings.TrimSpace`; if it starts with ` ``` `, strip the ` ```json … ``` ` wrapper
   (a cheap safeguard in case the model wraps the JSON in Markdown). Take the substring from the first `{` to the last `}`.
2. `json.Unmarshal` into the summary struct; ignore unknown keys.
3. Normalisation and checks — see the "Summary fields" table above. A retry (with `format` = schema) is triggered only by: invalid JSON,
   empty problem/approach/topic/read_if/one_liner, 0 results or prerequisites, `kind` outside the enum, `level` not 1–5, < 3 tags.
   Violations of "soft" rules (topic > 6 words, 1 results bullet, two sentences in problem) do not trigger a retry.
4. one_liner length is counted in **runes** (`utf8.RuneCountInString`), limit **90** (`model.MaxOneLinerRunes`).

### Retries and recovery

| Situation | What to do |
|---|---|
| Answer does not parse / missing key / enum outside the list / < 3 tags | retry: history + `assistant` (the bad answer) + `user` listing the problems, **with `format` = schema**. Second failure → job `failed`, requeued with backoff |
| one_liner > 90 runes | short "shorten" request to 75 (below), ~1 s; if that is still > 90, cut at a word boundary to 89 + "…" (no full retry needed) |
| `prompt_eval_count` < 0.6 × (prompt length in characters / 4.5) **or** `prompt_eval_count` ≥ `num_ctx` − `num_predict` | Ollama silently truncated the prompt (no error!): cut `Text` by 30 %, `Truncated=true`, retry |
| HTTP 404 model not found | create the model from the embedded Modelfile (`/api/create`) and retry |
| `done_reason: "length"` | the answer hit `num_predict 1024` (not observed: 340–550 tokens) — retry with `format` |

The "shorten" request (answer ≈ 25 tokens, prompt ≈ 250; uses the same model, SYSTEM overridden by
a `system` message; `format` is safe here — the string is short, but if typos appear, drop it too):

```json
{
  "model": "tarxiv-summarizer", "stream": false, "think": false,
  "messages": [
    {"role": "system", "content": "You shorten one-line summaries of research papers. Reply with JSON only."},
    {"role": "user", "content": "This one-line summary is <N> characters long; the hard limit is 90. Rewrite it in the same language to at most 75 characters. Keep the main outcome and the key number, drop method details. No trailing period.\n\nPaper results for reference: <results joined with \"; \">\n\nOne-line summary: <one_liner>"}
  ],
  "format": {"type": "object", "properties": {"one_liner": {"type": "string"}}, "required": ["one_liner"]}
}
```

This is better than a corrective message in the same conversation: that regenerates the whole JSON (~7 s) and doesn't always fit.

**Counters.** `LLMSummarizer.Stats()` counts successful summaries, schema retries, text shrinks (truncated
prompt), "shorten" requests and dropped generic tags; each event is logged at debug level.
`tarxiv fetch` prints one line at the end:
`tarxiv: llm: 127 summaries; 3 retries with schema, 1 text shrinks (prompt truncated), 9 one_liner shortenings, 20 generic tags dropped`.

## Text preparation (internal/pdf)

- `pdftotext -enc UTF-8 file.pdf -` without `-layout`.
- Join hyphenation `(\w)-\n(\w)` → `$1$2`; single `\n` → space; `\f` → `\n`; collapse whitespace.
- Cut at the first heading line `^\s*([A-Z]\.?|\d+\.?)?\s*(References|Bibliography|Appendix|Appendices|Supplementary material)\s*[:.]?\s*$`
  (case-insensitive, line < 40 characters) found **after the first 15 % of lines** (one survey started References at 28 %).
- Budget: `input_token_budget` = **16000** text tokens, converted to characters × 3 (conservative: measured 2.8–4.8 chars/token);
  cut at the last space, `Truncated = true`.
- Abstract from Atom: collapse whitespace; replace simple LaTeX (`$\times$` → `×`, `$\sim$` → `~`, `\%` → `%`,
  drop remaining `$`) — otherwise the model copies `$	imes$` into one_liner (happened in "abstract only" mode).
- Small caps in headings ("T EMPORAL DYNAMICS") and two-column layout debris are handled fine by the model — don't clean them.

## Calling ask

```http
POST /api/chat
{
  "model": "tarxiv-ask",
  "messages": [{"role": "user", "content": "<rendered ask.tmpl>"}],
  "stream": true, "think": false, "keep_alive": "5m"
}
```

- No `format` (plain text). First token ≈ 1.3 s (≈ 7 s with model load), answer 1.5–3 s.
- `tarxiv-ask` and `tarxiv-summarizer` are different models in Ollama: keeping both loaded is 2 × ~9 GB — it won't fit,
  so Ollama unloads one (≈ 7 s to reload). During the summarize phase a RAG question waits for the model load — that's fine;
  show "loading model…" until the first token.
- After the answer: find `\[(\d+)\]`; drop numbers outside the result set `{N}` (not observed). Link [n] in the UI to row n.
- An answer with no citations and no "nothing found" is suspicious, but show it as is.

## Known weak spots (watch in operation)

1. **gemma4:12b uses a narrow level scale.** The model almost never gives 1, and gives 5 only to pure maths; the 3/4 boundary for
   "method + experiments" CS papers flips with the slightest prompt change (see "`level` calibration" above).
   Level is useful for a "≤ 2" filter (surveys), not for fine 3 vs 4 sorting.
2. **Numbers computed by the model.** Despite the ban, results sometimes contain the model's own ratio/percentage
   («менее 0.001% вычислений», "less than 0.001% of compute", from "≈13 vs >89k TFLOPs"). Checking numbers by grepping the paper text is in BENCH.md.
3. **Mangled calques/transliterations** (2–3 per 12 papers): «безпотерьный» (lossless), «репелсивный» (repulsive),
   «лоджиты» (logits). The "write lossless" example in SYSTEM helps partly; `format` only makes it worse.
4. **Off-topic tags from the vocabulary**: Coda consistently gets `mixture-of-experts` (which is in the accepted-tag vocabulary).
5. **English insertions**: terms are deliberately kept in English (KV-cache, self-speculative decoding), but sometimes
   an English phrase in quotes slips through ("'trivial satisfaction'") or "SOTA". The prompt only partly fixes this.
6. **Jargon transliteration** («оффлодинг», «драфтинг», «денойзинг» — offloading, drafting, denoising) — fine for a specialist reader.
7. **Cyrillic typos** — the main argument against `format`. If they appear on the `format` retry, that's acceptable (rare path).
8. **Tags**: the accepted-tag vocabulary "pulls" — before the fix the model put `kv-cache` on a paper about repetition in generation.
   The vocabulary is now at the end of the prompt with the caveat "only if the paper is really about this"; watch the share of synonyms (M5).
9. **one_liner sometimes lists the method instead of the result** («Архитектура RAI для … через …», "RAI architecture for … via …") — acceptable for papers
   without numbers.
10. **Ollama silently truncates the prompt** when it exceeds `num_ctx` — check `prompt_eval_count` (see the retries table).
11. Formulas: we ask for plain text, but results contain `O(h[1 + log(d/(αε))]+)`, `Θ(R + m/B)` — readable; LaTeX has not appeared
   since the fix (except for `$\times$` from the abstract).

## Sample final answers (final prompt, run 1, after `summary.Parse`)

The summaries below are actual model output in Russian (`summary_language: ru`) and are kept verbatim as data.

**2612.15124 Survey on Linguistic Style** (survey):
```json
{"kind": "survey", "level": 2,
 "problem": "Отсутствие четкого определения и стандартизированных методов представления лингвистического стиля в NLP затрудняет разработку устойчивых моделей и анализ стилистических особенностей.",
 "approach": "Обзор концептуализаций стиля в лингвистике и NLP, предложение единого определения для практиков и систематизация методов создания и оценки нейронных стилевых эмбеддингов.",
 "results": ["Предложено определение стиля как отличительных паттернов использования языка для объекта исследования (индивид, группа, регистр) в лексических, синтаксических и других измерениях.",
             "Стилевые эмбеддинги (например, StyleDistance) превосходят GPT-5.2 в задачах верификации авторства при использовании в 6000 раз меньше вычислительных ресурсов.",
             "Выявлены ключевые вызовы: отсутствие стандартизированных бенчмарков, проблемы отделения стиля от содержания и нехватка мультиязычных ресурсов.",
             "Описаны возможности применения стилевых представлений для курации данных, детекции машинного текста, персонализации и обеспечения приватности."],
 "prerequisites": ["основы NLP", "эмбеддинги", "лингвистическая стилометрия"],
 "topic": "Представление лингвистического стиля в NLP",
 "read_if": "вы занимаетесь анализом авторского стиля, детекцией машинного текста или разработкой методов отделения содержания от формы",
 "one_liner": "Обзор методов и определений стилевых эмбеддингов для улучшения устойчивости NLP",
 "tags": ["linguistic-style", "stylometry", "representation-learning", "content-disentanglement", "authorship-verification"]}
```
(«в 6000 раз», "6000 times" — the paper says "> 6.000× less compute".)

**2612.22688 Coda** (system; the model's `topic` was «Эффективное обслуживание…» ("Efficient serving…"), Go stripped the evaluative word;
`one_liner` was 91 characters → the "shorten" request gave «Coda ускоряет генерацию в 1.3–3.4× по сравнению с vLLM»):
```json
{"kind": "system", "level": 4,
 "problem": "Рост контекста в LLM быстро исчерпывает память GPU, а стандартное вытеснение KV-кэша в память хоста ограничивается низкой пропускной способностью интерконнекта.",
 "approach": "Ко-дизайн self-speculative decoding с иерархическим KV-кэшем, использующий log-structured управление памятью, планировщик запросов с учетом пропускной способности и конвейерный префетчинг на уровне слоев.",
 "results": ["Увеличение пропускной способности генерации в 1.30×–2.79× на H100 NVL по сравнению с vLLM",
             "Увеличение пропускной способности в 2.16×–3.44× на GH200 Superchip по сравнению с vLLM",
             "Превосходство над SOTA системой безпотерьного вытеснения кэша на 23%–48%"],
 "prerequisites": ["KV-кэш", "speculative decoding", "sparse attention", "DMA transfers"],
 "topic": "Обслуживание LLM с длинным контекстом",
 "read_if": "вы разрабатываете системы высокопроизводительного инференса для моделей с длинным контекстом",
 "one_liner": "Coda ускоряет генерацию в 1.3–3.4× по сравнению с vLLM",
 "tags": ["kv-cache", "mixture-of-experts", "speculative-decoding", "hierarchical-memory"]}
```
(Known weaknesses are visible: «безпотерьного» instead of lossless, and the off-topic vocabulary tag `mixture-of-experts`.)

**2612.22838 Arithmeticity of some double octic monodromy groups** (math.GR/math.AG, theory):
```json
{"kind": "theory", "level": 5,
 "problem": "Определение арифметичности групп монодромии для однопараметрических семейств Calabi-Yau трехмерностей является сложной задачей, так как группы могут быть либо арифметическими, либо тонкими (thin).",
 "approach": "Авторы используют критерий Венкатараманы, находя в группах монодромии конкретные нетривиальные унипотентные элементы, соответствующие высшим корням симплектической группы Sp4.",
 "results": ["Доказана арифметичность групп монодромии для 31 из 58 семейств double octic с плотными в смысле Зариски группами",
             "Идентифицированы 21 из 24 эквивалентных классов операторов как арифметические",
             "Установлено, что для всех 63 семейств double octic статус (арифметичность или тонкость) определен для всех, кроме 10 случаев"],
 "prerequisites": ["группы монодромии", "операторы Пикар-Фукса", "симплектические группы", "критерий Венкатараманы"],
 "topic": "Арифметичность групп монодромии Calabi-Yau",
 "read_if": "вы изучаете арифметичность групп монодромии или свойства операторов Пикар-Фукса для семейств Calabi-Yau",
 "one_liner": "Доказана арифметичность 31 группы монодромии double octic по критерию Венкатараманы",
 "tags": ["calabi-yau", "monodromy-groups", "picard-fuchs", "arithmetic-groups", "symplectic-groups"]}
```

**ask**, question «была статья про квантование экспертов MoE до 2 бит, что там получилось?» ("there was a paper on quantizing MoE experts to 2 bits, what did it find?"; the correct paper is #2 of 5):
> В статье [2] описывается двухэтапный аллокатор для MoE-моделей, который позволяет квантовать экспертов до 2 бит.
> Авторы добились падения точности менее 3% на бенчмарках MATH500, AMC23 и AIME25, при этом пропускная способность
> модели Qwen3-30B-A3B выросла в 2.47 раза по сравнению с FP16. …

**ask**, a question the library cannot answer («роботы-манипуляторы по видео с людьми», "robot manipulators learned from human videos"):
> В библиотеке не нашлось статей про обучение роботов-манипуляторов по видео с людьми.
