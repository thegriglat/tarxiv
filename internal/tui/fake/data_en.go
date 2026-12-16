package fake

import (
	"github.com/thegriglat/tarxiv/internal/i18n"
	"github.com/thegriglat/tarxiv/internal/model"
)

// content is the language-dependent text of the fake library: the summary
// content an LLM would write in summary.language, and the few messages the
// fakes return. Options.Lang picks it (English by default; the Russian
// goldens use Russian content).
type content struct {
	oneLiners                       []string // parallel to samples
	about                           []about  // parallel to samples
	topics, prereqs                 []string
	olSubjects, olEffects, olQuals  []string
	problem, approach, readIf       string
	results                         []string
	planned, simulated, noNew       string
	answer                          [3]string // %s in the first chunk: the title of [1]
	tagDef, feedExists, noFeed, rej string    // fmt patterns
}

func contentFor(l i18n.Lang) *content {
	if l == i18n.RU {
		return &contentRU
	}
	return &contentEN
}

var contentEN = content{
	oneLiners: []string{
		"chunking after the encoder gives +4.1 nDCG on BEIR without fine-tuning",
		"entropy routing cuts expert imbalance threefold",
		"a benchmark of 12k questions where RAG systems lose 20 points",
		"ring attention scales to 4M tokens on 64 GPUs",
		"the agent picks the retriever itself; +7 EM on HotpotQA",
		"theory; useful only if you work on PAC-Bayes",
		"LLM labels agree with human assessors in 86% of cases",
		"merging MoE experts without retraining loses 1% quality",
		"a 1B byte-level model matches BPE at twice the budget",
		"semantic chunk boundaries give +2 Recall@10",
		"a hierarchy of chunks instead of a flat index for long PDFs",
		"a plain RRF mix of BM25 and dense matches a learned one",
		"compares 9 encoders with 8k+ windows on long documents",
		"decodes long contexts 2.4 times faster on H100",
		"pretraining on arXiv citations gives +5 nDCG on SciDocs",
		"confidence calibration cuts hallucinations by 30%",
		"tokens skip layers; −40% FLOPs at the same perplexity",
		"the first open Russian retrieval benchmark, 14 tasks",
		"a 1B model rewrites queries as well as GPT-4 for BM25",
		"MoE scaling laws: the optimum is 64 experts",
		"a survey of 120 papers on agentic retrieval with a taxonomy",
		"DSI on 100M documents still trails dense retrieval",
		"flows speed up lattice field sampling tenfold",
		"5% of attention heads do the retrieval from context",
		"a systematic comparison of 9 chunking strategies",
	},
	about: []about{
		{"late chunking for dense retrieval", model.KindMethod, 3, []string{"dense retrieval", "token embeddings", "nDCG"}},
		{"routing balance in sparse MoE", model.KindMethod, 4, []string{"mixture-of-experts", "routing", "entropy"}},
		{"a hard-question benchmark for RAG", model.KindBenchmark, 2, []string{"RAG", "exact match"}},
		{"ring attention for long context", model.KindSystem, 4, []string{"attention", "tensor parallelism", "GPU clusters"}},
		{"agents choose the retriever in QA", model.KindMethod, 3, []string{"RAG", "LLM agents", "HotpotQA"}},
		{"generalization of sparse mixtures", model.KindTheory, 5, []string{"PAC-Bayes", "mixture-of-experts", "learning theory"}},
		{"LLM relevance labels vs assessors", model.KindBenchmark, 2, []string{"retrieval evaluation", "LLM-as-judge"}},
		{"", "", 0, nil},
		{"tokenizer-free language models", model.KindMethod, 3, []string{"BPE", "byte-level models", "scaling laws"}},
		{"semantic chunk boundaries", model.KindMethod, 2, []string{"RAG", "Recall@k"}},
		{"a hierarchical chunk graph", model.KindSystem, 3, []string{"RAG", "vector indexes"}},
		{"BM25 and dense fused with RRF", model.KindBenchmark, 2, []string{"BM25", "dense retrieval", "RRF"}},
		{"long-context encoders for RAG", model.KindBenchmark, 2, []string{"embeddings", "RAG"}},
		{"fast decoding of long contexts", model.KindSystem, 4, []string{"KV cache", "CUDA", "attention"}},
		{"pretraining scientific retrievers", model.KindMethod, 3, []string{"contrastive learning", "SciDocs"}},
		{"", "", 0, nil},
		{"layer skipping in transformers", model.KindMethod, 3, []string{"transformers", "FLOPs", "perplexity"}},
		{"a Russian retrieval benchmark", model.KindBenchmark, 1, []string{"information retrieval"}},
		{"query rewriting with a small model", model.KindMethod, 2, []string{"BM25", "query rewriting"}},
		{"scaling laws of sparse experts", model.KindTheory, 4, []string{"scaling laws", "mixture-of-experts"}},
		{"a survey of agentic retrieval", model.KindSurvey, 1, []string{"RAG", "LLM agents"}},
		{"differentiable search indexes", model.KindPosition, 3, []string{"DSI", "seq2seq", "dense retrieval"}},
		{"normalizing flows in lattice theory", model.KindMethod, 5, []string{"lattice QFT", "normalizing flows", "MCMC"}},
		{"retrieval heads in transformers", model.KindMethod, 4, []string{"attention", "interpretability"}},
		{"comparing chunking strategies for RAG", model.KindBenchmark, 1, []string{"RAG", "chunking"}},
	},
	topics:  []string{"retriever distillation", "KV-cache compression", "expert routing", "hierarchical indexes", "cross-encoder reranking", "contrastive fine-tuning", "multilingual retrieval", "LLM self-verification", "curriculum learning"},
	prereqs: []string{"transformers", "dense retrieval", "BM25", "LoRA", "KV cache", "attention", "nDCG", "distillation", "mixture-of-experts"},
	olSubjects: []string{"a method", "a simple heuristic", "a new loss", "distillation into a small model",
		"cross-encoder reranking", "a LoRA adapter", "pretraining on synthetic data", "KV-cache compression",
		"expert routing", "a hierarchical index", "contrastive fine-tuning", "model self-verification",
		"hybrid BM25+dense retrieval", "curriculum learning"},
	olEffects: []string{"gives +%d nDCG on BEIR", "speeds up inference %dx", "cuts memory by %d0%%",
		"raises EM by %d points", "cuts hallucinations by %d0%%", "matches a model %dx larger",
		"saves %d0%% of context tokens", "improves Recall@10 by %d points", "cuts latency to %d0 ms"},
	olQuals: []string{"without fine-tuning", "on long documents", "for 7B models", "in Russian and English",
		"at the same budget", "on 5 of 6 benchmarks", "without quality loss", "on a single GPU", "", ""},
	problem:   "the usual approach loses the document context; quality drops on long texts",
	approach:  "the authors encode the whole document and move pooling to the last step, keeping the index as is",
	readIf:    "you build RAG over long documents",
	results:   []string{"+4.1 nDCG@10 on BEIR (mean over 13 tasks)", "no index change and no fine-tuning", "1.3x slower indexing"},
	planned:   "added from an arXiv search; summary generated by the simulator",
	simulated: "summary generated by the simulator",
	noNew:     "arXiv: feeds refreshed, no new papers",
	answer: [3]string{
		"In your library this is most likely %s [1]: the document is encoded whole and chunks are pooled after the encoder. ",
		"Encoders for long documents are compared in [2]; ",
		"speeding up attention itself on long context is in [3] and [5].\n\nIf you read one paper, start with [1].",
	},
	tagDef:     "#%s (tag)",
	feedExists: "feed \"%s\" already exists",
	noFeed:     "no feed %q",
	rej:        "tag %q is rejected",
}
