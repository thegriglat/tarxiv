package search

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"text/template"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/thegriglat/tarxiv/internal/llm"
	"github.com/thegriglat/tarxiv/internal/model"
	"github.com/thegriglat/tarxiv/internal/store"
)

// RRFK is the Reciprocal Rank Fusion constant: score = Σ 1/(RRFK + rank).
const RRFK = 60

// ErrNoSummaries: none of the papers given to Answer has a summary.
var ErrNoSummaries = errors.New("search: no summaries to answer from")

// Store is the part of *store.Store the searcher needs.
type Store interface {
	SearchFTSMatch(ctx context.Context, match string, limit int) ([]store.Hit, error)
	NearestPapers(ctx context.Context, vec []float32, k int) ([]store.Hit, error)
	GetPaper(ctx context.Context, id string) (model.Paper, error)
	GetSummary(ctx context.Context, paperID string) (model.Summary, error)
}

// Options configures Engine.
type Options struct {
	Store      Store
	LLM        llm.Client
	EmbedModel string // config ollama.embed_model, "bge-m3"
	AskModel   string // config ollama.ask_model, "tarxiv-ask"
	// AskTemplate is the embedded prompts/ask.tmpl.
	AskTemplate string
	Language    string // config summary.language
	// Depth is how many candidates each retriever contributes to fusion;
	// default max(50, 3k).
	Depth int
	// MaxAnswerPapers caps the summaries sent to tarxiv-ask (default 10).
	MaxAnswerPapers int
	// AskKeepAlive for tarxiv-ask; nil = Ollama default.
	AskKeepAlive *time.Duration
}

// Engine implements Searcher: bge-m3 kNN + FTS5 merged with RRF, and a
// streamed tarxiv-ask answer.
type Engine struct {
	opts Options
	ask  *template.Template
}

var _ Searcher = (*Engine)(nil)

// New parses the ask template.
func New(opts Options) (*Engine, error) {
	if opts.Store == nil || opts.LLM == nil {
		return nil, errors.New("search: store and llm are required")
	}
	if opts.MaxAnswerPapers <= 0 {
		opts.MaxAnswerPapers = 10
	}
	t, err := template.New("ask").Option("missingkey=error").Parse(opts.AskTemplate)
	if err != nil {
		return nil, fmt.Errorf("search: parse ask template: %w", err)
	}
	return &Engine{opts: opts, ask: t}, nil
}

// Hybrid implements Searcher. bge-m3 needs no query instruction prefix
// (unlike bge-en/e5), so the query is embedded as is.
func (h *Engine) Hybrid(ctx context.Context, query string, k int) ([]Result, bool, error) {
	query = strings.TrimSpace(query)
	if query == "" || k <= 0 {
		return nil, false, nil
	}
	depth := h.opts.Depth
	if depth <= 0 {
		depth = max(50, 3*k)
	}

	var vecHits []store.Hit
	ftsOnly := false
	vecs, err := h.opts.LLM.Embed(ctx, h.opts.EmbedModel, []string{query})
	switch {
	case err == nil && len(vecs) == 1:
		if vecHits, err = h.opts.Store.NearestPapers(ctx, vecs[0], depth); err != nil {
			return nil, false, fmt.Errorf("search: %w", err)
		}
	case ctx.Err() != nil:
		return nil, false, ctx.Err()
	default:
		// Ollama down, bge-m3 missing or any other embedding failure:
		// degrade to full-text search (the TUI shows a "full-text search only" notice).
		ftsOnly = true
	}

	var ftsHits []store.Hit
	if match := MatchExpr(query); match != "" {
		if ftsHits, err = h.opts.Store.SearchFTSMatch(ctx, match, depth); err != nil {
			return nil, ftsOnly, fmt.Errorf("search: %w", err)
		}
	}
	return Fuse(vecHits, ftsHits, k), ftsOnly, nil
}

// Fuse merges two best-first hit lists with Reciprocal Rank Fusion and
// returns the top k. Ties go to the paper with the better single rank.
func Fuse(vec, fts []store.Hit, k int) []Result {
	byID := map[string]*Result{}
	var order []*Result
	add := func(hits []store.Hit, setRank func(*Result, int)) {
		seen := map[string]bool{}
		rank := 0
		for _, hit := range hits {
			if seen[hit.PaperID] {
				continue
			}
			seen[hit.PaperID] = true
			rank++
			r := byID[hit.PaperID]
			if r == nil {
				r = &Result{PaperID: hit.PaperID}
				byID[hit.PaperID] = r
				order = append(order, r)
			}
			setRank(r, rank)
			r.Score += 1.0 / float64(RRFK+rank)
		}
	}
	add(vec, func(r *Result, n int) { r.VecRank = n })
	add(fts, func(r *Result, n int) { r.FTSRank = n })
	sort.SliceStable(order, func(i, j int) bool {
		a, b := order[i], order[j]
		if a.Score != b.Score {
			return a.Score > b.Score
		}
		return bestRank(a) < bestRank(b)
	})
	if len(order) > k {
		order = order[:k]
	}
	out := make([]Result, len(order))
	for i, r := range order {
		out[i] = *r
		out[i].Rank = i + 1
	}
	return out
}

func bestRank(r *Result) int {
	best := 1 << 30
	for _, n := range []int{r.VecRank, r.FTSRank} {
		if n > 0 && n < best {
			best = n
		}
	}
	return best
}

// stopwords are conversational fillers of "where did I read about …"
// questions; they would match half the library.
var stopwords = wordSet(`
		a an the of in on at to for from by with about and or not is are was were be been it its this that these those
		what which who where when how why i me my we our you your there some any paper papers article read saw seen
		somewhere something someone recall remember did do does
		и в во на с со к ко по о об обо от до из за для про при без над под что как где когда кто какой какая какие
		это этот эта эти тот та те то я мне меня мы вы ты он она они его её их у же ли бы не ни да или а но
		где-то когда-то что-то какой-то какая-то какие-то читал читала читали видел видела видели помню вспомнить
		статья статье статью статьи статей было была были был есть`)

func wordSet(words string) map[string]bool {
	set := map[string]bool{}
	for _, w := range strings.Fields(words) {
		set[w] = true
	}
	return set
}

// MatchExpr turns a free-text question into a safe FTS5 MATCH expression:
// letter/digit tokens only, each double-quoted, stopwords removed, OR-ed.
// Tokens of 6+ runes also match by prefix without their last two runes
// ("chunking" → "chunki"*), a crude stemmer for Russian and English
// inflections (the unicode61 tokenizer does not stem). If every token is a
// stopword the tokens are used as is. Returns "" for no tokens.
func MatchExpr(query string) string {
	q := strings.ToLower(query)
	// Keep hyphenated fillers ("где-то") whole for the stopword check.
	raw := strings.FieldsFunc(q, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '-' })
	var tokens []string
	for _, w := range raw {
		if stopwords[w] {
			continue
		}
		for _, t := range strings.Split(w, "-") {
			if t != "" && !stopwords[t] {
				tokens = append(tokens, t)
			}
		}
	}
	if len(tokens) == 0 {
		for _, w := range raw {
			for _, t := range strings.Split(w, "-") {
				if t != "" {
					tokens = append(tokens, t)
				}
			}
		}
	}
	seen := map[string]bool{}
	var terms []string
	for _, t := range tokens {
		term := `"` + t + `"`
		if n := utf8.RuneCountInString(t); n >= 6 {
			term = `"` + string([]rune(t)[:n-2]) + `"*`
		}
		if !seen[term] {
			seen[term] = true
			terms = append(terms, term)
		}
	}
	return strings.Join(terms, " OR ")
}
