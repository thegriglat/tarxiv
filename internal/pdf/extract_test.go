package pdf

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestExtractSamplePDF(t *testing.T) {
	if _, err := exec.LookPath("pdftotext"); err != nil {
		t.Skip("pdftotext not installed")
	}
	out := filepath.Join(t.TempDir(), "text", "sample.txt")
	x := NewExtractor()
	if err := x.Extract(context.Background(), filepath.Join("..", "..", "testdata", "pdf", "sample.pdf"), out); err != nil {
		t.Fatalf("Extract: %v", err)
	}
	b, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	text := string(b)
	noPart(t, out)
	for _, want := range []string{"1 Introduction", "3 Results", "contextualization of each passage", "References"} {
		if !strings.Contains(text, want) {
			t.Errorf("missing %q", want)
		}
	}
	// Running header (the title on every page) and page numbers are gone.
	if n := strings.Count(text, "Late Chunking for Dense Retrieval"); n != 0 {
		t.Errorf("running header kept %d times", n)
	}
	if strings.Contains(text, "\n\n1\n\n") || strings.Contains(text, "\f") {
		t.Error("page number or form feed kept")
	}

	trimmed := TrimForLLM(text, 0)
	if strings.Contains(trimmed, "Dense passage retrieval") || strings.Contains(trimmed, "ablations") ||
		strings.Contains(trimmed, "anonymous reviewers") {
		t.Errorf("back matter kept:\n%s", trimmed)
	}
	if !strings.Contains(trimmed, "free lunch") {
		t.Error("conclusion lost")
	}
}

func TestExtractMissingBinary(t *testing.T) {
	x := &Pdftotext{Bin: "tarxiv-no-such-pdftotext"}
	err := x.Extract(context.Background(), "in.pdf", filepath.Join(t.TempDir(), "out.txt"))
	if !errors.Is(err, ErrNoPdftotext) {
		t.Fatalf("err = %v, want ErrNoPdftotext", err)
	}
	if !errors.Is(x.Available(), ErrNoPdftotext) {
		t.Error("Available() must report ErrNoPdftotext")
	}
}

func TestExtractBadPDF(t *testing.T) {
	if _, err := exec.LookPath("pdftotext"); err != nil {
		t.Skip("pdftotext not installed")
	}
	dir := t.TempDir()
	in := filepath.Join(dir, "bad.pdf")
	if err := os.WriteFile(in, []byte("%PDF-1.5 broken"), 0o644); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(dir, "out.txt")
	err := NewExtractor().Extract(context.Background(), in, out)
	if err == nil || errors.Is(err, ErrNoPdftotext) {
		t.Fatalf("err = %v", err)
	}
	if _, statErr := os.Stat(out); !os.IsNotExist(statErr) {
		t.Error("out must not exist")
	}
}

func TestExtractTimeout(t *testing.T) {
	// A fake "pdftotext" that hangs: the timeout must kill it.
	dir := t.TempDir()
	bin := filepath.Join(dir, "pdftotext")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\nexec sleep 10\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	x := &Pdftotext{Bin: bin, Timeout: 100 * time.Millisecond}
	start := time.Now()
	err := x.Extract(context.Background(), "in.pdf", filepath.Join(dir, "out.txt"))
	if err == nil || !strings.Contains(err.Error(), "timed out") {
		t.Fatalf("err = %v", err)
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Errorf("took %s", d)
	}
}
