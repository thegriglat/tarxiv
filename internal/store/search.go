package store

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"unicode"

	sqlitevec "github.com/asg017/sqlite-vec-go-bindings/ncruces"

	"github.com/thegriglat/tarxiv/internal/model"
)

// EmbeddingDim is the dimension of paper_vec embeddings (bge-m3).
const EmbeddingDim = 1024

// Hit is a search hit. Hits are ordered best first; Score is lower-is-better
// (bm25 for full-text search, cosine distance for vector search).
type Hit struct {
	PaperID string
	Score   float64
}

func upsertFTSPaper(ctx context.Context, tx *sql.Tx, num int64, title, abstract string) error {
	res, err := tx.ExecContext(ctx, `UPDATE papers_fts SET title = ?, abstract = ? WHERE rowid = ?`, title, abstract, num)
	if err != nil {
		return fmt.Errorf("fts update: %w", err)
	}
	if n, _ := res.RowsAffected(); n > 0 {
		return nil
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO papers_fts (rowid, title, abstract, one_liner, summary) VALUES (?, ?, ?, '', '')`,
		num, title, abstract); err != nil {
		return fmt.Errorf("fts insert: %w", err)
	}
	return nil
}

func updateFTSSummary(ctx context.Context, tx *sql.Tx, sm model.Summary) error {
	_, err := tx.ExecContext(ctx, `UPDATE papers_fts SET one_liner = ?, summary = ?
		WHERE rowid = (SELECT num FROM papers WHERE id = ?)`, sm.OneLiner, summaryText(sm), sm.PaperID)
	if err != nil {
		return fmt.Errorf("fts summary %s: %w", sm.PaperID, err)
	}
	return nil
}

// FTSQuery turns free text into a safe FTS5 query: every word is quoted and
// words are OR-ed, so punctuation never causes syntax errors. It returns ""
// if the text has no words.
func FTSQuery(text string) string {
	words := strings.FieldsFunc(text, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
	for i, w := range words {
		words[i] = `"` + w + `"`
	}
	return strings.Join(words, " OR ")
}

// SearchFTS runs a full-text search over title, abstract, one-liner and
// summary. text is free text (see FTSQuery).
func (s *Store) SearchFTS(ctx context.Context, text string, limit int) ([]Hit, error) {
	q := FTSQuery(text)
	if q == "" || limit <= 0 {
		return nil, nil
	}
	// Column weights: title, abstract, one_liner, summary.
	rows, err := s.db.QueryContext(ctx, `
		SELECT p.id, bm25(papers_fts, 10.0, 1.0, 5.0, 2.0) AS score
		FROM papers_fts JOIN papers p ON p.num = papers_fts.rowid
		WHERE papers_fts MATCH ? ORDER BY score LIMIT ?`, q, limit)
	if err != nil {
		return nil, fmt.Errorf("fts search: %w", err)
	}
	return scanHits(rows)
}

// UpsertEmbedding stores the summary embedding of a paper.
func (s *Store) UpsertEmbedding(ctx context.Context, paperID string, vec []float32) error {
	blob, err := encodeVec(vec)
	if err != nil {
		return fmt.Errorf("embedding %s: %w", paperID, err)
	}
	// vec0 has no UPSERT: delete + insert in one transaction.
	return s.inTx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `DELETE FROM paper_vec WHERE paper_id = ?`, paperID); err != nil {
			return fmt.Errorf("embedding %s: %w", paperID, err)
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO paper_vec (paper_id, embedding) VALUES (?, ?)`, paperID, blob); err != nil {
			return fmt.Errorf("embedding %s: %w", paperID, err)
		}
		return nil
	})
}

// NearestPapers returns the k papers whose embeddings are closest to vec.
func (s *Store) NearestPapers(ctx context.Context, vec []float32, k int) ([]Hit, error) {
	if k <= 0 {
		return nil, nil
	}
	blob, err := encodeVec(vec)
	if err != nil {
		return nil, fmt.Errorf("knn: %w", err)
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT paper_id, distance FROM paper_vec
		WHERE embedding MATCH ? AND k = ? ORDER BY distance`, blob, k)
	if err != nil {
		return nil, fmt.Errorf("knn: %w", err)
	}
	return scanHits(rows)
}

func encodeVec(vec []float32) ([]byte, error) {
	if len(vec) != EmbeddingDim {
		return nil, fmt.Errorf("embedding has %d dims, want %d", len(vec), EmbeddingDim)
	}
	return sqlitevec.SerializeFloat32(vec)
}

func scanHits(rows *sql.Rows) ([]Hit, error) {
	defer rows.Close()
	var hits []Hit
	for rows.Next() {
		var h Hit
		if err := rows.Scan(&h.PaperID, &h.Score); err != nil {
			return nil, err
		}
		hits = append(hits, h)
	}
	return hits, rows.Err()
}
