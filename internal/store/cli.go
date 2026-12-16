package store

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"github.com/thegriglat/tarxiv/internal/model"
)

// Queries used by the command line (internal/cli).

// CacheEntry is a paper with the cache state of its files.
type CacheEntry struct {
	PaperID   string
	Published time.Time
	Favorite  bool
	PDFPath   string
	PDFState  model.FileState
	TextPath  string
	TextState model.FileState
	// Busy: the paper has a pending or running job (its files may be in use).
	Busy bool
}

// CacheEntries returns every paper with its file states (FileNone for
// papers without a files row), newest first.
func (s *Store) CacheEntries(ctx context.Context) ([]CacheEntry, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT p.id, p.published_at, p.favorite,
			coalesce(f.pdf_path, ''), coalesce(f.pdf_state, 'none'),
			coalesce(f.text_path, ''), coalesce(f.text_state, 'none'),
			EXISTS (SELECT 1 FROM jobs j WHERE j.paper_id = p.id AND j.state IN ('pending', 'running'))
		FROM papers p LEFT JOIN files f ON f.paper_id = p.id
		ORDER BY p.published_at DESC, p.id DESC`)
	if err != nil {
		return nil, fmt.Errorf("cache entries: %w", err)
	}
	var out []CacheEntry
	err = eachRow(rows, func(r *sql.Rows) error {
		var (
			e         CacheEntry
			published int64
			fav       int
			pdf, text string
		)
		if err := r.Scan(&e.PaperID, &published, &fav, &e.PDFPath, &pdf, &e.TextPath, &text, &e.Busy); err != nil {
			return err
		}
		e.Published, e.Favorite = fromUnix(published), fav == 1
		e.PDFState, e.TextState = model.FileState(pdf), model.FileState(text)
		out = append(out, e)
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("cache entries: %w", err)
	}
	return out, nil
}

// SummarizedPapers returns the ids of papers that have a summary.
func (s *Store) SummarizedPapers(ctx context.Context) ([]string, error) {
	ids, err := s.queryStrings(ctx, `SELECT paper_id FROM summaries ORDER BY paper_id`)
	if err != nil {
		return nil, fmt.Errorf("summarized papers: %w", err)
	}
	return ids, nil
}

// StageActivity is the queue of a job stage plus the jobs that finished
// since a point in time (progress of another process, seen read-only).
type StageActivity struct {
	Queued       int // pending + running
	DoneSince    int // done with their work (skipped jobs excluded)
	SkippedSince int // done without their work (model.Job.Skipped)
	FailedSince  int
}

// ActivitySince returns StageActivity for every job stage.
func (s *Store) ActivitySince(ctx context.Context, since time.Time) (map[model.Stage]StageActivity, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT stage,
			count(*) FILTER (WHERE state IN ('pending', 'running')),
			count(*) FILTER (WHERE state = 'done' AND error = '' AND updated_at >= ?1),
			count(*) FILTER (WHERE state = 'done' AND error <> '' AND updated_at >= ?1),
			count(*) FILTER (WHERE state = 'failed' AND updated_at >= ?1)
		FROM jobs GROUP BY stage`, unix(since))
	if err != nil {
		return nil, fmt.Errorf("activity: %w", err)
	}
	out := make(map[model.Stage]StageActivity)
	err = eachRow(rows, func(r *sql.Rows) error {
		var (
			stage string
			a     StageActivity
		)
		if err := r.Scan(&stage, &a.Queued, &a.DoneSince, &a.SkippedSince, &a.FailedSince); err != nil {
			return err
		}
		out[model.Stage(stage)] = a
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("activity: %w", err)
	}
	return out, nil
}

// PapersChangedSince returns papers whose jobs, files or summary changed
// at or after since (rows to reload while another process works).
func (s *Store) PapersChangedSince(ctx context.Context, since time.Time) ([]string, error) {
	ids, err := s.queryStrings(ctx, `
		SELECT paper_id FROM jobs WHERE updated_at >= ?1
		UNION SELECT paper_id FROM files WHERE updated_at >= ?1
		UNION SELECT paper_id FROM summaries WHERE created_at >= ?1
		UNION SELECT id FROM papers WHERE fetched_at >= ?1`, unix(since))
	if err != nil {
		return nil, fmt.Errorf("changed papers: %w", err)
	}
	return ids, nil
}

// FailedJobsSince returns jobs that became failed at or after since.
func (s *Store) FailedJobsSince(ctx context.Context, since time.Time) ([]model.Job, error) {
	return s.jobsSince(ctx, `state = 'failed'`, since)
}

// SkippedJobsSince returns jobs skipped (model.Job.Skipped) at or after since.
func (s *Store) SkippedJobsSince(ctx context.Context, since time.Time) ([]model.Job, error) {
	return s.jobsSince(ctx, `state = 'done' AND error <> ''`, since)
}

func (s *Store) jobsSince(ctx context.Context, cond string, since time.Time) ([]model.Job, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+jobCols+` FROM jobs
		WHERE `+cond+` AND updated_at >= ? ORDER BY stage, paper_id`, unix(since))
	if err != nil {
		return nil, fmt.Errorf("jobs: %w", err)
	}
	var out []model.Job
	err = eachRow(rows, func(r *sql.Rows) error {
		j, err := scanJob(r)
		if err != nil {
			return err
		}
		out = append(out, j)
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("jobs: %w", err)
	}
	return out, nil
}
