package pdf

import (
	"regexp"
	"strings"
	"unicode/utf8"
)

// CharsPerToken is the estimate used to turn a token budget into a text
// length. docs/BENCH.md measured 2.8–4.8 characters per gemma4 token on
// pdftotext output (formulas and tables 2.8–3.0, prose 3.6–4.2); 3 keeps
// almost every paper under the budget (docs/PROMPTS.md).
const CharsPerToken = 3.0

// PromptOverhead is the token cost of everything in the summarizer prompt
// except the paper text: SYSTEM, template, title, abstract and the tag
// vocabulary (measured 1650–1900, docs/BENCH.md) plus a margin.
const PromptOverhead = 2500

// MinTextBudget is the smallest text budget TextBudget returns.
const MinTextBudget = 1000

// TextBudget returns the token budget for the paper text: the configured
// input_token_budget, lowered if the prompt (text + PromptOverhead) and an
// answer of numPredict tokens would not fit into numCtx. numCtx <= 0 means
// unknown (the budget is returned as is).
func TextBudget(inputBudget, numCtx, numPredict int) int {
	if numCtx <= 0 {
		return inputBudget
	}
	room := numCtx - max(numPredict, 0) - PromptOverhead
	if inputBudget <= 0 || inputBudget > room {
		inputBudget = room
	}
	return max(inputBudget, MinTextBudget)
}

// cutHeadingRe matches headings of back matter that is useless for a
// summary; everything from the first such heading on is dropped.
var cutHeadingRe = regexp.MustCompile(`^(?:(?:\d{1,2}|[A-Z]|[IVX]{1,5})\.?\s+)?(?i:references|bibliography|acknowledge?ments?|appendix|appendices|supplementary materials?|literature cited)\b`)

// minCutFraction: back-matter headings earlier than this fraction of the
// text are ignored (table of contents, a sentence mentioning "Appendix A").
const minCutFraction = 0.25

// TrimForLLM cuts References/Bibliography/Acknowledgments/Appendix sections
// and truncates text to approximately tokenBudget tokens (CharsPerToken
// characters per token), preferring a paragraph or sentence boundary.
// tokenBudget <= 0 disables truncation. Pure function.
func TrimForLLM(text string, tokenBudget int) string {
	out, _ := Truncate(text, tokenBudget)
	return out
}

// Truncate is TrimForLLM that also reports whether the text was cut to the
// budget (back matter removal alone does not count).
func Truncate(text string, tokenBudget int) (string, bool) {
	text = strings.TrimSpace(cutBackMatter(text))
	if tokenBudget <= 0 {
		return text, false
	}
	maxRunes := int(float64(tokenBudget) * CharsPerToken)
	if utf8.RuneCountInString(text) <= maxRunes {
		return text, false
	}
	cut := runeOffset(text, maxRunes)
	head := text[:cut]
	// Prefer a paragraph break in the last 20%, then a sentence end or line
	// break in the last 10%, then a space.
	if i := strings.LastIndex(head, "\n\n"); i > cut*4/5 {
		head = head[:i]
	} else if i := lastSentenceEnd(head); i > cut*9/10 {
		head = head[:i]
	} else if i := strings.LastIndexAny(head, " \n"); i > cut*9/10 {
		head = head[:i]
	}
	return strings.TrimSpace(head) + "\n[…]", true
}

// cutBackMatter drops everything from the first back-matter heading located
// after minCutFraction of the text.
func cutBackMatter(text string) string {
	minPos := int(float64(len(text)) * minCutFraction)
	pos := 0
	for _, line := range strings.SplitAfter(text, "\n") {
		start := pos
		pos += len(line)
		if start < minPos {
			continue
		}
		l := strings.TrimSpace(line)
		if l == "" || !cutHeadingRe.MatchString(l) {
			continue
		}
		if utf8.RuneCountInString(l) > 60 || len(strings.Fields(l)) > 6 || strings.HasSuffix(l, ".") {
			continue // a sentence, not a heading
		}
		return text[:start]
	}
	return text
}

// runeOffset returns the byte offset of the n-th rune of s.
func runeOffset(s string, n int) int {
	for i := range s {
		if n == 0 {
			return i
		}
		n--
	}
	return len(s)
}

func lastSentenceEnd(s string) int {
	best := -1
	for _, sep := range []string{". ", ".\n", "! ", "? "} {
		if i := strings.LastIndex(s, sep); i >= 0 && i+1 > best {
			best = i + 1
		}
	}
	return best
}
