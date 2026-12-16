package fetch

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/thegriglat/tarxiv/internal/arxiv"
	"github.com/thegriglat/tarxiv/internal/config"
	"github.com/thegriglat/tarxiv/internal/model"
	"github.com/thegriglat/tarxiv/internal/store"
)

var now = time.Date(2024, 12, 10, 12, 0, 0, 0, time.UTC)

// fakeClient serves a fixed result list (newest first) filtered by
// SubmittedAfter the way arXiv would, paginated by Start/MaxResults.
type fakeClient struct {
	mu      sync.Mutex
	papers  []model.Paper
	failAt  int // fail the n-th call (1-based); 0 = never
	ignore  bool
	queries []arxiv.Query
}

func (c *fakeClient) Query(_ context.Context, q arxiv.Query) (arxiv.Page, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.queries = append(c.queries, q)
	if c.failAt == len(c.queries) {
		return arxiv.Page{}, fmt.Errorf("%w: http 503", arxiv.ErrUnavailable)
	}
	var match []model.Paper
	for _, p := range c.papers {
		if c.ignore || q.SubmittedAfter.IsZero() || !p.Published.Before(q.SubmittedAfter) {
			match = append(match, p)
		}
	}
	page := arxiv.Page{Total: len(match), Start: q.Start}
	if q.Start < len(match) {
		page.Papers = match[q.Start:min(q.Start+q.MaxResults, len(match))]
	}
	return page, nil
}

// papers returns n papers p1..pn submitted 1 h apart, newest first,
// the first one hoursAgo before now.
func papers(n, hoursAgo int) []model.Paper {
	out := make([]model.Paper, n)
	for i := range out {
		at := now.Add(-time.Duration(hoursAgo+i) * time.Hour)
		out[i] = model.Paper{
			ID: fmt.Sprintf("2412.%05d", 90000-hoursAgo-i), Version: 1, Title: "t",
			Cats: []string{"cs.CL"}, PrimaryCat: "cs.CL", Published: at, Updated: at,
		}
	}
	return out
}

func ids(ps []model.Paper) []string {
	out := make([]string, len(ps))
	for i, p := range ps {
		out[i] = p.ID
	}
	return out
}

func newStore(t *testing.T) *store.Store {
	t.Helper()
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "x.db"), store.WithClock(func() time.Time { return now }))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

var rag = model.Feed{Name: "rag", Categories: []string{"cs.CL", "cs.IR"}, Query: "abs:RAG"}

func TestFetchFeed(t *testing.T) {
	ctx := context.Background()
	older := papers(3, 30) // 30..32 h ago
	newer := papers(2, 2)  // 2..3 h ago
	recent := append(append([]model.Paper{}, newer...), older...)

	tests := []struct {
		name      string
		state     *model.FeedState // pre-existing feed_state
		preload   []model.Paper    // papers already in the library
		client    *fakeClient
		cfg       config.Fetch
		pageSize  int
		cutoff    time.Time
		fetched   int
		added     []string
		requests  int
		newest    time.Time
		wantErr   error
		stateKept bool
	}{
		{
			name:     "first run takes initial_days, paginates",
			client:   &fakeClient{papers: append(recent, papers(2, 24*5)...)},
			cfg:      config.Fetch{InitialDays: 3, MaxResultsPerFeed: 200},
			pageSize: 2,
			cutoff:   now.AddDate(0, 0, -3),
			fetched:  5, added: ids(recent), requests: 3, newest: newer[0].Published,
		},
		{
			name:    "next run overlaps one day and counts only new ids as added",
			state:   &model.FeedState{Feed: "rag", LastFetchAt: now.Add(-time.Hour), LastSubmittedAt: older[0].Published},
			preload: older,
			client:  &fakeClient{papers: recent},
			cfg:     config.Fetch{InitialDays: 3, MaxResultsPerFeed: 200},
			cutoff:  older[0].Published.Add(-24 * time.Hour),
			fetched: 5, added: ids(newer), requests: 1, newest: newer[0].Published,
		},
		{
			name:    "feed fetched before but empty uses last fetch time",
			state:   &model.FeedState{Feed: "rag", LastFetchAt: now.Add(-48 * time.Hour)},
			client:  &fakeClient{papers: newer},
			cfg:     config.Fetch{InitialDays: 3, MaxResultsPerFeed: 200},
			cutoff:  now.Add(-72 * time.Hour),
			fetched: 2, added: ids(newer), requests: 1, newest: newer[0].Published,
		},
		{
			name:     "stops at papers older than the cutoff",
			client:   &fakeClient{papers: append(append([]model.Paper{}, newer...), papers(4, 24*4)...), ignore: true},
			cfg:      config.Fetch{InitialDays: 1, MaxResultsPerFeed: 200},
			pageSize: 3,
			cutoff:   now.AddDate(0, 0, -1),
			fetched:  2, added: ids(newer), requests: 1, newest: newer[0].Published,
		},
		{
			name:     "max_results_per_feed caps the fetch",
			client:   &fakeClient{papers: recent},
			cfg:      config.Fetch{InitialDays: 3, MaxResultsPerFeed: 3},
			pageSize: 2,
			cutoff:   now.AddDate(0, 0, -3),
			fetched:  3, added: ids(recent[:3]), requests: 2, newest: newer[0].Published,
		},
		{
			name:    "nothing new keeps the newest submission",
			state:   &model.FeedState{Feed: "rag", LastFetchAt: now.Add(-time.Hour), LastSubmittedAt: now.Add(-time.Minute)},
			client:  &fakeClient{},
			cfg:     config.Fetch{InitialDays: 3, MaxResultsPerFeed: 200},
			cutoff:  now.Add(-time.Minute - 24*time.Hour),
			fetched: 0, requests: 1, newest: now.Add(-time.Minute),
		},
		{
			name:     "API error keeps feed_state, reports stored papers",
			client:   &fakeClient{papers: recent, failAt: 2},
			cfg:      config.Fetch{InitialDays: 3, MaxResultsPerFeed: 200},
			pageSize: 2,
			cutoff:   now.AddDate(0, 0, -3),
			fetched:  2, added: ids(recent[:2]), requests: 2,
			wantErr: arxiv.ErrUnavailable, stateKept: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			st := newStore(t)
			if len(tt.preload) > 0 {
				if _, err := st.UpsertPapers(ctx, "rag", tt.preload); err != nil {
					t.Fatal(err)
				}
			}
			var before model.FeedState
			if tt.state != nil {
				if err := st.SetFeedState(ctx, *tt.state); err != nil {
					t.Fatal(err)
				}
				before = *tt.state
			}
			f := New(Options{Client: tt.client, Store: st, Config: tt.cfg, Now: func() time.Time { return now }, PageSize: tt.pageSize})

			res, err := f.FetchFeed(ctx, rag)
			if !errors.Is(err, tt.wantErr) || (err != nil) != (tt.wantErr != nil) {
				t.Fatalf("err = %v, want %v", err, tt.wantErr)
			}
			if res.Feed != "rag" || res.Fetched != tt.fetched || !reflect.DeepEqual(res.Added, tt.added) {
				t.Errorf("result = %+v, want fetched %d added %v", res, tt.fetched, tt.added)
			}
			if len(tt.client.queries) != tt.requests {
				t.Fatalf("requests = %d, want %d", len(tt.client.queries), tt.requests)
			}
			for i, q := range tt.client.queries {
				if !q.SubmittedAfter.Equal(tt.cutoff) || q.Expr != rag.Query || !reflect.DeepEqual(q.Categories, rag.Categories) {
					t.Errorf("query %d = %+v, want cutoff %v", i, q, tt.cutoff)
				}
			}

			got, err := st.GetFeedState(ctx, "rag")
			if err != nil {
				t.Fatal(err)
			}
			if tt.stateKept {
				if !got.LastFetchAt.Equal(before.LastFetchAt) || !got.LastSubmittedAt.Equal(before.LastSubmittedAt) {
					t.Errorf("feed state changed on error: %+v", got)
				}
				return
			}
			if !got.LastFetchAt.Equal(now) || !got.LastSubmittedAt.Equal(tt.newest) {
				t.Errorf("feed state = %+v, want fetch %v submitted %v", got, now, tt.newest)
			}
			n, err := st.CountPapers(ctx, store.PaperFilter{Feed: "rag"})
			if err != nil {
				t.Fatal(err)
			}
			if want := len(tt.preload) + len(tt.added); n.Total != want {
				t.Errorf("papers in feed = %d, want %d", n.Total, want)
			}
		})
	}
}

func TestFetchFeedSharedPaperStoredOnce(t *testing.T) {
	ctx := context.Background()
	st := newStore(t)
	client := &fakeClient{papers: papers(2, 1)}
	f := New(Options{Client: client, Store: st, Now: func() time.Time { return now }})

	a, err := f.FetchFeed(ctx, model.Feed{Name: "a", Categories: []string{"cs.CL"}})
	if err != nil {
		t.Fatal(err)
	}
	b, err := f.FetchFeed(ctx, model.Feed{Name: "b", Categories: []string{"cs.IR"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(a.Added) != 2 || len(b.Added) != 0 || b.Fetched != 2 {
		t.Fatalf("a = %+v, b = %+v", a, b)
	}
	for _, feed := range []string{"a", "b", ""} {
		n, err := st.CountPapers(ctx, store.PaperFilter{Feed: feed})
		if err != nil || n.Total != 2 {
			t.Errorf("feed %q: %d papers, err %v", feed, n.Total, err)
		}
	}
}

func TestFetchFeedSkipsAndRejects(t *testing.T) {
	ctx := context.Background()
	client := &fakeClient{papers: papers(1, 1)}
	f := New(Options{Client: client, Store: nil, Now: func() time.Time { return now }})

	res, err := f.FetchFeed(ctx, model.Feed{Name: "moe", Tag: "mixture-of-experts"})
	if err != nil || res.Feed != "moe" || res.Fetched != 0 {
		t.Errorf("tag feed: %+v, %v", res, err)
	}
	if _, err := f.FetchFeed(ctx, model.Feed{Name: "empty"}); !errors.Is(err, arxiv.ErrBadQuery) {
		t.Errorf("empty feed: err = %v, want ErrBadQuery", err)
	}
	if len(client.queries) != 0 {
		t.Errorf("queries = %d, want 0", len(client.queries))
	}
}

// TestFetchFeedOverHTTP runs the real arxiv client against a recorded page.
func TestFetchFeedOverHTTP(t *testing.T) {
	body, err := os.ReadFile(filepath.Join("..", "..", "testdata", "arxiv", "search_page.xml"))
	if err != nil {
		t.Fatal(err)
	}
	var queries []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		queries = append(queries, r.URL.Query().Get("search_query"))
		_, _ = w.Write(body)
	}))
	defer srv.Close()

	ctx := context.Background()
	st := newStore(t)
	fetchNow := time.Date(2024, 12, 5, 12, 0, 0, 0, time.UTC)
	f := New(Options{
		Client: arxiv.New(arxiv.Options{BaseURL: srv.URL}),
		Store:  st,
		Config: config.Fetch{InitialDays: 3, MaxResultsPerFeed: 5},
		Now:    func() time.Time { return fetchNow },
	})
	res, err := f.FetchFeed(ctx, model.Feed{Name: "nlp", Categories: []string{"cs.CL", "cs.IR"}})
	if err != nil {
		t.Fatal(err)
	}
	if res.Fetched != 5 || len(res.Added) != 5 || res.Added[0] != "2412.03775" {
		t.Fatalf("result = %+v", res)
	}
	// The upper bound comes from the client's own (wall) clock.
	if len(queries) != 1 || !strings.HasPrefix(queries[0], "(cat:cs.CL OR cat:cs.IR) AND submittedDate:[202412021200 TO ") {
		t.Errorf("queries = %q", queries)
	}
	p, err := st.GetPaper(ctx, "2412.03704")
	if err != nil {
		t.Fatal(err)
	}
	if p.Version != 3 || p.PrimaryCat != "cs.CV" || !strings.HasPrefix(p.PDFURL, "https://arxiv.org/pdf/") {
		t.Errorf("stored paper = %+v", p)
	}
	state, err := st.GetFeedState(ctx, "nlp")
	if err != nil {
		t.Fatal(err)
	}
	if want := time.Date(2024, 12, 4, 23, 36, 23, 0, time.UTC); !state.LastSubmittedAt.Equal(want) {
		t.Errorf("last submitted = %v, want %v", state.LastSubmittedAt, want)
	}
}
