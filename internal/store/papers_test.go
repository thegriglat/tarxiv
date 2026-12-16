package store

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"github.com/thegriglat/tarxiv/internal/model"
)

func TestUpsertPapers(t *testing.T) {
	ctx := context.Background()
	s, _ := newTestStore(t)

	added := mustUpsert(t, s, "rag", paper("2412.00001", 1), paper("2412.00002", 2))
	if !reflect.DeepEqual(added, []string{"2412.00001", "2412.00002"}) {
		t.Fatalf("added = %v", added)
	}
	if err := s.SetStatus(ctx, model.StatusSeen, "2412.00001"); err != nil {
		t.Fatal(err)
	}
	if err := s.SetFavorite(ctx, "2412.00001", true); err != nil {
		t.Fatal(err)
	}

	// Same paper from another feed, new version: one row, metadata updated, status kept.
	p := paper("2412.00001", 1)
	p.Version, p.Title = 2, "Updated title"
	added = mustUpsert(t, s, "ml", p, paper("2412.00003", 3))
	if !reflect.DeepEqual(added, []string{"2412.00003"}) {
		t.Fatalf("added = %v", added)
	}
	got, err := s.GetPaper(ctx, "2412.00001")
	if err != nil {
		t.Fatal(err)
	}
	if got.Version != 2 || got.Title != "Updated title" || got.Status != model.StatusSeen || !got.Favorite {
		t.Errorf("got %+v", got)
	}
	if !got.Published.Equal(p.Published) || !reflect.DeepEqual(got.Authors, p.Authors) || !reflect.DeepEqual(got.Cats, p.Cats) {
		t.Errorf("round trip mismatch: %+v", got)
	}
	if got.FetchedAt.IsZero() {
		t.Error("FetchedAt not defaulted")
	}

	// Older version must not downgrade.
	old := paper("2412.00001", 1)
	mustUpsert(t, s, "", old)
	if got, _ := s.GetPaper(ctx, "2412.00001"); got.Version != 2 {
		t.Errorf("version downgraded to %d", got.Version)
	}

	if _, err := s.GetPaper(ctx, "nope"); !errors.Is(err, ErrNotFound) {
		t.Errorf("GetPaper missing: %v", err)
	}
	if _, err := s.UpsertPapers(ctx, "x", []model.Paper{{}}); err == nil {
		t.Error("empty id accepted")
	}
}

func TestListPapers(t *testing.T) {
	ctx := context.Background()
	s, _ := newTestStore(t)
	mustUpsert(t, s, "rag", paper("a", 1), paper("b", 3))
	mustUpsert(t, s, "ml", paper("b", 3), paper("c", 2), paper("d", 4))
	must(t, s.SetStatus(ctx, model.StatusSeen, "c"))
	must(t, s.SetStatus(ctx, model.StatusLater, "d"))
	must(t, s.SetFavorite(ctx, "b", true))
	must(t, s.SaveSummary(ctx, model.Summary{PaperID: "a", OneLiner: "one", Source: model.SourcePDF, Tags: []string{"rag", "eval"}}))
	must(t, s.SaveSummary(ctx, model.Summary{PaperID: "b", OneLiner: "two", Source: model.SourceAbstract, Tags: []string{"retrieval-aug"}}))
	must(t, s.AcceptTag(ctx, "rag"))
	must(t, s.AliasTag(ctx, "retrieval-aug", "rag"))
	must(t, s.SetPDF(ctx, "a", model.FileReady, "/x.pdf", ""))
	_, err := s.EnqueueJob(ctx, "c", model.StageSummarize, 0)
	must(t, err)

	tests := []struct {
		name string
		f    PaperFilter
		want []string
	}{
		{"all by date desc", PaperFilter{}, []string{"a", "c", "b", "d"}},
		{"feed", PaperFilter{Feed: "ml"}, []string{"c", "b", "d"}},
		{"hide seen", PaperFilter{HideSeen: true}, []string{"a", "b", "d"}},
		{"favorites", PaperFilter{FavoritesOnly: true}, []string{"b"}},
		{"tag incl alias", PaperFilter{Tag: "rag"}, []string{"a", "b"}},
		{"pending tag is not a filter", PaperFilter{Tag: "eval"}, nil},
		{"ids", PaperFilter{IDs: []string{"d", "a"}}, []string{"a", "d"}},
		{"empty ids", PaperFilter{IDs: []string{}}, nil},
		{"limit offset", PaperFilter{Limit: 2, Offset: 1}, []string{"c", "b"}},
		{"combined", PaperFilter{Feed: "ml", HideSeen: true, FavoritesOnly: true}, []string{"b"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			items, err := s.ListPapers(ctx, tt.f)
			if err != nil {
				t.Fatal(err)
			}
			if got := ids(items); !reflect.DeepEqual(got, tt.want) && !(len(got) == 0 && len(tt.want) == 0) {
				t.Errorf("got %v, want %v", got, tt.want)
			}
		})
	}

	items, err := s.ListPapers(ctx, PaperFilter{IDs: []string{"a", "b", "c"}})
	must(t, err)
	byID := map[string]model.PaperItem{}
	for _, it := range items {
		byID[it.ID] = it
	}
	if a := byID["a"]; a.OneLiner != "one" || a.PDFState != model.FileReady || !reflect.DeepEqual(a.Tags, []string{"rag"}) || a.Analysis != "" {
		t.Errorf("a = %+v", a)
	}
	if b := byID["b"]; !reflect.DeepEqual(b.Tags, []string{"rag"}) || b.PDFState != model.FileNone {
		t.Errorf("b = %+v", b)
	}
	if c := byID["c"]; c.Analysis != model.JobPending || c.OneLiner != "" || c.Tags != nil {
		t.Errorf("c = %+v", c)
	}
}

func TestCountPapersAndStatus(t *testing.T) {
	ctx := context.Background()
	s, _ := newTestStore(t)
	mustUpsert(t, s, "rag", paper("a", 1), paper("b", 2), paper("c", 3))
	must(t, s.SetStatus(ctx, model.StatusSeen, "a", "b"))

	c, err := s.CountPapers(ctx, PaperFilter{Feed: "rag"})
	must(t, err)
	if c != (model.PaperCounts{Total: 3, New: 1}) {
		t.Errorf("counts = %+v", c)
	}
	c, err = s.CountPapers(ctx, PaperFilter{Feed: "none"})
	must(t, err)
	if c != (model.PaperCounts{}) {
		t.Errorf("empty counts = %+v", c)
	}

	tests := []struct {
		name   string
		status model.Status
		ids    []string
		err    error
		anyErr bool
	}{
		{"invalid status", "bogus", []string{"a"}, nil, true},
		{"missing paper", model.StatusSeen, []string{"zzz"}, ErrNotFound, true},
		{"no ids is a no-op", model.StatusSeen, nil, nil, false},
		{"ok", model.StatusNew, []string{"a"}, nil, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := s.SetStatus(ctx, tt.status, tt.ids...)
			if (err != nil) != tt.anyErr || (tt.err != nil && !errors.Is(err, tt.err)) {
				t.Errorf("err = %v", err)
			}
		})
	}
	if err := s.SetFavorite(ctx, "zzz", true); !errors.Is(err, ErrNotFound) {
		t.Errorf("SetFavorite missing: %v", err)
	}
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
