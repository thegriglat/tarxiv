package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/thegriglat/tarxiv/internal/model"
)

// paperCols are the papers columns scanned by scanPaper, in order.
const paperCols = `p.id, p.version, p.title, p.authors_json, p.abstract, p.primary_cat, p.cats_json,
	p.published_at, p.updated_at, p.pdf_url, p.fetched_at, p.status, p.favorite`

type scanner interface{ Scan(dest ...any) error }

func scanPaper(r scanner, extra ...any) (model.Paper, error) {
	var (
		p                         model.Paper
		authors, cats, status     string
		published, updated, fetch int64
		fav                       int
	)
	dest := append([]any{&p.ID, &p.Version, &p.Title, &authors, &p.Abstract, &p.PrimaryCat, &cats,
		&published, &updated, &p.PDFURL, &fetch, &status, &fav}, extra...)
	if err := r.Scan(dest...); err != nil {
		return model.Paper{}, err
	}
	var err error
	if p.Authors, err = parseStrings(authors); err != nil {
		return model.Paper{}, fmt.Errorf("paper %s authors: %w", p.ID, err)
	}
	if p.Cats, err = parseStrings(cats); err != nil {
		return model.Paper{}, fmt.Errorf("paper %s cats: %w", p.ID, err)
	}
	p.Published, p.Updated, p.FetchedAt = fromUnix(published), fromUnix(updated), fromUnix(fetch)
	p.Status, p.Favorite = model.Status(status), fav == 1
	return p, nil
}

// UpsertPapers stores papers and links them to feed (empty feed = no link,
// e.g. a paper added from an arXiv query). Metadata of existing papers is
// refreshed; status and favorite are preserved. It returns the ids of papers
// that were not in the library before, in input order.
func (s *Store) UpsertPapers(ctx context.Context, feed string, papers []model.Paper) ([]string, error) {
	var added []string
	now := unix(s.now())
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		for _, p := range papers {
			if p.ID == "" {
				return errors.New("upsert paper: empty id")
			}
			var exists bool
			if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM papers WHERE id = ?)`, p.ID).Scan(&exists); err != nil {
				return fmt.Errorf("upsert paper %s: %w", p.ID, err)
			}
			fetched := unix(p.FetchedAt)
			if fetched == 0 {
				fetched = now
			}
			version := max(p.Version, 1)
			var num int64
			err := tx.QueryRowContext(ctx, `
				INSERT INTO papers (id, version, title, authors_json, abstract, primary_cat, cats_json,
					published_at, updated_at, pdf_url, fetched_at)
				VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
				ON CONFLICT (id) DO UPDATE SET
					version = max(version, excluded.version), title = excluded.title,
					authors_json = excluded.authors_json, abstract = excluded.abstract,
					primary_cat = excluded.primary_cat, cats_json = excluded.cats_json,
					published_at = excluded.published_at, updated_at = excluded.updated_at,
					pdf_url = excluded.pdf_url, fetched_at = excluded.fetched_at
				RETURNING num`,
				p.ID, version, p.Title, jsonStrings(p.Authors), p.Abstract, p.PrimaryCat, jsonStrings(p.Cats),
				unix(p.Published), unix(p.Updated), p.PDFURL, fetched).Scan(&num)
			if err != nil {
				return fmt.Errorf("upsert paper %s: %w", p.ID, err)
			}
			if err := upsertFTSPaper(ctx, tx, num, p.Title, p.Abstract); err != nil {
				return err
			}
			if feed != "" {
				if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO feed_papers (feed, paper_id) VALUES (?, ?)`, feed, p.ID); err != nil {
					return fmt.Errorf("link paper %s to %s: %w", p.ID, feed, err)
				}
			}
			if !exists {
				added = append(added, p.ID)
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return added, nil
}

// GetPaper returns a paper by id or ErrNotFound.
func (s *Store) GetPaper(ctx context.Context, id string) (model.Paper, error) {
	row := s.db.QueryRowContext(ctx, `SELECT `+paperCols+` FROM papers p WHERE p.id = ?`, id)
	p, err := scanPaper(row)
	if errors.Is(err, sql.ErrNoRows) {
		return model.Paper{}, fmt.Errorf("paper %s: %w", id, ErrNotFound)
	}
	return p, err
}

// PaperFilter selects papers for a list view. Zero value = all papers.
type PaperFilter struct {
	Feed          string // arXiv feed name; empty = all feeds
	Tag           string // accepted tag (aliases resolved); empty = any
	HideSeen      bool
	FavoritesOnly bool
	IDs           []string // restrict to these ids (e.g. search results); nil = no restriction
	Limit         int      // 0 = no limit
	Offset        int
}

func (f PaperFilter) where() (string, []any) {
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
			WHERE ts.paper_id = p.id AND coalesce(t.alias_of, t.name) = ?)`)
		args = append(args, f.Tag)
	}
	if f.HideSeen {
		conds = append(conds, `p.status <> 'seen'`)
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

// acceptedTagsExpr yields "tag1,tag2" of accepted tags of p (aliases resolved).
const acceptedTagsExpr = `(SELECT group_concat(name, ',') FROM (
	SELECT DISTINCT coalesce(t.alias_of, t.name) AS name FROM tag_suggestions ts
	JOIN tags t ON t.name = ts.tag AND t.state = 'accepted'
	WHERE ts.paper_id = p.id ORDER BY 1))`

// ListPapers returns list rows ordered by submission date, newest first.
func (s *Store) ListPapers(ctx context.Context, f PaperFilter) ([]model.PaperItem, error) {
	where, args := f.where()
	q := `SELECT ` + paperCols + `,
		coalesce(sm.one_liner, ''), coalesce(fl.pdf_state, 'none'), coalesce(` + acceptedTagsExpr + `, ''),
		coalesce((SELECT j.state FROM jobs j WHERE j.paper_id = p.id AND j.stage = 'summarize'), '')
		FROM papers p
		LEFT JOIN summaries sm ON sm.paper_id = p.id
		LEFT JOIN files fl ON fl.paper_id = p.id` + where + `
		ORDER BY p.published_at DESC, p.id DESC`
	if f.Limit > 0 {
		q += ` LIMIT ? OFFSET ?`
		args = append(args, f.Limit, f.Offset)
	}
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, fmt.Errorf("list papers: %w", err)
	}
	defer rows.Close()
	var items []model.PaperItem
	for rows.Next() {
		var (
			it       model.PaperItem
			pdfState string
			tags     string
			analysis string
		)
		it.Paper, err = scanPaper(rows, &it.OneLiner, &pdfState, &tags, &analysis)
		if err != nil {
			return nil, fmt.Errorf("list papers: %w", err)
		}
		it.PDFState, it.Analysis = model.FileState(pdfState), model.JobState(analysis)
		if tags != "" {
			it.Tags = strings.Split(tags, ",")
		}
		items = append(items, it)
	}
	return items, rows.Err()
}

// CountPapers counts papers matching f (Limit/Offset are ignored).
func (s *Store) CountPapers(ctx context.Context, f PaperFilter) (model.PaperCounts, error) {
	where, args := f.where()
	var c model.PaperCounts
	err := s.db.QueryRowContext(ctx, `SELECT count(*), coalesce(sum(p.status = 'new'), 0) FROM papers p`+where, args...).
		Scan(&c.Total, &c.New)
	if err != nil {
		return c, fmt.Errorf("count papers: %w", err)
	}
	return c, nil
}

// SetStatus sets the reading status of the given papers.
func (s *Store) SetStatus(ctx context.Context, status model.Status, ids ...string) error {
	if !status.Valid() {
		return fmt.Errorf("set status: invalid status %q", status)
	}
	res, err := s.db.ExecContext(ctx, `UPDATE papers SET status = ? WHERE id IN (SELECT value FROM json_each(?))`,
		string(status), jsonStrings(ids))
	if err != nil {
		return fmt.Errorf("set status: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 && len(ids) > 0 {
		return fmt.Errorf("set status: %w", ErrNotFound)
	}
	return nil
}

// SetFavorite sets or clears the favorite flag.
func (s *Store) SetFavorite(ctx context.Context, id string, favorite bool) error {
	res, err := s.db.ExecContext(ctx, `UPDATE papers SET favorite = ? WHERE id = ?`, boolInt(favorite), id)
	if err != nil {
		return fmt.Errorf("set favorite: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("set favorite %s: %w", id, ErrNotFound)
	}
	return nil
}
