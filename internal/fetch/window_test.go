package fetch

import (
	"context"
	"testing"
	"time"

	"github.com/thegriglat/tarxiv/internal/config"
	"github.com/thegriglat/tarxiv/internal/model"
)

func TestFetchSinceOverridesWindowWithoutMovingStateBack(t *testing.T) {
	ctx := context.Background()
	st := newStore(t)
	newestKnown := now.Add(-time.Hour)
	if err := st.SetFeedState(ctx, model.FeedState{Feed: rag.Name, LastFetchAt: now, LastSubmittedAt: newestKnown}); err != nil {
		t.Fatal(err)
	}
	c := &fakeClient{papers: papers(5, 24*4)} // 4 days ago and older
	since := now.Add(-5 * 24 * time.Hour)
	f := New(Options{Client: c, Store: st, Config: config.Fetch{InitialDays: 1, MaxResultsPerFeed: 100}, Now: func() time.Time { return now }, Since: since})
	res, err := f.FetchFeed(ctx, rag)
	if err != nil {
		t.Fatal(err)
	}
	if res.Fetched != 5 || len(res.Added) != 5 || res.Truncated {
		t.Errorf("res = %+v", res)
	}
	if got := c.queries[0].SubmittedAfter; !got.Equal(since) {
		t.Errorf("cutoff = %v, want %v", got, since)
	}
	state, _ := st.GetFeedState(ctx, rag.Name)
	if !state.LastSubmittedAt.Equal(newestKnown) {
		t.Errorf("feed_state moved: %v, want %v", state.LastSubmittedAt, newestKnown)
	}
}

func TestFetchTruncated(t *testing.T) {
	ctx := context.Background()
	for _, tt := range []struct {
		name      string
		n, limit  int
		pageSize  int
		truncated bool
	}{
		{"fits", 3, 5, 2, false},
		{"exact", 4, 4, 2, false},
		{"over within a page", 5, 3, 10, true},
		{"over across pages", 6, 4, 2, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			st := newStore(t)
			c := &fakeClient{papers: papers(tt.n, 1)}
			f := New(Options{Client: c, Store: st, Config: config.Fetch{InitialDays: 3, MaxResultsPerFeed: tt.limit},
				Now: func() time.Time { return now }, PageSize: tt.pageSize})
			res, err := f.FetchFeed(ctx, rag)
			if err != nil {
				t.Fatal(err)
			}
			if res.Truncated != tt.truncated || res.Fetched != min(tt.n, tt.limit) {
				t.Errorf("res = %+v, want truncated %v", res, tt.truncated)
			}
		})
	}
}

func TestFetchLatestDay(t *testing.T) {
	ctx := context.Background()
	st := newStore(t)
	// now is 2024-12-10 12:00 UTC. Newest papers: 2024-12-08 (arXiv lag),
	// then 2024-12-07.
	day := func(d, h int) time.Time { return time.Date(2024, 12, d, h, 0, 0, 0, time.UTC) }
	ps := []model.Paper{
		{ID: "2412.00003", Version: 1, Title: "a", Published: day(8, 20)},
		{ID: "2412.00002", Version: 1, Title: "b", Published: day(8, 1)},
		{ID: "2412.00001", Version: 1, Title: "c", Published: day(7, 23)},
	}
	c := &fakeClient{papers: ps}
	f := New(Options{Client: c, Store: st, Config: config.Fetch{InitialDays: 1, MaxResultsPerFeed: 100},
		Now: func() time.Time { return now }, LatestDay: true})
	res, err := f.FetchFeed(ctx, rag)
	if err != nil {
		t.Fatal(err)
	}
	if got := res.Added; len(got) != 2 || got[0] != "2412.00003" || got[1] != "2412.00002" {
		t.Errorf("added = %v", got)
	}
	if got := c.queries[0].SubmittedAfter; !got.Equal(now.Add(-LatestDayLookback)) {
		t.Errorf("lookback cutoff = %v", got)
	}
}
