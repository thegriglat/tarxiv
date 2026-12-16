package model

import "time"

// Status is the reading status of a paper.
type Status string

// Reading statuses (REQUIREMENTS F2).
const (
	StatusNew   Status = "new"
	StatusLater Status = "later"
	StatusSeen  Status = "seen"
)

// Valid reports whether s is a known status.
func (s Status) Valid() bool {
	switch s {
	case StatusNew, StatusLater, StatusSeen:
		return true
	}
	return false
}

// Paper is an arXiv paper as stored in the library.
type Paper struct {
	ID         string // arXiv id without version, e.g. "2412.01234"
	Version    int    // latest known version, e.g. 2 for "v2"
	Title      string
	Authors    []string
	Abstract   string
	PrimaryCat string   // e.g. "cs.CL"
	Cats       []string // all categories including the primary one
	Published  time.Time
	Updated    time.Time
	PDFURL     string
	FetchedAt  time.Time
	Status     Status
	Favorite   bool
}

// PaperItem is a paper together with everything a list row needs.
type PaperItem struct {
	Paper
	OneLiner string    // empty until the summary is ready
	Tags     []string  // accepted tags (aliases resolved), sorted
	PDFState FileState // cache column
	Analysis JobState  // state of the summarize job; "" if none was ever queued
}

// PaperCounts are counters for a feed or filter.
type PaperCounts struct {
	Total int
	New   int // status = new
}
