package store

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
	"strings"

	"github.com/thegriglat/tarxiv/internal/model"
)

// NormalizeTag trims and lower-cases a tag. Further normalization
// (kebab-case) is the job of the summary package.
func NormalizeTag(tag string) string { return strings.ToLower(strings.TrimSpace(tag)) }

func replaceTagSuggestions(ctx context.Context, tx *sql.Tx, paperID string, tags []string) error {
	if _, err := tx.ExecContext(ctx, `DELETE FROM tag_suggestions WHERE paper_id = ?`, paperID); err != nil {
		return fmt.Errorf("tag suggestions %s: %w", paperID, err)
	}
	for _, t := range tags {
		if t = NormalizeTag(t); t == "" {
			continue
		}
		if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO tag_suggestions (paper_id, tag) VALUES (?, ?)`, paperID, t); err != nil {
			return fmt.Errorf("tag suggestions %s: %w", paperID, err)
		}
	}
	return nil
}

// TagSuggestions lists suggested tags that were not rejected, with the
// number of papers each was suggested for, most frequent first (view T).
func (s *Store) TagSuggestions(ctx context.Context) ([]model.TagSuggestion, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT ts.tag, count(*), coalesce(t.state, ''), coalesce(t.alias_of, '')
		FROM tag_suggestions ts LEFT JOIN tags t ON t.name = ts.tag
		WHERE coalesce(t.state, '') <> 'rejected'
		GROUP BY ts.tag ORDER BY count(*) DESC, ts.tag`)
	if err != nil {
		return nil, fmt.Errorf("tag suggestions: %w", err)
	}
	defer rows.Close()
	var out []model.TagSuggestion
	for rows.Next() {
		var ts model.TagSuggestion
		var state string
		if err := rows.Scan(&ts.Tag, &ts.Count, &state, &ts.AliasOf); err != nil {
			return nil, fmt.Errorf("tag suggestions: %w", err)
		}
		ts.State = model.TagState(state)
		out = append(out, ts)
	}
	return out, rows.Err()
}

// AcceptedTags returns the canonical accepted tags (aliases excluded),
// sorted. This is the preferred vocabulary passed to the LLM.
func (s *Store) AcceptedTags(ctx context.Context) ([]string, error) {
	return s.queryStrings(ctx, `SELECT name FROM tags WHERE state = 'accepted' AND alias_of IS NULL ORDER BY name`)
}

// PaperTags returns accepted tags of a paper (aliases resolved) and its
// still-pending suggestions; rejected suggestions are omitted.
func (s *Store) PaperTags(ctx context.Context, paperID string) (accepted, pending []string, err error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT coalesce(t.alias_of, ts.tag), coalesce(t.state, '')
		FROM tag_suggestions ts LEFT JOIN tags t ON t.name = ts.tag
		WHERE ts.paper_id = ? ORDER BY 1`, paperID)
	if err != nil {
		return nil, nil, fmt.Errorf("paper tags %s: %w", paperID, err)
	}
	defer rows.Close()
	for rows.Next() {
		var name, state string
		if err := rows.Scan(&name, &state); err != nil {
			return nil, nil, fmt.Errorf("paper tags %s: %w", paperID, err)
		}
		switch model.TagState(state) {
		case model.TagAccepted:
			if !slices.Contains(accepted, name) {
				accepted = append(accepted, name)
			}
		case model.TagPending:
			pending = append(pending, name)
		}
	}
	return accepted, pending, rows.Err()
}

// AcceptTag adds a tag to the dictionary (clearing any alias or rejection).
func (s *Store) AcceptTag(ctx context.Context, name string) error {
	name = NormalizeTag(name)
	if name == "" {
		return fmt.Errorf("accept tag: empty name")
	}
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO tags (name, state, alias_of) VALUES (?, 'accepted', NULL)
		ON CONFLICT (name) DO UPDATE SET state = 'accepted', alias_of = NULL`, name)
	if err != nil {
		return fmt.Errorf("accept tag %s: %w", name, err)
	}
	return nil
}

// RejectTag rejects a tag forever. Tags aliased to it become pending again.
func (s *Store) RejectTag(ctx context.Context, name string) error {
	name = NormalizeTag(name)
	if name == "" {
		return fmt.Errorf("reject tag: empty name")
	}
	return s.inTx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `DELETE FROM tags WHERE alias_of = ?`, name); err != nil {
			return fmt.Errorf("reject tag %s: %w", name, err)
		}
		_, err := tx.ExecContext(ctx, `
			INSERT INTO tags (name, state, alias_of) VALUES (?, 'rejected', NULL)
			ON CONFLICT (name) DO UPDATE SET state = 'rejected', alias_of = NULL`, name)
		if err != nil {
			return fmt.Errorf("reject tag %s: %w", name, err)
		}
		return nil
	})
}

// AliasTag merges name into target: target is accepted (if target is itself
// an alias, its canonical tag is used), name and everything aliased to name
// now resolve to target. Renaming = aliasing to a new name.
func (s *Store) AliasTag(ctx context.Context, name, target string) error {
	name, target = NormalizeTag(name), NormalizeTag(target)
	if name == "" || target == "" {
		return fmt.Errorf("alias tag: empty name")
	}
	return s.inTx(ctx, func(tx *sql.Tx) error {
		var canonical string
		err := tx.QueryRowContext(ctx, `SELECT coalesce(alias_of, name) FROM tags WHERE name = ? AND state = 'accepted'`, target).Scan(&canonical)
		switch {
		case isNoRows(err):
			canonical = target
		case err != nil:
			return fmt.Errorf("alias tag %s: %w", name, err)
		}
		if canonical == name {
			return fmt.Errorf("alias tag %s: cannot alias a tag to itself", name)
		}
		stmts := []struct {
			q    string
			args []any
		}{
			{`INSERT INTO tags (name, state, alias_of) VALUES (?, 'accepted', NULL)
				ON CONFLICT (name) DO UPDATE SET state = 'accepted', alias_of = NULL`, []any{canonical}},
			{`INSERT INTO tags (name, state, alias_of) VALUES (?, 'accepted', ?)
				ON CONFLICT (name) DO UPDATE SET state = 'accepted', alias_of = excluded.alias_of`, []any{name, canonical}},
			{`UPDATE tags SET alias_of = ? WHERE alias_of = ?`, []any{canonical, name}},
		}
		for _, st := range stmts {
			if _, err := tx.ExecContext(ctx, st.q, st.args...); err != nil {
				return fmt.Errorf("alias tag %s -> %s: %w", name, canonical, err)
			}
		}
		return nil
	})
}
