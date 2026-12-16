package store

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"testing"
	"time"

	"github.com/thegriglat/tarxiv/internal/model"
)

// tagFixture: a (newest) .. e (oldest) with suggestions.
func tagFixture(t *testing.T) *Store {
	t.Helper()
	ctx := context.Background()
	s, _ := newTestStore(t)
	mustUpsert(t, s, "rag", paper("a", 1), paper("b", 2), paper("c", 3), paper("d", 4), paper("e", 5))
	for id, tags := range map[string][]string{
		"a": {"rag", "chunking", "long-ctx"},
		"b": {"rag", "retrieval-augmented-generation"},
		"c": {"retrieval-augmented-generation", "chunking"},
		"d": {"rag", "paper", "chunking"},
		"e": {"long-context", "chunking"},
	} {
		must(t, s.SaveSummary(ctx, model.Summary{PaperID: id, OneLiner: "ol " + id, Source: model.SourcePDF, Tags: tags}))
	}
	return s
}

func statByName(stats []TagStat) map[string]TagStat {
	m := make(map[string]TagStat, len(stats))
	for _, st := range stats {
		m[st.Name] = st
	}
	return m
}

func TestTagStats(t *testing.T) {
	ctx := context.Background()
	s := tagFixture(t)

	stats, err := s.TagStats(ctx)
	must(t, err)
	var names []string
	for _, st := range stats {
		names = append(names, fmt.Sprintf("%s:%d", st.Name, st.Count))
	}
	// Pending by count desc, ties by name.
	want := []string{"chunking:4", "rag:3", "retrieval-augmented-generation:2", "long-context:1", "long-ctx:1", "paper:1"}
	if !reflect.DeepEqual(names, want) {
		t.Errorf("order = %v, want %v", names, want)
	}
	if got := statByName(stats)["chunking"].RecentTitles; !reflect.DeepEqual(got, []string{"Paper a", "Paper c", "Paper d"}) {
		t.Errorf("recent titles = %v", got)
	}

	must(t, s.AcceptTag(ctx, "rag"))
	must(t, s.AcceptTag(ctx, "long-context"))
	must(t, s.AliasTag(ctx, "retrieval-augmented-generation", "rag"))
	must(t, s.AliasTag(ctx, "long-ctx", "long-context"))
	must(t, s.RejectTag(ctx, "paper"))
	must(t, s.RejectTag(ctx, "never-suggested"))

	stats, err = s.TagStats(ctx)
	must(t, err)
	got := make([]string, len(stats))
	for i, st := range stats {
		got[i] = fmt.Sprintf("%s:%s:%s:%d", st.Name, st.State, st.AliasOf, st.Count)
	}
	want = []string{
		"chunking:::4",
		"long-context:accepted::2", // e + a via alias
		"long-ctx:accepted:long-context:1",
		"rag:accepted::4", // a b d + c via alias
		"retrieval-augmented-generation:accepted:rag:2",
		"never-suggested:rejected::0",
		"paper:rejected::1",
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("stats:\n got %v\nwant %v", got, want)
	}

	n, err := s.TagPaperCount(ctx, "retrieval-augmented-generation")
	must(t, err)
	if n != 4 {
		t.Errorf("TagPaperCount(alias) = %d, want 4", n)
	}
	if n, _ := s.TagPaperCount(ctx, "chunking"); n != 0 {
		t.Errorf("TagPaperCount(pending) = %d", n)
	}
	rej, err := s.RejectedTags(ctx)
	must(t, err)
	if !reflect.DeepEqual(rej, []string{"never-suggested", "paper"}) {
		t.Errorf("rejected = %v", rej)
	}
	if c, ok, _ := s.CanonicalTag(ctx, "long-ctx"); !ok || c != "long-context" {
		t.Errorf("CanonicalTag = %q %v", c, ok)
	}
	if _, ok, _ := s.CanonicalTag(ctx, "paper"); ok {
		t.Error("rejected tag has a canonical name")
	}

	byPaper, err := s.AcceptedTagsByPaper(ctx, nil)
	must(t, err)
	wantBy := map[string][]string{
		"a": {"long-context", "rag"}, "b": {"rag"}, "c": {"rag"}, "d": {"rag"}, "e": {"long-context"},
	}
	if !reflect.DeepEqual(byPaper, wantBy) {
		t.Errorf("by paper = %v", byPaper)
	}
	byPaper, err = s.AcceptedTagsByPaper(ctx, []string{"e", "zz"})
	must(t, err)
	if !reflect.DeepEqual(byPaper, map[string][]string{"e": {"long-context"}}) {
		t.Errorf("by paper subset = %v", byPaper)
	}
}

func TestAcceptAppliesToFutureSummaries(t *testing.T) {
	ctx := context.Background()
	s := tagFixture(t)
	must(t, s.AcceptTag(ctx, "chunking"))
	mustUpsert(t, s, "rag", paper("f", 0))
	must(t, s.SaveSummary(ctx, model.Summary{PaperID: "f", OneLiner: "x", Source: model.SourcePDF, Tags: []string{"chunking", "paper"}}))
	rows, err := s.ListRows(ctx, RowFilter{Tag: "chunking"})
	must(t, err)
	if got := rowIDs(rows); !reflect.DeepEqual(got, []string{"f", "a", "c", "d", "e"}) {
		t.Errorf("tag feed = %v", got)
	}
}

func TestRenameTag(t *testing.T) {
	ctx := context.Background()
	type check struct {
		name, state, alias string
	}
	tests := []struct {
		name     string
		setup    func(s *Store)
		from, to string
		wantN    int
		wantErr  error
		want     []check
		feed     string // tag feed to check
		feedIDs  []string
	}{
		{
			name: "merge into existing accepted", from: "retrieval-augmented-generation", to: "rag", wantN: 2,
			setup: func(s *Store) { must(t, s.AcceptTag(ctx, "rag")) },
			want:  []check{{"rag", "accepted", ""}, {"retrieval-augmented-generation", "accepted", "rag"}},
			feed:  "rag", feedIDs: []string{"a", "b", "c", "d"},
		},
		{
			name: "merge into alias resolves canonical", from: "chunking", to: "retrieval-augmented-generation", wantN: 4,
			setup: func(s *Store) { must(t, s.AliasTag(ctx, "retrieval-augmented-generation", "rag")) },
			want:  []check{{"chunking", "accepted", "rag"}},
			feed:  "rag", feedIDs: []string{"a", "b", "c", "d", "e"},
		},
		{
			name: "accept under new name", from: "long-ctx", to: "long-context-models", wantN: 1,
			want: []check{{"long-context-models", "accepted", ""}, {"long-ctx", "accepted", "long-context-models"}},
			feed: "long-ctx", feedIDs: []string{"a"},
		},
		{
			name: "canonical with aliases moves them", from: "rag", to: "retrieval", wantN: 4,
			setup: func(s *Store) { must(t, s.AliasTag(ctx, "retrieval-augmented-generation", "rag")) },
			want: []check{{"retrieval", "accepted", ""}, {"rag", "accepted", "retrieval"},
				{"retrieval-augmented-generation", "accepted", "retrieval"}},
			feed: "retrieval", feedIDs: []string{"a", "b", "c", "d"},
		},
		{
			name: "rename to own alias swaps", from: "rag", to: "retrieval-augmented-generation", wantN: 4,
			setup: func(s *Store) { must(t, s.AliasTag(ctx, "retrieval-augmented-generation", "rag")) },
			want: []check{{"retrieval-augmented-generation", "accepted", ""},
				{"rag", "accepted", "retrieval-augmented-generation"}},
			feed: "rag", feedIDs: []string{"a", "b", "c", "d"},
		},
		{
			name: "same name accepts", from: "paper", to: "paper", wantN: 1,
			want: []check{{"paper", "accepted", ""}},
		},
		{
			name: "rejected target", from: "chunking", to: "paper", wantErr: ErrTagRejected,
			setup: func(s *Store) { must(t, s.RejectTag(ctx, "paper")) },
			want:  []check{{"chunking", "", ""}},
		},
		{name: "not kebab", from: "chunking", to: "Bad Name", wantErr: ErrInvalidTag},
		{name: "unknown from", from: "nope", to: "rag", wantErr: ErrNotFound},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := tagFixture(t)
			if tt.setup != nil {
				tt.setup(s)
			}
			n, err := s.RenameTag(ctx, tt.from, tt.to)
			if tt.wantErr != nil {
				if !errors.Is(err, tt.wantErr) {
					t.Fatalf("err = %v, want %v", err, tt.wantErr)
				}
			} else if err != nil {
				t.Fatal(err)
			}
			if n != tt.wantN {
				t.Errorf("affected = %d, want %d", n, tt.wantN)
			}
			stats, err := s.TagStats(ctx)
			must(t, err)
			m := statByName(stats)
			for _, c := range tt.want {
				st := m[c.name]
				if string(st.State) != c.state || st.AliasOf != c.alias {
					t.Errorf("%s = %q→%q, want %q→%q", c.name, st.State, st.AliasOf, c.state, c.alias)
				}
			}
			if tt.feed != "" {
				rows, err := s.ListRows(ctx, RowFilter{Tag: tt.feed})
				must(t, err)
				if got := rowIDs(rows); !reflect.DeepEqual(got, tt.feedIDs) {
					t.Errorf("feed %s = %v, want %v", tt.feed, got, tt.feedIDs)
				}
			}
		})
	}
}

func TestListRowsAndQueue(t *testing.T) {
	ctx := context.Background()
	s, clock := newTestStore(t)
	mustUpsert(t, s, "rag", paper("a", 1), paper("b", 2))
	mustUpsert(t, s, "ml", paper("c", 3))
	must(t, s.SetFavorite(ctx, "c", true))
	must(t, s.SaveSummary(ctx, model.Summary{PaperID: "a", OneLiner: "one a", Source: model.SourcePDF, Tags: []string{"rag", "x"}}))
	must(t, s.AcceptTag(ctx, "rag"))
	must(t, s.SetPDF(ctx, "a", model.FileReady, "/a.pdf", ""))
	must(t, s.SetText(ctx, "a", model.FileReady, "/a.txt", ""))
	must(t, s.SetPDF(ctx, "b", model.FileError, "", "HTTP 404"))
	for _, id := range []string{"a", "b", "c"} {
		_, err := s.EnqueueJob(ctx, id, model.StageDownload, 0)
		must(t, err)
	}
	_, err := s.EnqueueJob(ctx, "b", model.StageSummarize, 0)
	must(t, err)
	clock.Advance(time.Second)
	j, ok, err := s.ClaimNext(ctx, model.StageDownload) // a: newest
	must(t, err)
	if !ok || j.PaperID != "a" {
		t.Fatalf("claimed %+v", j)
	}

	rows, err := s.ListRows(ctx, RowFilter{})
	must(t, err)
	if got := rowIDs(rows); !reflect.DeepEqual(got, []string{"a", "b", "c"}) {
		t.Fatalf("rows = %v", got)
	}
	a, b := rows[0], rows[1]
	if a.OneLiner != "one a" || !a.HasSummary || !reflect.DeepEqual(a.Tags, []string{"rag"}) ||
		a.PDFState != model.FileReady || a.TextState != model.FileReady || !a.DownloadActive {
		t.Errorf("row a = %+v", a)
	}
	if b.HasSummary || b.PDFState != model.FileError || b.SummarizeJob != model.JobPending || b.Tags != nil {
		t.Errorf("row b = %+v", b)
	}
	for _, tc := range []struct {
		f    RowFilter
		want []string
	}{
		{RowFilter{Feed: "rag"}, []string{"a", "b"}},
		{RowFilter{FavoritesOnly: true}, []string{"c"}},
		{RowFilter{SuggestedTag: "x"}, []string{"a"}},
		{RowFilter{Tag: "x"}, nil},
		{RowFilter{IDs: []string{"c", "b"}}, []string{"b", "c"}},
	} {
		rows, err := s.ListRows(ctx, tc.f)
		must(t, err)
		if got := rowIDs(rows); !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%+v: %v, want %v", tc.f, got, tc.want)
		}
	}

	q, err := s.QueueJobs(ctx, "")
	must(t, err)
	var got []string
	for _, j := range q {
		got = append(got, fmt.Sprintf("%s/%s/%s/%d/%d", j.Stage, j.PaperID, j.State, j.Position, j.Queued))
	}
	want := []string{
		"download/a/running/0/2", "download/b/pending/1/2", "download/c/pending/2/2",
		"summarize/b/pending/1/1",
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("queue:\n got %v\nwant %v", got, want)
	}
	if q[0].Title != "Paper a" {
		t.Errorf("title = %q", q[0].Title)
	}
	q, err = s.QueueJobs(ctx, "c")
	must(t, err)
	if len(q) != 1 || q[0].Position != 2 || q[0].Queued != 2 {
		t.Errorf("queue c = %+v", q)
	}
	if s.MaxAttempts() != DefaultRetryPolicy.MaxAttempts {
		t.Error("MaxAttempts")
	}
}

func rowIDs(rows []Row) []string {
	var out []string
	for _, r := range rows {
		out = append(out, r.ID)
	}
	return out
}

// TestListRows10k checks the 10k-papers budget of docs/TUI.md §10.3 loosely
// (the race detector makes it slower, so only a generous bound is enforced).
func TestListRows10k(t *testing.T) {
	if testing.Short() {
		t.Skip("short")
	}
	ctx := context.Background()
	s, _ := newTestStore(t)
	const n = 10000
	papers := make([]model.Paper, n)
	for i := range papers {
		papers[i] = paper(fmt.Sprintf("p%05d", i), i)
	}
	mustUpsert(t, s, "rag", papers...)
	for i := 0; i < n; i += 2 {
		must(t, s.SaveSummary(ctx, model.Summary{PaperID: papers[i].ID, OneLiner: "x", Source: model.SourcePDF,
			Tags: []string{"rag", fmt.Sprintf("t%d", i%50), "eval"}}))
	}
	must(t, s.AcceptTag(ctx, "rag"))
	must(t, s.AcceptTag(ctx, "t0"))
	start := time.Now()
	rows, err := s.ListRows(ctx, RowFilter{})
	must(t, err)
	el := time.Since(start)
	if len(rows) != n {
		t.Fatalf("rows = %d", len(rows))
	}
	if el > 3*time.Second {
		t.Errorf("ListRows(10k) took %v", el)
	}
	t.Logf("ListRows(10k) = %v", el)
	start = time.Now()
	stats, err := s.TagStats(ctx)
	must(t, err)
	t.Logf("TagStats = %v (%d tags)", time.Since(start), len(stats))
}
