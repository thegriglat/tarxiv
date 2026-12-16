// Package llm is a minimal Ollama HTTP client: /api/chat (JSON-schema
// format, streaming), /api/embed, /api/create, /api/show.
//
// Owner: wave-B agent "llm" (M3–M4). Contract: Client and its types.
//
// Model versioning: EnsureModel stores a hash of the embedded Modelfile in
// the created model's LICENSE as a line "tarxiv-hash: <hex>" (see
// ModelfileHash). LICENSE does not reach the prompt, survives in
// /api/show, and is the only free-form metadata field of an Ollama model.
package llm

import (
	"context"
	"encoding/json"
	"errors"
	"time"
)

// Errors returned by Client implementations (wrapped).
var (
	// ErrUnavailable: Ollama is not reachable. The pipeline shows "LLM ✗ ollama".
	ErrUnavailable = errors.New("llm: ollama unavailable")
	// ErrModelNotFound: the model does not exist in Ollama.
	ErrModelNotFound = errors.New("llm: model not found")
)

// Message is a chat message; Role is "system", "user" or "assistant".
type Message struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

// ChatRequest is a /api/chat request.
type ChatRequest struct {
	Model    string
	Messages []Message
	// Format is a JSON Schema constraining the output (Ollama "format");
	// nil for free text.
	Format json.RawMessage
	// Options are Ollama model options (temperature, num_ctx, …).
	Options map[string]any
	// KeepAlive overrides how long the model stays loaded; 0 unloads it
	// right after the response. nil = server default.
	KeepAlive *time.Duration
	// Think toggles the reasoning phase of thinking models (Ollama "think").
	// nil = model default. gemma4 thinks by default, tarxiv sends false.
	Think *bool
}

// ChatResponse is the final result of a chat call.
type ChatResponse struct {
	Content      string // full assistant message (concatenated stream)
	PromptTokens int    // prompt_eval_count
	EvalTokens   int    // eval_count
	Duration     time.Duration
	// DoneReason is Ollama's done_reason: "stop", or "length" when the
	// answer hit num_predict.
	DoneReason string
}

// CreateProgress is a status update while a model is created.
type CreateProgress struct {
	Status  string
	Percent int // 0..100, -1 if unknown
}

// ModelInfo is the subset of /api/show used by tarxiv.
type ModelInfo struct {
	Name       string
	Modelfile  string
	System     string
	Parameters string
	// Hash is the tarxiv Modelfile hash recorded when the model was created,
	// "" if the model was not created by tarxiv.
	Hash string
}

// Client talks to Ollama. Implementations must be safe for concurrent use.
type Client interface {
	// Chat sends a chat request. If onChunk is non-nil the response is
	// streamed and onChunk receives each content delta (called from the
	// calling goroutine); the full text is returned either way.
	Chat(ctx context.Context, req ChatRequest, onChunk func(delta string)) (ChatResponse, error)
	// Embed returns one vector per input, in order.
	Embed(ctx context.Context, model string, inputs []string) ([][]float32, error)
	// EnsureModel creates model name from modelfile if it is missing or its
	// recorded hash differs from the hash of modelfile. It reports whether
	// the model was (re)created. onProgress may be nil.
	EnsureModel(ctx context.Context, name, modelfile string, onProgress func(CreateProgress)) (created bool, err error)
	// Show describes a model or returns ErrModelNotFound.
	Show(ctx context.Context, name string) (ModelInfo, error)
	// Unload evicts a model from VRAM (keep_alive: 0).
	Unload(ctx context.Context, model string) error
}
