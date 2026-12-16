package model

import "time"

// Kind values allowed in a summary: what the paper mainly contributes.
const (
	KindMethod    = "method"
	KindSystem    = "system"
	KindBenchmark = "benchmark" // also datasets, measurements, empirical studies
	KindSurvey    = "survey"
	KindTheory    = "theory"
	KindPosition  = "position"
)

// Kinds lists the allowed Summary.Kind values in prompt order.
var Kinds = []string{KindMethod, KindSystem, KindBenchmark, KindSurvey, KindTheory, KindPosition}

// Level bounds of Summary.Level (reader preparation, 1 = general reader,
// 5 = niche expert; labels: summary.LevelLabel).
const (
	MinLevel = 1
	MaxLevel = 5
)

// Summary sources.
const (
	SourcePDF      = "pdf"      // title + abstract + extracted text
	SourceAbstract = "abstract" // PDF unavailable, abstract only
)

// MaxOneLinerRunes is the maximum length of Summary.OneLiner.
const MaxOneLinerRunes = 90

// Summary is the LLM analysis of a paper (REQUIREMENTS F5, docs/PROMPTS.md).
//
// Fields with json tags are exactly the JSON object returned by
// tarxiv-summarizer; the rest is metadata filled in by tarxiv.
type Summary struct {
	OneLiner      string   `json:"one_liner"`     // "TL;DR" line, ≤ MaxOneLinerRunes
	Topic         string   `json:"topic"`         // "Topic", 3–6 words
	Kind          string   `json:"kind"`          // "Kind", one of Kinds
	Level         int      `json:"level"`         // "Level" 1–5, 0 = unknown (old summary)
	Prerequisites []string `json:"prerequisites"` // "Prerequisites", 2–4 concepts
	Problem       string   `json:"problem"`
	Approach      string   `json:"approach"`
	Results       []string `json:"results"`
	ReadIf        string   `json:"read_if"` // completes "Read if …"
	Tags          []string `json:"tags"`    // suggested tags, kebab-case English

	PaperID    string    `json:"-"`
	Source     string    `json:"-"` // SourcePDF or SourceAbstract
	Model      string    `json:"-"` // Ollama model name
	PromptHash string    `json:"-"` // hash of Modelfile + prompt template
	CreatedAt  time.Time `json:"-"`
}
