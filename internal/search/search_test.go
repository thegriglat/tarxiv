package search

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/thegriglat/tarxiv/internal/llm"
	"github.com/thegriglat/tarxiv/internal/model"
	"github.com/thegriglat/tarxiv/internal/store"
)

func askTemplate(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "..", "prompts", "ask.tmpl"))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func hits(ids ...string) []store.Hit {
	out := make([]store.Hit, len(ids))
	for i, id := range ids {
		out[i] = store.Hit{PaperID: id, Score: float64(i)}
	}
	return out
}

func TestFuse(t *testing.T) {
	got := Fuse(hits("a", "b", "c"), hits("c", "d", "a"), 10)
	var ids []string
	for _, r := range got {
		ids = append(ids, r.PaperID)
	}
	// a: 1/61+1/63, c: 1/63+1/61 (tie, best rank 1 for both → stable: a first), b: 1/62, d: 1/62.
	if want := []string{"a", "c", "b", "d"}; !reflect.DeepEqual(ids, want) {
		t.Errorf("order %v, want %v", ids, want)
	}
	a := got[0]
	if a.Rank != 1 || a.VecRank != 1 || a.FTSRank != 3 || a.Score != 1.0/61+1.0/63 {
		t.Errorf("a = %+v", a)
	}
	if d := got[3]; d.VecRank != 0 || d.FTSRank != 2 || d.Rank != 4 {
		t.Errorf("d = %+v", d)
	}
	if got := Fuse(hits("a", "a", "b"), nil, 1); len(got) != 1 || got[0].PaperID != "a" || got[0].Score != 1.0/61 {
		t.Errorf("dedupe/limit: %+v", got)
	}
	if got := Fuse(nil, nil, 5); len(got) != 0 {
		t.Errorf("empty: %+v", got)
	}
}

func TestMatchExpr(t *testing.T) {
	tests := []struct{ in, want string }{
		{"", ""},
		{`"; DROP TABLE papers; --`, `"drop" OR "table"`},
		{"где-то я читал про late chunking", `"late" OR "chunki"*`},
		{"ускорение attention на длинном контексте", `"ускорен"* OR "attenti"* OR "длинн"* OR "контекс"*`},
		{"long-context KV cache", `"long" OR "conte"* OR "kv" OR "cache"`},
		{"про что это", `"про" OR "что" OR "это"`}, // only stopwords: keep them
		{"rag RAG Rag", `"rag"`},
		{`x* AND (y) NEAR/2 "z`, `"x" OR "y" OR "near" OR "2" OR "z"`},
	}
	for _, tt := range tests {
		if got := MatchExpr(tt.in); got != tt.want {
			t.Errorf("MatchExpr(%q) = %s, want %s", tt.in, got, tt.want)
		}
	}
}

// fakeStore is an in-memory Store.
type fakeStore struct {
	fts, vec  []store.Hit
	match     string
	papers    map[string]model.Paper
	summaries map[string]model.Summary
}

func (f *fakeStore) SearchFTSMatch(_ context.Context, match string, limit int) ([]store.Hit, error) {
	f.match = match
	return f.fts, nil
}

func (f *fakeStore) NearestPapers(_ context.Context, vec []float32, k int) ([]store.Hit, error) {
	return f.vec, nil
}

func (f *fakeStore) GetPaper(_ context.Context, id string) (model.Paper, error) {
	p, ok := f.papers[id]
	if !ok {
		return p, store.ErrNotFound
	}
	return p, nil
}

func (f *fakeStore) GetSummary(_ context.Context, id string) (model.Summary, error) {
	s, ok := f.summaries[id]
	if !ok {
		return s, fmt.Errorf("summary %s: %w", id, store.ErrNotFound)
	}
	return s, nil
}

// fakeLLM implements Embed and Chat.
type fakeLLM struct {
	llm.Client
	mu       sync.Mutex
	embedErr error
	chunks   []string
	chatErr  error
	block    bool // Chat waits for ctx cancellation after the chunks
	reqs     []llm.ChatRequest
}

func (f *fakeLLM) Embed(_ context.Context, model string, in []string) ([][]float32, error) {
	if f.embedErr != nil {
		return nil, f.embedErr
	}
	return [][]float32{make([]float32, 1024)}, nil
}

func (f *fakeLLM) Chat(ctx context.Context, req llm.ChatRequest, onChunk func(string)) (llm.ChatResponse, error) {
	f.mu.Lock()
	f.reqs = append(f.reqs, req)
	f.mu.Unlock()
	var b strings.Builder
	for _, c := range f.chunks {
		onChunk(c)
		b.WriteString(c)
	}
	if f.block {
		<-ctx.Done()
		return llm.ChatResponse{}, ctx.Err()
	}
	return llm.ChatResponse{Content: b.String()}, f.chatErr
}

func newEngine(t *testing.T, st Store, c llm.Client) *Engine {
	t.Helper()
	e, err := New(Options{Store: st, LLM: c, EmbedModel: "bge-m3", AskModel: "tarxiv-ask",
		AskTemplate: askTemplate(t), Language: "ru"})
	if err != nil {
		t.Fatal(err)
	}
	return e
}

func TestHybrid(t *testing.T) {
	st := &fakeStore{vec: hits("v1", "both"), fts: hits("both", "f1")}
	tests := []struct {
		name     string
		embedErr error
		wantIDs  []string
		wantFTS  bool
	}{
		{"hybrid", nil, []string{"both", "v1", "f1"}, false},
		{"ollama down", fmt.Errorf("embed: %w", llm.ErrUnavailable), []string{"both", "f1"}, true},
		{"no bge-m3", fmt.Errorf("embed: %w", llm.ErrModelNotFound), []string{"both", "f1"}, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e := newEngine(t, st, &fakeLLM{embedErr: tt.embedErr})
			res, ftsOnly, err := e.Hybrid(context.Background(), "где-то читал про late chunking", 10)
			if err != nil {
				t.Fatal(err)
			}
			var ids []string
			for _, r := range res {
				ids = append(ids, r.PaperID)
			}
			if !reflect.DeepEqual(ids, tt.wantIDs) || ftsOnly != tt.wantFTS {
				t.Errorf("ids %v ftsOnly %v", ids, ftsOnly)
			}
			if st.match != `"late" OR "chunki"*` {
				t.Errorf("match %s", st.match)
			}
		})
	}
	e := newEngine(t, st, &fakeLLM{})
	if res, _, err := e.Hybrid(context.Background(), "  ", 10); res != nil || err != nil {
		t.Errorf("empty query: %v %v", res, err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	e = newEngine(t, st, &fakeLLM{embedErr: context.Canceled})
	if _, _, err := e.Hybrid(ctx, "q", 10); !errors.Is(err, context.Canceled) {
		t.Errorf("cancelled: %v", err)
	}
}

func libraryStore() *fakeStore {
	return &fakeStore{
		papers: map[string]model.Paper{
			"2612.11873": {ID: "2612.11873", Title: "Late-Chunking Retrieval"},
			"2612.02291": {ID: "2612.02291", Title: "Chunking Matters"},
		},
		summaries: map[string]model.Summary{
			"2612.11873": {OneLiner: "Late chunking: +4.1 nDCG", Topic: "Чанкинг для dense retrieval", Problem: "Контекст теряется", Approach: "Пулинг после энкодера",
				Results: []string{"+4.1 nDCG", "без дообучения"}, Tags: []string{"late-chunking", "rag"}},
			"2612.02291": {OneLiner: "Сравнение 9 стратегий чанкинга"},
		},
	}
}

func TestRenderAsk(t *testing.T) {
	e := newEngine(t, libraryStore(), &fakeLLM{})
	// "missing" has no summary: skipped, but numbering follows the list.
	prompt, err := e.RenderAsk(context.Background(), "late chunking?", []string{"2612.11873", "missing", "2612.02291"})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"[1] Late-Chunking Retrieval (arXiv:2612.11873)\nTopic: Чанкинг для dense retrieval\nOne-liner: Late chunking: +4.1 nDCG",
		"Results: +4.1 nDCG; без дообучения", "Tags: late-chunking, rag", "[3] Chunking Matters (arXiv:2612.02291)",
		"Question: late chunking?", "Russian",
	} {
		if !strings.Contains(prompt, want) {
			t.Errorf("prompt lacks %q:\n%s", want, prompt)
		}
	}
	if strings.Count(prompt, "Topic:") != 1 { // old summary without topic: no line
		t.Errorf("topic lines:\n%s", prompt)
	}
	if strings.Contains(prompt, "[2]") || strings.Contains(prompt, "missing") {
		t.Errorf("prompt has the paper without summary:\n%s", prompt)
	}
	if _, err := e.RenderAsk(context.Background(), "q", []string{"missing"}); !errors.Is(err, ErrNoSummaries) {
		t.Errorf("err %v", err)
	}
}

func collect(t *testing.T, ch <-chan AnswerChunk) (text string, last AnswerChunk) {
	t.Helper()
	timeout := time.After(5 * time.Second)
	for {
		select {
		case c, ok := <-ch:
			if !ok {
				return text, last
			}
			text += c.Text
			last = c
		case <-timeout:
			t.Fatal("stream did not finish")
		}
	}
}

func TestAnswer(t *testing.T) {
	f := &fakeLLM{chunks: []string{"Это ", "[1]."}}
	e := newEngine(t, libraryStore(), f)
	ch, err := e.Answer(context.Background(), "q", []string{"2612.11873"})
	if err != nil {
		t.Fatal(err)
	}
	text, last := collect(t, ch)
	if text != "Это [1]." || !last.Done || last.Err != nil {
		t.Errorf("text %q last %+v", text, last)
	}
	req := f.reqs[0]
	if req.Model != "tarxiv-ask" || req.Think == nil || *req.Think || req.Format != nil {
		t.Errorf("request %+v", req)
	}

	f = &fakeLLM{chunks: []string{"a"}, chatErr: llm.ErrUnavailable}
	e = newEngine(t, libraryStore(), f)
	ch, _ = e.Answer(context.Background(), "q", []string{"2612.11873"})
	if _, last := collect(t, ch); !last.Done || !errors.Is(last.Err, llm.ErrUnavailable) {
		t.Errorf("last %+v", last)
	}
}

func TestAnswerCancel(t *testing.T) {
	f := &fakeLLM{chunks: []string{"a"}, block: true}
	e := newEngine(t, libraryStore(), f)
	ctx, cancel := context.WithCancel(context.Background())
	ch, err := e.Answer(ctx, "q", []string{"2612.11873"})
	if err != nil {
		t.Fatal(err)
	}
	if c := <-ch; c.Text != "a" {
		t.Errorf("first chunk %+v", c)
	}
	cancel()
	// The channel must close; a Done chunk, if delivered, carries the error.
	for c := range ch {
		if !c.Done || !errors.Is(c.Err, context.Canceled) {
			t.Errorf("after cancel %+v", c)
		}
	}
}

// End to end: real store (FTS5 + sqlite-vec) and the real HTTP client
// against a fake Ollama.
func TestHybridIntegration(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "x.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	unit := func(i int) []float32 {
		v := make([]float32, store.EmbeddingDim)
		v[i] = 1
		return v
	}
	papers := []model.Paper{
		{ID: "p1", Version: 1, Title: "Late chunking for long documents", Abstract: "Pool chunk embeddings after the encoder."},
		{ID: "p2", Version: 1, Title: "Mixture of experts routing", Abstract: "Entropy based routing."},
		{ID: "p3", Version: 1, Title: "Sparse attention kernels", Abstract: "Faster attention on long context."},
	}
	if _, err := st.UpsertPapers(ctx, "rag", papers); err != nil {
		t.Fatal(err)
	}
	for i, p := range papers {
		if err := st.SaveSummary(ctx, model.Summary{PaperID: p.ID, OneLiner: p.Title, Problem: "p", Approach: "a",
			Results: []string{"r"}, Topic: "t", Kind: model.KindMethod, Level: 2, ReadIf: "r", Source: model.SourcePDF,
			Tags: []string{"tag-a", "tag-b", "tag-c"}}); err != nil {
			t.Fatal(err)
		}
		if err := st.UpsertEmbedding(ctx, p.ID, unit(i)); err != nil {
			t.Fatal(err)
		}
	}

	var down atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if down.Load() {
			http.Error(w, `{"error":"model 'bge-m3' not found, try pulling it first"}`, http.StatusNotFound)
			return
		}
		var req struct {
			Model string   `json:"model"`
			Input []string `json:"input"`
		}
		b, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(b, &req)
		if r.URL.Path != "/api/embed" || req.Model != "bge-m3" || len(req.Input) != 1 {
			http.Error(w, `{"error":"bad request"}`, http.StatusBadRequest)
			return
		}
		// The query is "closest" to p3.
		_ = json.NewEncoder(w).Encode(map[string]any{"model": "bge-m3", "embeddings": [][]float32{unit(2)}})
	}))
	defer srv.Close()

	e, err := New(Options{Store: st, LLM: llm.New(llm.Options{BaseURL: srv.URL}), EmbedModel: "bge-m3",
		AskModel: "tarxiv-ask", AskTemplate: askTemplate(t)})
	if err != nil {
		t.Fatal(err)
	}
	res, ftsOnly, err := e.Hybrid(ctx, "где-то я читал про chunking", 2)
	if err != nil || ftsOnly {
		t.Fatalf("err %v ftsOnly %v", err, ftsOnly)
	}
	// p1 is FTS #1, p3 is kNN #1: equal RRF scores, both in the top 2.
	if len(res) != 2 || res[0].VecRank == 0 && res[0].FTSRank == 0 {
		t.Fatalf("res %+v", res)
	}
	got := map[string]Result{res[0].PaperID: res[0], res[1].PaperID: res[1]}
	if got["p1"].FTSRank != 1 || got["p3"].VecRank != 1 {
		t.Errorf("res %+v", res)
	}

	down.Store(true)
	res, ftsOnly, err = e.Hybrid(ctx, "chunking", 5)
	if err != nil || !ftsOnly || len(res) != 1 || res[0].PaperID != "p1" || res[0].VecRank != 0 {
		t.Errorf("fts only: %+v %v %v", res, ftsOnly, err)
	}
}
