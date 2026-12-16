package tui

import (
	"strings"

	"github.com/thegriglat/tarxiv/internal/i18n"
	"github.com/thegriglat/tarxiv/internal/pipeline"
)

// The UI text lives in the message catalogue (internal/i18n, ui.language);
// this file holds the helpers that assemble catalogue entries.

// offlineLabel translates the offline label of a pipeline stage
// (pipeline.OfflineNet, OfflineOllama, OfflinePdftotext) or a stored feed
// error. The tool names stay as they are; any other text is a cause from
// the pipeline and is shown as is. Empty means the generic "offline".
func offlineLabel(tr *i18n.Catalog, s string) string {
	switch s {
	case "", pipeline.OfflineNet:
		return tr.T(i18n.Offline)
	}
	return s
}

// ollamaDownMsg is the one-time prompt-line error when the LLM stage is
// offline. err is the pipeline cause; it often is just the label
// "ollama", which must not be repeated after the "Ollama" prefix.
func ollamaDownMsg(tr *i18n.Catalog, err string) string {
	tail := tr.T(i18n.MsgOllamaTail)
	e := strings.TrimSpace(err)
	switch low := strings.ToLower(e); {
	case low == "" || low == pipeline.OfflineOllama:
		return tr.T(i18n.MsgOllamaDown) + tail
	case strings.HasPrefix(low, pipeline.OfflineOllama):
		return e + tail
	}
	return "Ollama: " + e + tail
}

// refreshReport is the message after a fetch: "+3 new, 1 error".
func refreshReport(tr *i18n.Catalog, added, failed int) string {
	return tr.F(i18n.MsgRefreshRep, added, tr.N(i18n.NNew, added), failed, tr.N(i18n.NErrors, failed))
}

// sectionGeneric is the help section of the keys common to all views.
const sectionGeneric = "generic"
