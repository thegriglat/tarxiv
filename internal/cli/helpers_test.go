package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/thegriglat/tarxiv/internal/arxiv"
	"github.com/thegriglat/tarxiv/internal/config"
	"github.com/thegriglat/tarxiv/internal/llm"
	"github.com/thegriglat/tarxiv/internal/model"
	"github.com/thegriglat/tarxiv/internal/pdf"
	"github.com/thegriglat/tarxiv/internal/store"
)

var update = flag.Bool("update", false, "rewrite golden files")

// testNow is the fake clock: Wednesday 2026-12-16 12:00 UTC.
var testNow = time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)

const testConfig = `feeds:
  - name: rag
    categories: [cs.CL, cs.IR]
    query: 'abs:RAG'
  - name: sys
    categories: [cs.DC]
  - name: evals
    tag: llm-evaluation
fetch:
  initial_days: 3
  max_results_per_feed: 50
ollama:
  url: http://127.0.0.1:1
summary:
  language: en
cache:
  max_age_days: 0
`

// runTimeout bounds one tarxiv invocation in tests.
const runTimeout = 30 * time.Second

// testEnv is an isolated XDG home with a config and fakes.
type testEnv struct {
	t     *testing.T
	home  string
	env   Env
	vars  map[string]string
	paths config.Paths
	arxiv *fakeArxiv
	llm   *fakeLLM
	stdin string
	tty   bool
	dl    pdf.Downloader // nil = fakeDownloader
	// tools are the executables found by LookPath.
	tools  map[string]string
	uiRuns int
}

func newTestEnv(t *testing.T, cfg string) *testEnv {
	t.Helper()
	home := t.TempDir()
	te := &testEnv{t: t, home: home, arxiv: &fakeArxiv{}, llm: &fakeLLM{},
		tools: map[string]string{"pdftotext": "/usr/bin/pdftotext", "xdg-open": "/usr/bin/xdg-open", "apt": "/usr/bin/apt"}}
	te.vars = map[string]string{
		"XDG_CONFIG_HOME": filepath.Join(home, "config"),
		"XDG_DATA_HOME":   filepath.Join(home, "data"),
		"XDG_CACHE_HOME":  filepath.Join(home, "cache"),
		"XDG_STATE_HOME":  filepath.Join(home, "state"),
	}
	paths, err := config.ResolvePaths(func(k string) string { return te.vars[k] }, home)
	if err != nil {
		t.Fatal(err)
	}
	te.paths = paths
	if err := paths.EnsureDirs(); err != nil {
		t.Fatal(err)
	}
	if cfg != "" {
		if err := os.WriteFile(paths.ConfigFile, []byte(cfg), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return te
}

func (te *testEnv) lookPath(name string) (string, error) {
	if p, ok := te.tools[name]; ok {
		return p, nil
	}
	return "", fmt.Errorf("%s: not found", name)
}

// run executes tarxiv with args and returns the exit code and outputs.
func (te *testEnv) run(args ...string) (code int, stdout, stderr string) {
	te.t.Helper()
	var out, errb bytes.Buffer
	var dl pdf.Downloader = fakeDownloader{}
	if te.dl != nil {
		dl = te.dl
	}
	env := Env{
		Getenv: func(k string) string { return te.vars[k] },
		Home:   te.home, Stdin: strings.NewReader(te.stdin), Stdout: &out, Stderr: &errb,
		Version: "test", Now: func() time.Time { return testNow },
		IsTerminal: func(any) bool { return te.tty },
		RunUI: func(context.Context, tea.Model) error {
			te.uiRuns++
			return nil
		},
		ArxivURL: "http://127.0.0.1:1/api/query",
		Backends: Backends{
			Arxiv: te.arxiv, Downloader: dl, Extractor: fakeExtractor{},
		},
		LookPath:     te.lookPath,
		GOOS:         "linux",
		PollInterval: 20 * time.Millisecond,
	}
	if te.llm != nil {
		env.Backends.LLM = te.llm
	}
	// No command may hang a test: a pipeline that never finishes (e.g. a
	// summary job that keeps failing) is cancelled and the test fails.
	ctx, cancel := context.WithTimeout(context.Background(), runTimeout)
	defer cancel()
	code = Main(ctx, args, env)
	if ctx.Err() != nil {
		te.t.Fatalf("tarxiv %v: still running after %v\nstderr:\n%s", args, runTimeout, errb.String())
	}
	return code, out.String(), errb.String()
}

// mustRun runs and fails the test on a non-zero exit code.
func (te *testEnv) mustRun(args ...string) string {
	te.t.Helper()
	code, out, errOut := te.run(args...)
	if code != 0 {
		te.t.Fatalf("tarxiv %v: exit %d\nstdout:\n%s\nstderr:\n%s", args, code, out, errOut)
	}
	return out
}

func (te *testEnv) store() *store.Store {
	te.t.Helper()
	st, err := store.Open(context.Background(), te.paths.DB, store.WithClock(func() time.Time { return testNow }))
	if err != nil {
		te.t.Fatal(err)
	}
	te.t.Cleanup(func() { _ = st.Close() })
	return st
}

// golden compares got with testdata/name.golden (go test -update rewrites).
func golden(t *testing.T, name, got string) {
	t.Helper()
	path := filepath.Join("testdata", name+".golden")
	if *update {
		if err := os.MkdirAll("testdata", 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("%v (run go test -update)", err)
	}
	if got != string(want) {
		t.Errorf("%s mismatch:\n--- got\n%s\n--- want\n%s", name, got, want)
	}
}

func day(d, h int) time.Time { return time.Date(2026, 12, d, h, 0, 0, 0, time.UTC) }

func paper(id string, published time.Time, title string) model.Paper {
	return model.Paper{
		ID: id, Version: 1, Title: title, Authors: []string{"Ada Lovelace", "Alan Turing"},
		Abstract: "We study " + strings.ToLower(title) + ".", PrimaryCat: "cs.CL", Cats: []string{"cs.CL", "cs.IR"},
		Published: published, Updated: published, PDFURL: "https://arxiv.org/pdf/" + id + "v1",
	}
}

func testSummary(id, oneLiner string) model.Summary {
	return model.Summary{
		PaperID: id, OneLiner: oneLiner,
		Problem:  "Retrieval-augmented generation retrieves too many irrelevant chunks for long questions.",
		Approach: "Late chunking: embed the whole document first, then pool token embeddings per chunk.",
		Results:  []string{"+4.1 nDCG@10 on BEIR", "2x fewer chunks retrieved at equal recall"},
		Topic:    "late chunking for dense retrieval", Kind: model.KindMethod, Level: 3,
		Prerequisites: []string{"dense retrieval", "token embeddings", "nDCG"},
		ReadIf:        "you build RAG pipelines over long documents.",
		Tags:          []string{"late-chunking", "llm-evaluation", "rag"},
		Source:        model.SourcePDF, Model: "tarxiv-summarizer", PromptHash: "oldhash", CreatedAt: day(15, 9),
	}
}

// seedLibrary stores a small library:
//
//	2612.00005 rag  2026-12-14 new   summary (method, level 3), pdf+text cached (old files)
//	2612.00004 rag  2026-12-14 later fav, summary (benchmark, level 2)
//	2612.00003 sys  2026-12-13 seen  no summary, pdf error
//	2612.00002 rag  2026-12-10 new   old summary (no level), text only
//	2612.00001 sys  2026-12-01 new   nothing
func (te *testEnv) seedLibrary() {
	te.t.Helper()
	ctx := context.Background()
	st := te.store()
	must := func(err error) {
		te.t.Helper()
		if err != nil {
			te.t.Fatal(err)
		}
	}
	_, err := st.UpsertPapers(ctx, "rag", []model.Paper{
		paper("2612.00005", day(14, 18), "Late Chunking for Long-Context Retrieval"),
		paper("2612.00004", day(14, 2), "Evaluating\tRAG with\nLLM Judges"),
		paper("2612.00002", day(10, 7), "Sparse Retrieval Revisited"),
	})
	must(err)
	_, err = st.UpsertPapers(ctx, "sys", []model.Paper{
		paper("2612.00003", day(13, 12), "Speculative Decoding at Scale"),
		paper("2612.00001", day(1, 12), "A Survey of KV Caches"),
	})
	must(err)
	must(st.SetStatus(ctx, model.StatusLater, "2612.00004"))
	must(st.SetStatus(ctx, model.StatusSeen, "2612.00003"))
	must(st.SetFavorite(ctx, "2612.00004", true))
	must(st.SaveSummary(ctx, testSummary("2612.00005", "Late chunking keeps context in chunk embeddings")))
	sm := testSummary("2612.00004", "LLM judges agree with humans on RAG answers")
	sm.Tags = []string{"llm-evaluation", "rag"}
	sm.Topic, sm.Kind, sm.Level = "LLM judges for RAG answers", model.KindBenchmark, 2
	must(st.SaveSummary(ctx, sm))
	sm = testSummary("2612.00002", "BM25 still wins on short queries")
	sm.PromptHash = ""
	// A summary made before prompt v2: no topic, kind, level, prerequisites.
	sm.Topic, sm.Kind, sm.Level, sm.Prerequisites = "", "", 0, nil
	must(st.SaveSummary(ctx, sm))
	must(st.AcceptTag(ctx, "llm-evaluation"))
	must(st.AcceptTag(ctx, "rag"))

	write := func(path, content string, age time.Duration) {
		must(os.WriteFile(path, []byte(content), 0o644))
		at := testNow.Add(-age)
		must(os.Chtimes(path, at, at))
	}
	p5, t5 := te.paths.PDFPath("2612.00005", 1), te.paths.TextPath("2612.00005", 1)
	write(p5, strings.Repeat("P", 2048), 90*24*time.Hour)
	write(t5, "Full text of late chunking.\n", 90*24*time.Hour)
	must(st.SetPDF(ctx, "2612.00005", model.FileReady, p5, ""))
	must(st.SetText(ctx, "2612.00005", model.FileReady, t5, ""))
	p4 := te.paths.PDFPath("2612.00004", 1)
	write(p4, strings.Repeat("P", 1024), 90*24*time.Hour)
	must(st.SetPDF(ctx, "2612.00004", model.FileReady, p4, ""))
	must(st.SetPDF(ctx, "2612.00003", model.FileError, "", "no PDF: withdrawn"))
	t2 := te.paths.TextPath("2612.00002", 1)
	write(t2, "text", 24*time.Hour)
	must(st.SetText(ctx, "2612.00002", model.FileReady, t2, ""))

	for _, id := range []string{"2612.00005", "2612.00004", "2612.00003", "2612.00002", "2612.00001"} {
		_, err := st.EnqueueJob(ctx, id, model.StageDownload, 0)
		must(err)
	}
	for _, id := range []string{"2612.00005", "2612.00004", "2612.00002"} {
		j, err := st.PaperJob(ctx, id, model.StageDownload)
		must(err)
		must(st.CompleteJob(ctx, j.ID))
	}
	j, err := st.PaperJob(ctx, "2612.00003", model.StageDownload)
	must(err)
	_, err = st.FailJobNow(ctx, j.ID, "no PDF")
	must(err)
	_, err = st.EnqueueJob(ctx, "2612.00003", model.StageSummarize, 0)
	must(err)
	must(st.Close())
}

// ---------------------------------------------------------------- fakes

// fakeArxiv serves papers newest first, filtered by SubmittedAfter or IDs.
type fakeArxiv struct {
	mu      sync.Mutex
	papers  []model.Paper
	err     error
	queries []arxiv.Query
}

func (f *fakeArxiv) Query(_ context.Context, q arxiv.Query) (arxiv.Page, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.queries = append(f.queries, q)
	if f.err != nil {
		return arxiv.Page{}, f.err
	}
	var match []model.Paper
	for _, p := range f.papers {
		switch {
		case len(q.IDs) > 0:
			if contains(q.IDs, p.ID) {
				match = append(match, p)
			}
		case q.SubmittedAfter.IsZero() || p.Published.After(q.SubmittedAfter):
			match = append(match, p)
		}
	}
	size := q.MaxResults
	if size <= 0 {
		size = 100
	}
	page := arxiv.Page{Total: len(match), Start: q.Start}
	if q.Start < len(match) {
		page.Papers = match[q.Start:min(q.Start+size, len(match))]
	}
	return page, nil
}

// fakeLLM answers summaries with valid JSON and the ask model with a
// streamed answer; down makes every call fail as if Ollama were stopped.
type fakeLLM struct {
	mu    sync.Mutex
	down  bool
	calls []string
}

func (f *fakeLLM) record(s string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, s)
	if f.down {
		return fmt.Errorf("%w: connection refused", llm.ErrUnavailable)
	}
	return nil
}

func (f *fakeLLM) Chat(_ context.Context, req llm.ChatRequest, onChunk func(string)) (llm.ChatResponse, error) {
	if err := f.record("chat " + req.Model); err != nil {
		return llm.ChatResponse{}, err
	}
	if strings.Contains(req.Model, "ask") {
		text := ""
		for _, part := range []string{"Late chunking ", "is described in [1]."} {
			if onChunk != nil {
				onChunk(part)
			}
			text += part
		}
		return llm.ChatResponse{Content: text, DoneReason: "stop"}, nil
	}
	b, _ := json.Marshal(map[string]any{
		"one_liner": "A fake summary", "problem": "A problem.", "approach": "An approach.",
		"results": []string{"a result"}, "topic": "fake summaries for tests", "kind": "method", "level": 2,
		"prerequisites": []string{"unit tests", "fakes"},
		"read_if":       "you test things.", "tags": []string{"testing", "fakes", "rag"},
	})
	return llm.ChatResponse{Content: string(b), DoneReason: "stop"}, nil
}

func (f *fakeLLM) Embed(_ context.Context, _ string, inputs []string) ([][]float32, error) {
	if err := f.record("embed"); err != nil {
		return nil, err
	}
	out := make([][]float32, len(inputs))
	for i := range out {
		v := make([]float32, store.EmbeddingDim)
		v[i%store.EmbeddingDim] = 1
		out[i] = v
	}
	return out, nil
}

func (f *fakeLLM) EnsureModel(_ context.Context, name, _ string, _ func(llm.CreateProgress)) (bool, error) {
	return false, f.record("ensure " + name)
}

func (f *fakeLLM) Show(_ context.Context, name string) (llm.ModelInfo, error) {
	return llm.ModelInfo{Name: name}, f.record("show " + name)
}

func (f *fakeLLM) Unload(_ context.Context, name string) error { return f.record("unload " + name) }

type fakeDownloader struct{}

func (fakeDownloader) Download(_ context.Context, p model.Paper, dst string) error {
	if _, err := os.Stat(dst); err == nil {
		return nil
	}
	return os.WriteFile(dst, []byte("%PDF-1.4 "+p.ID), 0o644)
}

type fakeExtractor struct{}

func (fakeExtractor) Extract(_ context.Context, pdfPath, textPath string) error {
	b, err := os.ReadFile(pdfPath)
	if err != nil {
		return err
	}
	return os.WriteFile(textPath, append([]byte("text of "), b...), 0o644)
}
