package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/thegriglat/tarxiv/internal/arxiv"
	"github.com/thegriglat/tarxiv/internal/config"
	"github.com/thegriglat/tarxiv/internal/i18n"
	"github.com/thegriglat/tarxiv/internal/model"
	"github.com/thegriglat/tarxiv/internal/pipeline"
	"github.com/thegriglat/tarxiv/internal/search"
	"github.com/thegriglat/tarxiv/internal/store"
)

var t0 = time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func paper(id string, hoursAgo int) model.Paper {
	at := t0.Add(-time.Duration(hoursAgo) * time.Hour)
	return model.Paper{
		ID: id, Version: 2, Title: "Paper " + id, Authors: []string{"A. Author"},
		Abstract: "First sentence of " + id + ". Second one.", PrimaryCat: "cs.CL", Cats: []string{"cs.CL", "cs.IR"},
		Published: at, Updated: at, PDFURL: "https://arxiv.org/pdf/" + id,
	}
}

// --- fakes ---

type fakeArxiv struct {
	mu      sync.Mutex
	queries []arxiv.Query
	papers  []model.Paper
	total   int
}

func (f *fakeArxiv) Query(_ context.Context, q arxiv.Query) (arxiv.Page, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.queries = append(f.queries, q)
	if len(q.IDs) > 0 {
		for _, p := range f.papers {
			if p.ID == q.IDs[0] {
				return arxiv.Page{Papers: []model.Paper{p}, Total: 1}, nil
			}
		}
		return arxiv.Page{}, nil
	}
	return arxiv.Page{Papers: f.papers, Total: f.total, Start: q.Start}, nil
}

type fakeSearcher struct {
	results []search.Result
	ftsOnly bool
	chunks  []search.AnswerChunk
	gotIDs  []string
	gotK    int
}

func (f *fakeSearcher) Hybrid(_ context.Context, _ string, k int) ([]search.Result, bool, error) {
	f.gotK = k
	return f.results, f.ftsOnly, nil
}

func (f *fakeSearcher) Answer(_ context.Context, _ string, ids []string) (<-chan search.AnswerChunk, error) {
	f.gotIDs = ids
	ch := make(chan search.AnswerChunk, len(f.chunks))
	for _, c := range f.chunks {
		ch <- c
	}
	close(ch)
	return ch, nil
}

type fakePipeline struct {
	pipeline.Pipeline // unimplemented methods panic
	added             []model.Paper
	stopErr           error
	stopped           bool
}

func (f *fakePipeline) AddPaper(_ context.Context, p model.Paper) error {
	f.added = append(f.added, p)
	return nil
}

func (f *fakePipeline) Stop(time.Duration) error { f.stopped = true; return f.stopErr }

// --- fixture ---

type fixture struct {
	app  *App
	st   *store.Store
	ax   *fakeArxiv
	srch *fakeSearcher
	pipe *fakePipeline
	dir  string
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	ctx := context.Background()
	dir := t.TempDir()
	st, err := store.Open(ctx, filepath.Join(dir, "x.db"), store.WithClock(func() time.Time { return t0 }))
	must(t, err)
	t.Cleanup(func() { _ = st.Close() })
	cfg := config.Default()
	cfg.Feeds = append(cfg.Feeds, model.Feed{Name: "long", Tag: "long-ctx"})
	cfg.Tags.MinSuggestions = 1 // TestTagsMinSuggestions covers the threshold
	f := &fixture{st: st, ax: &fakeArxiv{}, srch: &fakeSearcher{}, pipe: &fakePipeline{}, dir: dir}
	f.app = New(Deps{Config: cfg, Store: st, Pipeline: f.pipe, Searcher: f.srch, Arxiv: f.ax})

	_, err = st.UpsertPapers(ctx, "rag", []model.Paper{paper("a", 1), paper("b", 2)})
	must(t, err)
	_, err = st.UpsertPapers(ctx, "ml", []model.Paper{paper("c", 3), paper("d", 4)})
	must(t, err)
	must(t, st.SetFeedState(ctx, model.FeedState{Feed: "rag", LastFetchAt: t0.Add(-time.Hour)}))
	must(t, st.SetFeedState(ctx, model.FeedState{Feed: "ml", LastFetchAt: t0}))
	must(t, st.SetStatus(ctx, model.StatusSeen, "d"))
	must(t, st.SetFavorite(ctx, "b", true))
	save := func(id string, tags ...string) {
		must(t, st.SaveSummary(ctx, model.Summary{PaperID: id, OneLiner: "ol " + id, Source: model.SourcePDF,
			Model: "m", Tags: tags}))
	}
	save("a", "rag", "long-context", "chunking")
	save("b", "retrieval-augmented-generation", "chunking")
	save("c", "long-context", "paper")
	must(t, st.AcceptTag(ctx, "long-context"))
	must(t, st.AliasTag(ctx, "long-ctx", "long-context"))

	// a: PDF + text cached; b: PDF failed; c: downloading; d: queued for download.
	pdf, txt := filepath.Join(dir, "a.pdf"), filepath.Join(dir, "a.txt")
	must(t, os.WriteFile(pdf, []byte("%PDF-1.4 0123456789"), 0o600))
	must(t, os.WriteFile(txt, []byte("page one\fpage two\fpage three"), 0o600))
	must(t, st.SetPDF(ctx, "a", model.FileReady, pdf, ""))
	must(t, st.SetText(ctx, "a", model.FileReady, txt, ""))
	must(t, st.SetPDF(ctx, "b", model.FileError, "", "HTTP 404"))
	must(t, st.SetPDF(ctx, "c", model.FileDownloading, "", ""))
	_, err = st.EnqueueJob(ctx, "d", model.StageDownload, 0)
	must(t, err)
	_, err = st.EnqueueJob(ctx, "c", model.StageDownload, 0)
	must(t, err)
	return f
}

func rowIDs(rows []PaperRow) string {
	ids := make([]string, len(rows))
	for i, r := range rows {
		ids[i] = r.ID
	}
	return strings.Join(ids, ",")
}

// --- tests ---

func TestListFeeds(t *testing.T) {
	f := newFixture(t)
	must(t, f.st.SetFeedError(context.Background(), "ml", "503"))
	must(t, f.st.SetStatus(context.Background(), model.StatusLater, "c"))
	feeds, err := f.app.Store.ListFeeds(context.Background())
	must(t, err)
	got := make([]string, len(feeds))
	for i, fi := range feeds {
		got[i] = fmt.Sprintf("%s|%d|%s|%d/%d|%s|%s", fi.Name, fi.Kind, fi.Def, fi.New, fi.Total, fi.LastFetch.Format("15:04"), fi.LastErr)
	}
	want := []string{
		"|0||2/4|10:00|",
		"|1||1/1|10:00|",
		"|4||0/1|10:00|",
		`rag|2|cs.CL cs.IR + abs:"retrieval augmented" OR abs:RAG|2/2|09:00|`,
		"ml|2|cs.LG stat.ML|0/2|10:00|503",
		"long|3|#long-ctx (tag)|1/2|10:00|",
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("feeds:\n got %v\nwant %v", got, want)
	}
}

func TestListPapers(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	for _, tc := range []struct {
		q    PaperQuery
		want string
	}{
		{PaperQuery{}, "a,b,c,d"},
		{PaperQuery{Favorites: true}, "b"},
		{PaperQuery{Feed: "ml"}, "c,d"},
		{PaperQuery{Feed: "long"}, "a,c"},
		{PaperQuery{Tag: "long-context"}, "a,c"},
		{PaperQuery{Feed: "rag", Tag: "long-ctx"}, "a"},
		{PaperQuery{SuggestedTag: "chunking"}, "a,b"},
	} {
		rows, err := f.app.Store.ListPapers(ctx, tc.q)
		must(t, err)
		if got := rowIDs(rows); got != tc.want {
			t.Errorf("%+v = %s, want %s", tc.q, got, tc.want)
		}
	}

	rows, err := f.app.Store.ListPapers(ctx, PaperQuery{})
	must(t, err)
	type st struct {
		Cache    CacheState
		Analysis JobState
		Tags     []string
		Status   Status
	}
	want := map[string]st{
		"a": {CacheOK, JobDone, []string{"long-context"}, model.StatusNew},
		"b": {CacheFailed, JobDone, nil, model.StatusNew},
		"c": {CacheBusy, JobDone, []string{"long-context"}, model.StatusNew},
		"d": {CacheNone, JobQueued, nil, model.StatusSeen},
	}
	for _, r := range rows {
		if got := (st{r.Cache, r.Analysis, r.Tags, r.Status}); !reflect.DeepEqual(got, want[r.ID]) {
			t.Errorf("row %s = %+v, want %+v", r.ID, got, want[r.ID])
		}
		if !r.InLibrary || r.Version != 2 || r.Title != "Paper "+r.ID {
			t.Errorf("row %s = %+v", r.ID, r)
		}
	}
	if rows[0].OneLiner != "ol a" || !rows[1].Favorite {
		t.Errorf("rows = %+v", rows[:2])
	}

	rows, err = f.app.Store.PapersByIDs(ctx, []string{"d", "zz", "a"})
	must(t, err)
	if rowIDs(rows) != "a,d" {
		t.Errorf("PapersByIDs = %s", rowIDs(rows))
	}
	if rows, _ := f.app.Store.PapersByIDs(ctx, nil); rows != nil {
		t.Error("PapersByIDs(nil) returned rows")
	}
}

func TestRowStates(t *testing.T) {
	r := func(mod func(*store.Row)) store.Row {
		row := store.Row{PDFState: model.FileNone, TextState: model.FileNone}
		mod(&row)
		return row
	}
	cache := []struct {
		row  store.Row
		want CacheState
	}{
		{r(func(*store.Row) {}), CacheNone},
		{r(func(x *store.Row) { x.DownloadActive = true }), CacheNone},
		{r(func(x *store.Row) { x.PDFState = model.FileDownloading }), CacheBusy},
		{r(func(x *store.Row) { x.PDFState, x.ExtractActive = model.FileReady, true }), CacheBusy},
		{r(func(x *store.Row) { x.PDFState, x.TextState = model.FileReady, model.FileDownloading }), CacheBusy},
		{r(func(x *store.Row) { x.PDFState = model.FileReady }), CacheOK},
		{r(func(x *store.Row) { x.PDFState, x.TextState = model.FileReady, model.FileError }), CacheOK},
		{r(func(x *store.Row) { x.PDFState = model.FileError }), CacheFailed},
	}
	for i, c := range cache {
		if got := cacheState(c.row); got != c.want {
			t.Errorf("cache %d = %d, want %d", i, got, c.want)
		}
	}
	analysis := []struct {
		row  store.Row
		want JobState
	}{
		{r(func(*store.Row) {}), JobNone},
		{r(func(x *store.Row) { x.ExtractActive = true }), JobQueued},
		{r(func(x *store.Row) { x.SummarizeJob = model.JobPending }), JobQueued},
		{r(func(x *store.Row) { x.SummarizeJob = model.JobRunning }), JobRunning},
		{r(func(x *store.Row) { x.SummarizeJob = model.JobFailed }), JobFailed},
		{r(func(x *store.Row) { x.HasSummary, x.SummarizeJob = true, model.JobPending }), JobDone},
	}
	for i, c := range analysis {
		if got := analysisState(c.row); got != c.want {
			t.Errorf("analysis %d = %q, want %q", i, got, c.want)
		}
	}
	for in, want := range map[string]string{
		"We propose X.  It works.": "We propose X.",
		"No break e.g.x here":      "No break e.g.x here",
		"Why?\nBecause.":           "Why?",
		"":                         "",
	} {
		if got := firstSentence(in); got != want {
			t.Errorf("firstSentence(%q) = %q", in, got)
		}
	}
}

func TestPaperDetail(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	d, err := f.app.Store.Paper(ctx, "a")
	must(t, err)
	if d.Row.ID != "a" || d.Row.Cache != CacheOK || d.Abstract == "" || d.Row.AbstractLead != "First sentence of a." {
		t.Errorf("row = %+v", d.Row)
	}
	if d.Summary == nil || d.Summary.OneLiner != "ol a" || d.Summary.Source != model.SourcePDF {
		t.Errorf("summary = %+v", d.Summary)
	}
	if !reflect.DeepEqual(d.Suggested, []string{"chunking", "rag"}) {
		t.Errorf("suggested = %v", d.Suggested)
	}
	if d.PDF.State != model.FileReady || d.PDF.SizeBytes != 19 || d.Text.Pages != 3 {
		t.Errorf("files = %+v %+v", d.PDF, d.Text)
	}
	text, err := f.app.Store.PaperText(ctx, "a")
	must(t, err)
	if text != "page one\fpage two\fpage three" {
		t.Errorf("text = %q", text)
	}
	if _, err := f.app.Store.PaperText(ctx, "b"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("text b: %v", err)
	}

	d, err = f.app.Store.Paper(ctx, "d")
	must(t, err)
	if d.Summary != nil || d.PDF.State != model.FileNone || len(d.Jobs) != 1 {
		t.Fatalf("d = %+v", d)
	}
	if j := d.Jobs[0]; j.Stage != model.StageDownload || j.State != JobQueued || j.Position != 2 || j.QueueLen != 2 ||
		j.MaxAttempts != 3 || j.Title != "Paper d" {
		t.Errorf("job = %+v", j)
	}
	d, err = f.app.Store.Paper(ctx, "b")
	must(t, err)
	if d.PDF.State != model.FileError || d.PDF.Err != "HTTP 404" {
		t.Errorf("b pdf = %+v", d.PDF)
	}

	if _, err := f.app.Store.Paper(ctx, "zz"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("unknown: %v", err)
	}
}

func TestStatusAndJobs(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	must(t, f.app.Store.SetStatus(ctx, []string{"a", "b"}, model.StatusLater))
	must(t, f.app.Store.SetStatus(ctx, nil, model.StatusLater))
	must(t, f.app.Store.SetFavorite(ctx, "a", true))
	rows, err := f.app.Store.PapersByIDs(ctx, []string{"a", "b"})
	must(t, err)
	if rows[0].Status != model.StatusLater || rows[1].Status != model.StatusLater || !rows[0].Favorite {
		t.Errorf("rows = %+v", rows)
	}
	if later, err := f.app.Store.ListPapers(ctx, PaperQuery{Later: true}); err != nil || rowIDs(later) != "a,b" {
		t.Errorf("later list = %s, %v; want a,b", rowIDs(later), err)
	}
	if err := f.app.Store.SetFavorite(ctx, "zz", true); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("favorite unknown: %v", err)
	}

	job, ok, err := f.st.ClaimNext(ctx, model.StageDownload)
	must(t, err)
	if !ok {
		t.Fatal("nothing claimed")
	}
	jobs, err := f.app.Store.Jobs(ctx)
	must(t, err)
	if len(jobs) != 2 || jobs[0].ID != job.ID || jobs[0].State != JobRunning || jobs[0].StartedAt != t0 ||
		jobs[1].State != JobQueued || jobs[1].Position != 1 {
		t.Errorf("jobs = %+v", jobs)
	}
}

func TestTagsMinSuggestions(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	f.app.Store.c.deps.Config.Tags.MinSuggestions = 2
	stats, err := f.app.Store.TagStats(ctx)
	must(t, err)
	var got []string
	for _, s := range stats {
		got = append(got, s.Name)
	}
	// Suggested once (paper, rag, …) are hidden; chunking (2 papers) stays;
	// accepted tags and aliases are always listed.
	want := []string{"chunking", "long-context", "long-ctx"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("stats = %v, want %v", got, want)
	}
}

func TestTags(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	stats, err := f.app.Store.TagStats(ctx)
	must(t, err)
	got := make([]string, len(stats))
	for i, s := range stats {
		got[i] = fmt.Sprintf("%s:%d:%s:%d", s.Name, s.State, s.AliasOf, s.Count)
	}
	want := []string{
		"chunking:0::2", "paper:0::1", "rag:0::1", "retrieval-augmented-generation:0::1",
		"long-context:1::2", "long-ctx:3:long-context:0",
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("stats:\n got %v\nwant %v", got, want)
	}
	if titles := stats[0].RecentTitles; !reflect.DeepEqual(titles, []string{"Paper a", "Paper b"}) {
		t.Errorf("titles = %v", titles)
	}

	n, err := f.app.Store.AcceptTag(ctx, "chunking")
	must(t, err)
	if n != 2 {
		t.Errorf("accept affected = %d", n)
	}
	must(t, f.app.Store.RejectTag(ctx, "paper"))
	n, err = f.app.Store.RenameTag(ctx, "retrieval-augmented-generation", "rag")
	must(t, err)
	if n != 1 {
		t.Errorf("rename affected = %d", n)
	}
	n, err = f.app.Store.RenameTag(ctx, "rag", "chunking") // merge into existing accepted
	must(t, err)
	if n != 2 {
		t.Errorf("merge affected = %d", n)
	}
	rows, err := f.app.Store.ListPapers(ctx, PaperQuery{Tag: "chunking"})
	must(t, err)
	if rowIDs(rows) != "a,b" || !reflect.DeepEqual(rows[0].Tags, []string{"chunking", "long-context"}) {
		t.Errorf("chunking rows = %+v", rows)
	}

	_, err = f.app.Store.RenameTag(ctx, "chunking", "paper")
	var te *TagError
	if !errors.As(err, &te) || !errors.Is(err, store.ErrTagRejected) || te.Error() != `Tag "paper" is rejected; restore it first (H, A)` {
		t.Errorf("rejected target: %v", err)
	}
	_, err = f.app.Store.RenameTag(ctx, "chunking", "Bad_Name")
	if !errors.As(err, &te) || te.Error() != "Tags must be kebab-case" {
		t.Errorf("invalid name: %v", err)
	}
}

func TestSearchArxiv(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	fresh := paper("n1", 0)
	f.ax.papers, f.ax.total = []model.Paper{fresh, paper("a", 1)}, 214
	details, total, err := f.app.Search.Arxiv(ctx, "late chunking", 50, 50)
	must(t, err)
	if total != 214 || len(details) != 2 {
		t.Fatalf("rows = %+v total %d", details, total)
	}
	rows := []PaperRow{details[0].Row, details[1].Row}
	if details[0].Abstract != fresh.Abstract || !reflect.DeepEqual(details[0].Authors, fresh.Authors) {
		t.Errorf("detail = %+v", details[0])
	}
	if q := f.ax.queries[0]; q.Expr != `all:"late chunking"` || q.Start != 50 || q.MaxResults != 50 {
		t.Errorf("query = %+v", q)
	}
	if r := rows[0]; r.InLibrary || r.Status != "" || r.AbstractLead != "First sentence of n1." || r.Title != "Paper n1" {
		t.Errorf("fresh row = %+v", r)
	}
	if r := rows[1]; !r.InLibrary || r.Status != model.StatusNew || r.OneLiner != "ol a" || r.Cache != CacheOK {
		t.Errorf("library row = %+v", r)
	}
	if got := ArxivExpr(` abs:"x" `); got != `abs:"x"` {
		t.Errorf("ArxivExpr = %q", got)
	}

	// Paper detail of a non-library result comes from the cache.
	d, err := f.app.Store.Paper(ctx, "n1")
	must(t, err)
	if d.Row.InLibrary || d.Abstract != fresh.Abstract || !reflect.DeepEqual(d.Authors, fresh.Authors) {
		t.Errorf("detail = %+v", d)
	}

	// AddPaper uses the cached full metadata.
	must(t, f.app.Pipeline.AddPaper(ctx, model.Paper{ID: "n1", Title: "Paper n1"}))
	if len(f.pipe.added) != 1 || f.pipe.added[0].Abstract != fresh.Abstract {
		t.Errorf("added = %+v", f.pipe.added)
	}
	// Uncached: looked up by id.
	f.ax.papers = append(f.ax.papers, paper("n2", 0))
	must(t, f.app.Pipeline.AddPaper(ctx, model.Paper{ID: "n2"}))
	if last := f.ax.queries[len(f.ax.queries)-1]; !reflect.DeepEqual(last.IDs, []string{"n2"}) {
		t.Errorf("lookup query = %+v", last)
	}
	if err := f.app.Pipeline.AddPaper(ctx, model.Paper{ID: "nope"}); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("unknown add: %v", err)
	}

	f.pipe.stopErr = errors.New("timeout")
	if err := f.app.Pipeline.Stop(time.Second); err == nil || !f.pipe.stopped {
		t.Error("Stop not forwarded")
	}
}

func TestRetrieveAndAnswer(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	f.srch.results = []search.Result{{PaperID: "c", Rank: 1}, {PaperID: "gone", Rank: 2}, {PaperID: "a", Rank: 3}}
	f.srch.ftsOnly = true
	rows, ftsOnly, err := f.app.Search.Retrieve(ctx, "late chunking")
	must(t, err)
	if !ftsOnly || rowIDs(rows) != "c,a" || rows[0].Rank != 1 || rows[1].Rank != 3 || f.srch.gotK != 10 {
		t.Errorf("rows = %+v fts %v k %d", rows, ftsOnly, f.srch.gotK)
	}

	f.srch.chunks = []search.AnswerChunk{{Text: "По "}, {Text: "[1]"}, {Done: true}}
	ch, err := f.app.Search.Answer(ctx, "q", rows)
	must(t, err)
	var text strings.Builder
	var done bool
	for c := range ch {
		text.WriteString(c.Text)
		done = done || c.Done
	}
	if text.String() != "По [1]" || !done || !reflect.DeepEqual(f.srch.gotIDs, []string{"c", "a"}) {
		t.Errorf("answer = %q done %v ids %v", text.String(), done, f.srch.gotIDs)
	}

	// Cancelled consumer: the forwarding goroutine exits and closes the channel.
	cctx, cancel := context.WithCancel(ctx)
	ch, err = f.app.Search.Answer(cctx, "q", rows)
	must(t, err)
	cancel()
	timeout := time.After(5 * time.Second)
	for {
		select {
		case _, ok := <-ch:
			if !ok {
				return
			}
		case <-timeout:
			t.Fatal("answer channel not closed after cancel")
		}
	}
}

func TestLatexCleanedForDisplay(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	p := paper("tex", 0)
	p.Title = `$3\times$ Faster  Retrieval`
	p.Abstract = `We get a $\sim$40\% gain. More.`
	_, err := f.st.UpsertPapers(ctx, "rag", []model.Paper{p})
	must(t, err)
	d, err := f.app.Store.Paper(ctx, "tex")
	must(t, err)
	if d.Row.Title != "3× Faster Retrieval" || d.Abstract != "We get a ~40% gain. More." || d.Row.AbstractLead != "We get a ~40% gain." {
		t.Errorf("detail = %q / %q / %q", d.Row.Title, d.Abstract, d.Row.AbstractLead)
	}
}

func TestCountPagesWithoutBreaks(t *testing.T) {
	path := filepath.Join(t.TempDir(), "t.txt")
	must(t, os.WriteFile(path, []byte("cleaned text\n\nwithout page breaks"), 0o600))
	if n := countPages(path); n != 0 {
		t.Errorf("pages = %d, want 0 (unknown)", n)
	}
}

// TestFeedDefLanguage: the tag feed definition follows ui.language.
func TestFeedDefLanguage(t *testing.T) {
	f := model.Feed{Name: "moe", Tag: "mixture-of-experts"}
	if got := feedDef(f, i18n.For(i18n.RU)); got != "#mixture-of-experts (тег)" {
		t.Errorf("ru: %q", got)
	}
	if got := feedDef(f, i18n.For(i18n.EN)); got != "#mixture-of-experts (tag)" {
		t.Errorf("en: %q", got)
	}
}
