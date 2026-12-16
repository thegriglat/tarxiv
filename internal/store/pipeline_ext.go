package store

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"github.com/thegriglat/tarxiv/internal/model"
)

// Queue helpers used by internal/pipeline (wave-B addition).

// QueueStats describes the jobs queue of one stage.
type QueueStats struct {
	Pending   int       // pending jobs, including those waiting for a retry
	Due       int       // pending jobs that can be claimed now
	Running   int       // claimed jobs
	NextRunAt time.Time // earliest next_run_at of pending jobs that are not due yet; zero if none
}

// Active is the number of unfinished jobs (pending + running).
func (q QueueStats) Active() int { return q.Pending + q.Running }

// StageQueue returns queue statistics for a job stage.
func (s *Store) StageQueue(ctx context.Context, stage model.Stage) (QueueStats, error) {
	if err := checkJobStage(stage); err != nil {
		return QueueStats{}, err
	}
	now := unix(s.now())
	var (
		q    QueueStats
		next int64
	)
	err := s.db.QueryRowContext(ctx, `
		SELECT count(*) FILTER (WHERE state = 'pending'),
			count(*) FILTER (WHERE state = 'pending' AND next_run_at <= ?1),
			count(*) FILTER (WHERE state = 'running'),
			coalesce(min(next_run_at) FILTER (WHERE state = 'pending' AND next_run_at > ?1), 0)
		FROM jobs WHERE stage = ?2`, now, string(stage)).Scan(&q.Pending, &q.Due, &q.Running, &next)
	if err != nil {
		return q, fmt.Errorf("queue %s: %w", stage, err)
	}
	q.NextRunAt = fromUnix(next)
	return q, nil
}

// ReleaseJob returns a running job to pending without spending an attempt
// (the claim is undone), to run again not before notBefore. Used on
// shutdown and when a dependency is offline.
func (s *Store) ReleaseJob(ctx context.Context, id int64, notBefore time.Time) error {
	now := unix(s.now())
	res, err := s.db.ExecContext(ctx, `
		UPDATE jobs SET state = 'pending', attempts = CASE WHEN rerun = 0 THEN max(attempts - 1, 0) ELSE 0 END,
			rerun = 0, next_run_at = ?, updated_at = ?
		WHERE id = ? AND state = 'running'`, max(unix(notBefore), now), now, id)
	if err != nil {
		return fmt.Errorf("release job %d: %w", id, err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("release job %d: %w", id, ErrNotFound)
	}
	return nil
}

// FailJobNow marks a job failed without further retries (permanent errors
// such as a broken PDF) and returns it. A job re-queued while running
// (RequeueJob) becomes pending with fresh attempts instead.
func (s *Store) FailJobNow(ctx context.Context, id int64, errMsg string) (model.Job, error) {
	now := unix(s.now())
	j, err := scanJob(s.db.QueryRowContext(ctx, `
		UPDATE jobs SET state = CASE WHEN rerun = 0 THEN 'failed' ELSE 'pending' END,
			attempts = CASE WHEN rerun = 0 THEN attempts ELSE 0 END,
			next_run_at = CASE WHEN rerun = 0 THEN next_run_at ELSE ?2 END,
			rerun = 0, error = ?1, updated_at = ?2 WHERE id = ?3
		RETURNING `+jobCols, errMsg, now, id))
	if isNoRows(err) {
		return j, fmt.Errorf("fail job %d: %w", id, ErrNotFound)
	}
	if err != nil {
		return j, fmt.Errorf("fail job %d: %w", id, err)
	}
	return j, nil
}

// PaperJob returns the job of a paper for a stage or ErrNotFound.
func (s *Store) PaperJob(ctx context.Context, paperID string, stage model.Stage) (model.Job, error) {
	j, err := scanJob(s.db.QueryRowContext(ctx, `SELECT `+jobCols+` FROM jobs WHERE paper_id = ? AND stage = ?`,
		paperID, string(stage)))
	if isNoRows(err) {
		return j, fmt.Errorf("job %s %s: %w", stage, paperID, ErrNotFound)
	}
	return j, err
}

// ResetBusyFiles turns file states left "downloading" by a previous process
// back to "none". Call it at startup together with ResetRunningJobs.
func (s *Store) ResetBusyFiles(ctx context.Context) (int, error) {
	var n int
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		for _, kind := range []string{"pdf", "text"} {
			res, err := tx.ExecContext(ctx, fmt.Sprintf(
				`UPDATE files SET %[1]s_state = 'none', updated_at = ? WHERE %[1]s_state = 'downloading'`, kind),
				unix(s.now()))
			if err != nil {
				return err
			}
			k, _ := res.RowsAffected()
			n += int(k)
		}
		return nil
	})
	if err != nil {
		return 0, fmt.Errorf("reset busy files: %w", err)
	}
	return n, nil
}

// PapersWithoutJobs returns library papers that never got a job (e.g. the
// process died between storing a paper and queueing it), newest first.
func (s *Store) PapersWithoutJobs(ctx context.Context) ([]string, error) {
	ids, err := s.queryStrings(ctx, `
		SELECT p.id FROM papers p WHERE NOT EXISTS (SELECT 1 FROM jobs j WHERE j.paper_id = p.id)
		ORDER BY p.published_at DESC, p.id DESC`)
	if err != nil {
		return nil, fmt.Errorf("papers without jobs: %w", err)
	}
	return ids, nil
}
