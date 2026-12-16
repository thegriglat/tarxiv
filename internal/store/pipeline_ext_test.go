package store

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/thegriglat/tarxiv/internal/model"
)

func TestStageQueueAndRelease(t *testing.T) {
	s, clock := newTestStore(t)
	ctx := context.Background()
	mustUpsert(t, s, "f", paper("a", 1), paper("b", 2), paper("c", 3))
	for _, id := range []string{"a", "b", "c"} {
		if _, err := s.EnqueueJob(ctx, id, model.StageDownload, 0); err != nil {
			t.Fatal(err)
		}
	}
	q, err := s.StageQueue(ctx, model.StageDownload)
	if err != nil || q != (QueueStats{Pending: 3, Due: 3}) || q.Active() != 3 {
		t.Fatalf("queue = %+v, %v", q, err)
	}

	jobs, err := s.ClaimJobs(ctx, model.StageDownload, 2)
	if err != nil || len(jobs) != 2 {
		t.Fatalf("claim: %v %v", jobs, err)
	}
	// One fails with backoff, one is released for later without spending an attempt.
	if _, err := s.FailJob(ctx, jobs[0].ID, "boom"); err != nil {
		t.Fatal(err)
	}
	later := t0.Add(10 * time.Minute)
	if err := s.ReleaseJob(ctx, jobs[1].ID, later); err != nil {
		t.Fatal(err)
	}
	if err := s.ReleaseJob(ctx, jobs[1].ID, later); !errors.Is(err, ErrNotFound) {
		t.Errorf("second release: %v, want ErrNotFound", err)
	}
	j, _ := s.GetJob(ctx, jobs[1].ID)
	if j.State != model.JobPending || j.Attempts != 0 || !j.NextRunAt.Equal(later) {
		t.Errorf("released job = %+v", j)
	}

	q, _ = s.StageQueue(ctx, model.StageDownload)
	want := QueueStats{Pending: 3, Due: 1, NextRunAt: t0.Add(DefaultRetryPolicy.BaseBackoff)}
	if q != want {
		t.Errorf("queue = %+v, want %+v", q, want)
	}
	clock.Advance(time.Hour)
	if q, _ = s.StageQueue(ctx, model.StageDownload); q.Due != 3 || !q.NextRunAt.IsZero() {
		t.Errorf("after an hour: %+v", q)
	}
	if _, err := s.StageQueue(ctx, model.StageFetch); err == nil {
		t.Error("fetch is not a job stage")
	}
}

func TestFailJobNowAndPaperJob(t *testing.T) {
	s, _ := newTestStore(t)
	ctx := context.Background()
	mustUpsert(t, s, "f", paper("a", 1))
	if _, err := s.PaperJob(ctx, "a", model.StageDownload); !errors.Is(err, ErrNotFound) {
		t.Errorf("err = %v", err)
	}
	_, _ = s.EnqueueJob(ctx, "a", model.StageDownload, 0)
	job, _, _ := s.ClaimNext(ctx, model.StageDownload)
	j, err := s.FailJobNow(ctx, job.ID, "HTTP 404")
	if err != nil || j.State != model.JobFailed || j.Error != "HTTP 404" {
		t.Fatalf("FailJobNow = %+v, %v", j, err)
	}
	got, err := s.PaperJob(ctx, "a", model.StageDownload)
	if err != nil || got.ID != job.ID || got.State != model.JobFailed {
		t.Errorf("PaperJob = %+v, %v", got, err)
	}
	if _, err := s.FailJobNow(ctx, 999, "x"); !errors.Is(err, ErrNotFound) {
		t.Errorf("missing job: %v", err)
	}
}

func TestResetBusyFilesAndPapersWithoutJobs(t *testing.T) {
	s, _ := newTestStore(t)
	ctx := context.Background()
	mustUpsert(t, s, "f", paper("a", 1), paper("b", 2), paper("c", 3))
	_ = s.SetPDF(ctx, "a", model.FileDownloading, "/a.pdf", "")
	_ = s.SetText(ctx, "a", model.FileDownloading, "/a.txt", "")
	_ = s.SetPDF(ctx, "b", model.FileReady, "/b.pdf", "")
	n, err := s.ResetBusyFiles(ctx)
	if err != nil || n != 2 {
		t.Fatalf("ResetBusyFiles = %d, %v", n, err)
	}
	if f, _ := s.GetFiles(ctx, "a"); f.PDFState != model.FileNone || f.TextState != model.FileNone || f.PDFPath != "/a.pdf" {
		t.Errorf("a files = %+v", f)
	}
	if f, _ := s.GetFiles(ctx, "b"); f.PDFState != model.FileReady {
		t.Errorf("b files = %+v", f)
	}

	_, _ = s.EnqueueJob(ctx, "b", model.StageDownload, 0)
	ids, err := s.PapersWithoutJobs(ctx)
	if err != nil || len(ids) != 2 || ids[0] != "a" || ids[1] != "c" {
		t.Errorf("PapersWithoutJobs = %v, %v", ids, err)
	}
}
