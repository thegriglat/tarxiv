// Package ollama embeds the Modelfiles of tarxiv-summarizer and tarxiv-ask
// (docs/PROMPTS.md). The pipeline creates the models from them at startup.
package ollama

import _ "embed" // go:embed

// Summarizer is ollama/summarizer.Modelfile (tarxiv-summarizer).
//
//go:embed summarizer.Modelfile
var Summarizer string

// Ask is ollama/ask.Modelfile (tarxiv-ask).
//
//go:embed ask.Modelfile
var Ask string
