package config

import (
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strings"

	"github.com/thegriglat/tarxiv/internal/i18n"
)

// uiLanguages lists the supported ui.language values: "en, ru".
func uiLanguages() string {
	var out []string
	for _, l := range i18n.Languages() {
		out = append(out, string(l))
	}
	return strings.Join(out, ", ")
}

var (
	// feedNameRe allows simple identifiers usable in the status line.
	feedNameRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]*$`)
	// categoryRe matches arXiv categories such as cs.CL, stat.ML, hep-th, math-ph.
	categoryRe = regexp.MustCompile(`^[a-z][a-z-]*(\.[A-Za-z][A-Za-z-]*)?$`)
	// tagRe matches kebab-case tags.
	tagRe = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)
)

// Limits enforced by Validate.
const (
	MaxDownloadWorkers = 2    // arXiv politeness: at most 2 parallel PDF downloads
	MaxResultsLimit    = 2000 // arXiv API max_results per request
)

// Validate checks the config and returns all problems joined, each prefixed
// with the YAML path of the offending field.
func (c Config) Validate() error {
	var errs []error
	add := func(field, format string, args ...any) {
		errs = append(errs, fmt.Errorf("%s: %s", field, fmt.Sprintf(format, args...)))
	}

	seen := make(map[string]bool)
	for i, f := range c.Feeds {
		p := fmt.Sprintf("feeds[%d]", i)
		switch {
		case f.Name == "":
			add(p+".name", "required")
		case !feedNameRe.MatchString(f.Name):
			add(p+".name", "%q: use letters, digits, '-', '_', '.'", f.Name)
		case seen[f.Name]:
			add(p+".name", "duplicate feed %q", f.Name)
		}
		seen[f.Name] = true

		isArxiv := len(f.Categories) > 0 || strings.TrimSpace(f.Query) != ""
		switch {
		case f.Tag != "" && isArxiv:
			add(p, "set either tag or categories/query, not both")
		case f.Tag == "" && !isArxiv:
			add(p, "set categories and/or query, or tag")
		case f.Tag != "" && !tagRe.MatchString(f.Tag):
			add(p+".tag", "%q is not kebab-case", f.Tag)
		}
		for j, cat := range f.Categories {
			if !categoryRe.MatchString(cat) {
				add(fmt.Sprintf("%s.categories[%d]", p, j), "%q is not an arXiv category (e.g. cs.CL)", cat)
			}
		}
	}

	if c.Fetch.InitialDays < 1 {
		add("fetch.initial_days", "must be >= 1, got %d", c.Fetch.InitialDays)
	}
	if c.Fetch.MaxResultsPerFeed < 1 || c.Fetch.MaxResultsPerFeed > MaxResultsLimit {
		add("fetch.max_results_per_feed", "must be in 1..%d, got %d", MaxResultsLimit, c.Fetch.MaxResultsPerFeed)
	}
	if c.Pipeline.DownloadWorkers < 1 || c.Pipeline.DownloadWorkers > MaxDownloadWorkers {
		add("pipeline.download_workers", "must be in 1..%d, got %d", MaxDownloadWorkers, c.Pipeline.DownloadWorkers)
	}
	if c.Pipeline.EmbedBatch < 1 {
		add("pipeline.embed_batch", "must be >= 1, got %d", c.Pipeline.EmbedBatch)
	}

	if u, err := url.Parse(c.Ollama.URL); err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		add("ollama.url", "%q is not an http(s) URL", c.Ollama.URL)
	}
	for _, r := range []struct{ field, value string }{
		{"ollama.base_model", c.Ollama.BaseModel},
		{"ollama.summarizer_model", c.Ollama.SummarizerModel},
		{"ollama.ask_model", c.Ollama.AskModel},
		{"ollama.embed_model", c.Ollama.EmbedModel},
		{"summary.language", c.Summary.Language},
	} {
		if strings.TrimSpace(r.value) == "" {
			add(r.field, "required")
		}
	}
	if _, err := i18n.Parse(c.UI.Language); err != nil {
		add("ui.language", "%q is not a supported UI language; use one of: %s", c.UI.Language, uiLanguages())
	}
	if c.Ollama.InputTokenBudget < 1000 {
		add("ollama.input_token_budget", "must be >= 1000, got %d", c.Ollama.InputTokenBudget)
	}
	if c.RAG.TopK < 1 || c.RAG.TopK > 100 {
		add("rag.top_k", "must be in 1..100, got %d", c.RAG.TopK)
	}
	if c.Tags.MinSuggestions < 1 {
		add("tags.min_suggestions", "must be >= 1, got %d", c.Tags.MinSuggestions)
	}
	if c.Cache.MaxAgeDays < 0 {
		add("cache.max_age_days", "must be >= 0, got %d", c.Cache.MaxAgeDays)
	}

	if len(errs) == 0 {
		return nil
	}
	return fmt.Errorf("invalid config:\n%w", errors.Join(errs...))
}
