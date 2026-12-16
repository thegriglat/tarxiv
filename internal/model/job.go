package model

import "time"

// Stage is a pipeline stage. Fetch and model are progress-only stages;
// the others are persisted as jobs (see Stage.IsJob).
type Stage string

// Pipeline stages in execution order (REQUIREMENTS F9).
const (
	StageFetch     Stage = "fetch"
	StageDownload  Stage = "download"
	StageExtract   Stage = "extract"
	StageSummarize Stage = "summarize"
	StageEmbed     Stage = "embed"
	StageModel     Stage = "model" // creation of Ollama models at startup
)

// JobStages lists the stages stored in the jobs table, in order.
var JobStages = []Stage{StageDownload, StageExtract, StageSummarize, StageEmbed}

// IsJob reports whether the stage is persisted in the jobs table.
func (s Stage) IsJob() bool {
	switch s {
	case StageDownload, StageExtract, StageSummarize, StageEmbed:
		return true
	}
	return false
}

// Next returns the stage that follows s for a paper, or "" for the last one.
func (s Stage) Next() Stage {
	switch s {
	case StageDownload:
		return StageExtract
	case StageExtract:
		return StageSummarize
	case StageSummarize:
		return StageEmbed
	}
	return ""
}

// JobState is the state of a job.
type JobState string

// Job states.
const (
	JobPending JobState = "pending"
	JobRunning JobState = "running"
	JobDone    JobState = "done"
	JobFailed  JobState = "failed" // attempts exhausted; needs manual retry
)

// Job is a unit of per-paper pipeline work.
type Job struct {
	ID        int64
	PaperID   string
	Stage     Stage
	State     JobState
	Priority  int // higher runs first; raised by "a" (analyze now)
	Attempts  int // number of times the job was claimed
	NextRunAt time.Time
	Error     string // last error message
	CreatedAt time.Time
	UpdatedAt time.Time
}

// Skipped reports a job that finished without doing its work for a
// permanent, expected reason (e.g. no PDF on arXiv: withdrawn paper, HTTP
// 404). It is stored as done with the reason in Error; it is not a failure.
func (j Job) Skipped() bool { return j.State == JobDone && j.Error != "" }
