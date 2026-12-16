package model

import "testing"

func TestStageNext(t *testing.T) {
	tests := []struct {
		in, want Stage
	}{
		{StageDownload, StageExtract},
		{StageExtract, StageSummarize},
		{StageSummarize, StageEmbed},
		{StageEmbed, ""},
		{StageFetch, ""},
	}
	for _, tt := range tests {
		if got := tt.in.Next(); got != tt.want {
			t.Errorf("%s.Next() = %q, want %q", tt.in, got, tt.want)
		}
	}
	for _, s := range JobStages {
		if !s.IsJob() {
			t.Errorf("%s.IsJob() = false", s)
		}
	}
	if StageFetch.IsJob() || StageModel.IsJob() {
		t.Error("fetch/model must not be job stages")
	}
}

func TestFeedKind(t *testing.T) {
	if (Feed{Name: "a", Categories: []string{"cs.CL"}}).Kind() != FeedArxiv {
		t.Error("want arxiv feed")
	}
	if (Feed{Name: "b", Tag: "rag"}).Kind() != FeedTag {
		t.Error("want tag feed")
	}
}

func TestProgressGet(t *testing.T) {
	p := Progress{Stages: []StageProgress{{Stage: StageSummarize, State: StageActive, Done: 1, Total: 3}}}
	if got := p.Get(StageSummarize); got.Done != 1 {
		t.Errorf("Get = %+v", got)
	}
	if got := p.Get(StageEmbed); got.State != StageIdle || got.Stage != StageEmbed {
		t.Errorf("missing stage = %+v", got)
	}
}
