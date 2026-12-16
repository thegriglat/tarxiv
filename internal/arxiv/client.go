package arxiv

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// Defaults for Options.
const (
	DefaultBaseURL     = "https://export.arxiv.org/api/query"
	DefaultMinInterval = 3 * time.Second
	DefaultRetries     = 3
	DefaultBackoff     = 5 * time.Second

	maxBackoff    = 2 * time.Minute
	maxBodyBytes  = 64 << 20
	errBodyPrefix = 512
)

// UserAgent returns the User-Agent tarxiv sends, e.g.
// "tarxiv/1.2.0 (+https://github.com/thegriglat/tarxiv)".
func UserAgent(version string) string {
	if version == "" {
		version = "dev"
	}
	return "tarxiv/" + version + " (+https://github.com/thegriglat/tarxiv)"
}

// Options configures HTTPClient. Zero fields take defaults.
type Options struct {
	BaseURL     string        // default DefaultBaseURL (http:// redirects to https://)
	UserAgent   string        // default UserAgent("dev")
	MinInterval time.Duration // between request starts; default 3s

	HTTPClient *http.Client  // default: a client with a 60 s timeout
	Clock      Clock         // default: wall clock (tests inject a fake)
	Retries    int           // extra attempts on 5xx/429/network errors; default 3, < 0 disables
	Backoff    time.Duration // first retry delay, doubled each time (Retry-After wins); default 5s
}

// HTTPClient is the Client implementation over net/http. It is safe for
// concurrent use; all callers share one rate limiter.
type HTTPClient struct {
	opts    Options
	limiter *limiter
}

// New returns an HTTPClient.
func New(opts Options) *HTTPClient {
	if opts.BaseURL == "" {
		opts.BaseURL = DefaultBaseURL
	}
	if opts.UserAgent == "" {
		opts.UserAgent = UserAgent("")
	}
	if opts.MinInterval <= 0 {
		opts.MinInterval = DefaultMinInterval
	}
	if opts.HTTPClient == nil {
		opts.HTTPClient = &http.Client{Timeout: 60 * time.Second}
	}
	if opts.Clock == nil {
		opts.Clock = realClock{}
	}
	switch {
	case opts.Retries == 0:
		opts.Retries = DefaultRetries
	case opts.Retries < 0:
		opts.Retries = 0
	}
	if opts.Backoff <= 0 {
		opts.Backoff = DefaultBackoff
	}
	return &HTTPClient{opts: opts, limiter: newLimiter(opts.MinInterval, opts.Clock)}
}

// transientError is a failure worth retrying.
type transientError struct {
	err        error
	retryAfter time.Duration // from the Retry-After header; 0 = use backoff
}

func (e *transientError) Error() string { return e.err.Error() }
func (e *transientError) Unwrap() error { return e.err }

// errEmptyPage marks arXiv's known flake: an empty page although
// start < totalResults.
var errEmptyPage = errors.New("empty page before end of results")

// Query implements Client. Errors wrap ErrBadQuery (rejected query),
// ErrUnavailable (network, 5xx, 429 after retries) or the context error.
func (c *HTTPClient) Query(ctx context.Context, q Query) (Page, error) {
	params, err := q.params(c.opts.Clock.Now())
	if err != nil {
		return Page{}, err
	}
	reqURL := c.opts.BaseURL + "?" + params.Encode()

	backoff := c.opts.Backoff
	var last Page
	for attempt := 0; ; attempt++ {
		page, err := c.do(ctx, reqURL)
		if err == nil && len(page.Papers) == 0 && page.Start < page.Total && len(q.IDs) == 0 {
			last, err = page, &transientError{err: errEmptyPage}
		}
		var te *transientError
		if err == nil || !errors.As(err, &te) {
			return page, err
		}
		if ctxErr := ctx.Err(); ctxErr != nil {
			return Page{}, ctxErr
		}
		if attempt >= c.opts.Retries {
			if errors.Is(err, errEmptyPage) {
				return last, nil // genuinely nothing more to read
			}
			return Page{}, fmt.Errorf("%w: %w", ErrUnavailable, err)
		}
		wait := backoff
		if te.retryAfter > 0 {
			wait = te.retryAfter
		}
		if err := sleep(ctx, c.opts.Clock, min(wait, maxBackoff)); err != nil {
			return Page{}, err
		}
		backoff = min(backoff*2, maxBackoff)
	}
}

// do performs one rate-limited request.
func (c *HTTPClient) do(ctx context.Context, reqURL string) (Page, error) {
	if err := c.limiter.wait(ctx); err != nil {
		return Page{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, reqURL, nil)
	if err != nil {
		return Page{}, fmt.Errorf("%w: %w", ErrBadQuery, err)
	}
	req.Header.Set("User-Agent", c.opts.UserAgent)
	req.Header.Set("Accept", "application/atom+xml")
	resp, err := c.opts.HTTPClient.Do(req)
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return Page{}, ctxErr
		}
		return Page{}, &transientError{err: fmt.Errorf("request: %w", err)}
	}
	defer resp.Body.Close()
	body := io.LimitReader(resp.Body, maxBodyBytes)

	switch code := resp.StatusCode; {
	case code == http.StatusOK:
		page, err := parseFeed(body)
		return page, classifyParse(err)
	case code == http.StatusTooManyRequests || code >= 500:
		_, _ = io.Copy(io.Discard, body)
		return Page{}, &transientError{
			err:        fmt.Errorf("http %d", code),
			retryAfter: retryAfter(resp.Header.Get("Retry-After")),
		}
	case code == http.StatusBadRequest:
		data, _ := io.ReadAll(body)
		if _, err := parseFeed(bytes.NewReader(data)); err != nil {
			var ae *apiError
			if errors.As(err, &ae) {
				return Page{}, fmt.Errorf("%w: %s", ErrBadQuery, ae.msg)
			}
		}
		return Page{}, fmt.Errorf("%w: http 400: %s", ErrBadQuery, snippet(data))
	default:
		data, _ := io.ReadAll(io.LimitReader(body, errBodyPrefix))
		return Page{}, fmt.Errorf("%w: http %d: %s", ErrUnavailable, code, snippet(data))
	}
}

// classifyParse maps parse failures of a 200 response: an arXiv error entry
// is a bad query; anything else (an HTML proxy page, truncated XML) means
// the API is not really reachable.
func classifyParse(err error) error {
	if err == nil {
		return nil
	}
	var ae *apiError
	if errors.As(err, &ae) {
		return fmt.Errorf("%w: %s", ErrBadQuery, ae.msg)
	}
	return fmt.Errorf("%w: %w", ErrUnavailable, err)
}

func retryAfter(h string) time.Duration {
	if n, err := strconv.Atoi(strings.TrimSpace(h)); err == nil && n > 0 {
		return time.Duration(n) * time.Second
	}
	return 0
}

func snippet(b []byte) string {
	s := clean(string(b))
	if len(s) > 200 {
		s = s[:200] + "…"
	}
	return s
}

var _ Client = (*HTTPClient)(nil)
