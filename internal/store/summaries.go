package store

import (
	"context"
	"database/sql"
	"fmt"
	"strings"

	"github.com/thegriglat/tarxiv/internal/model"
)

// SaveSummary stores (or replaces) a summary, replaces the paper's tag
// suggestions with s.Tags and updates the full-text index, atomically.
// CreatedAt defaults to now.
func (s *Store) SaveSummary(ctx context.Context, sm model.Summary) error {
	if sm.PaperID == "" {
		return fmt.Errorf("save summary: empty paper id")
	}
	if sm.Source != model.SourcePDF && sm.Source != model.SourceAbstract {
		return fmt.Errorf("save summary %s: invalid source %q", sm.PaperID, sm.Source)
	}
	created := unix(sm.CreatedAt)
	if created == 0 {
		created = unix(s.now())
	}
	return s.inTx(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `
			INSERT INTO summaries (paper_id, one_liner, topic, kind, level, prerequisites_json, problem, approach,
				results_json, novelty, evidence, read_if, source, model, prompt_hash, created_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, '', '', ?, ?, ?, ?, ?)
			ON CONFLICT (paper_id) DO UPDATE SET
				one_liner = excluded.one_liner, topic = excluded.topic, kind = excluded.kind, level = excluded.level,
				prerequisites_json = excluded.prerequisites_json, problem = excluded.problem,
				approach = excluded.approach, results_json = excluded.results_json, novelty = '', evidence = '',
				read_if = excluded.read_if, source = excluded.source, model = excluded.model,
				prompt_hash = excluded.prompt_hash, created_at = excluded.created_at`,
			sm.PaperID, sm.OneLiner, sm.Topic, sm.Kind, sm.Level, jsonStrings(sm.Prerequisites), sm.Problem,
			sm.Approach, jsonStrings(sm.Results), sm.ReadIf, sm.Source, sm.Model, sm.PromptHash, created)
		if err != nil {
			return fmt.Errorf("save summary %s: %w", sm.PaperID, err)
		}
		if err := replaceTagSuggestions(ctx, tx, sm.PaperID, sm.Tags); err != nil {
			return err
		}
		return updateFTSSummary(ctx, tx, sm)
	})
}

// GetSummary returns the summary of a paper (Tags = its raw suggestions)
// or ErrNotFound. A summary made before prompt v2 has Level 0 and empty
// Topic, Kind and Prerequisites; the obsolete novelty/evidence columns
// are not read.
func (s *Store) GetSummary(ctx context.Context, paperID string) (model.Summary, error) {
	sm := model.Summary{PaperID: paperID}
	var results, prereq string
	var created int64
	err := s.db.QueryRowContext(ctx, `
		SELECT one_liner, topic, kind, level, prerequisites_json, problem, approach, results_json, read_if,
			source, model, prompt_hash, created_at
		FROM summaries WHERE paper_id = ?`, paperID).
		Scan(&sm.OneLiner, &sm.Topic, &sm.Kind, &sm.Level, &prereq, &sm.Problem, &sm.Approach, &results, &sm.ReadIf,
			&sm.Source, &sm.Model, &sm.PromptHash, &created)
	if isNoRows(err) {
		return sm, fmt.Errorf("summary %s: %w", paperID, ErrNotFound)
	}
	if err != nil {
		return sm, fmt.Errorf("get summary %s: %w", paperID, err)
	}
	if sm.Results, err = parseStrings(results); err != nil {
		return sm, fmt.Errorf("summary %s results: %w", paperID, err)
	}
	if sm.Prerequisites, err = parseStrings(prereq); err != nil {
		return sm, fmt.Errorf("summary %s prerequisites: %w", paperID, err)
	}
	sm.CreatedAt = fromUnix(created)
	sm.Tags, err = s.queryStrings(ctx, `SELECT tag FROM tag_suggestions WHERE paper_id = ? ORDER BY tag`, paperID)
	return sm, err
}

// StaleSummaries returns ids of papers whose summary was made with a
// prompt hash different from promptHash (for `tarxiv resummarize --stale`).
func (s *Store) StaleSummaries(ctx context.Context, promptHash string) ([]string, error) {
	return s.queryStrings(ctx, `SELECT paper_id FROM summaries WHERE prompt_hash <> ? ORDER BY paper_id`, promptHash)
}

// summaryText is the FTS "summary" column: everything except the one-liner.
func summaryText(sm model.Summary) string {
	parts := []string{sm.Topic, sm.Problem, sm.Approach, strings.Join(sm.Results, "\n"),
		strings.Join(sm.Prerequisites, "\n"), sm.ReadIf, strings.Join(sm.Tags, " ")}
	return strings.Join(parts, "\n")
}

func (s *Store) queryStrings(ctx context.Context, q string, args ...any) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var v string
		if err := rows.Scan(&v); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}
