package pdf

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"

	"github.com/thegriglat/tarxiv/internal/model"
)

// Defaults of DownloaderOptions.
const (
	DefaultUserAgent = "tarxiv (+https://github.com/thegriglat/tarxiv)"
	DefaultBaseURL   = "https://arxiv.org/pdf/"
	DefaultMinSize   = 1 << 10   // smaller files are error pages, not papers
	DefaultMaxSize   = 200 << 20 // arXiv caps submissions far below this
)

var pdfMagic = []byte("%PDF-")

// DownloaderOptions configures HTTPDownloader. Zero fields take defaults.
type DownloaderOptions struct {
	Client    *http.Client // default: http.Client without a global timeout (ctx bounds requests)
	UserAgent string
	// BaseURL is used when the paper has no PDFURL: BaseURL + id + "v" + version.
	BaseURL string
	MinSize int64
	MaxSize int64
}

// HTTPDownloader downloads arXiv PDFs over HTTP. It is safe for concurrent
// use; the pipeline limits concurrency.
type HTTPDownloader struct {
	opts DownloaderOptions
}

// NewDownloader returns an HTTPDownloader.
func NewDownloader(opts DownloaderOptions) *HTTPDownloader {
	if opts.Client == nil {
		opts.Client = &http.Client{}
	}
	if opts.UserAgent == "" {
		opts.UserAgent = DefaultUserAgent
	}
	if opts.BaseURL == "" {
		opts.BaseURL = DefaultBaseURL
	}
	if opts.MinSize <= 0 {
		opts.MinSize = DefaultMinSize
	}
	if opts.MaxSize <= 0 {
		opts.MaxSize = DefaultMaxSize
	}
	return &HTTPDownloader{opts: opts}
}

// URL returns the PDF URL of p.
func (d *HTTPDownloader) URL(p model.Paper) string {
	if p.PDFURL != "" {
		return p.PDFURL
	}
	return d.opts.BaseURL + p.ID + "v" + strconv.Itoa(max(p.Version, 1))
}

// Download implements Downloader. Errors wrap ErrUnavailable (network),
// ErrNoPDF (404/410: permanent) or describe a bad response (retryable).
func (d *HTTPDownloader) Download(ctx context.Context, p model.Paper, dst string) error {
	if d.validFile(dst) == nil {
		return nil
	}
	if err := d.download(ctx, d.URL(p), dst); err != nil {
		return fmt.Errorf("download %s: %w", p.ID, err)
	}
	return nil
}

func (d *HTTPDownloader) download(ctx context.Context, url, dst string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", d.opts.UserAgent)
	req.Header.Set("Accept", "application/pdf")
	resp, err := d.opts.Client.Do(req)
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return ctxErr
		}
		return fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusGone:
		return fmt.Errorf("%w: HTTP %d", ErrNoPDF, resp.StatusCode)
	case resp.StatusCode != http.StatusOK:
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	case resp.ContentLength > d.opts.MaxSize:
		return fmt.Errorf("PDF too large: %d bytes", resp.ContentLength)
	}

	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	part := dst + ".part"
	n, err := d.writePart(resp.Body, part)
	if err != nil {
		_ = os.Remove(part)
		if ctxErr := ctx.Err(); ctxErr != nil {
			return ctxErr
		}
		return err
	}
	if resp.ContentLength >= 0 && n != resp.ContentLength {
		_ = os.Remove(part)
		return fmt.Errorf("%w: short body: %d of %d bytes", ErrUnavailable, n, resp.ContentLength)
	}
	if err := os.Rename(part, dst); err != nil {
		_ = os.Remove(part)
		return err
	}
	syncDir(filepath.Dir(dst))
	return nil
}

// writePart streams body into path, checking the PDF magic and size limits,
// and fsyncs the file.
func (d *HTTPDownloader) writePart(body io.Reader, path string) (int64, error) {
	br := bufio.NewReader(body)
	head, err := br.Peek(len(pdfMagic))
	if err != nil && !errors.Is(err, io.EOF) {
		return 0, fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	if !bytes.Equal(head, pdfMagic) {
		return 0, errors.New("response is not a PDF")
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return 0, err
	}
	n, err := io.Copy(f, io.LimitReader(br, d.opts.MaxSize+1))
	if err != nil {
		_ = f.Close()
		return n, fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	if n > d.opts.MaxSize {
		_ = f.Close()
		return n, fmt.Errorf("PDF too large: more than %d bytes", d.opts.MaxSize)
	}
	if n < d.opts.MinSize {
		_ = f.Close()
		return n, fmt.Errorf("PDF too small: %d bytes", n)
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return n, err
	}
	return n, f.Close()
}

// validFile reports whether path is an existing PDF of a sane size.
func (d *HTTPDownloader) validFile(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return err
	}
	if st.Size() < d.opts.MinSize || st.Size() > d.opts.MaxSize {
		return fmt.Errorf("%s: bad size %d", path, st.Size())
	}
	head := make([]byte, len(pdfMagic))
	if _, err := io.ReadFull(f, head); err != nil {
		return err
	}
	if !bytes.Equal(head, pdfMagic) {
		return fmt.Errorf("%s: not a PDF", path)
	}
	return nil
}

// syncDir makes a rename durable; errors are ignored (best effort, and not
// supported on every platform).
func syncDir(dir string) {
	if f, err := os.Open(dir); err == nil {
		_ = f.Sync()
		_ = f.Close()
	}
}
