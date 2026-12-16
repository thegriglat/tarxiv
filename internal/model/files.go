package model

import "time"

// FileState is the state of a cached file (PDF or extracted text).
type FileState string

// File states. The cache column maps them to ○ ↓ ● ✗.
const (
	FileNone        FileState = "none"
	FileDownloading FileState = "downloading"
	FileReady       FileState = "ready"
	FileError       FileState = "error"
)

// Valid reports whether s is a known file state.
func (s FileState) Valid() bool {
	switch s {
	case FileNone, FileDownloading, FileReady, FileError:
		return true
	}
	return false
}

// Files describes the cached artifacts of a paper.
type Files struct {
	PaperID   string
	PDFPath   string
	PDFState  FileState
	PDFError  string
	TextPath  string
	TextState FileState
	TextError string
	UpdatedAt time.Time
}
