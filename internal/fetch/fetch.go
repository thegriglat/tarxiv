// Package fetch implements incremental feed fetching: "what is new in this
// feed since the last successful fetch" (REQUIREMENTS F1).
//
// For an arXiv feed it reads feed_state, queries arxiv.Client from
// LastSubmittedAt minus a 1-day margin (or now - fetch.initial_days on the
// first run) up to fetch.max_results_per_feed, upserts papers with
// store.UpsertPapers (dedup by id, feed membership) and updates feed_state.
// Jobs for new papers are enqueued by the pipeline from Result.Added.
//
// Owner: wave-B agent "arxiv" (M1). Contract: Fetcher, Result.
package fetch

import (
	"context"
	"fmt"
	"time"

	"github.com/thegriglat/tarxiv/internal/arxiv"
	"github.com/thegriglat/tarxiv/internal/config"
	"github.com/thegriglat/tarxiv/internal/model"
)

// Result is the outcome of fetching one feed.
type Result struct {
	Feed    string
	Fetched int      // papers returned by the API
	Added   []string // ids new to the library (the pipeline enqueues downloads for them)
	// Truncated: fetch.max_results_per_feed was reached while the window
	// had more papers (older ones were not fetched).
	Truncated bool
}

// Fetcher fetches arXiv feeds into the store. Tag feeds are local filters
// and must not be passed to it.
type Fetcher interface {
	FetchFeed(ctx context.Context, feed model.Feed) (Result, error)
}

// Store is the part of *store.Store the fetcher needs.
type Store interface {
	GetFeedState(ctx context.Context, feed string) (model.FeedState, error)
	SetFeedState(ctx context.Context, st model.FeedState) error
	UpsertPapers(ctx context.Context, feed string, papers []model.Paper) ([]string, error)
}

const (
	// overlap is the safety margin before the newest known submission:
	// arXiv announces papers in batches, so late ones may carry older dates.
	overlap         = 24 * time.Hour
	defaultInitial  = 3
	defaultMax      = 200
	defaultPageSize = 100
)

// Options configures ArxivFetcher.
type Options struct {
	Client   arxiv.Client
	Store    Store
	Config   config.Fetch     // InitialDays, MaxResultsPerFeed (<= 0 → 3 and 200)
	Now      func() time.Time // default time.Now
	PageSize int              // results per API request; default min(100, MaxResultsPerFeed)

	// Since overrides the incremental window start for every feed (tarxiv
	// fetch --since). feed_state is still only moved forward. Zero = off.
	Since time.Time
	// LatestDay keeps only the newest submission day found in the window
	// (tarxiv fetch --today; arXiv lists papers 1–3 days late, so this is
	// not the calendar day). The window is Since, or LatestDayLookback
	// back from now.
	LatestDay bool
}

// LatestDayLookback is the window searched for the newest submission day
// when Options.LatestDay is set without Since.
const LatestDayLookback = 7 * 24 * time.Hour

// ArxivFetcher is the Fetcher over arxiv.Client and the store.
type ArxivFetcher struct {
	opts Options
}

// New returns an ArxivFetcher.
func New(opts Options) *ArxivFetcher {
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if opts.Config.InitialDays <= 0 {
		opts.Config.InitialDays = defaultInitial
	}
	if opts.Config.MaxResultsPerFeed <= 0 {
		opts.Config.MaxResultsPerFeed = defaultMax
	}
	if opts.PageSize <= 0 {
		opts.PageSize = defaultPageSize
	}
	opts.PageSize = min(opts.PageSize, opts.Config.MaxResultsPerFeed)
	return &ArxivFetcher{opts: opts}
}

// FetchFeed implements Fetcher. Tag feeds are a no-op. Papers are stored
// page by page; on error the Result still lists what was stored before the
// failure, and feed_state is left untouched so the next run repeats the
// window. Errors from the API wrap arxiv.ErrUnavailable/ErrBadQuery.
func (f *ArxivFetcher) FetchFeed(ctx context.Context, feed model.Feed) (Result, error) {
	res := Result{Feed: feed.Name}
	if feed.Kind() == model.FeedTag {
		return res, nil
	}
	if len(feed.Categories) == 0 && feed.Query == "" {
		return res, fmt.Errorf("fetch %s: %w: feed has no categories or query", feed.Name, arxiv.ErrBadQuery)
	}
	now := f.opts.Now()
	state, err := f.opts.Store.GetFeedState(ctx, feed.Name)
	if err != nil {
		return res, fmt.Errorf("fetch %s: %w", feed.Name, err)
	}
	cutoff := f.cutoff(state, now)
	switch {
	case !f.opts.Since.IsZero():
		cutoff = f.opts.Since
	case f.opts.LatestDay:
		cutoff = now.Add(-LatestDayLookback)
	}
	dayFixed := false // LatestDay: the cutoff was raised to the newest day

	limit := f.opts.Config.MaxResultsPerFeed
	seen := map[string]bool{}
	newest := state.LastSubmittedAt
	q := arxiv.Query{Categories: feed.Categories, Expr: feed.Query, SubmittedAfter: cutoff, MaxResults: f.opts.PageSize}
	done := false
	for !done && res.Fetched < limit {
		page, err := f.opts.Client.Query(ctx, q)
		if err != nil {
			return res, fmt.Errorf("fetch %s: %w", feed.Name, err)
		}
		var batch []model.Paper
		for _, p := range page.Papers {
			if f.opts.LatestDay && !dayFixed {
				dayFixed = true
				y, m, d := p.Published.UTC().Date()
				cutoff = time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
			}
			if p.Published.Before(cutoff) {
				done = true // sorted newest first: everything after is older
				break
			}
			if seen[p.ID] {
				continue
			}
			if res.Fetched+len(batch) >= limit {
				res.Truncated = true
				continue
			}
			seen[p.ID] = true
			batch = append(batch, p)
			if p.Published.After(newest) {
				newest = p.Published
			}
		}
		if len(batch) > 0 {
			added, err := f.opts.Store.UpsertPapers(ctx, feed.Name, batch)
			if err != nil {
				return res, fmt.Errorf("fetch %s: %w", feed.Name, err)
			}
			res.Added = append(res.Added, added...)
			res.Fetched += len(batch)
		}
		q.Start += len(page.Papers)
		if len(page.Papers) == 0 || q.Start >= page.Total {
			done = true
		}
	}
	if !done {
		res.Truncated = true // stopped at the limit with pages left
	}

	st := model.FeedState{Feed: feed.Name, LastFetchAt: now, LastSubmittedAt: newest}
	if err := f.opts.Store.SetFeedState(ctx, st); err != nil {
		return res, fmt.Errorf("fetch %s: %w", feed.Name, err)
	}
	return res, nil
}

// cutoff is the start of the fetch window: the newest known submission (or
// the last fetch if the feed was empty so far) minus the overlap, or
// InitialDays back on the first run.
func (f *ArxivFetcher) cutoff(st model.FeedState, now time.Time) time.Time {
	switch {
	case !st.LastSubmittedAt.IsZero():
		return st.LastSubmittedAt.Add(-overlap)
	case !st.LastFetchAt.IsZero():
		return st.LastFetchAt.Add(-overlap)
	default:
		return now.AddDate(0, 0, -f.opts.Config.InitialDays)
	}
}

var _ Fetcher = (*ArxivFetcher)(nil)

// Stub is a placeholder Fetcher kept for callers wired before M1; it
// fetches nothing.
type Stub struct{}

// FetchFeed implements Fetcher.
func (Stub) FetchFeed(_ context.Context, feed model.Feed) (Result, error) {
	return Result{Feed: feed.Name}, nil
}

var _ Fetcher = Stub{}
