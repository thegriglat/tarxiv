package store

import (
	"context"
	"reflect"
	"slices"
	"testing"
)

func TestSearchFTSMatch(t *testing.T) {
	ctx := context.Background()
	s, _ := newTestStore(t)
	a, b := paper("a", 1), paper("b", 2)
	a.Title, a.Abstract = "Late chunking for retrieval", "We embed first and chunk later."
	b.Title, b.Abstract = "Mixture of experts routing", "Entropy based routing."
	mustUpsert(t, s, "rag", a, b)

	for _, tt := range []struct {
		match string
		want  []string
	}{
		{`"chunk"*`, []string{"a"}},
		{`"rout"* OR "late"`, []string{"b", "a"}},
		{``, nil},
	} {
		hits, err := s.SearchFTSMatch(ctx, tt.match, 10)
		must(t, err)
		var got []string
		for _, h := range hits {
			got = append(got, h.PaperID)
		}
		if len(got) != len(tt.want) || (len(got) > 0 && !reflect.DeepEqual(sortedCopy(got), sortedCopy(tt.want))) {
			t.Errorf("%s: got %v, want %v", tt.match, got, tt.want)
		}
	}
	if _, err := s.SearchFTSMatch(ctx, `"unterminated`, 10); err == nil {
		t.Error("want syntax error")
	}
}

func sortedCopy(s []string) []string {
	c := slices.Clone(s)
	slices.Sort(c)
	return c
}
