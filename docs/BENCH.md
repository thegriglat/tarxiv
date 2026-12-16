# tarxiv — LLM measurements (summarizer / ask)

> DRAFT — will be refined from operating experience. Measured on 2026-12-16, one run per configuration,
> no concurrent GPU load.

## Test rig

| What | Value |
|---|---|
| GPU | RTX 4070 SUPER 12 GB (290–455 MiB in use when idle) |
| Ollama | 0.40.12, `/api/chat`, `think:false` |
| Model | `gemma4:12b` (Q4_K_M, 11.9B; the base model's Modelfile has `draft_num_predict 3`, i.e. speculative decoding) |
| Input | 9 arXiv papers from 2026-12-03…14 (list below), `pdftotext` without `-layout` |
| Cleaning | join hyphenation `(\w)-\n(\w)`, join single `\n`, cut at the first `References/Bibliography/Appendix/Appendices/Supplementary material` heading (line < 40 characters, after the first 15 % of lines) |
| VRAM | peak of `nvidia-smi --query-gpu=memory.used`, polled every 250 ms during the request |

Papers (chosen to cover different types):

| arXiv | Type | Characters after cleaning |
|---|---|---|
| 2612.22794 PreferTripPlan | cs.CL, benchmark | 48 462 |
| 2612.20436 Precision in MoE | cs.LG, method + large experiments | 41 418 |
| 2612.21696 RevANN (large-k ANNS) | cs.IR, systems | 29 163 |
| 2612.19021 DRF prediction intervals | stat.ML, simulations + OpenML | 57 079 |
| 2612.09773 Finite-Round Theory of Discrete Diffusion | theory | 36 165 |
| 2612.15124 Survey on Linguistic Style | survey | 47 265 |
| 2612.19200 Position: RAI blueprint | position paper, no experiments | 31 261 |
| 2612.22688 Coda (KV offloading) | cs.LG, systems | 69 267 |
| 2612.17946 Semantic Lenia | weak evidence, "dirty" PDF (small caps) | 28 411 |

The cut heuristic worked on all 9; on the survey an "after 30 % of lines" threshold missed
(References start at 28 % of the file), hence the 15 % threshold.

## Tokens per character

`prompt_eval_count` minus overhead (SYSTEM + template + abstract ≈ 1 650–1 900 tokens) versus text length:
**2.8–4.8 characters per token** (formulas and tables give 2.8–3.0, ordinary prose 3.6–4.2).
The "characters / 3" estimate is conservative for all 9 papers.

## Summary: num_ctx × text budget

The text budget is in tokens, converted to characters as `budget × 3.0–3.3`; times are median/max excluding model load.

| num_ctx | Text budget | Prompt tokens (min/med/max) | Papers truncated | Wall, s (med / max) | Prefill, tok/s | Generation, tok/s | Peak VRAM, MiB | `ollama ps` |
|---|---|---|---|---|---|---|---|---|
| 8 192 | 5 000 | 5 348 / 5 845 / 7 659 | 9/9 | 9.6 / 10.9 | 2 516 | 66 | 9 644 | 100% GPU |
| 16 384 | 12 000 | 8 231 / 11 813 / 15 203 | 5/9 | 11.3 / 13.1 | 2 711 | 67 | 9 662 | 100% GPU |
| **24 576** | **16 000** | 8 231 / 13 037 / 15 595 | 3/9 | **11.8 / 13.8** | 2 824 | 68 | 9 933 | 100% GPU |
| 24 576 | 19 000 | 8 231 / 13 037 / 19 567 | 1/9 | 12.9 / 16.6 | 2 561 | 63 | 9 812 | 100% GPU |
| 32 768 | 26 000 | 8 231 / 13 037 / 21 742 | 0/9 | 11.8 / 15.7 | 2 763 | 68 | 9 804 | 100% GPU |
| (abstract only) | — | 1 641 / 1 778 / 1 900 | — | 5.3 / 6.8 | 4 302 | 76 | 9 923 | 100% GPU |

- Loading the model into VRAM (first request after idle or a `num_ctx` change): **6.3–7.8 s**.
- Answer: 340–550 tokens, 6–8 s of generation — the bulk of the time; prefill of 12–16k tokens takes 4–6 s.
- VRAM barely depends on `num_ctx` (gemma4 uses sliding-window attention in most layers): 8k → 32k = +0.2 GB.
  Occasional spikes up to 10.7 GB (2 samples out of ~150) — probably temporary prefill buffers. That leaves ≥ 1.3 GB of the 12 GB,
  but keeping `bge-m3` (1.2 GB) loaded alongside is risky — keep the summarize/embed phases separate, as in REQUIREMENTS.
- Summary quality barely changes between 16k and 32k (abstract + introduction + conclusions carry most of it); at 8k
  numbers from the experiments section are lost more often.
- Without the draft model (`draft_num_predict 0`) generation is 39 tok/s instead of 68 — **do not disable it**.

**Choice: `num_ctx 24576`, `input_token_budget 16000` (≈ 48 000 characters with the "characters / 3" estimate).**
Worst case (2.8 chars/token): 17.1k of text + 1.9k overhead + ≤ 1k answer ≈ 20k < 24.5k.
Cost versus 16k: +0.2 GB VRAM and ~+0.5 s per paper, but 3/9 papers are truncated instead of 5/9 and there is headroom against overflow.
`config.example.yml` / REQUIREMENTS §F10 currently has `input_token_budget: 12000` — it should be raised to 16000.

## Context overflow

`num_ctx 8192` + 12 000 tokens of text: **no error**; Ollama silently truncates the prompt
(`prompt_eval_count` = 4 099 ≈ num_ctx/2) and the summary becomes vague. Detect this in code
(see docs/PROMPTS.md): `prompt_eval_count` noticeably lower than expected → shrink the text and retry.

## `format` (JSON Schema) corrupts Cyrillic

The same prompt compared with `format` = schema and without `format` (suspicious words counted with
`aspell -l ru` minus a list of jargon such as «эмбеддинги», «инференс»; ≈ 1 000–1 350 Russian words across 9 papers):

| Mode | With `format` (schema) | Without `format` |
|---|---|---|
| Full text | 0–1 typo across 9 papers («затрудничным») | 0–2 («передака») |
| Abstract only | **11–28 typos across 9 papers** («разрабатыете», «последущего», «справзываютляются», «требуетжаетет») | 0–2 |
| `temperature 0`, `repeat_penalty 1.0`, `num_ctx 8192`, no draft | typos persist | — |
| `format: "json"` | typos persist, schema not followed | — |

The cause is constrained decoding (grammar) in Ollama for gemma4 + multi-byte tokens; it does not depend on sampling.
In addition, with `format` the one_liner limit is exceeded more often (up to 129 characters), and `maxLength` in the schema cuts the string
mid-word (verified: «…иерархической» at character 120).

Without `format`, given an explicit JSON skeleton at the end of the prompt, the model produced **36/36 valid JSON** answers (2 runs × 9 papers ×
{full text, abstract}): all keys present and in the right order, enum values correct, tags match
`^[a-z0-9]+(-[a-z0-9]+)*$`, no one_liner > 120.
Hence the recommendation: first attempt without `format`, retry after an invalid answer with `format` = schema.

## Summarizer prompt iterations (full text, 9 papers)

| Version | Change | Result |
|---|---|---|
| v1 | first SYSTEM, `maxLength 120` in the schema | one_liner cut mid-word by the grammar; vocabulary tags stick to unrelated papers |
| v2 | one_liner at the end of the JSON, no maxLength | one_liner more informative, 4/9 > 120; novelty 8/9 `solid` |
| v3 | "≤ 12 words" limit, no LaTeX, no English insertions | one_liner 1/9 > 120; novelty still almost all `solid`, `kv-cache` tag on a paper about repetition |
| v4 | evidence before novelty; tag vocabulary at the end of the prompt with a caveat | tags became accurate; evidence more correct (Lenia → small-scale) |
| v5 | strict novelty rule | skewed: 8/9 `incremental` |
| v6 / final | soft novelty rule (≥ 1.5× / several points, a new combination counts) | 2–5/9 `solid`, the rest `incremental`, `significant` — 0 |
| final, no `format` | JSON skeleton in the template | 36/36 valid, 0 limit violations, almost no typos |

Final distribution (2 runs, full text): novelty `solid` 5 / `incremental` 4 (survey, position paper, benchmark,
Semantic Lenia — `incremental`); evidence: theory 1, survey 1, position 1, small-scale 2, large-scale 4.
From the abstract alone the model more often picks `small-scale experiments` (it cannot see the scale of the experiments).

## Prompt v2: new summary fields (2026-12-16)

Fields `topic`, `kind`, `level`, `prerequisites` instead of `novelty`/`evidence`, one_liner limit 90 (contract in docs/PROMPTS.md).
Same rig, `num_ctx 24576`, budget 16000 tokens (× 3 characters), request as in Go: `/api/chat`, `think:false`, no `format`,
retry on prompt truncation detected via `prompt_eval_count`. 12 papers: the 9 from the table above + 3 non-CS ones (2612.22750 q-bio/cond-mat survey,
2612.22736 econ.GN, 2612.22838 math.GR/AG). Another agent was sometimes using Ollama concurrently, so timings may be noisy.
About 14 runs of 12 papers went into calibrating `level` (the table of rounds is in PROMPTS.md).

| Metric (final prompt, 2 runs × 12) | Value |
|---|---|
| Valid JSON on the first attempt, no `format` | 24/24 (the schema retry was never needed) |
| Prompt tokens (min / med / max) | 8 739 / 13 079 / 16 103 |
| Answer, `eval_count` (min / med / max) | 369 / 434 / 506 — ~5 % longer than v1 (340–550) |
| Wall per paper, s (med / max, excluding model load) | 11.0 / 12.3 (≈ same as v1: 11.8 / 13.8) |
| Generation, tok/s | 76 (median) |
| one_liner > 90 characters | 3 of 24 (91–94); "shorten to 75" request — 6/6 succeeded, 0.6–1.1 s, 210–280 prompt tokens |
| topic | 3–7 words (7 once); «Эффективное …» ("Efficient …") in 1–2 of 12 (Go strips the evaluative word) |
| kind | matched between runs in 11/12 (the maths paper: theory / method) |
| level | matched in 10/12; run 1 distribution: 2 ×2, 3 ×4, 4 ×5, 5 ×1 |
| Numbers in results and one_liner | all 134 numbers from the two final runs were found in the paper text (grep allowing ".66" = 0.66 and "6.000" = 6000); in intermediate rounds (r4, r10) the model twice computed its own percentage («менее 0.001%», "less than 0.001%") — after banning its own ratios/percentages this did not recur |
| Suspicious Russian words (`aspell -l ru` minus jargon) | 61–70 per ≈ 1 400 words, almost all terms and surnames; actually mangled: 2–3 per run: «безпотерьный», «репелсивный», «лоджиты» |

**Maths is more expensive in tokens.** For paper 2612.22838 (math, many formulas) 48 000 characters of text gave > 24 300 prompt
tokens: Ollama silently truncated it at `num_ctx`, and the retry with text cut by 30 % kicked in (33 600 characters →
15 100 tokens, ≈ 2.55 characters per token versus 2.8–4.8 for the others). The "characters / 3" estimate is not conservative
for formula-heavy texts; the retry mechanism covers this at the cost of one extra request (~11 s). If such papers become common,
lower the budget or estimate chars/token from the share of non-letter characters.

## Retry for a long one_liner

A separate short "shorten to ≤ 100 characters" request (text in docs/PROMPTS.md) to the same model:
**0.7–1.3 s**, 213–262 prompt tokens, 4/4 succeeded (129→104, 122→92, 122→97, 121→77).

## tarxiv-ask

`num_ctx 8192`, 5 summaries in the prompt ≈ 2 050–2 250 tokens (≈ 330 tokens per summary + ~400 overhead; top 10 ≈ 4k).

Questions were asked in Russian; English glosses are given.

| Question | Expected | Result |
|---|---|---|
| "how to keep the KV cache in host memory without losing quality" | Coda (#3 of 5) | correct, citations [3], numbers from the summary |
| "quantizing MoE experts to 2 bits" | #2 | correct, [2], numbers 2.47×, 79.7 %, < 3 % |
| "prediction intervals that adapt to heterogeneity" | DRF-PI (#2) | correct, [2] |
| "ANNS when many candidates must be returned" | RevANN (#2) | correct, [2] |
| "robot manipulators learned from human videos" | not in the library | «В библиотеке не нашлось статей про …» ("No papers about … were found in the library", one sentence) |
| "federated learning on smartphones with DP" | not in the library | same |

- Timing: first token 1.2–1.5 s (7.3 s with model load), full answer 1.4–2.8 s, 26–140 tokens.
- Peak VRAM ≈ 9.7 GB.
- Before the prompt fix, a refusal listed all irrelevant papers with citations; after it, a single sentence.
- Across all 11 answers: no citation of a number outside the list, no fact not taken from the summaries.
