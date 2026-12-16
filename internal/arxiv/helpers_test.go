package arxiv

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

// fakeClock advances only when somebody waits on it; After fires at once
// and records the requested duration.
type fakeClock struct {
	mu     sync.Mutex
	now    time.Time
	sleeps []time.Duration
}

func newFakeClock() *fakeClock {
	return &fakeClock{now: time.Date(2024, 12, 5, 12, 0, 0, 0, time.UTC)}
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) After(d time.Duration) <-chan time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.sleeps = append(c.sleeps, d)
	c.now = c.now.Add(d)
	ch := make(chan time.Time, 1)
	ch <- c.now
	return ch
}

func (c *fakeClock) Sleeps() []time.Duration {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]time.Duration(nil), c.sleeps...)
}

func fixture(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "..", "testdata", "arxiv", name))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// response is one canned HTTP reply.
type response struct {
	status int
	body   []byte
	header map[string]string
}

// server replies with responses in order (repeating the last one) and
// records the requests it saw.
type server struct {
	*httptest.Server
	mu        sync.Mutex
	responses []response
	requests  []*http.Request
}

func newServer(t *testing.T, responses ...response) *server {
	t.Helper()
	s := &server{responses: responses}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		i := min(len(s.requests), len(s.responses)-1)
		s.requests = append(s.requests, r.Clone(r.Context()))
		resp := s.responses[i]
		s.mu.Unlock()
		for k, v := range resp.header {
			w.Header().Set(k, v)
		}
		w.Header().Set("Content-Type", "application/atom+xml; charset=utf-8")
		w.WriteHeader(resp.status)
		_, _ = w.Write(resp.body)
	}))
	t.Cleanup(s.Close)
	return s
}

func (s *server) Requests() []*http.Request {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]*http.Request(nil), s.requests...)
}

func ok(body []byte) response { return response{status: http.StatusOK, body: body} }

func newTestClient(s *server, clock *fakeClock) *HTTPClient {
	return New(Options{BaseURL: s.URL, Clock: clock, UserAgent: UserAgent("test")})
}
