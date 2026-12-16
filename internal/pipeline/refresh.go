package pipeline

import (
	"context"
	"time"

	"github.com/thegriglat/tarxiv/internal/model"
)

// DefaultRefreshInterval is fetch.refresh_interval when it is not set.
const DefaultRefreshInterval = time.Hour

// RefreshInterval resolves fetch.refresh_interval: nil means the default
// (1h), 0 (or less) disables the periodic refresh.
func RefreshInterval(cfg *time.Duration) time.Duration {
	if cfg == nil {
		return DefaultRefreshInterval
	}
	return max(*cfg, 0)
}

// DueFeeds decides which feeds an automatic refresh fetches now. last maps
// a feed to the end of its last successful fetch by any process (zero:
// never fetched). A feed is due when it was never fetched or its last fetch
// is at least interval old. next is when the earliest feed that is not due
// becomes due (zero if all are due).
//
// interval <= 0 disables the periodic refresh, not the startup fetch:
// every feed is due and next is zero.
func DueFeeds(feeds []string, last map[string]time.Time, now time.Time, interval time.Duration) (due []string, next time.Time) {
	for _, f := range feeds {
		at := last[f]
		if interval <= 0 || at.IsZero() || now.Sub(at) >= interval {
			due = append(due, f)
			continue
		}
		if at := at.Add(interval); next.IsZero() || at.Before(next) {
			next = at
		}
	}
	return due, next
}

// refreshLoop is the automatic fetch of the TUI (Deps.AutoRefresh). At
// start it fetches only the feeds whose last successful fetch, by this or
// another process (e.g. a cron `tarxiv fetch`), is older than
// fetch.refresh_interval; then it fetches each feed again one interval
// after its last successful fetch. A manual Refetch (R) always fetches.
func (r *Runner) refreshLoop(ctx context.Context) {
	interval := RefreshInterval(r.deps.Config.Fetch.RefreshInterval)
	// triggered: when this loop last queued a feed. A queued feed may take a
	// while (or fail, offline) before feed_state moves; until then the
	// trigger time counts as its last fetch, so it is not queued again.
	triggered := map[string]time.Time{}
	for {
		wake := r.refreshWake.wait()
		now := r.now()
		names := r.arxivFeedNames()
		last := make(map[string]time.Time, len(names))
		for _, name := range names {
			st, err := r.deps.Store.GetFeedState(ctx, name)
			if err != nil {
				if ctx.Err() != nil {
					return
				}
				r.log.Warn("feed state", "feed", name, "err", err)
			}
			last[name] = st.LastFetchAt
			if t := triggered[name]; t.After(last[name]) {
				last[name] = t
			}
		}
		due, next := DueFeeds(names, last, now, interval)
		if len(due) > 0 {
			r.log.Info("auto refresh", "feeds", due, "interval", interval)
			for _, name := range due {
				triggered[name] = now
			}
			r.queueFeeds(due)
		}
		if interval <= 0 {
			return // startup fetch only
		}
		if next.IsZero() {
			next = now.Add(interval)
		}
		if !sleep(ctx, next.Sub(r.now()), wake) {
			return
		}
	}
}

// arxivFeedNames returns the known arXiv feeds.
func (r *Runner) arxivFeedNames() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []string
	for _, f := range r.feedDefs {
		if f.Kind() == model.FeedArxiv {
			out = append(out, f.Name)
		}
	}
	return out
}

// queueFeeds appends feeds to the fetch queue without the manual-refetch
// side effects (an offline back-off is respected).
func (r *Runner) queueFeeds(names []string) {
	r.mu.Lock()
	for _, name := range names {
		if !contains(r.feeds, name) {
			r.feeds = append(r.feeds, name)
		}
	}
	r.mu.Unlock()
	r.wake[model.StageFetch].notify()
	r.notify()
}
