package llm

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
)

func fixture(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "..", "testdata", "ollama", name))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// fakeOllama records requests and answers each path with a handler.
type fakeOllama struct {
	mu       sync.Mutex
	requests map[string][]map[string]any
	handlers map[string]http.HandlerFunc
}

func newFake(t *testing.T) (*fakeOllama, *HTTPClient) {
	t.Helper()
	f := &fakeOllama{requests: map[string][]map[string]any{}, handlers: map[string]http.HandlerFunc{}}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var m map[string]any
		_ = json.Unmarshal(body, &m)
		f.mu.Lock()
		f.requests[r.URL.Path] = append(f.requests[r.URL.Path], m)
		h := f.handlers[r.URL.Path]
		f.mu.Unlock()
		if h == nil {
			http.Error(w, `{"error":"unexpected path"}`, http.StatusTeapot)
			return
		}
		h(w, r)
	}))
	t.Cleanup(srv.Close)
	return f, New(Options{BaseURL: srv.URL + "/"})
}

func (f *fakeOllama) handle(path string, h http.HandlerFunc) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.handlers[path] = h
}

func (f *fakeOllama) reqs(path string) []map[string]any {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.requests[path]
}

func respond(status int, body string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/x-ndjson")
		w.WriteHeader(status)
		// Write line by line with flushes, like a real stream.
		for _, line := range strings.SplitAfter(body, "\n") {
			_, _ = io.WriteString(w, line)
			if fl, ok := w.(http.Flusher); ok {
				fl.Flush()
			}
		}
	}
}

func TestChatStream(t *testing.T) {
	f, c := newFake(t)
	f.handle("/api/chat", respond(200, fixture(t, "chat_stream.ndjson")))
	var chunks []string
	think := false
	keep := 30 * time.Second
	resp, err := c.Chat(context.Background(), ChatRequest{
		Model: "tarxiv-ask", Messages: []Message{{Role: "user", Content: "q"}},
		Options: map[string]any{"temperature": 0.3}, KeepAlive: &keep, Think: &think,
	}, func(d string) { chunks = append(chunks, d) })
	if err != nil {
		t.Fatal(err)
	}
	if want := "Похоже, это статья про late chunking [1]."; resp.Content != want {
		t.Errorf("content %q, want %q", resp.Content, want)
	}
	if len(chunks) != 3 || strings.Join(chunks, "") != resp.Content {
		t.Errorf("chunks %q", chunks)
	}
	if resp.PromptTokens != 1834 || resp.EvalTokens != 57 || resp.Duration != 8200*time.Millisecond {
		t.Errorf("stats %+v", resp)
	}
	req := f.reqs("/api/chat")[0]
	if req["stream"] != true || req["think"] != false || req["keep_alive"] != 30.0 || req["model"] != "tarxiv-ask" {
		t.Errorf("request %v", req)
	}
	if _, ok := req["format"]; ok {
		t.Errorf("format sent without schema")
	}
}

func TestChatNonStreamWithFormat(t *testing.T) {
	f, c := newFake(t)
	f.handle("/api/chat", respond(200, fixture(t, "chat_summary.json")))
	schema := json.RawMessage(`{"type":"object"}`)
	zero := time.Duration(0)
	resp, err := c.Chat(context.Background(), ChatRequest{Model: "tarxiv-summarizer", Format: schema, KeepAlive: &zero}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(resp.Content, `"one_liner"`) || resp.PromptTokens != 11234 {
		t.Errorf("resp %+v", resp)
	}
	req := f.reqs("/api/chat")[0]
	if req["stream"] != false || !reflect.DeepEqual(req["format"], map[string]any{"type": "object"}) || req["keep_alive"] != 0.0 {
		t.Errorf("request %v", req)
	}
}

func TestChatErrors(t *testing.T) {
	tests := []struct {
		name    string
		h       http.HandlerFunc
		wantIs  error
		wantMsg string
	}{
		{"404 model", respond(404, `{"error":"model 'tarxiv-ask' not found"}`), ErrModelNotFound, "not found"},
		{"503 busy", respond(503, `{"error":"server busy, please try again.  maximum pending requests exceeded"}`), ErrUnavailable, "busy"},
		{"500", respond(500, `{"error":"llama runner process has terminated: exit status 2"}`), nil, "runner"},
		{"in-stream error", respond(200, `{"message":{"content":"a"},"done":false}`+"\n"+`{"error":"an error was encountered while running the model"}`+"\n"), nil, "running the model"},
		{"truncated stream", respond(200, `{"message":{"content":"a"},"done":false}`+"\n"), io.ErrUnexpectedEOF, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f, c := newFake(t)
			f.handle("/api/chat", tt.h)
			_, err := c.Chat(context.Background(), ChatRequest{Model: "m"}, func(string) {})
			if err == nil {
				t.Fatal("no error")
			}
			if tt.wantIs != nil && !errors.Is(err, tt.wantIs) {
				t.Errorf("err %v, want Is %v", err, tt.wantIs)
			}
			if tt.wantIs == nil && (errors.Is(err, ErrUnavailable) || errors.Is(err, ErrModelNotFound)) {
				t.Errorf("err %v must be a plain model error", err)
			}
			if !strings.Contains(err.Error(), tt.wantMsg) {
				t.Errorf("err %q, want %q", err, tt.wantMsg)
			}
		})
	}
}

func TestUnavailable(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	ln.Close() // nothing listens there now → connection refused
	c := New(Options{BaseURL: "http://" + addr})
	ctx := context.Background()
	if _, err := c.Chat(ctx, ChatRequest{Model: "m"}, nil); !errors.Is(err, ErrUnavailable) {
		t.Errorf("chat: %v", err)
	}
	if _, err := c.Embed(ctx, "bge-m3", []string{"x"}); !errors.Is(err, ErrUnavailable) {
		t.Errorf("embed: %v", err)
	}
	if _, err := c.EnsureModel(ctx, "m", "FROM x", nil); !errors.Is(err, ErrUnavailable) {
		t.Errorf("ensure: %v", err)
	}
}

func TestChatCancel(t *testing.T) {
	f, c := newFake(t)
	started := make(chan struct{})
	f.handle("/api/chat", func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"message":{"content":"a"},"done":false}`+"\n")
		w.(http.Flusher).Flush()
		close(started)
		<-r.Context().Done()
	})
	ctx, cancel := context.WithCancel(context.Background())
	go func() { <-started; cancel() }()
	_, err := c.Chat(ctx, ChatRequest{Model: "m"}, func(string) {})
	if !errors.Is(err, context.Canceled) || errors.Is(err, ErrUnavailable) {
		t.Errorf("err %v, want context.Canceled", err)
	}
}

func TestChatTimeoutIsNotUnavailable(t *testing.T) {
	f, c := newFake(t)
	c.opts.LongTimeout = 50 * time.Millisecond
	f.handle("/api/chat", func(w http.ResponseWriter, r *http.Request) { <-r.Context().Done() })
	_, err := c.Chat(context.Background(), ChatRequest{Model: "m"}, nil)
	if !errors.Is(err, context.DeadlineExceeded) || errors.Is(err, ErrUnavailable) {
		t.Errorf("err %v", err)
	}
}

func TestEmbed(t *testing.T) {
	f, c := newFake(t)
	f.handle("/api/embed", respond(200, fixture(t, "embed.json")))
	vecs, err := c.Embed(context.Background(), "bge-m3", []string{"hello world", "late chunking"})
	if err != nil {
		t.Fatal(err)
	}
	if len(vecs) != 2 || len(vecs[0]) != 1024 || vecs[0][0] != -0.06 {
		t.Errorf("vecs %d×%d, v[0][0]=%v", len(vecs), len(vecs[0]), vecs[0][0])
	}
	req := f.reqs("/api/embed")[0]
	if req["model"] != "bge-m3" || len(req["input"].([]any)) != 2 || req["truncate"] != true {
		t.Errorf("request %v", req)
	}
	// Count mismatch is an error.
	if _, err := c.Embed(context.Background(), "bge-m3", []string{"one"}); err == nil {
		t.Error("want count mismatch error")
	}
	// Empty input makes no request.
	if v, err := c.Embed(context.Background(), "bge-m3", nil); v != nil || err != nil || len(f.reqs("/api/embed")) != 2 {
		t.Errorf("empty input: %v %v", v, err)
	}
}

func TestShow(t *testing.T) {
	f, c := newFake(t)
	f.handle("/api/show", respond(200, strings.ReplaceAll(fixture(t, "show.json"), "HASH", "0123456789abcdef0123456789abcdef")))
	info, err := c.Show(context.Background(), "tarxiv-summarizer")
	if err != nil {
		t.Fatal(err)
	}
	if info.Hash != "0123456789abcdef0123456789abcdef" || info.System != "You are a research triage assistant." ||
		!strings.Contains(info.Parameters, "num_ctx") || !strings.Contains(info.Modelfile, "FROM") {
		t.Errorf("info %+v", info)
	}
	if f.reqs("/api/show")[0]["model"] != "tarxiv-summarizer" {
		t.Error("model not sent")
	}

	f.handle("/api/show", respond(404, `{"error":"model 'nope-x:latest' not found"}`))
	if _, err := c.Show(context.Background(), "nope-x"); !errors.Is(err, ErrModelNotFound) {
		t.Errorf("err %v", err)
	}
}

const testModelfile = `# DRAFT comment
FROM gemma4:12b

PARAMETER num_ctx 16384
PARAMETER temperature 0.2
PARAMETER stop "<end>"
PARAMETER stop "<eos>"
SYSTEM """You are a helper.

Rules:
- be "brief"."""
LICENSE "MIT"
`

func TestEnsureModel(t *testing.T) {
	hash := ModelfileHash(testModelfile)
	tests := []struct {
		name        string
		show        http.HandlerFunc
		create      string
		wantCreated bool
		wantErr     error
	}{
		{"up to date", respond(200, strings.ReplaceAll(fixture(t, "show.json"), "HASH", hash)), "", false, nil},
		{"missing", respond(404, `{"error":"model 'tarxiv-summarizer:latest' not found"}`), fixture(t, "create_stream.ndjson"), true, nil},
		{"stale hash", respond(200, strings.ReplaceAll(fixture(t, "show.json"), "HASH", "ffffffffffffffff")), fixture(t, "create_stream.ndjson"), true, nil},
		{"foreign model", respond(200, `{"license":"MIT","modelfile":"FROM x","system":"s"}`), fixture(t, "create_stream.ndjson"), true, nil},
		{"base missing", respond(404, `{"error":"not found"}`), fixture(t, "create_error.ndjson"), false, ErrModelNotFound},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f, c := newFake(t)
			f.handle("/api/show", tt.show)
			f.handle("/api/create", respond(200, tt.create))
			var progress []CreateProgress
			created, err := c.EnsureModel(context.Background(), "tarxiv-summarizer", testModelfile,
				func(p CreateProgress) { progress = append(progress, p) })
			if tt.wantErr != nil {
				if !errors.Is(err, tt.wantErr) {
					t.Fatalf("err %v, want %v", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if created != tt.wantCreated {
				t.Errorf("created %v", created)
			}
			reqs := f.reqs("/api/create")
			if !tt.wantCreated {
				if len(reqs) != 0 {
					t.Error("unexpected create")
				}
				return
			}
			if len(progress) != 5 || progress[0].Percent != -1 || progress[4] != (CreateProgress{Status: "success", Percent: 100}) {
				t.Errorf("progress %+v", progress)
			}
			req := reqs[0]
			want := map[string]any{
				"model": "tarxiv-summarizer", "from": "gemma4:12b", "stream": true,
				"system":     "You are a helper.\n\nRules:\n- be \"brief\".",
				"license":    []any{"MIT", "tarxiv-hash: " + hash},
				"parameters": map[string]any{"num_ctx": 16384.0, "temperature": 0.2, "stop": []any{"<end>", "<eos>"}},
			}
			if !reflect.DeepEqual(req, want) {
				t.Errorf("create request\n got %#v\nwant %#v", req, want)
			}
		})
	}
}

func TestUnload(t *testing.T) {
	f, c := newFake(t)
	f.handle("/api/generate", respond(200, `{"model":"tarxiv-summarizer","created_at":"2026-12-16T09:00:00Z","response":"","done":true,"done_reason":"unload"}`))
	if err := c.Unload(context.Background(), "tarxiv-summarizer"); err != nil {
		t.Fatal(err)
	}
	req := f.reqs("/api/generate")[0]
	if req["keep_alive"] != 0.0 || req["model"] != "tarxiv-summarizer" {
		t.Errorf("request %v", req)
	}
	f.handle("/api/generate", respond(404, `{"error":"model 'x' not found"}`))
	if err := c.Unload(context.Background(), "x"); err != nil {
		t.Errorf("unload missing model: %v", err)
	}
}
