package store

import (
	"context"
	"math"
	"reflect"
	"testing"

	"github.com/thegriglat/tarxiv/internal/model"
)

func TestFTSQuery(t *testing.T) {
	tests := []struct{ in, want string }{
		{"", ""},
		{"  ?! ", ""},
		{"late chunk", `"late" OR "chunk"`},
		{`abs:"RAG" AND (x`, `"abs" OR "RAG" OR "AND" OR "x"`},
		{"ускорение attention", `"ускорение" OR "attention"`},
	}
	for _, tt := range tests {
		if got := FTSQuery(tt.in); got != tt.want {
			t.Errorf("FTSQuery(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}
}

func TestSearchFTS(t *testing.T) {
	ctx := context.Background()
	s, _ := newTestStore(t)
	a, b, c := paper("a", 1), paper("b", 2), paper("c", 3)
	a.Title, a.Abstract = "Late chunking for retrieval", "We embed first and chunk later."
	b.Title, b.Abstract = "Mixture of experts routing", "Entropy based routing."
	c.Title, c.Abstract = "Unrelated", "Nothing here."
	mustUpsert(t, s, "rag", a, b, c)
	must(t, s.SaveSummary(ctx, model.Summary{PaperID: "c", OneLiner: "ускорение attention на длинном контексте",
		Problem: "длинный контекст", Source: model.SourcePDF, Tags: []string{"long-context"}}))
	// Re-upsert must keep summary columns in the index.
	mustUpsert(t, s, "rag", c)

	tests := []struct {
		query string
		want  []string
	}{
		{"chunking", []string{"a"}},
		{"routing experts", []string{"b"}},
		{"ускорение attention", []string{"c"}},
		{"long-context", []string{"c"}},
		{`"; DROP TABLE papers; --`, nil},
		{"", nil},
	}
	for _, tt := range tests {
		t.Run(tt.query, func(t *testing.T) {
			hits, err := s.SearchFTS(ctx, tt.query, 10)
			must(t, err)
			var got []string
			for _, h := range hits {
				got = append(got, h.PaperID)
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("got %v, want %v", got, tt.want)
			}
		})
	}
}

// unitVec returns a 1024-dim vector pointing mostly along axis i.
func unitVec(i int, noise float32) []float32 {
	v := make([]float32, EmbeddingDim)
	v[i] = 1
	v[(i+1)%EmbeddingDim] = noise
	return v
}

func TestVectorSearch(t *testing.T) {
	ctx := context.Background()
	s, _ := newTestStore(t)
	mustUpsert(t, s, "rag", paper("a", 1), paper("b", 2), paper("c", 3))
	must(t, s.UpsertEmbedding(ctx, "a", unitVec(0, 0)))
	must(t, s.UpsertEmbedding(ctx, "b", unitVec(1, 0)))
	must(t, s.UpsertEmbedding(ctx, "c", unitVec(2, 0)))
	must(t, s.UpsertEmbedding(ctx, "c", unitVec(0, 0.5))) // replace: c now close to a

	hits, err := s.NearestPapers(ctx, unitVec(0, 0.1), 2)
	must(t, err)
	if len(hits) != 2 || hits[0].PaperID != "a" || hits[1].PaperID != "c" {
		t.Fatalf("hits = %+v", hits)
	}
	if hits[0].Score < 0 || hits[0].Score > hits[1].Score || math.IsNaN(hits[0].Score) {
		t.Errorf("distances not ascending: %+v", hits)
	}
	if err := s.UpsertEmbedding(ctx, "a", []float32{1, 2}); err == nil {
		t.Error("wrong dimension accepted")
	}
	if _, err := s.NearestPapers(ctx, []float32{1}, 2); err == nil {
		t.Error("wrong query dimension accepted")
	}
}
