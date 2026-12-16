package pipeline

import (
	"sync"
	"time"
)

// signal is a broadcast wake-up: wait returns a channel that is closed by
// the next notify. Take the channel before checking for work, so a notify
// between the check and the select is not lost.
type signal struct {
	mu sync.Mutex
	ch chan struct{}
}

func newSignal() *signal { return &signal{ch: make(chan struct{})} }

func (s *signal) wait() <-chan struct{} {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.ch
}

func (s *signal) notify() {
	s.mu.Lock()
	defer s.mu.Unlock()
	close(s.ch)
	s.ch = make(chan struct{})
}

// clampWait bounds a sleep computed from the (injectable) clock.
func clampWait(d time.Duration) time.Duration {
	return min(max(d, minWait), maxIdleWait)
}
