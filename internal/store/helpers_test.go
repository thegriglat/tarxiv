package store

import (
	"context"
	"fmt"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/thegriglat/tarxiv/internal/model"
)

// testClock is a settable clock for deterministic timestamps.
type testClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *testClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *testClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

var t0 = time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)

func newTestStore(t *testing.T) (*Store, *testClock) {
	t.Helper()
	clock := &testClock{t: t0}
	s, err := Open(context.Background(), filepath.Join(t.TempDir(), "test.db"), WithClock(clock.Now))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s, clock
}

// paper builds a test paper published n hours before t0.
func paper(id string, hoursAgo int) model.Paper {
	return model.Paper{
		ID:         id,
		Version:    1,
		Title:      "Paper " + id,
		Authors:    []string{"A. Author", "B. Author"},
		Abstract:   "Abstract of " + id,
		PrimaryCat: "cs.CL",
		Cats:       []string{"cs.CL", "cs.IR"},
		Published:  t0.Add(-time.Duration(hoursAgo) * time.Hour),
		Updated:    t0.Add(-time.Duration(hoursAgo) * time.Hour),
		PDFURL:     fmt.Sprintf("https://arxiv.org/pdf/%sv1", id),
	}
}

func mustUpsert(t *testing.T, s *Store, feed string, ps ...model.Paper) []string {
	t.Helper()
	added, err := s.UpsertPapers(context.Background(), feed, ps)
	if err != nil {
		t.Fatalf("UpsertPapers: %v", err)
	}
	return added
}

func ids(items []model.PaperItem) []string {
	out := make([]string, len(items))
	for i, it := range items {
		out[i] = it.ID
	}
	return out
}
