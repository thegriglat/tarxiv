package cli

import (
	"strings"
	"time"

	"github.com/thegriglat/tarxiv/internal/arxiv"
	"github.com/thegriglat/tarxiv/internal/fetch"
	"github.com/thegriglat/tarxiv/internal/llm"
	"github.com/thegriglat/tarxiv/internal/model"
	"github.com/thegriglat/tarxiv/internal/pdf"
	"github.com/thegriglat/tarxiv/internal/pipeline"
	"github.com/thegriglat/tarxiv/internal/search"
	"github.com/thegriglat/tarxiv/internal/summary"
	"github.com/thegriglat/tarxiv/ollama"
	"github.com/thegriglat/tarxiv/prompts"
)

// stopTimeout bounds waiting for the pipeline workers on exit; unfinished
// jobs stay queued and resume on the next start.
const stopTimeout = 5 * time.Second

// Keep-alive of the Ollama models after a request.
var (
	keepSummarizer = 10 * time.Minute
	keepAsk        = 5 * time.Minute
)

func (s *session) arxivClient() arxiv.Client {
	if c := s.env.Backends.Arxiv; c != nil {
		return c
	}
	return arxiv.New(arxiv.Options{BaseURL: s.env.ArxivURL, UserAgent: arxiv.UserAgent(s.env.Version)})
}

func (s *session) llmClient() llm.Client {
	if c := s.env.Backends.LLM; c != nil {
		return c
	}
	return llm.New(llm.Options{BaseURL: s.cfg.Ollama.URL})
}

func (s *session) downloader() pdf.Downloader {
	if d := s.env.Backends.Downloader; d != nil {
		return d
	}
	return pdf.NewDownloader(pdf.DownloaderOptions{UserAgent: arxiv.UserAgent(s.env.Version)})
}

func (s *session) extractor() pdf.Extractor {
	if e := s.env.Backends.Extractor; e != nil {
		return e
	}
	return pdf.NewExtractor()
}

func (s *session) summarizerModelfile() string {
	return withBaseModel(ollama.Summarizer, s.cfg.Ollama.BaseModel)
}

func (s *session) askModelfile() string { return withBaseModel(ollama.Ask, s.cfg.Ollama.BaseModel) }

func (s *session) summarizer(client llm.Client) (*summary.LLMSummarizer, error) {
	return summary.New(summary.Options{
		Client: client, Model: s.cfg.Ollama.SummarizerModel, Modelfile: s.summarizerModelfile(),
		Template: prompts.Summary, Schema: prompts.SummarySchema, Language: s.cfg.Summary.Language,
		KeepAlive: &keepSummarizer, Logger: s.log,
	})
}

func (s *session) searchEngine(client llm.Client) (*search.Engine, error) {
	cfg := s.cfg
	return search.New(search.Options{
		Store: s.st, LLM: client, EmbedModel: cfg.Ollama.EmbedModel, AskModel: cfg.Ollama.AskModel,
		AskTemplate: prompts.Ask, Language: cfg.Summary.Language, MaxAnswerPapers: min(max(cfg.RAG.TopK, 1), 10),
		AskKeepAlive: &keepAsk,
	})
}

// runnerOptions adjust the pipeline for headless runs.
type runnerOptions struct {
	fetcher fetch.Fetcher // nil = incremental fetcher
	noLLM   bool
	// autoRefresh: the TUI's automatic fetch (pipeline.Deps.AutoRefresh).
	autoRefresh bool
	// feeds replaces the config feeds (the feeds Start fetches) when set.
	feeds    []model.Feed
	setFeeds bool
}

// runner wires the pipeline over the session's store and config.
func (s *session) runner(client llm.Client, ax arxiv.Client, o runnerOptions) (*pipeline.Runner, error) {
	cfg := s.cfg
	if o.setFeeds {
		cfg.Feeds = o.feeds
	}
	summ, err := s.summarizer(client)
	if err != nil {
		return nil, err
	}
	fetcher := o.fetcher
	if fetcher == nil {
		fetcher = fetch.New(fetch.Options{Client: ax, Store: s.st, Config: cfg.Fetch, Now: s.env.Now})
	}
	return pipeline.New(pipeline.Deps{
		Config: cfg, Paths: s.paths, Store: s.st, Fetcher: fetcher, Downloader: s.downloader(),
		Extractor: s.extractor(), Summarizer: summ, LLM: client, Logger: s.log, Now: s.env.Now,
		Models: []pipeline.ModelSpec{
			{Name: cfg.Ollama.SummarizerModel, Modelfile: s.summarizerModelfile()},
			{Name: cfg.Ollama.AskModel, Modelfile: s.askModelfile()},
		},
		NoLLM: o.noLLM, AutoRefresh: o.autoRefresh,
	}), nil
}

// withBaseModel replaces the FROM line of an embedded Modelfile with the
// configured ollama.base_model.
func withBaseModel(modelfile, base string) string {
	base = strings.TrimSpace(base)
	if base == "" {
		return modelfile
	}
	lines := strings.Split(modelfile, "\n")
	for i, l := range lines {
		if f := strings.Fields(l); len(f) == 2 && strings.EqualFold(f[0], "FROM") {
			lines[i] = "FROM " + base
			break
		}
	}
	return strings.Join(lines, "\n")
}
