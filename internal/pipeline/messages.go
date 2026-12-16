package pipeline

import (
	"errors"
	"strings"

	"github.com/thegriglat/tarxiv/internal/arxiv"
	"github.com/thegriglat/tarxiv/internal/llm"
	"github.com/thegriglat/tarxiv/internal/pdf"
)

// Offline labels: StageProgress.Err of a stage in StageOffline and the
// stored feed error of a feed that could not be reached (docs/TUI.md §3.2).
// They are labels, not sentences: the UI may translate them.
const (
	OfflineNet       = "offline"
	OfflineOllama    = "ollama"
	OfflinePdftotext = "pdftotext"
)

// User-facing messages of the pipeline (Event.Message: the TUI prompt line
// and the "note:" lines of tarxiv fetch). They are English and kept here so
// that a later localization pass can replace them in one place.
const (
	MsgUnknownFeed  = "no arXiv feed %q" // feed name
	MsgFeedError    = "feed %s: %v"      // feed name, error
	MsgModelCreated = "model %s created" // model name
	MsgModelError   = "model %s: %v"     // model name, error
	MsgJobFailed    = "%s %s: %v"        // stage, paper id, error
	MsgStageOffline = "%s ✗ %s"          // stage label, offline label; + ": cause"
)

// offlineCause is the part of an offline error worth showing after the
// label: the sentinel prefixes that only repeat the label ("llm: ollama
// unavailable: …" after "ollama") are dropped, so a message reads
// "LLM ✗ ollama: dial tcp …: connection refused", not "LLM ✗ ollama: llm:
// ollama unavailable: dial tcp …".
func offlineCause(label string, err error) string {
	if err == nil {
		return ""
	}
	msg := err.Error()
	for _, s := range []error{llm.ErrUnavailable, arxiv.ErrUnavailable, pdf.ErrUnavailable, pdf.ErrNoPdftotext} {
		if !errors.Is(err, s) {
			continue
		}
		sentinel := s.Error()
		if i := strings.Index(msg, sentinel); i >= 0 {
			// Keep what precedes the sentinel only if it adds information
			// (not just "chat: " style call prefixes).
			rest := strings.TrimLeft(msg[i+len(sentinel):], ": ")
			if rest == "" {
				msg = sentinel
			} else {
				msg = rest
			}
		}
		break
	}
	msg = strings.TrimSpace(msg)
	// "ollama: …" after the label "ollama".
	if l := strings.ToLower(label); l != "" {
		for strings.HasPrefix(strings.ToLower(msg), l+":") {
			msg = strings.TrimSpace(msg[len(l)+1:])
		}
		if strings.EqualFold(msg, l) {
			msg = ""
		}
	}
	return msg
}
