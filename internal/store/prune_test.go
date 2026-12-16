package store

import (
	"context"
	"reflect"
	"testing"

	"github.com/thegriglat/tarxiv/internal/model"
)

func TestPrune(t *testing.T) {
	ctx := context.Background()
	s, _ := newTestStore(t)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	up := func(feed string, ps ...model.Paper) {
		t.Helper()
		_, err := s.UpsertPapers(ctx, feed, ps)
		must(err)
	}
	up("keep", paper("1", 1), paper("2", 2))
	up("gone", paper("2", 2), paper("3", 3), paper("4", 4), paper("5", 5))
	up("", paper("6", 6))
	must(s.SetFavorite(ctx, "4", true))
	must(s.SetStatus(ctx, model.StatusLater, "5"))
	must(s.SaveSummary(ctx, model.Summary{PaperID: "3", OneLiner: "zebra", Source: model.SourceAbstract, Tags: []string{"t"}}))
	must(s.UpsertEmbedding(ctx, "3", make([]float32, EmbeddingDim)))
	_, err := s.EnqueueJob(ctx, "3", model.StageDownload, 0)
	must(err)
	must(s.SetPDF(ctx, "3", model.FileReady, "/x/3.pdf", ""))
	must(s.SetFeedState(ctx, model.FeedState{Feed: "gone", LastFetchAt: t0}))

	byFeed, unlinked, err := s.FeedPaperCounts(ctx)
	must(err)
	if !reflect.DeepEqual(byFeed, map[string]int{"keep": 2, "gone": 4}) || unlinked != 1 {
		t.Errorf("counts = %v, %d", byFeed, unlinked)
	}

	out, err := s.PapersOutsideFeeds(ctx, []string{"keep"})
	must(err)
	var ids []string
	for _, p := range out {
		ids = append(ids, p.ID)
	}
	// 2 is also in "keep", 6 is in no feed.
	if !reflect.DeepEqual(ids, []string{"3", "4", "5"}) {
		t.Fatalf("outside = %v", ids)
	}
	if p := out[0]; p.Kept() || p.PDFPath != "/x/3.pdf" || !reflect.DeepEqual(p.Feeds, []string{"gone"}) {
		t.Errorf("3 = %+v", p)
	}
	if !out[1].Kept() || !out[2].Kept() {
		t.Errorf("favourite/later not kept: %+v", out[1:])
	}

	n, err := s.DeletePapers(ctx, []string{"3", "missing"})
	must(err)
	if n != 1 {
		t.Errorf("deleted %d", n)
	}
	if _, err := s.GetPaper(ctx, "3"); err == nil {
		t.Error("paper 3 still there")
	}
	if hits, err := s.SearchFTS(ctx, "zebra", 10); err != nil || len(hits) != 0 {
		t.Errorf("fts hits %v, %v", hits, err)
	}
	if hits, err := s.NearestPapers(ctx, make([]float32, EmbeddingDim), 10); err != nil || len(hits) != 0 {
		t.Errorf("vec hits %v, %v", hits, err)
	}
	if j, err := s.ListJobs(ctx, JobFilter{}); err != nil || len(j) != 0 {
		t.Errorf("jobs %v, %v", j, err)
	}

	gone, err := s.ForgetFeeds(ctx, []string{"keep"})
	must(err)
	if !reflect.DeepEqual(gone, []string{"gone"}) {
		t.Errorf("forgot %v", gone)
	}
	byFeed, unlinked, err = s.FeedPaperCounts(ctx)
	must(err)
	// 4 and 5 lost their only link and count as added by id now.
	if !reflect.DeepEqual(byFeed, map[string]int{"keep": 2}) || unlinked != 3 {
		t.Errorf("counts after = %v, %d", byFeed, unlinked)
	}
	if st, err := s.GetFeedState(ctx, "gone"); err != nil || !st.LastFetchAt.IsZero() {
		t.Errorf("feed state %+v, %v", st, err)
	}
}
