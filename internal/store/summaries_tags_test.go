package store

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"github.com/thegriglat/tarxiv/internal/model"
)

func TestSummaries(t *testing.T) {
	ctx := context.Background()
	s, _ := newTestStore(t)
	mustUpsert(t, s, "rag", paper("a", 1), paper("b", 2))

	if _, err := s.GetSummary(ctx, "a"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing summary: %v", err)
	}
	in := model.Summary{
		PaperID: "a", OneLiner: "late chunking", Topic: "Чанкинг для dense retrieval", Kind: model.KindMethod,
		Level: 3, Prerequisites: []string{"dense retrieval", "BEIR"}, Problem: "p", Approach: "ap",
		Results: []string{"+4.1 nDCG"}, ReadIf: "if RAG", Tags: []string{"RAG ", "eval", "rag"}, Source: model.SourcePDF,
		Model: "tarxiv-summarizer", PromptHash: "h1",
	}
	must(t, s.SaveSummary(ctx, in))
	got, err := s.GetSummary(ctx, "a")
	must(t, err)
	want := in
	want.Tags, want.CreatedAt = []string{"eval", "rag"}, t0
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got  %+v\nwant %+v", got, want)
	}

	// The obsolete novelty/evidence columns are written empty.
	var nov, ev string
	must(t, s.db.QueryRowContext(ctx, "SELECT novelty, evidence FROM summaries WHERE paper_id = 'a'").Scan(&nov, &ev))
	if nov != "" || ev != "" {
		t.Errorf("obsolete columns = %q, %q", nov, ev)
	}

	// Replace: tags replaced too.
	in.Tags, in.PromptHash = []string{"chunking"}, "h2"
	must(t, s.SaveSummary(ctx, in))
	got, _ = s.GetSummary(ctx, "a")
	if !reflect.DeepEqual(got.Tags, []string{"chunking"}) {
		t.Errorf("tags = %v", got.Tags)
	}
	must(t, s.SaveSummary(ctx, model.Summary{PaperID: "b", OneLiner: "x", Source: model.SourceAbstract, PromptHash: "h1"}))
	stale, err := s.StaleSummaries(ctx, "h2")
	must(t, err)
	if !reflect.DeepEqual(stale, []string{"b"}) {
		t.Errorf("stale = %v", stale)
	}

	for _, bad := range []model.Summary{{OneLiner: "x", Source: model.SourcePDF}, {PaperID: "a", Source: "web"}} {
		if err := s.SaveSummary(ctx, bad); err == nil {
			t.Errorf("SaveSummary(%+v) accepted", bad)
		}
	}
}

func TestTags(t *testing.T) {
	ctx := context.Background()
	s, _ := newTestStore(t)
	mustUpsert(t, s, "rag", paper("a", 1), paper("b", 2), paper("c", 3))
	save := func(id string, tags ...string) {
		must(t, s.SaveSummary(ctx, model.Summary{PaperID: id, OneLiner: id, Source: model.SourcePDF, Tags: tags}))
	}
	save("a", "rag", "eval", "llm")
	save("b", "rag", "retrieval-augmented-generation", "llm")
	save("c", "rag", "moe")

	steps := []struct {
		name         string
		do           func() error
		wantSugg     []model.TagSuggestion
		wantAccepted []string
		paperA       [2][]string // accepted, pending
	}{
		{
			name: "initial",
			do:   func() error { return nil },
			wantSugg: []model.TagSuggestion{
				{Tag: "rag", Count: 3}, {Tag: "llm", Count: 2}, {Tag: "eval", Count: 1},
				{Tag: "moe", Count: 1}, {Tag: "retrieval-augmented-generation", Count: 1},
			},
			paperA: [2][]string{nil, {"eval", "llm", "rag"}},
		},
		{
			name: "accept, reject, alias",
			do: func() error {
				return errors.Join(s.AcceptTag(ctx, "RAG"), s.RejectTag(ctx, "llm"),
					s.AliasTag(ctx, "retrieval-augmented-generation", "rag"))
			},
			wantSugg: []model.TagSuggestion{
				{Tag: "rag", Count: 3, State: model.TagAccepted}, {Tag: "eval", Count: 1}, {Tag: "moe", Count: 1},
				{Tag: "retrieval-augmented-generation", Count: 1, State: model.TagAccepted, AliasOf: "rag"},
			},
			wantAccepted: []string{"rag"},
			paperA:       [2][]string{{"rag"}, {"eval"}},
		},
		{
			name: "alias chain is flattened and target accepted",
			do: func() error {
				return errors.Join(s.AliasTag(ctx, "rag", "retrieval"), s.AliasTag(ctx, "eval", "rag"))
			},
			wantSugg: []model.TagSuggestion{
				{Tag: "rag", Count: 3, State: model.TagAccepted, AliasOf: "retrieval"},
				{Tag: "eval", Count: 1, State: model.TagAccepted, AliasOf: "retrieval"},
				{Tag: "moe", Count: 1},
				{Tag: "retrieval-augmented-generation", Count: 1, State: model.TagAccepted, AliasOf: "retrieval"},
			},
			wantAccepted: []string{"retrieval"},
			paperA:       [2][]string{{"retrieval"}, nil},
		},
	}
	for _, st := range steps {
		t.Run(st.name, func(t *testing.T) {
			must(t, st.do())
			sugg, err := s.TagSuggestions(ctx)
			must(t, err)
			if !reflect.DeepEqual(sugg, st.wantSugg) {
				t.Errorf("suggestions:\n got %+v\nwant %+v", sugg, st.wantSugg)
			}
			acc, err := s.AcceptedTags(ctx)
			must(t, err)
			if !reflect.DeepEqual(acc, st.wantAccepted) {
				t.Errorf("accepted = %v, want %v", acc, st.wantAccepted)
			}
			a, p, err := s.PaperTags(ctx, "a")
			must(t, err)
			if !reflect.DeepEqual([2][]string{a, p}, st.paperA) {
				t.Errorf("paper a tags = %v %v, want %v", a, p, st.paperA)
			}
		})
	}

	items, err := s.ListPapers(ctx, PaperFilter{Tag: "retrieval"})
	must(t, err)
	if got := ids(items); !reflect.DeepEqual(got, []string{"a", "b", "c"}) {
		t.Errorf("tag feed = %v", got)
	}
	if err := s.AliasTag(ctx, "x", "x"); err == nil {
		t.Error("self alias accepted")
	}
	if err := s.AcceptTag(ctx, " "); err == nil {
		t.Error("empty tag accepted")
	}
}
