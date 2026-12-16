package store

import (
	"context"
	"fmt"
)

// SearchFTSMatch is SearchFTS for a ready FTS5 MATCH expression (e.g. with
// prefix terms "chunk"*). The caller must build match from quoted tokens
// only (see search.MatchExpr); a syntax error is returned as an error.
func (s *Store) SearchFTSMatch(ctx context.Context, match string, limit int) ([]Hit, error) {
	if match == "" || limit <= 0 {
		return nil, nil
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT p.id, bm25(papers_fts, 10.0, 1.0, 5.0, 2.0) AS score
		FROM papers_fts JOIN papers p ON p.num = papers_fts.rowid
		WHERE papers_fts MATCH ? ORDER BY score LIMIT ?`, match, limit)
	if err != nil {
		return nil, fmt.Errorf("fts match: %w", err)
	}
	return scanHits(rows)
}
