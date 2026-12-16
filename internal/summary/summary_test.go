package summary

import (
	"testing"

	"github.com/thegriglat/tarxiv/internal/model"
)

func TestEmbedText(t *testing.T) {
	tests := []struct {
		name string
		p    model.Paper
		s    model.Summary
		want string
	}{
		{"full", model.Paper{Title: "T"}, model.Summary{Topic: "t", OneLiner: "o", Problem: "p", Approach: "a",
			Results: []string{"r1", "r2"}, Prerequisites: []string{"x", "y"}, Tags: []string{"rag", "eval"}},
			"T\nt\no\np\na\nr1\nr2\nx, y\nrag, eval"},
		{"skips empty", model.Paper{Title: "T"}, model.Summary{OneLiner: " o ", Results: []string{""}}, "T\no"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := EmbedText(tt.p, tt.s); got != tt.want {
				t.Errorf("got %q, want %q", got, tt.want)
			}
		})
	}
}
