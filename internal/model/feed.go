package model

import "time"

// FeedKind distinguishes arXiv feeds from local tag feeds.
type FeedKind int

// Feed kinds.
const (
	FeedArxiv FeedKind = iota // categories and/or query against the arXiv API
	FeedTag                   // local filter by an accepted tag
)

// Feed is a named feed from the config (REQUIREMENTS F1).
type Feed struct {
	Name       string   `yaml:"name"`
	Categories []string `yaml:"categories,omitempty"`
	Query      string   `yaml:"query,omitempty"`
	Tag        string   `yaml:"tag,omitempty"`
}

// Kind returns FeedTag when the feed is a tag feed.
func (f Feed) Kind() FeedKind {
	if f.Tag != "" {
		return FeedTag
	}
	return FeedArxiv
}

// FeedState is the incremental fetch state of an arXiv feed.
type FeedState struct {
	Feed            string
	LastFetchAt     time.Time // last successful fetch; zero if never fetched
	LastSubmittedAt time.Time // newest submittedDate seen in that feed
}
