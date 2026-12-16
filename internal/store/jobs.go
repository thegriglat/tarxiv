package store

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"

	"github.com/thegriglat/tarxiv/internal/model"
)

const jobCols = `id, paper_id, stage, state, priority, attempts, next_run_at, error, created_at, updated_at`

func scanJob(r scanner) (model.Job, error) {
	var (
		j                     model.Job
		stage, state          string
		next, created, update int64
	)
	if err := r.Scan(&j.ID, &j.PaperID, &stage, &state, &j.Priority, &j.Attempts, &next, &j.Error, &created, &update); err != nil {
		return j, err
	}
	j.Stage, j.State = model.Stage(stage), model.JobState(state)
	j.NextRunAt, j.CreatedAt, j.UpdatedAt = fromUnix(next), fromUnix(created), fromUnix(update)
	return j, nil
}

func checkJobStage(stage model.Stage) error {
	if !stage.IsJob() {
		return fmt.Errorf("stage %q is not a job stage", stage)
	}
	return nil
}

// EnqueueJob adds a pending job unless a job for (paperID, stage) already
// exists in any state. It reports whether a job was added.
func (s *Store) EnqueueJob(ctx context.Context, paperID string, stage model.Stage, priority int) (bool, error) {
	if err := checkJobStage(stage); err != nil {
		return false, err
	}
	now := unix(s.now())
	res, err := s.db.ExecContext(ctx, `
		INSERT INTO jobs (paper_id, stage, priority, next_run_at, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT (paper_id, stage) DO NOTHING`, paperID, string(stage), priority, now, now, now)
	if err != nil {
		return false, fmt.Errorf("enqueue %s %s: %w", stage, paperID, err)
	}
	n, _ := res.RowsAffected()
	return n == 1, nil
}

// RequeueJob makes sure (paperID, stage) runs (again) after now, with
// fresh attempts, creating the job if needed (e.g. re-summarize after a
// prompt change). It is idempotent: a pending job stays a single pending job
// (its priority is only raised); a running job is not touched but marked
// rerun, so it goes back to pending when the current attempt ends instead of
// running twice at the same time.
func (s *Store) RequeueJob(ctx context.Context, paperID string, stage model.Stage, priority int) error {
	if err := checkJobStage(stage); err != nil {
		return err
	}
	now := unix(s.now())
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO jobs (paper_id, stage, priority, next_run_at, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT (paper_id, stage) DO UPDATE SET
			rerun = CASE WHEN jobs.state = 'running' THEN 1 ELSE 0 END,
			state = CASE WHEN jobs.state = 'running' THEN 'running' ELSE 'pending' END,
			attempts = CASE WHEN jobs.state = 'running' THEN jobs.attempts ELSE 0 END,
			error = CASE WHEN jobs.state = 'running' THEN jobs.error ELSE '' END,
			priority = max(jobs.priority, excluded.priority),
			next_run_at = CASE WHEN jobs.state = 'pending' THEN min(jobs.next_run_at, excluded.next_run_at)
				ELSE excluded.next_run_at END,
			updated_at = excluded.updated_at`,
		paperID, string(stage), priority, now, now, now)
	if err != nil {
		return fmt.Errorf("requeue %s %s: %w", stage, paperID, err)
	}
	return nil
}

// rerunPending is the SET clause that ends a running attempt of a job
// marked rerun: back to pending with fresh attempts, due now (?1 = now).
const rerunPending = `state = 'pending', attempts = 0, error = '', next_run_at = ?1, rerun = 0`

// ClaimJobs atomically moves up to n due pending jobs of a stage to running
// and returns them in execution order: priority, then newest paper first.
// Each job is returned to exactly one caller, even across goroutines.
func (s *Store) ClaimJobs(ctx context.Context, stage model.Stage, n int) ([]model.Job, error) {
	if err := checkJobStage(stage); err != nil {
		return nil, err
	}
	if n <= 0 {
		return nil, nil
	}
	now := unix(s.now())
	var jobs []model.Job
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `
			UPDATE jobs SET state = 'running', attempts = attempts + 1, updated_at = ?
			WHERE id IN (
				SELECT j.id FROM jobs j JOIN papers p ON p.id = j.paper_id
				WHERE j.stage = ? AND j.state = 'pending' AND j.next_run_at <= ?
				ORDER BY j.priority DESC, p.published_at DESC, j.id LIMIT ?)
			RETURNING `+jobCols, now, string(stage), now, n)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			j, err := scanJob(rows)
			if err != nil {
				return err
			}
			jobs = append(jobs, j)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, fmt.Errorf("claim %s: %w", stage, err)
	}
	if len(jobs) > 1 {
		if err := s.sortClaimed(ctx, jobs); err != nil {
			return nil, err
		}
	}
	return jobs, nil
}

// sortClaimed restores execution order, which RETURNING does not guarantee.
func (s *Store) sortClaimed(ctx context.Context, jobs []model.Job) error {
	ids := make([]string, len(jobs))
	byID := make(map[string]model.Job, len(jobs))
	for i, j := range jobs {
		ids[i] = fmt.Sprint(j.ID)
		byID[ids[i]] = j
	}
	order, err := s.queryStrings(ctx, `
		SELECT j.id FROM jobs j JOIN papers p ON p.id = j.paper_id
		WHERE j.id IN (SELECT value FROM json_each(?))
		ORDER BY j.priority DESC, p.published_at DESC, j.id`, "["+strings.Join(ids, ",")+"]")
	if err != nil {
		return fmt.Errorf("claim order: %w", err)
	}
	for i, id := range order {
		jobs[i] = byID[id]
	}
	return nil
}

// ClaimNext claims a single job; ok is false when nothing is due.
func (s *Store) ClaimNext(ctx context.Context, stage model.Stage) (job model.Job, ok bool, err error) {
	jobs, err := s.ClaimJobs(ctx, stage, 1)
	if err != nil || len(jobs) == 0 {
		return model.Job{}, false, err
	}
	return jobs[0], true, nil
}

// CompleteJob marks a job done, or pending again if it was re-queued while
// running (RequeueJob).
func (s *Store) CompleteJob(ctx context.Context, id int64) error {
	return s.finishJob(ctx, id, `state = 'done', error = ''`)
}

// SkipJob marks a job done without its work: the reason is kept in error
// (model.Job.Skipped). Used for permanent, expected outcomes such as a
// paper without a PDF; a skipped job is not a failure.
func (s *Store) SkipJob(ctx context.Context, id int64, reason string) error {
	if reason == "" {
		reason = "skipped"
	}
	return s.finishJob(ctx, id, `state = 'done', error = ?3`, reason)
}

// finishJob applies set to job id, unless the job is marked rerun: then it
// becomes pending again. ?1 is now, ?2 the id, ?3… the extra args.
func (s *Store) finishJob(ctx context.Context, id int64, set string, args ...any) error {
	now := unix(s.now())
	q := `UPDATE jobs SET ` + set + `, updated_at = ?1 WHERE id = ?2 AND rerun = 0`
	res, err := s.db.ExecContext(ctx, q, append([]any{now, id}, args...)...)
	if err != nil {
		return fmt.Errorf("update job %d: %w", id, err)
	}
	if n, _ := res.RowsAffected(); n == 1 {
		return nil
	}
	res, err = s.db.ExecContext(ctx, `UPDATE jobs SET `+rerunPending+`, updated_at = ?1 WHERE id = ?2`, now, id)
	if err != nil {
		return fmt.Errorf("update job %d: %w", id, err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("job %d: %w", id, ErrNotFound)
	}
	return nil
}

// FailJob records a failure. The job is retried with exponential backoff
// until RetryPolicy.MaxAttempts claims were made, then becomes failed.
// It returns the updated job.
func (s *Store) FailJob(ctx context.Context, id int64, errMsg string) (model.Job, error) {
	var job model.Job
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		var attempts, rerun int
		if err := tx.QueryRowContext(ctx, `SELECT attempts, rerun FROM jobs WHERE id = ?`, id).Scan(&attempts, &rerun); err != nil {
			if isNoRows(err) {
				return ErrNotFound
			}
			return err
		}
		now := s.now()
		state, next := model.JobFailed, now
		switch {
		case rerun != 0: // re-queued while running: a fresh start
			state, attempts = model.JobPending, 0
		case attempts < s.retry.MaxAttempts:
			state, next = model.JobPending, now.Add(s.retry.backoff(attempts))
		}
		row := tx.QueryRowContext(ctx, `
			UPDATE jobs SET state = ?, error = ?, next_run_at = ?, attempts = ?, rerun = 0, updated_at = ? WHERE id = ?
			RETURNING `+jobCols, string(state), errMsg, unix(next), attempts, unix(now), id)
		var err error
		job, err = scanJob(row)
		return err
	})
	if err != nil {
		return job, fmt.Errorf("fail job %d: %w", id, err)
	}
	return job, nil
}

// backoff returns the delay after the given number of failed attempts.
func (p RetryPolicy) backoff(attempts int) time.Duration {
	d := p.BaseBackoff
	for i := 1; i < attempts && d < p.MaxBackoff; i++ {
		d *= 2
	}
	return min(d, p.MaxBackoff)
}

// RetryJob makes a job pending now with attempts reset (key "r").
func (s *Store) RetryJob(ctx context.Context, id int64) error {
	return s.updateJob(ctx, id, `state = 'pending', attempts = 0, error = '', next_run_at = ?1`)
}

// PrioritizePaper moves the paper's unfinished jobs to the head of their
// queues (key "a") and returns the priority used; the pipeline should
// enqueue the paper's next stages with the same priority.
func (s *Store) PrioritizePaper(ctx context.Context, paperID string) (int, error) {
	var prio int
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		if err := tx.QueryRowContext(ctx, `SELECT coalesce(max(priority), 0) + 1 FROM jobs`).Scan(&prio); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `
			UPDATE jobs SET priority = ?, next_run_at = min(next_run_at, ?), updated_at = ?
			WHERE paper_id = ? AND state IN ('pending', 'running')`, prio, unix(s.now()), unix(s.now()), paperID)
		return err
	})
	if err != nil {
		return 0, fmt.Errorf("prioritize %s: %w", paperID, err)
	}
	return prio, nil
}

// ResetRunningJobs returns jobs left running by a previous process to
// pending. Call it once at startup, before workers start.
func (s *Store) ResetRunningJobs(ctx context.Context) (int, error) {
	res, err := s.db.ExecContext(ctx, `UPDATE jobs SET state = 'pending', rerun = 0, updated_at = ? WHERE state = 'running'`, unix(s.now()))
	if err != nil {
		return 0, fmt.Errorf("reset running jobs: %w", err)
	}
	n, _ := res.RowsAffected()
	return int(n), nil
}

func (s *Store) updateJob(ctx context.Context, id int64, set string) error {
	now := unix(s.now())
	res, err := s.db.ExecContext(ctx, `UPDATE jobs SET `+set+`, updated_at = ?1 WHERE id = ?2`, now, id)
	if err != nil {
		return fmt.Errorf("update job %d: %w", id, err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("job %d: %w", id, ErrNotFound)
	}
	return nil
}

// GetJob returns a job by id or ErrNotFound.
func (s *Store) GetJob(ctx context.Context, id int64) (model.Job, error) {
	j, err := scanJob(s.db.QueryRowContext(ctx, `SELECT `+jobCols+` FROM jobs WHERE id = ?`, id))
	if isNoRows(err) {
		return j, fmt.Errorf("job %d: %w", id, ErrNotFound)
	}
	return j, err
}

// JobFilter selects jobs for ListJobs. Zero value = all jobs.
type JobFilter struct {
	PaperID string
	Stage   model.Stage
	States  []model.JobState
	Limit   int // 0 = no limit
}

// ListJobs returns jobs, most recently updated first (view p).
func (s *Store) ListJobs(ctx context.Context, f JobFilter) ([]model.Job, error) {
	var (
		conds []string
		args  []any
	)
	if f.PaperID != "" {
		conds, args = append(conds, "paper_id = ?"), append(args, f.PaperID)
	}
	if f.Stage != "" {
		conds, args = append(conds, "stage = ?"), append(args, string(f.Stage))
	}
	if len(f.States) > 0 {
		states := make([]string, len(f.States))
		for i, st := range f.States {
			states[i] = string(st)
		}
		conds, args = append(conds, "state IN (SELECT value FROM json_each(?))"), append(args, jsonStrings(states))
	}
	q := `SELECT ` + jobCols + ` FROM jobs`
	if len(conds) > 0 {
		q += " WHERE " + strings.Join(conds, " AND ")
	}
	q += " ORDER BY updated_at DESC, id DESC"
	if f.Limit > 0 {
		q, args = q+" LIMIT ?", append(args, f.Limit)
	}
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, fmt.Errorf("list jobs: %w", err)
	}
	defer rows.Close()
	var jobs []model.Job
	for rows.Next() {
		j, err := scanJob(rows)
		if err != nil {
			return nil, fmt.Errorf("list jobs: %w", err)
		}
		jobs = append(jobs, j)
	}
	return jobs, rows.Err()
}

// JobCounts returns the number of jobs per stage and state.
func (s *Store) JobCounts(ctx context.Context) (map[model.Stage]map[model.JobState]int, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT stage, state, count(*) FROM jobs GROUP BY stage, state`)
	if err != nil {
		return nil, fmt.Errorf("job counts: %w", err)
	}
	defer rows.Close()
	out := make(map[model.Stage]map[model.JobState]int)
	for rows.Next() {
		var stage, state string
		var n int
		if err := rows.Scan(&stage, &state, &n); err != nil {
			return nil, fmt.Errorf("job counts: %w", err)
		}
		if out[model.Stage(stage)] == nil {
			out[model.Stage(stage)] = make(map[model.JobState]int)
		}
		out[model.Stage(stage)][model.JobState(state)] = n
	}
	return out, rows.Err()
}
