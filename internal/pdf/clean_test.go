package pdf

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCleanFixture(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "testdata", "pdf", "raw_moe.txt"))
	if err != nil {
		t.Fatal(err)
	}
	want := strings.Join([]string{
		"Sparse Routing for Mixture of Experts",
		"1 Introduction",
		"Mixture-of-experts models route each token to a small subset of experts. The routing network is trained jointly with the experts, which often leads to load imbalance.",
		"We propose entropy-regularized routing that reduces imbalance by a factor of three. fine-tuning is not required.",
		"2.1 Setup",
		"We train on 8 GPUs with 2 experts per token.",
		"References",
		"[1] N. Shazeer. Outrageously large neural networks. 2017.\n[2] W. Fedus. Switch transformers. 2021.",
	}, "\n\n")
	if got := Clean(string(raw)); got != want {
		t.Errorf("Clean mismatch\n--- got ---\n%s\n--- want ---\n%s", got, want)
	}
}

func TestClean(t *testing.T) {
	tests := []struct {
		name, in, want string
	}{
		{"dehyphenate", "contextu-\nalization works", "contextualization works"},
		{"keep compound before capital", "retrieval-\nAugmented", "retrieval- Augmented"},
		{"keep dash after digit", "pages 1-\nnext", "pages 1- next"},
		{"collapse spaces", "a  \t b c", "a b c"},
		{"paragraphs", "one\ntwo\n\n\n\nthree", "one two\n\nthree"},
		{"heading after sentence", "end of text.\n3 Results\nWe win.", "end of text.\n\n3 Results\n\nWe win."},
		{"no heading mid-sentence", "we use\n2 GPUs for training", "we use 2 GPUs for training"},
		{"soft hyphen", "co­operation", "cooperation"},
		{"single page number", "Text.\n\n7\n", "Text."},
		{"crlf", "a\r\nb", "a b"},
		{"empty", "", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := Clean(tt.in); got != tt.want {
				t.Errorf("Clean(%q) = %q, want %q", tt.in, got, tt.want)
			}
		})
	}
}

func TestCleanRepeatedHeaders(t *testing.T) {
	words := []string{"alpha", "beta", "gamma", "delta"}
	var pages []string
	for i, w := range words {
		pages = append(pages, "Journal of Things, Vol. 3\nBody text about "+w+".\n\nPage "+string(rune('1'+i)))
	}
	got := Clean(strings.Join(pages, "\f"))
	if strings.Contains(got, "Journal") || strings.Contains(got, "Page") {
		t.Errorf("headers/footers kept:\n%s", got)
	}
	if strings.Count(got, "Body text") != 4 {
		t.Errorf("body lost:\n%s", got)
	}
}
