// Package prompts embeds the user-prompt templates (text/template) and the
// JSON Schema of the summarizer answer (docs/PROMPTS.md).
package prompts

import _ "embed" // go:embed

// Summary is prompts/summary.tmpl.
//
//go:embed summary.tmpl
var Summary string

// SummarySchema is prompts/summary.schema.json.
//
//go:embed summary.schema.json
var SummarySchema []byte

// Ask is prompts/ask.tmpl.
//
//go:embed ask.tmpl
var Ask string
