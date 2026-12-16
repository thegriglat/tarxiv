// Package store is the SQLite persistence layer of tarxiv: papers, feeds,
// cached files, summaries, tags, the job queue, FTS5 and sqlite-vec search.
//
// The database uses WAL, so the TUI can read while the pipeline writes.
// All methods are safe for concurrent use.
package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"time"

	// Registers a SQLite wasm build with sqlite-vec compiled in. It replaces
	// github.com/ncruces/go-sqlite3/embed; never import both.
	_ "github.com/asg017/sqlite-vec-go-bindings/ncruces"
	_ "github.com/ncruces/go-sqlite3/driver"
)

// ErrNotFound is returned when a requested row does not exist.
var ErrNotFound = errors.New("not found")

// RetryPolicy controls job retries (REQUIREMENTS F9).
type RetryPolicy struct {
	MaxAttempts int           // job becomes failed after this many attempts
	BaseBackoff time.Duration // delay after the 1st failure; doubles each time
	MaxBackoff  time.Duration
}

// DefaultRetryPolicy is 3 attempts with 30s, 60s backoff.
var DefaultRetryPolicy = RetryPolicy{MaxAttempts: 3, BaseBackoff: 30 * time.Second, MaxBackoff: time.Hour}

// Store is a handle to the tarxiv database.
type Store struct {
	db    *sql.DB
	now   func() time.Time
	retry RetryPolicy
}

// Option configures a Store.
type Option func(*Store)

// WithClock overrides time.Now (tests).
func WithClock(now func() time.Time) Option { return func(s *Store) { s.now = now } }

// WithRetryPolicy overrides DefaultRetryPolicy.
func WithRetryPolicy(p RetryPolicy) Option { return func(s *Store) { s.retry = p } }

// Open opens (creating if needed) the database at path and applies migrations.
func Open(ctx context.Context, path string, opts ...Option) (*Store, error) {
	q := url.Values{}
	for _, p := range []string{"busy_timeout(10000)", "journal_mode(wal)", "synchronous(normal)", "foreign_keys(on)"} {
		q.Add("_pragma", p)
	}
	q.Set("_txlock", "immediate") // write transactions take the lock up front: no upgrade deadlocks
	dsn := (&url.URL{Scheme: "file", OmitHost: true, Path: path, RawQuery: q.Encode()}).String()

	db, err := sql.Open("sqlite3", dsn)
	if err != nil {
		return nil, fmt.Errorf("open db: %w", err)
	}
	s := &Store{db: db, now: time.Now, retry: DefaultRetryPolicy}
	for _, o := range opts {
		o(s)
	}
	if err := s.migrate(ctx); err != nil {
		_ = db.Close()
		return nil, err
	}
	return s, nil
}

// Close closes the database.
func (s *Store) Close() error { return s.db.Close() }

// VecVersion returns the sqlite-vec version (smoke check of the extension).
func (s *Store) VecVersion(ctx context.Context) (string, error) {
	var v string
	if err := s.db.QueryRowContext(ctx, "SELECT vec_version()").Scan(&v); err != nil {
		return "", fmt.Errorf("vec_version: %w", err)
	}
	return v, nil
}

// inTx runs fn in a write transaction.
func (s *Store) inTx(ctx context.Context, fn func(tx *sql.Tx) error) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin: %w", err)
	}
	if err := fn(tx); err != nil {
		_ = tx.Rollback()
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit: %w", err)
	}
	return nil
}
