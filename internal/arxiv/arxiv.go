// Package arxiv is a client for the arXiv Atom API (export.arxiv.org/api/query):
// query building, pagination, a 1 request / 3 s rate limit, retries and Atom
// parsing into model.Paper.
//
// Owner: wave-B agent "arxiv" (M1). Contract: Client, Query, Page, errors.
package arxiv

import (
	"context"
	"errors"
	"time"

	"github.com/thegriglat/tarxiv/internal/model"
)

// Errors returned by Client implementations (wrapped).
var (
	// ErrUnavailable means the API could not be reached (offline, DNS, 5xx
	// after retries). The pipeline shows "API ✗ offline" and keeps working.
	ErrUnavailable = errors.New("arxiv: unavailable")
	// ErrBadQuery means the API rejected the query.
	ErrBadQuery = errors.New("arxiv: bad query")
)

// Query describes one page of an arXiv API search.
type Query struct {
	Categories []string // OR-ed (cat:cs.CL OR cat:cs.IR)
	Expr       string   // raw arXiv expression (abs:"x" AND au:y), AND-ed with Categories
	IDs        []string // id_list; may be combined with an empty search

	// SubmittedAfter restricts to submittedDate > this time; zero = no bound.
	SubmittedAfter time.Time

	Start      int // offset for pagination
	MaxResults int // page size (<= 2000)
	// Results are always sorted by submittedDate, descending.
}

// Page is one page of results.
type Page struct {
	Papers []model.Paper // Status/Favorite/FetchedAt are left zero
	Total  int           // opensearch:totalResults
	Start  int
}

// Client queries the arXiv API. Implementations must be safe for concurrent
// use and enforce the rate limit across all callers (>= 3 s between requests)
// and send a User-Agent naming tarxiv.
type Client interface {
	// Query fetches one page. Callers paginate by advancing q.Start.
	Query(ctx context.Context, q Query) (Page, error)
}
