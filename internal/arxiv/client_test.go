package arxiv

import (
	"context"
	"errors"
	"net/http"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestClientQuery(t *testing.T) {
	srv := newServer(t, ok(fixture(t, "search_page.xml")))
	clock := newFakeClock()
	c := newTestClient(srv, clock)

	q := Query{Categories: []string{"cs.CL", "cs.IR"}, MaxResults: 5}
	page, err := c.Query(context.Background(), q)
	if err != nil {
		t.Fatal(err)
	}
	if page.Total != 231 || len(page.Papers) != 5 {
		t.Fatalf("total=%d papers=%d", page.Total, len(page.Papers))
	}
	reqs := srv.Requests()
	if len(reqs) != 1 {
		t.Fatalf("requests = %d", len(reqs))
	}
	r := reqs[0]
	if ua := r.Header.Get("User-Agent"); ua != "tarxiv/test (+https://github.com/thegriglat/tarxiv)" {
		t.Errorf("User-Agent = %q", ua)
	}
	v := r.URL.Query()
	if v.Get("search_query") != "cat:cs.CL OR cat:cs.IR" || v.Get("max_results") != "5" || v.Get("sortBy") != "submittedDate" {
		t.Errorf("query = %s", r.URL.RawQuery)
	}
	if len(clock.Sleeps()) != 0 {
		t.Errorf("first request should not wait: %v", clock.Sleeps())
	}
}

func TestClientErrors(t *testing.T) {
	tests := []struct {
		name      string
		responses []response
		want      error
		wantMsg   string
		requests  int
		sleeps    []time.Duration
	}{
		{
			name:      "400 with error feed",
			responses: []response{{status: http.StatusBadRequest, body: fixture(t, "error_400.xml")}},
			want:      ErrBadQuery, wantMsg: "incorrect id format for not-an-id", requests: 1,
		},
		{
			name:      "400 without feed",
			responses: []response{{status: http.StatusBadRequest, body: []byte("bad")}},
			want:      ErrBadQuery, wantMsg: "http 400", requests: 1,
		},
		{
			name:      "200 with legacy error entry",
			responses: []response{ok(fixture(t, "error_legacy.xml"))},
			want:      ErrBadQuery, wantMsg: "unknown field foo", requests: 1,
		},
		{
			name:      "200 with HTML",
			responses: []response{ok(fixture(t, "not_atom.html"))},
			want:      ErrUnavailable, requests: 1,
		},
		{
			name:      "404 is not retried",
			responses: []response{{status: http.StatusNotFound, body: []byte("nope")}},
			want:      ErrUnavailable, wantMsg: "http 404", requests: 1,
		},
		{
			name:      "5xx retried with exponential backoff",
			responses: []response{{status: http.StatusServiceUnavailable}},
			want:      ErrUnavailable, wantMsg: "http 503", requests: 4,
			sleeps: []time.Duration{5 * time.Second, 10 * time.Second, 20 * time.Second},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv := newServer(t, tt.responses...)
			clock := newFakeClock()
			_, err := newTestClient(srv, clock).Query(context.Background(), Query{Categories: []string{"cs.CL"}})
			if !errors.Is(err, tt.want) {
				t.Fatalf("err = %v, want %v", err, tt.want)
			}
			if !strings.Contains(err.Error(), tt.wantMsg) {
				t.Errorf("err = %q, want it to contain %q", err, tt.wantMsg)
			}
			if n := len(srv.Requests()); n != tt.requests {
				t.Errorf("requests = %d, want %d", n, tt.requests)
			}
			if got := clock.Sleeps(); !reflect.DeepEqual(got, tt.sleeps) {
				t.Errorf("sleeps = %v, want %v", got, tt.sleeps)
			}
		})
	}
}

func TestClientRetriesThenSucceeds(t *testing.T) {
	srv := newServer(t,
		response{status: http.StatusTooManyRequests, header: map[string]string{"Retry-After": "7"}},
		response{status: http.StatusBadGateway},
		ok(fixture(t, "search_page.xml")),
	)
	clock := newFakeClock()
	page, err := newTestClient(srv, clock).Query(context.Background(), Query{Categories: []string{"cs.CL"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Papers) != 5 || len(srv.Requests()) != 3 {
		t.Fatalf("papers=%d requests=%d", len(page.Papers), len(srv.Requests()))
	}
	// Retry-After (7 s) wins over the backoff; the next backoff is doubled.
	if want := []time.Duration{7 * time.Second, 10 * time.Second}; !reflect.DeepEqual(clock.Sleeps(), want) {
		t.Errorf("sleeps = %v, want %v", clock.Sleeps(), want)
	}
}

func TestClientEmptyPageFlake(t *testing.T) {
	flake := []byte(`<feed xmlns="http://www.w3.org/2005/Atom" xmlns:opensearch="http://a9.com/-/spec/opensearch/1.1/">
<opensearch:totalResults>231</opensearch:totalResults><opensearch:startIndex>0</opensearch:startIndex></feed>`)

	t.Run("recovers", func(t *testing.T) {
		srv := newServer(t, ok(flake), ok(fixture(t, "search_page.xml")))
		page, err := newTestClient(srv, newFakeClock()).Query(context.Background(), Query{Categories: []string{"cs.CL"}})
		if err != nil || len(page.Papers) != 5 {
			t.Fatalf("papers=%d err=%v", len(page.Papers), err)
		}
	})
	t.Run("gives up without error", func(t *testing.T) {
		srv := newServer(t, ok(flake))
		page, err := newTestClient(srv, newFakeClock()).Query(context.Background(), Query{Categories: []string{"cs.CL"}})
		if err != nil || len(page.Papers) != 0 || page.Total != 231 {
			t.Fatalf("page=%+v err=%v", page, err)
		}
		if n := len(srv.Requests()); n != 1+DefaultRetries {
			t.Errorf("requests = %d", n)
		}
	})
	t.Run("empty result is final", func(t *testing.T) {
		srv := newServer(t, ok(fixture(t, "empty.xml")))
		page, err := newTestClient(srv, newFakeClock()).Query(context.Background(), Query{Categories: []string{"cs.CL"}})
		if err != nil || len(page.Papers) != 0 || len(srv.Requests()) != 1 {
			t.Fatalf("page=%+v err=%v requests=%d", page, err, len(srv.Requests()))
		}
	})
}

func TestClientNetworkError(t *testing.T) {
	srv := newServer(t, ok(nil))
	srv.Close()
	clock := newFakeClock()
	c := New(Options{BaseURL: srv.URL, Clock: clock, Retries: 1, Backoff: time.Second})
	_, err := c.Query(context.Background(), Query{Categories: []string{"cs.CL"}})
	if !errors.Is(err, ErrUnavailable) {
		t.Fatalf("err = %v, want ErrUnavailable", err)
	}
	if want := []time.Duration{time.Second, 2 * time.Second}; !reflect.DeepEqual(clock.Sleeps(), want) {
		// 1 s backoff, then the limiter tops the gap up to 3 s.
		t.Errorf("sleeps = %v, want %v", clock.Sleeps(), want)
	}
}

func TestClientRateLimitSequential(t *testing.T) {
	srv := newServer(t, ok(fixture(t, "empty.xml")))
	clock := newFakeClock()
	c := newTestClient(srv, clock)
	for range 3 {
		if _, err := c.Query(context.Background(), Query{Categories: []string{"cs.CL"}}); err != nil {
			t.Fatal(err)
		}
	}
	if want := []time.Duration{3 * time.Second, 3 * time.Second}; !reflect.DeepEqual(clock.Sleeps(), want) {
		t.Errorf("sleeps = %v, want %v", clock.Sleeps(), want)
	}
}

// stillClock never advances; it records waits and fires them at once.
type stillClock struct {
	mu     sync.Mutex
	sleeps []time.Duration
}

func (c *stillClock) Now() time.Time { return time.Unix(1e9, 0) }
func (c *stillClock) After(d time.Duration) <-chan time.Time {
	c.mu.Lock()
	c.sleeps = append(c.sleeps, d)
	c.mu.Unlock()
	ch := make(chan time.Time, 1)
	ch <- c.Now()
	return ch
}

func TestLimiterConcurrentCallersGetDistinctSlots(t *testing.T) {
	clock := &stillClock{}
	l := newLimiter(3*time.Second, clock)
	var wg sync.WaitGroup
	for range 5 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := l.wait(context.Background()); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	got := map[time.Duration]bool{}
	for _, d := range clock.sleeps {
		got[d] = true
	}
	want := map[time.Duration]bool{3 * time.Second: true, 6 * time.Second: true, 9 * time.Second: true, 12 * time.Second: true}
	if !reflect.DeepEqual(got, want) || len(clock.sleeps) != 4 {
		t.Errorf("sleeps = %v", clock.sleeps)
	}
}

func TestClientContextCancel(t *testing.T) {
	srv := newServer(t, ok(fixture(t, "empty.xml")))
	c := New(Options{BaseURL: srv.URL, MinInterval: time.Hour}) // real clock

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := c.Query(ctx, Query{Categories: []string{"cs.CL"}}); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled: err = %v", err)
	}

	ctx, cancel = context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	// The cancelled call reserved a slot, so this one has to wait ~1 h.
	start := time.Now()
	if _, err := c.Query(ctx, Query{Categories: []string{"cs.CL"}}); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("deadline: err = %v", err)
	}
	if time.Since(start) > 5*time.Second {
		t.Error("limiter did not honour the context")
	}
	if n := len(srv.Requests()); n != 0 {
		t.Errorf("requests = %d, want 0", n)
	}
}

func TestClientBadQueryMakesNoRequest(t *testing.T) {
	srv := newServer(t, ok(nil))
	if _, err := newTestClient(srv, newFakeClock()).Query(context.Background(), Query{}); !errors.Is(err, ErrBadQuery) {
		t.Fatalf("err = %v", err)
	}
	if len(srv.Requests()) != 0 {
		t.Error("request sent for an empty query")
	}
}

func TestUserAgent(t *testing.T) {
	if got := UserAgent(""); got != "tarxiv/dev (+https://github.com/thegriglat/tarxiv)" {
		t.Errorf("UserAgent = %q", got)
	}
}
