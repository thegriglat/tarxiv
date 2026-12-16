package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"

	"github.com/thegriglat/tarxiv/internal/model"
)

// Pruning the library down to the configured feeds (tarxiv cache clean).

// FeedPaperCounts returns the number of papers linked to each feed name in
// feed_papers, including feeds that are no longer in the config, and the
// number of papers linked to no feed at all (added by id or from a query).
func (s *Store) FeedPaperCounts(ctx context.Context) (byFeed map[string]int, unlinked int, err error) {
	rows, err := s.db.QueryContext(ctx, `SELECT feed, count(*) FROM feed_papers GROUP BY feed`)
	if err != nil {
		return nil, 0, fmt.Errorf("feed paper counts: %w", err)
	}
	byFeed = map[string]int{}
	err = eachRow(rows, func(r *sql.Rows) error {
		var (
			feed string
			n    int
		)
		if err := r.Scan(&feed, &n); err != nil {
			return err
		}
		byFeed[feed] = n
		return nil
	})
	if err != nil {
		return nil, 0, fmt.Errorf("feed paper counts: %w", err)
	}
	err = s.db.QueryRowContext(ctx, `
		SELECT count(*) FROM papers p
		WHERE NOT EXISTS (SELECT 1 FROM feed_papers fp WHERE fp.paper_id = p.id)`).Scan(&unlinked)
	if err != nil {
		return nil, 0, fmt.Errorf("feed paper counts: %w", err)
	}
	return byFeed, unlinked, nil
}

// OutsidePaper is a paper that came only from feeds that are no longer
// configured.
type OutsidePaper struct {
	ID       string
	Title    string
	Feeds    []string // the (removed) feeds it came from
	Favorite bool
	Status   model.Status
	PDFPath  string // '' if none
	TextPath string // '' if none
}

// Kept reports whether the user marked the paper (favourite or later), so
// pruning keeps it.
func (p OutsidePaper) Kept() bool { return p.Favorite || p.Status == model.StatusLater }

// PapersOutsideFeeds returns papers that are linked to at least one feed
// but to none of feeds, newest first. Papers linked to no feed (added by
// id) are not returned.
func (s *Store) PapersOutsideFeeds(ctx context.Context, feeds []string) ([]OutsidePaper, error) {
	keep, err := json.Marshal(nonNil(feeds))
	if err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT p.id, p.title, p.favorite, p.status,
			(SELECT json_group_array(fp.feed) FROM feed_papers fp WHERE fp.paper_id = p.id),
			coalesce(f.pdf_path, ''), coalesce(f.text_path, '')
		FROM papers p LEFT JOIN files f ON f.paper_id = p.id
		WHERE EXISTS (SELECT 1 FROM feed_papers fp WHERE fp.paper_id = p.id)
			AND NOT EXISTS (SELECT 1 FROM feed_papers fp WHERE fp.paper_id = p.id
				AND fp.feed IN (SELECT value FROM json_each(?)))
		ORDER BY p.published_at DESC, p.id DESC`, string(keep))
	if err != nil {
		return nil, fmt.Errorf("papers outside feeds: %w", err)
	}
	var out []OutsidePaper
	err = eachRow(rows, func(r *sql.Rows) error {
		var (
			p             OutsidePaper
			fav           int
			status, feeds string
		)
		if err := r.Scan(&p.ID, &p.Title, &fav, &status, &feeds, &p.PDFPath, &p.TextPath); err != nil {
			return err
		}
		if err := json.Unmarshal([]byte(feeds), &p.Feeds); err != nil {
			return err
		}
		p.Favorite, p.Status = fav == 1, model.Status(status)
		out = append(out, p)
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("papers outside feeds: %w", err)
	}
	return out, nil
}

// DeletePapers removes papers from the library with everything attached
// to them: feed links, file states, summary, tags suggested for them,
// jobs, full-text and vector index entries. Cached files on disk are left
// to the caller. Unknown ids are ignored. It returns the number deleted.
func (s *Store) DeletePapers(ctx context.Context, ids []string) (int, error) {
	n := 0
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		for _, id := range ids {
			if _, err := tx.ExecContext(ctx, `DELETE FROM paper_vec WHERE paper_id = ?`, id); err != nil {
				return fmt.Errorf("delete paper %s: %w", id, err)
			}
			if _, err := tx.ExecContext(ctx, `DELETE FROM papers_fts WHERE rowid = (SELECT num FROM papers WHERE id = ?)`, id); err != nil {
				return fmt.Errorf("delete paper %s: %w", id, err)
			}
			// feed_papers, files, summaries, tag_suggestions, jobs: ON DELETE CASCADE.
			res, err := tx.ExecContext(ctx, `DELETE FROM papers WHERE id = ?`, id)
			if err != nil {
				return fmt.Errorf("delete paper %s: %w", id, err)
			}
			if k, _ := res.RowsAffected(); k > 0 {
				n++
			}
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	return n, nil
}

// ForgetFeeds drops the feed links and fetch state of every feed not in
// keep. Papers stay; a paper that loses its last link counts as added by
// id from then on. It returns the names of the forgotten feeds.
func (s *Store) ForgetFeeds(ctx context.Context, keep []string) ([]string, error) {
	js, err := json.Marshal(nonNil(keep))
	if err != nil {
		return nil, err
	}
	const others = `feed NOT IN (SELECT value FROM json_each(?))`
	gone, err := s.queryStrings(ctx, `
		SELECT feed FROM feed_papers WHERE `+others+`
		UNION SELECT feed FROM feed_state WHERE `+others+`
		ORDER BY 1`, string(js), string(js))
	if err != nil {
		return nil, fmt.Errorf("forget feeds: %w", err)
	}
	err = s.inTx(ctx, func(tx *sql.Tx) error {
		for _, table := range []string{"feed_papers", "feed_state"} {
			if _, err := tx.ExecContext(ctx, `DELETE FROM `+table+` WHERE `+others, string(js)); err != nil {
				return fmt.Errorf("forget feeds: %w", err)
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return gone, nil
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}
