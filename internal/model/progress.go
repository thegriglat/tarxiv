package model

import "time"

// StageState is the coarse state of a pipeline stage for the status line.
type StageState string

// Stage states (docs/TUI.md §3.2).
const (
	StageIdle     StageState = "idle"     // nothing queued; counters of the wave are reset
	StageActive   StageState = "active"   // working on the current wave
	StagePaused   StageState = "paused"   // waiting by design (LLM while embeddings run)
	StageCreating StageState = "creating" // creating an Ollama model (Percent is set)
	StageOffline  StageState = "offline"  // dependency unavailable; Err names it: pipeline.OfflineNet ("offline"), "ollama", "pdftotext"
)

// StageProgress is the progress of one stage in the current wave. A wave
// starts when an idle stage gets work and ends when it has no queued or
// running jobs.
type StageProgress struct {
	Stage   Stage
	State   StageState
	Done    int           // finished in this wave (including failed)
	Total   int           // Done + queued + running
	Failed  int           // failed in this wave
	Current string        // current item, e.g. paper id, empty if idle
	ETA     time.Duration // remaining time estimate, 0 if unknown (LLM only)
	Percent int           // 0..100, only for StageCreating
	Err     string        // last error message, empty if none
	LastOK  time.Time     // last successful completion (API shows "API ✓ 12:04")
}

// Progress is a snapshot of all stages, in the order of Stage execution
// (fetch, download, extract, summarize, embed).
type Progress struct {
	Stages []StageProgress
	At     time.Time
}

// Get returns the progress of a stage (zero value if absent).
func (p Progress) Get(s Stage) StageProgress {
	for _, sp := range p.Stages {
		if sp.Stage == s {
			return sp
		}
	}
	return StageProgress{Stage: s, State: StageIdle}
}
