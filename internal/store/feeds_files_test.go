package store

import (
	"context"
	"testing"
	"time"

	"github.com/thegriglat/tarxiv/internal/model"
)

func TestFeedState(t *testing.T) {
	ctx := context.Background()
	s, _ := newTestStore(t)
	st, err := s.GetFeedState(ctx, "rag")
	must(t, err)
	if st.Feed != "rag" || !st.LastFetchAt.IsZero() {
		t.Fatalf("fresh state = %+v", st)
	}
	want := model.FeedState{Feed: "rag", LastFetchAt: t0, LastSubmittedAt: t0.Add(-time.Hour)}
	must(t, s.SetFeedState(ctx, want))
	want.LastFetchAt = t0.Add(time.Hour)
	must(t, s.SetFeedState(ctx, want))
	got, err := s.GetFeedState(ctx, "rag")
	must(t, err)
	if !got.LastFetchAt.Equal(want.LastFetchAt) || !got.LastSubmittedAt.Equal(want.LastSubmittedAt) {
		t.Errorf("got %+v, want %+v", got, want)
	}
}

func TestFiles(t *testing.T) {
	ctx := context.Background()
	s, _ := newTestStore(t)
	mustUpsert(t, s, "rag", paper("a", 1))

	f, err := s.GetFiles(ctx, "a")
	must(t, err)
	if f.PDFState != model.FileNone || f.TextState != model.FileNone {
		t.Fatalf("fresh files = %+v", f)
	}
	must(t, s.SetPDF(ctx, "a", model.FileDownloading, "", ""))
	must(t, s.SetPDF(ctx, "a", model.FileReady, "/c/a.pdf", ""))
	must(t, s.SetText(ctx, "a", model.FileError, "", "pdftotext: exit 1"))
	f, err = s.GetFiles(ctx, "a")
	must(t, err)
	want := model.Files{PaperID: "a", PDFPath: "/c/a.pdf", PDFState: model.FileReady,
		TextState: model.FileError, TextError: "pdftotext: exit 1", UpdatedAt: t0}
	if f != want {
		t.Errorf("got %+v\nwant %+v", f, want)
	}
	if err := s.SetPDF(ctx, "a", "weird", "", ""); err == nil {
		t.Error("invalid state accepted")
	}
	if err := s.SetPDF(ctx, "missing", model.FileReady, "", ""); err == nil {
		t.Error("foreign key not enforced")
	}
}
