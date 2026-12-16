package arxiv

import (
	"context"
	"sync"
	"time"
)

// Clock abstracts time for the rate limiter and retry backoff.
type Clock interface {
	Now() time.Time
	After(d time.Duration) <-chan time.Time
}

type realClock struct{}

func (realClock) Now() time.Time                         { return time.Now() }
func (realClock) After(d time.Duration) <-chan time.Time { return time.After(d) }

// limiter spaces request starts at least interval apart across goroutines.
// Each caller reserves the next free slot under the mutex and then waits
// for it without holding the lock.
type limiter struct {
	mu       sync.Mutex
	next     time.Time // earliest start of the next request
	interval time.Duration
	clock    Clock
}

func newLimiter(interval time.Duration, clock Clock) *limiter {
	return &limiter{interval: interval, clock: clock}
}

// wait blocks until the caller may send a request. A slot reserved by a
// cancelled caller stays consumed, which only makes the limiter stricter.
func (l *limiter) wait(ctx context.Context) error {
	l.mu.Lock()
	now := l.clock.Now()
	at := l.next
	if at.Before(now) {
		at = now
	}
	l.next = at.Add(l.interval)
	l.mu.Unlock()
	return sleep(ctx, l.clock, at.Sub(now))
}

// sleep waits for d or until ctx is done.
func sleep(ctx context.Context, clock Clock, d time.Duration) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if d <= 0 {
		return nil
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-clock.After(d):
		return nil
	}
}
