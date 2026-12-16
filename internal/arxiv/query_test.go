package arxiv

import (
	"errors"
	"testing"
	"time"
)

func TestQueryParams(t *testing.T) {
	now := time.Date(2024, 12, 5, 12, 30, 0, 0, time.UTC)
	after := time.Date(2024, 12, 1, 8, 15, 0, 0, time.FixedZone("CET", 3600))
	tests := []struct {
		name   string
		q      Query
		search string
		ids    string
		start  string
		max    string
	}{
		{
			name:   "one category",
			q:      Query{Categories: []string{"cs.CL"}},
			search: "cat:cs.CL", start: "0", max: "100",
		},
		{
			name:   "categories OR-ed",
			q:      Query{Categories: []string{"cs.CL", " cs.IR ", ""}, MaxResults: 50, Start: 100},
			search: "cat:cs.CL OR cat:cs.IR", start: "100", max: "50",
		},
		{
			name:   "categories AND expression",
			q:      Query{Categories: []string{"cs.CL", "cs.IR"}, Expr: `abs:"retrieval augmented" OR abs:RAG`},
			search: `(cat:cs.CL OR cat:cs.IR) AND (abs:"retrieval augmented" OR abs:RAG)`, start: "0", max: "100",
		},
		{
			name:   "single tokens are not grouped",
			q:      Query{Categories: []string{"cs.CL"}, Expr: "au:hinton"},
			search: "cat:cs.CL AND au:hinton", start: "0", max: "100",
		},
		{
			name:   "date range in UTC",
			q:      Query{Categories: []string{"cs.CL", "cs.IR"}, SubmittedAfter: after},
			search: "(cat:cs.CL OR cat:cs.IR) AND submittedDate:[202412010715 TO 202412061230]",
			start:  "0", max: "100",
		},
		{
			name:   "expression only with date",
			q:      Query{Expr: "ti:transformer", SubmittedAfter: after, MaxResults: 5000},
			search: "ti:transformer AND submittedDate:[202412010715 TO 202412061230]",
			start:  "0", max: "2000",
		},
		{
			name: "id list",
			q:    Query{IDs: []string{"2412.01234", "hep-th/9901001v1"}},
			ids:  "2412.01234,hep-th/9901001v1", start: "0", max: "100",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			v, err := tt.q.params(now)
			if err != nil {
				t.Fatal(err)
			}
			for key, want := range map[string]string{
				"search_query": tt.search, "id_list": tt.ids, "start": tt.start, "max_results": tt.max,
				"sortBy": "submittedDate", "sortOrder": "descending",
			} {
				if got := v.Get(key); got != want {
					t.Errorf("%s = %q, want %q", key, got, want)
				}
			}
		})
	}
}

func TestQueryParamsInvalid(t *testing.T) {
	for name, q := range map[string]Query{
		"empty":          {},
		"blank entries":  {Categories: []string{" "}, IDs: []string{""}},
		"negative start": {Categories: []string{"cs.CL"}, Start: -1},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := q.params(time.Now()); !errors.Is(err, ErrBadQuery) {
				t.Fatalf("err = %v, want ErrBadQuery", err)
			}
		})
	}
}
