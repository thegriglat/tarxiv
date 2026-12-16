package store

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"

	"github.com/thegriglat/tarxiv/internal/model"
)

// RowFilter selects papers for ListRows. Zero value = all papers.
type RowFilter struct {
	Feed          string   // arXiv feed name (feed_papers)
	Tag           string   // accepted tag or alias; matches the canonical tag (tag feeds)
	SuggestedTag  string   // raw suggested tag, any decision state
	FavoritesOnly bool     // pseudo-feed "favorites"
	IDs           []string // restrict to these ids; nil = no restriction
}

// Row is a lightweight list row: no authors or abstract, plus the raw
// facts (files, jobs, summary) from which list states are derived.
type Row struct {
	ID         string
	Version    int
	Published  time.Time
	Status     model.Status
	Favorite   bool
	PrimaryCat string
	Title      string
	OneLiner   string // empty without a summary
	Topic      string // summary "Topic"; empty without a v2 summary
	Kind       string // summary "Kind" (model.Kinds); empty without a v2 summary
	Level      int    // summary "Level" 1–5; 0 without a v2 summary
	HasSummary bool
	Tags       []string // accepted, aliases resolved, sorted

	PDFState  model.FileState
	TextState model.FileState
	// SummarizeJob is the state of an unfinished (pending, running, failed)
	// summarize job; "" if there is none or it is done.
	SummarizeJob model.JobState
	// DownloadActive / ExtractActive: a download / extract job is pending or running.
	DownloadActive bool
	ExtractActive  bool
}

func (f RowFilter) where() (string, []any) {
	var (
		conds []string
		args  []any
	)
	if f.Feed != "" {
		conds = append(conds, `EXISTS (SELECT 1 FROM feed_papers fp WHERE fp.paper_id = p.id AND fp.feed = ?)`)
		args = append(args, f.Feed)
	}
	if f.Tag != "" {
		conds = append(conds, `EXISTS (SELECT 1 FROM tag_suggestions ts JOIN tags t ON t.name = ts.tag AND t.state = 'accepted'
			WHERE ts.paper_id = p.id AND coalesce(t.alias_of, t.name) =
				(SELECT coalesce(alias_of, name) FROM tags WHERE name = ? AND state = 'accepted'))`)
		args = append(args, NormalizeTag(f.Tag))
	}
	if f.SuggestedTag != "" {
		conds = append(conds, `EXISTS (SELECT 1 FROM tag_suggestions ts WHERE ts.paper_id = p.id AND ts.tag = ?)`)
		args = append(args, NormalizeTag(f.SuggestedTag))
	}
	if f.FavoritesOnly {
		conds = append(conds, `p.favorite = 1`)
	}
	if f.IDs != nil {
		conds = append(conds, `p.id IN (SELECT value FROM json_each(?))`)
		args = append(args, jsonStrings(f.IDs))
	}
	if len(conds) == 0 {
		return "", nil
	}
	return " WHERE " + strings.Join(conds, " AND "), args
}

// ListRows returns list rows ordered by published_at desc, id desc, in
// three queries (rows, accepted tags, unfinished jobs) regardless of the
// number of papers.
func (s *Store) ListRows(ctx context.Context, f RowFilter) ([]Row, error) {
	where, args := f.where()
	q := `SELECT p.id, p.version, p.published_at, p.status, p.favorite, p.primary_cat, p.title,
			coalesce(sm.one_liner, ''), coalesce(sm.topic, ''), coalesce(sm.kind, ''), coalesce(sm.level, 0),
			sm.paper_id IS NOT NULL,
			coalesce(fl.pdf_state, 'none'), coalesce(fl.text_state, 'none')
		FROM papers p
		LEFT JOIN summaries sm ON sm.paper_id = p.id
		LEFT JOIN files fl ON fl.paper_id = p.id` + where + `
		ORDER BY p.published_at DESC, p.id DESC`
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, fmt.Errorf("list rows: %w", err)
	}
	var out []Row
	err = eachRow(rows, func(r *sql.Rows) error {
		var (
			row               Row
			published         int64
			status, pdf, text string
			fav               int
		)
		if err := r.Scan(&row.ID, &row.Version, &published, &status, &fav, &row.PrimaryCat, &row.Title,
			&row.OneLiner, &row.Topic, &row.Kind, &row.Level, &row.HasSummary, &pdf, &text); err != nil {
			return err
		}
		row.Published, row.Status, row.Favorite = fromUnix(published), model.Status(status), fav == 1
		row.PDFState, row.TextState = model.FileState(pdf), model.FileState(text)
		out = append(out, row)
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("list rows: %w", err)
	}
	if len(out) == 0 {
		return out, nil
	}
	// Side queries are scoped to the ids when the list is a subset.
	var subset []string
	if where != "" {
		subset = make([]string, len(out))
		for i, r := range out {
			subset[i] = r.ID
		}
	}
	tags, err := s.AcceptedTagsByPaper(ctx, subset)
	if err != nil {
		return nil, err
	}
	jobs, err := s.unfinishedJobs(ctx, subset)
	if err != nil {
		return nil, err
	}
	for i := range out {
		r := &out[i]
		r.Tags = tags[r.ID]
		for _, j := range jobs[r.ID] {
			active := j.state == model.JobPending || j.state == model.JobRunning
			switch j.stage {
			case model.StageSummarize:
				r.SummarizeJob = j.state
			case model.StageDownload:
				r.DownloadActive = active
			case model.StageExtract:
				r.ExtractActive = active
			}
		}
	}
	return out, nil
}

type jobBrief struct {
	stage model.Stage
	state model.JobState
}

// unfinishedJobs returns pending/running/failed jobs per paper (ids == nil: all).
// Finished jobs are the bulk of the table and carry no list state.
func (s *Store) unfinishedJobs(ctx context.Context, ids []string) (map[string][]jobBrief, error) {
	q := `SELECT paper_id, stage, state FROM jobs WHERE state <> 'done'`
	var args []any
	if ids != nil {
		q += ` AND paper_id IN (SELECT value FROM json_each(?))`
		args = append(args, jsonStrings(ids))
	}
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, fmt.Errorf("list rows jobs: %w", err)
	}
	out := make(map[string][]jobBrief)
	err = eachRow(rows, func(r *sql.Rows) error {
		var id, stage, state string
		if err := r.Scan(&id, &stage, &state); err != nil {
			return err
		}
		out[id] = append(out[id], jobBrief{model.Stage(stage), model.JobState(state)})
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("list rows jobs: %w", err)
	}
	return out, nil
}

// QueueJob is an unfinished job with what the queue view shows.
type QueueJob struct {
	model.Job
	Title string
	// Position is the 1-based place of a pending job in its stage queue (claim
	// order: priority desc, newest paper first); 0 for running/failed jobs.
	Position int
	// Queued is the number of pending jobs in the job's stage.
	Queued int
}

// QueueJobs returns unfinished (pending, running, failed) jobs with paper
// titles and queue positions, ordered by stage (pipeline order), then
// running, failed, pending (pending in claim order). paperID == "" means all.
func (s *Store) QueueJobs(ctx context.Context, paperID string) ([]QueueJob, error) {
	q := `SELECT ` + prefixCols("j.", jobCols) + `, p.title, j.pos, j.queued FROM (
			SELECT jb.*,
				CASE WHEN jb.state = 'pending' THEN row_number() OVER (
					PARTITION BY jb.stage, jb.state = 'pending'
					ORDER BY jb.priority DESC, pp.published_at DESC, jb.id) ELSE 0 END AS pos,
				sum(jb.state = 'pending') OVER (PARTITION BY jb.stage) AS queued,
				pp.published_at AS published_at
			FROM jobs jb JOIN papers pp ON pp.id = jb.paper_id
			WHERE jb.state IN ('pending', 'running', 'failed')) j
		JOIN papers p ON p.id = j.paper_id`
	var args []any
	if paperID != "" {
		q += ` WHERE j.paper_id = ?`
		args = append(args, paperID)
	}
	q += ` ORDER BY CASE j.stage WHEN 'download' THEN 0 WHEN 'extract' THEN 1 WHEN 'summarize' THEN 2 ELSE 3 END,
		CASE j.state WHEN 'running' THEN 0 WHEN 'failed' THEN 1 ELSE 2 END,
		CASE WHEN j.state = 'pending' THEN j.pos ELSE 0 END, j.updated_at DESC, j.id`
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, fmt.Errorf("queue jobs: %w", err)
	}
	var out []QueueJob
	err = eachRow(rows, func(r *sql.Rows) error {
		var (
			qj                    QueueJob
			stage, state          string
			next, created, update int64
		)
		if err := r.Scan(&qj.ID, &qj.PaperID, &stage, &state, &qj.Priority, &qj.Attempts, &next, &qj.Error,
			&created, &update, &qj.Title, &qj.Position, &qj.Queued); err != nil {
			return err
		}
		qj.Stage, qj.State = model.Stage(stage), model.JobState(state)
		qj.NextRunAt, qj.CreatedAt, qj.UpdatedAt = fromUnix(next), fromUnix(created), fromUnix(update)
		out = append(out, qj)
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("queue jobs: %w", err)
	}
	return out, nil
}

// MaxAttempts is the retry policy limit (shown as "2/3" in the queue view).
func (s *Store) MaxAttempts() int { return s.retry.MaxAttempts }

// prefixCols prefixes every column of a comma-separated list.
func prefixCols(prefix, cols string) string {
	parts := strings.Split(cols, ",")
	for i, c := range parts {
		parts[i] = prefix + strings.TrimSpace(c)
	}
	return strings.Join(parts, ", ")
}
