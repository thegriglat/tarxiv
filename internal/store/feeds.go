package store

import (
	"context"
	"fmt"

	"github.com/thegriglat/tarxiv/internal/model"
)

// GetFeedState returns the fetch state of a feed. A never-fetched feed
// yields a zero state (LastFetchAt.IsZero()) and no error.
func (s *Store) GetFeedState(ctx context.Context, feed string) (model.FeedState, error) {
	st := model.FeedState{Feed: feed}
	var last, submitted int64
	err := s.db.QueryRowContext(ctx,
		`SELECT coalesce(max(last_fetch_at), 0), coalesce(max(last_submitted_at), 0) FROM feed_state WHERE feed = ?`, feed).
		Scan(&last, &submitted)
	if err != nil {
		return st, fmt.Errorf("get feed state %s: %w", feed, err)
	}
	st.LastFetchAt, st.LastSubmittedAt = fromUnix(last), fromUnix(submitted)
	return st, nil
}

// SetFeedState stores the fetch state of a feed.
func (s *Store) SetFeedState(ctx context.Context, st model.FeedState) error {
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO feed_state (feed, last_fetch_at, last_submitted_at) VALUES (?, ?, ?)
		ON CONFLICT (feed) DO UPDATE SET last_fetch_at = excluded.last_fetch_at, last_submitted_at = excluded.last_submitted_at`,
		st.Feed, unix(st.LastFetchAt), unix(st.LastSubmittedAt))
	if err != nil {
		return fmt.Errorf("set feed state %s: %w", st.Feed, err)
	}
	return nil
}
