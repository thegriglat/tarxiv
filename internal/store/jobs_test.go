package store

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/thegriglat/tarxiv/internal/model"
)

func TestJobsLifecycle(t *testing.T) {
	ctx := context.Background()
	s, clock := newTestStore(t)
	mustUpsert(t, s, "rag", paper("old", 10), paper("new", 1), paper("mid", 5))
	for _, id := range []string{"old", "new", "mid"} {
		added, err := s.EnqueueJob(ctx, id, model.StageDownload, 0)
		if err != nil || !added {
			t.Fatalf("enqueue %s: %v %v", id, added, err)
		}
	}
	if added, err := s.EnqueueJob(ctx, "new", model.StageDownload, 0); err != nil || added {
		t.Fatalf("duplicate enqueue: %v %v", added, err)
	}
	if _, err := s.EnqueueJob(ctx, "new", model.StageFetch, 0); err == nil {
		t.Fatal("fetch is not a job stage")
	}

	// "a" on old paper: it jumps the queue.
	prio, err := s.PrioritizePaper(ctx, "old")
	must(t, err)
	if prio != 1 {
		t.Errorf("prio = %d", prio)
	}
	jobs, err := s.ClaimJobs(ctx, model.StageDownload, 10)
	must(t, err)
	var order []string
	for _, j := range jobs {
		order = append(order, j.PaperID)
		if j.State != model.JobRunning || j.Attempts != 1 {
			t.Errorf("claimed job %+v", j)
		}
	}
	if fmt.Sprint(order) != "[old new mid]" {
		t.Errorf("claim order = %v", order)
	}
	if _, ok, err := s.ClaimNext(ctx, model.StageDownload); ok || err != nil {
		t.Errorf("nothing should be due: %v %v", ok, err)
	}

	byPaper := map[string]model.Job{}
	for _, j := range jobs {
		byPaper[j.PaperID] = j
	}
	must(t, s.CompleteJob(ctx, byPaper["new"].ID))

	// Fail "mid" three times: backoff 30s, 60s, then failed.
	id := byPaper["mid"].ID
	for attempt, wantDelay := range []time.Duration{30 * time.Second, 60 * time.Second} {
		j, err := s.FailJob(ctx, id, "boom")
		must(t, err)
		if j.State != model.JobPending || !j.NextRunAt.Equal(clock.Now().Add(wantDelay)) || j.Error != "boom" {
			t.Fatalf("attempt %d: %+v", attempt+1, j)
		}
		if _, ok, _ := s.ClaimNext(ctx, model.StageDownload); ok {
			t.Fatal("claimed before backoff elapsed")
		}
		clock.Advance(wantDelay)
		j, ok, err := s.ClaimNext(ctx, model.StageDownload)
		if err != nil || !ok || j.ID != id || j.Attempts != attempt+2 {
			t.Fatalf("reclaim: %+v %v %v", j, ok, err)
		}
	}
	j, err := s.FailJob(ctx, id, "final")
	must(t, err)
	if j.State != model.JobFailed || j.Error != "final" {
		t.Fatalf("after max attempts: %+v", j)
	}

	failed, err := s.ListJobs(ctx, JobFilter{States: []model.JobState{model.JobFailed}})
	must(t, err)
	if len(failed) != 1 || failed[0].ID != id {
		t.Errorf("failed jobs = %+v", failed)
	}

	// "r": retry resets attempts.
	must(t, s.RetryJob(ctx, id))
	j, ok, err := s.ClaimNext(ctx, model.StageDownload)
	if err != nil || !ok || j.ID != id || j.Attempts != 1 {
		t.Fatalf("after retry: %+v %v %v", j, ok, err)
	}

	// Crash recovery.
	n, err := s.ResetRunningJobs(ctx)
	must(t, err)
	if n != 2 { // "old" and "mid" are running
		t.Errorf("reset %d jobs", n)
	}

	counts, err := s.JobCounts(ctx)
	must(t, err)
	if counts[model.StageDownload][model.JobPending] != 2 || counts[model.StageDownload][model.JobDone] != 1 {
		t.Errorf("counts = %v", counts)
	}

	// Requeue a done job.
	must(t, s.RequeueJob(ctx, "new", model.StageDownload, 5))
	got, err := s.GetJob(ctx, byPaper["new"].ID)
	must(t, err)
	if got.State != model.JobPending || got.Attempts != 0 || got.Priority != 5 {
		t.Errorf("requeued = %+v", got)
	}

	for name, err := range map[string]error{
		"complete": s.CompleteJob(ctx, 999),
		"retry":    s.RetryJob(ctx, 999),
	} {
		if !errors.Is(err, ErrNotFound) {
			t.Errorf("%s missing job: %v", name, err)
		}
	}
	if _, err := s.FailJob(ctx, 999, "x"); !errors.Is(err, ErrNotFound) {
		t.Errorf("fail missing job: %v", err)
	}
	if _, err := s.GetJob(ctx, 999); !errors.Is(err, ErrNotFound) {
		t.Errorf("get missing job: %v", err)
	}
}

func TestListJobsFilter(t *testing.T) {
	ctx := context.Background()
	s, clock := newTestStore(t)
	mustUpsert(t, s, "rag", paper("a", 1), paper("b", 2))
	for _, st := range []model.Stage{model.StageDownload, model.StageSummarize} {
		for _, id := range []string{"a", "b"} {
			clock.Advance(time.Second)
			_, err := s.EnqueueJob(ctx, id, st, 0)
			must(t, err)
		}
	}
	tests := []struct {
		name string
		f    JobFilter
		want int
	}{
		{"all", JobFilter{}, 4},
		{"paper", JobFilter{PaperID: "a"}, 2},
		{"stage", JobFilter{Stage: model.StageSummarize}, 2},
		{"state", JobFilter{States: []model.JobState{model.JobDone}}, 0},
		{"limit", JobFilter{Limit: 3}, 3},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			jobs, err := s.ListJobs(ctx, tt.f)
			must(t, err)
			if len(jobs) != tt.want {
				t.Errorf("got %d jobs, want %d", len(jobs), tt.want)
			}
		})
	}
	jobs, _ := s.ListJobs(ctx, JobFilter{})
	if jobs[0].PaperID != "b" || jobs[0].Stage != model.StageSummarize {
		t.Errorf("not ordered by updated_at desc: %+v", jobs[0])
	}
}

func TestClaimConcurrent(t *testing.T) {
	ctx := context.Background()
	s, _ := newTestStore(t)
	const nJobs, workers = 60, 6
	var ps []model.Paper
	for i := range nJobs {
		ps = append(ps, paper(fmt.Sprintf("p%03d", i), i))
	}
	mustUpsert(t, s, "rag", ps...)
	for _, p := range ps {
		_, err := s.EnqueueJob(ctx, p.ID, model.StageSummarize, 0)
		must(t, err)
	}

	var (
		mu      sync.Mutex
		claimed = map[int64]int{}
		wg      sync.WaitGroup
		errs    = make(chan error, workers)
	)
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				jobs, err := s.ClaimJobs(ctx, model.StageSummarize, 2)
				if err != nil {
					errs <- err
					return
				}
				if len(jobs) == 0 {
					return
				}
				mu.Lock()
				for _, j := range jobs {
					claimed[j.ID]++
				}
				mu.Unlock()
				for _, j := range jobs {
					if err := s.CompleteJob(ctx, j.ID); err != nil {
						errs <- err
						return
					}
				}
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
	if len(claimed) != nJobs {
		t.Fatalf("claimed %d distinct jobs, want %d", len(claimed), nJobs)
	}
	for id, n := range claimed {
		if n != 1 {
			t.Errorf("job %d claimed %d times", id, n)
		}
	}
}

func TestBackoff(t *testing.T) {
	p := RetryPolicy{MaxAttempts: 10, BaseBackoff: time.Second, MaxBackoff: 5 * time.Second}
	want := []time.Duration{time.Second, 2 * time.Second, 4 * time.Second, 5 * time.Second, 5 * time.Second}
	for i, w := range want {
		if got := p.backoff(i + 1); got != w {
			t.Errorf("backoff(%d) = %v, want %v", i+1, got, w)
		}
	}
}

// TestRequeueJobIdempotent: re-queueing never creates a second pending or
// running job, and a request made while the job runs is not lost.
func TestRequeueJobIdempotent(t *testing.T) {
	ctx := context.Background()
	s, _ := newTestStore(t)
	mustUpsert(t, s, "rag", paper("p", 1))
	st := model.StageSummarize

	// Pending: stays one pending job; the priority only goes up.
	must(t, s.RequeueJob(ctx, "p", st, 5))
	must(t, s.RequeueJob(ctx, "p", st, 2))
	j, err := s.PaperJob(ctx, "p", st)
	must(t, err)
	if j.State != model.JobPending || j.Priority != 5 {
		t.Fatalf("pending job = %+v", j)
	}

	// Running: not reset to pending (no second claim) but marked rerun.
	j, ok, err := s.ClaimNext(ctx, st)
	if err != nil || !ok {
		t.Fatal(ok, err)
	}
	must(t, s.RequeueJob(ctx, "p", st, 0))
	if got, _ := s.PaperJob(ctx, "p", st); got.State != model.JobRunning {
		t.Fatalf("running job reset: %+v", got)
	}
	if _, ok, _ := s.ClaimNext(ctx, st); ok {
		t.Fatal("a running job was claimed twice")
	}
	// The attempt ends: the job runs again instead of being done.
	must(t, s.CompleteJob(ctx, j.ID))
	got, _ := s.PaperJob(ctx, "p", st)
	if got.State != model.JobPending || got.Attempts != 0 {
		t.Fatalf("after complete with rerun: %+v", got)
	}
	j, _, _ = s.ClaimNext(ctx, st)
	must(t, s.CompleteJob(ctx, j.ID))
	if got, _ := s.PaperJob(ctx, "p", st); got.State != model.JobDone {
		t.Fatalf("second complete: %+v", got)
	}

	// A permanent failure of a re-requested attempt also runs again.
	must(t, s.RequeueJob(ctx, "p", st, 0))
	j, _, _ = s.ClaimNext(ctx, st)
	must(t, s.RequeueJob(ctx, "p", st, 0))
	if got, err := s.FailJobNow(ctx, j.ID, "boom"); err != nil || got.State != model.JobPending {
		t.Fatalf("fail now with rerun: %+v %v", got, err)
	}
	j, _, _ = s.ClaimNext(ctx, st)
	if got, err := s.FailJobNow(ctx, j.ID, "boom"); err != nil || got.State != model.JobFailed {
		t.Fatalf("fail now: %+v %v", got, err)
	}
	// Failed and done jobs become pending again.
	must(t, s.RequeueJob(ctx, "p", st, 0))
	if got, _ := s.PaperJob(ctx, "p", st); got.State != model.JobPending || got.Error != "" {
		t.Fatalf("requeue failed: %+v", got)
	}
}

func TestSkipJob(t *testing.T) {
	ctx := context.Background()
	s, clock := newTestStore(t)
	since := clock.Now()
	mustUpsert(t, s, "rag", paper("gone", 1), paper("ok", 2))
	for _, id := range []string{"gone", "ok"} {
		if _, err := s.EnqueueJob(ctx, id, model.StageDownload, 0); err != nil {
			t.Fatal(err)
		}
	}
	jobs, err := s.ClaimJobs(ctx, model.StageDownload, 2)
	must(t, err)
	for _, j := range jobs {
		if j.PaperID == "gone" {
			must(t, s.SkipJob(ctx, j.ID, "pdf: not available: HTTP 404"))
		} else {
			must(t, s.CompleteJob(ctx, j.ID))
		}
	}
	if j, _ := s.PaperJob(ctx, "gone", model.StageDownload); !j.Skipped() || j.Error == "" {
		t.Errorf("skipped job = %+v", j)
	}
	act, err := s.ActivitySince(ctx, since)
	must(t, err)
	if a := act[model.StageDownload]; a.DoneSince != 1 || a.SkippedSince != 1 || a.FailedSince != 0 {
		t.Errorf("activity = %+v", a)
	}
	skipped, err := s.SkippedJobsSince(ctx, since)
	must(t, err)
	failed, err := s.FailedJobsSince(ctx, since)
	must(t, err)
	if len(skipped) != 1 || skipped[0].PaperID != "gone" || len(failed) != 0 {
		t.Errorf("skipped = %+v, failed = %+v", skipped, failed)
	}
}
