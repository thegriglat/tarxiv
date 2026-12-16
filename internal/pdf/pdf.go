// Package pdf downloads PDFs into the cache, extracts text with pdftotext,
// cleans it and trims it for the LLM.
//
// Owner: wave-B agent "pipeline-pdf" (M2). Contract: Downloader, Extractor,
// TrimForLLM, errors.
package pdf

import (
	"context"
	"errors"

	"github.com/thegriglat/tarxiv/internal/model"
)

// Errors returned by implementations (wrapped).
var (
	// ErrUnavailable: network problem while downloading.
	ErrUnavailable = errors.New("pdf: unavailable")
	// ErrNoPdftotext: the pdftotext binary is not installed. The pipeline
	// marks the stage offline and summaries fall back to the abstract.
	ErrNoPdftotext = errors.New("pdf: pdftotext not found")
	// ErrNoPDF: the PDF does not exist and retrying will not help (HTTP 404/410,
	// withdrawn paper). The pipeline fails the job at once and summarizes the
	// abstract. Addition to the M0 contract.
	ErrNoPDF = errors.New("pdf: not available")

	errNotImplemented = errors.New("not implemented")
)

// Downloader fetches a paper PDF into the cache.
type Downloader interface {
	// Download writes p's PDF to dst atomically (dst+".part", fsync, rename),
	// so a crash never leaves a truncated dst. An existing dst is reused.
	// Implementations must respect the arXiv politeness rules (User-Agent);
	// concurrency (<= 2) is limited by the pipeline.
	Download(ctx context.Context, p model.Paper, dst string) error
}

// Extractor converts a PDF to cleaned text.
type Extractor interface {
	// Extract runs pdftotext on pdfPath, cleans the result (hyphenation,
	// running headers/footers) and writes it atomically to textPath.
	Extract(ctx context.Context, pdfPath, textPath string) error
}

// Stub is a placeholder Downloader and Extractor (always fails).
type Stub struct{}

// Download implements Downloader.
func (Stub) Download(ctx context.Context, p model.Paper, dst string) error { return errNotImplemented }

// Extract implements Extractor.
func (Stub) Extract(ctx context.Context, pdfPath, textPath string) error { return errNotImplemented }

var (
	_ Downloader = Stub{}
	_ Extractor  = Stub{}
	_ Downloader = (*HTTPDownloader)(nil)
	_ Extractor  = (*Pdftotext)(nil)
)
