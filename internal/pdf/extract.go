package pdf

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// DefaultExtractTimeout bounds one pdftotext run.
const DefaultExtractTimeout = 2 * time.Minute

// Pdftotext is an Extractor running the poppler pdftotext binary (without
// -layout: reading order is better for two-column papers).
type Pdftotext struct {
	Bin     string        // default "pdftotext" (looked up in PATH)
	Timeout time.Duration // default DefaultExtractTimeout
}

// NewExtractor returns a Pdftotext extractor with defaults.
func NewExtractor() *Pdftotext { return &Pdftotext{} }

// Available reports whether the pdftotext binary can be found. The error
// wraps ErrNoPdftotext.
func (x *Pdftotext) Available() error {
	_, err := x.lookPath()
	return err
}

func (x *Pdftotext) lookPath() (string, error) {
	bin := x.Bin
	if bin == "" {
		bin = "pdftotext"
	}
	path, err := exec.LookPath(bin)
	if err != nil {
		return "", fmt.Errorf("%w: %w (install poppler-utils)", ErrNoPdftotext, err)
	}
	return path, nil
}

// Extract implements Extractor.
func (x *Pdftotext) Extract(ctx context.Context, pdfPath, textPath string) error {
	bin, err := x.lookPath()
	if err != nil {
		return err
	}
	timeout := x.Timeout
	if timeout <= 0 {
		timeout = DefaultExtractTimeout
	}
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	var stdout, stderr bytes.Buffer
	cmd := exec.CommandContext(runCtx, bin, "-enc", "UTF-8", "-q", pdfPath, "-")
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	cmd.WaitDelay = 5 * time.Second // do not hang on children holding the pipes
	if err := cmd.Run(); err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return ctxErr
		}
		if errors.Is(runCtx.Err(), context.DeadlineExceeded) {
			return fmt.Errorf("pdftotext %s: timed out after %s", filepath.Base(pdfPath), timeout)
		}
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = err.Error()
		}
		return fmt.Errorf("pdftotext %s: %s", filepath.Base(pdfPath), msg)
	}
	text := Clean(stdout.String())
	if strings.TrimSpace(text) == "" {
		return fmt.Errorf("pdftotext %s: no text (scanned PDF?)", filepath.Base(pdfPath))
	}
	return writeFileAtomic(textPath, []byte(text))
}

// writeFileAtomic writes data to path via path+".part", fsync and rename.
func writeFileAtomic(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	part := path + ".part"
	f, err := os.OpenFile(part, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(part, path)
	}
	if err != nil {
		_ = os.Remove(part)
		return fmt.Errorf("write %s: %w", path, err)
	}
	syncDir(filepath.Dir(path))
	return nil
}
