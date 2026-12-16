package store

import (
	"context"
	"testing"

	"github.com/thegriglat/tarxiv/internal/model"
)

func TestFeedError(t *testing.T) {
	ctx := context.Background()
	s, _ := newTestStore(t)
	msg, err := s.FeedError(ctx, "rag")
	must(t, err)
	if msg != "" {
		t.Fatalf("fresh error %q", msg)
	}
	// An error before the first successful fetch leaves the state zero.
	must(t, s.SetFeedError(ctx, "rag", "503"))
	st, err := s.GetFeedState(ctx, "rag")
	must(t, err)
	if !st.LastFetchAt.IsZero() {
		t.Errorf("state %+v", st)
	}
	must(t, s.SetFeedState(ctx, model.FeedState{Feed: "rag", LastFetchAt: t0}))
	if msg, _ := s.FeedError(ctx, "rag"); msg != "503" {
		t.Errorf("SetFeedState cleared the error: %q", msg)
	}
	must(t, s.SetFeedError(ctx, "rag", ""))
	if msg, _ := s.FeedError(ctx, "rag"); msg != "" {
		t.Errorf("error not cleared: %q", msg)
	}
	if st, _ := s.GetFeedState(ctx, "rag"); !st.LastFetchAt.Equal(t0) {
		t.Errorf("SetFeedError changed the state: %+v", st)
	}
}
