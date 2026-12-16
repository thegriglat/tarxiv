package pdf

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func body(n int) string {
	return strings.Repeat("Dense retrieval with late chunking keeps the context of every chunk. ", n)
}

func TestTrimForLLMCutsBackMatter(t *testing.T) {
	main := "1 Introduction\n\n" + body(20) + "\n\n5 Conclusion\n\nIt works."
	tests := []struct {
		name, tail string
	}{
		{"references", "\n\nReferences\n\n[1] A. Doe. Paper. 2020."},
		{"numbered references", "\n\n6 References\n\n[1] A. Doe."},
		{"bibliography caps", "\n\nBIBLIOGRAPHY\n\n[1] A. Doe."},
		{"acknowledgments", "\n\nAcknowledgments\n\nWe thank X.\n\nReferences\n\n[1] Y."},
		{"acknowledgements", "\n\nAcknowledgements\n\nWe thank X."},
		{"appendix", "\n\nAppendix A: Proofs\n\nProof of lemma."},
		{"appendix letter", "\n\nA. Appendix\n\nMore tables."},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := TrimForLLM(main+tt.tail, 0); got != main {
				t.Errorf("got tail %q", strings.TrimPrefix(got, main))
			}
		})
	}
}

func TestTrimForLLMKeepsEarlyAndInlineMentions(t *testing.T) {
	// A heading-like line in the first quarter (table of contents) and a
	// sentence starting with "Appendix" are not cut points.
	text := "Contents\nReferences\n\n" + body(20) + "\n\nAppendix B contains the proofs.\n\n" + body(5)
	if got := TrimForLLM(text, 0); got != strings.TrimSpace(text) {
		t.Errorf("text was cut: %d of %d bytes", len(got), len(text))
	}
}

func TestTrimForLLMBudget(t *testing.T) {
	text := body(200) // ~14k chars
	got := TrimForLLM(text, 1000)
	limit := int(1000 * CharsPerToken)
	if n := utf8.RuneCountInString(got); n > limit+len("\n[…]") || n < limit*8/10 {
		t.Errorf("len = %d, limit %d", n, limit)
	}
	if !strings.HasSuffix(got, "chunk.\n[…]") {
		t.Errorf("not cut at a sentence end: %q", got[len(got)-40:])
	}
	if small := "short text"; TrimForLLM(small, 1000) != small {
		t.Error("short text changed")
	}
}

func TestTrimForLLMUTF8(t *testing.T) {
	text := strings.Repeat("плотный поиск ", 1000)
	got := TrimForLLM(text, 100)
	if !utf8.ValidString(got) {
		t.Error("invalid UTF-8")
	}
	if n := utf8.RuneCountInString(got); n > 360 {
		t.Errorf("runes = %d", n)
	}
}

func TestTruncateReportsCut(t *testing.T) {
	if _, cut := Truncate(body(10), 10000); cut {
		t.Error("short text reported as cut")
	}
	got, cut := Truncate(body(200), 1000)
	if !cut || utf8.RuneCountInString(got) > 3000+len("\n[…]") {
		t.Errorf("cut=%v len=%d", cut, utf8.RuneCountInString(got))
	}
}

func TestTextBudget(t *testing.T) {
	tests := []struct{ budget, ctx, predict, want int }{
		{16000, 24576, 1024, 16000},               // fits: 16000 + 2500 + 1024 < 24576
		{24000, 24576, 1024, 24576 - 1024 - 2500}, // capped by the context window
		{16000, 8192, 1024, 8192 - 1024 - 2500},
		{16000, 0, 1024, 16000}, // unknown context
		{0, 24576, 1024, 24576 - 1024 - 2500},
		{16000, 3000, 1024, MinTextBudget},
	}
	for _, tt := range tests {
		if got := TextBudget(tt.budget, tt.ctx, tt.predict); got != tt.want {
			t.Errorf("TextBudget(%d, %d, %d) = %d, want %d", tt.budget, tt.ctx, tt.predict, got, tt.want)
		}
	}
	// 16000 tokens of text at 3 chars/token is the ~48k characters of docs/BENCH.md.
	if n := int(16000 * CharsPerToken); n != 48000 {
		t.Errorf("chars %d", n)
	}
}
