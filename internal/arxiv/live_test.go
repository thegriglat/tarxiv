//go:build live

package arxiv

import (
	"context"
	"testing"
	"time"
)

// TestLive hits the real arXiv API (one request). Run with
// go test -tags live ./internal/arxiv -run TestLive
func TestLive(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	page, err := New(Options{}).Query(ctx, Query{
		Categories:     []string{"cs.CL"},
		SubmittedAfter: time.Now().AddDate(0, 0, -7),
		MaxResults:     3,
	})
	if err != nil {
		t.Fatal(err)
	}
	if page.Total == 0 || len(page.Papers) == 0 {
		t.Fatalf("no results: %+v", page)
	}
	for _, p := range page.Papers {
		if p.ID == "" || p.Version == 0 || p.Title == "" || p.Published.IsZero() || p.PDFURL == "" {
			t.Errorf("incomplete paper: %+v", p)
		}
	}
}
