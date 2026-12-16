package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

// SetFeedError records the error of the last fetch of a feed; "" clears
// it (after a successful fetch). The fetch state itself is not changed.
func (s *Store) SetFeedError(ctx context.Context, feed, msg string) error {
	at := int64(0)
	if msg != "" {
		at = s.now().Unix()
	}
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO feed_state (feed, last_error, last_error_at) VALUES (?, ?, ?)
		ON CONFLICT (feed) DO UPDATE SET last_error = excluded.last_error, last_error_at = excluded.last_error_at`,
		feed, msg, at)
	if err != nil {
		return fmt.Errorf("set feed error %s: %w", feed, err)
	}
	return nil
}

// FeedError returns the error of the last fetch of a feed, "" if it
// succeeded or the feed was never fetched.
func (s *Store) FeedError(ctx context.Context, feed string) (string, error) {
	var msg string
	err := s.db.QueryRowContext(ctx, `SELECT last_error FROM feed_state WHERE feed = ?`, feed).Scan(&msg)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("feed error %s: %w", feed, err)
	}
	return msg, nil
}
