package arxiv

import (
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const (
	defaultPageSize = 100
	maxPageSize     = 2000
	dateLayout      = "200601021504" // submittedDate range bound, UTC
)

// params builds the URL query of q. now is the upper bound of the
// submittedDate range (padded by a day against clock skew on either side).
func (q Query) params(now time.Time) (url.Values, error) {
	var terms []string
	if cats := nonEmpty(q.Categories); len(cats) > 0 {
		for i, c := range cats {
			cats[i] = "cat:" + c
		}
		terms = append(terms, strings.Join(cats, " OR "))
	}
	if expr := strings.TrimSpace(q.Expr); expr != "" {
		terms = append(terms, expr)
	}
	if !q.SubmittedAfter.IsZero() {
		terms = append(terms, fmt.Sprintf("submittedDate:[%s TO %s]",
			q.SubmittedAfter.UTC().Format(dateLayout), now.UTC().Add(24*time.Hour).Format(dateLayout)))
	}
	ids := nonEmpty(q.IDs)
	if len(terms) == 0 && len(ids) == 0 {
		return nil, fmt.Errorf("%w: empty query", ErrBadQuery)
	}
	if q.Start < 0 {
		return nil, fmt.Errorf("%w: negative start %d", ErrBadQuery, q.Start)
	}
	if len(terms) > 1 {
		for i, t := range terms {
			terms[i] = group(t)
		}
	}

	size := q.MaxResults
	switch {
	case size <= 0:
		size = defaultPageSize
	case size > maxPageSize:
		size = maxPageSize
	}

	v := url.Values{}
	if len(terms) > 0 {
		v.Set("search_query", strings.Join(terms, " AND "))
	}
	if len(ids) > 0 {
		v.Set("id_list", strings.Join(ids, ","))
	}
	v.Set("sortBy", "submittedDate")
	v.Set("sortOrder", "descending")
	v.Set("start", strconv.Itoa(q.Start))
	v.Set("max_results", strconv.Itoa(size))
	return v, nil
}

// group parenthesises a term that is AND-ed with others unless it is a
// single token (cat:cs.CL) or a date range.
func group(s string) string {
	if !strings.ContainsRune(s, ' ') || strings.HasPrefix(s, "submittedDate:[") {
		return s
	}
	return "(" + s + ")"
}

func nonEmpty(in []string) []string {
	out := make([]string, 0, len(in))
	for _, s := range in {
		if s = strings.TrimSpace(s); s != "" {
			out = append(out, s)
		}
	}
	return out
}
