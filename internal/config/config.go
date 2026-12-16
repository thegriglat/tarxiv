// Package config loads, validates and generates the tarxiv YAML config and
// resolves XDG paths (REQUIREMENTS §3, F10).
package config

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/thegriglat/tarxiv/internal/i18n"
	"github.com/thegriglat/tarxiv/internal/model"
	"gopkg.in/yaml.v3"
)

// Config is the content of config.yml.
type Config struct {
	Feeds    []model.Feed `yaml:"feeds"`
	Fetch    Fetch        `yaml:"fetch"`
	Pipeline Pipeline     `yaml:"pipeline"`
	Ollama   Ollama       `yaml:"ollama"`
	Summary  Summary      `yaml:"summary"`
	RAG      RAG          `yaml:"rag"`
	UI       UI           `yaml:"ui"`
	Cache    Cache        `yaml:"cache"`
	Tags     Tags         `yaml:"tags"`
}

// Fetch configures arXiv fetching.
type Fetch struct {
	InitialDays       int `yaml:"initial_days"`
	MaxResultsPerFeed int `yaml:"max_results_per_feed"`
	// RefreshInterval re-fetches feeds while the TUI is open; nil means the
	// default (1h), 0 disables.
	RefreshInterval *time.Duration `yaml:"refresh_interval"`
}

// Pipeline configures background workers.
type Pipeline struct {
	DownloadWorkers int `yaml:"download_workers"`
	EmbedBatch      int `yaml:"embed_batch"`
}

// Ollama configures the local LLM server and models.
type Ollama struct {
	URL              string `yaml:"url"`
	BaseModel        string `yaml:"base_model"`
	SummarizerModel  string `yaml:"summarizer_model"`
	AskModel         string `yaml:"ask_model"`
	EmbedModel       string `yaml:"embed_model"`
	InputTokenBudget int    `yaml:"input_token_budget"`
}

// Summary configures summary generation.
type Summary struct {
	Language string `yaml:"language"`
}

// RAG configures memory search.
type RAG struct {
	TopK   int  `yaml:"top_k"`
	Answer bool `yaml:"answer"`
}

// UI configures the TUI.
type UI struct {
	// Language is the UI language (en, ru); it is independent of
	// summary.language, the language of the LLM summaries.
	Language      string `yaml:"language"`
	DaySeparators bool   `yaml:"day_separators"`
	HideSeen      bool   `yaml:"hide_seen"`
	// OpenCmd opens PDFs and URLs; empty means the OS default (OpenCommand).
	OpenCmd string `yaml:"open_cmd"`
	// Split shows the paper card next to the list on wide screens; nil
	// means the default (true).
	Split *bool `yaml:"split"`
}

// Tags configures the LLM tag suggestions.
type Tags struct {
	// MinSuggestions hides a suggested (not yet accepted) tag from the tags
	// view until the LLM suggested it for at least this many papers; 1
	// shows all. Accepted tags are always shown.
	MinSuggestions int `yaml:"min_suggestions"`
}

// DefaultMinTagSuggestions is the default of tags.min_suggestions.
const DefaultMinTagSuggestions = 3

// Cache configures cache cleanup.
type Cache struct {
	MaxAgeDays int `yaml:"max_age_days"` // 0 = never clean
}

// Default returns the built-in configuration. It equals the parsed
// DefaultYAML template.
func Default() Config {
	return Config{
		Feeds: []model.Feed{
			{Name: "rag", Categories: []string{"cs.CL", "cs.IR"}, Query: `abs:"retrieval augmented" OR abs:RAG`},
			{Name: "ml", Categories: []string{"cs.LG", "stat.ML"}},
		},
		Fetch:    Fetch{InitialDays: 3, MaxResultsPerFeed: 200, RefreshInterval: ptr(time.Hour)},
		Pipeline: Pipeline{DownloadWorkers: 2, EmbedBatch: 16},
		Ollama: Ollama{
			URL:              "http://localhost:11434",
			BaseModel:        "gemma4:12b",
			SummarizerModel:  "tarxiv-summarizer",
			AskModel:         "tarxiv-ask",
			EmbedModel:       "bge-m3",
			InputTokenBudget: 16000,
		},
		Summary: Summary{Language: "ru"},
		RAG:     RAG{TopK: 10, Answer: true},
		UI:      UI{Language: string(i18n.Default), Split: ptr(true)},
		Tags:    Tags{MinSuggestions: DefaultMinTagSuggestions},
	}
}

// Parse decodes YAML on top of Default() and validates the result.
// Unknown keys are rejected to catch typos.
func Parse(r io.Reader) (Config, error) {
	cfg := Default()
	dec := yaml.NewDecoder(r)
	dec.KnownFields(true)
	if err := dec.Decode(&cfg); err != nil && !errors.Is(err, io.EOF) {
		return Config{}, fmt.Errorf("parse config: %w", err)
	}
	if err := cfg.Validate(); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

// Load reads and validates the config file at path.
// It returns an error wrapping fs.ErrNotExist if the file is missing.
func Load(path string) (Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return Config{}, fmt.Errorf("read config: %w", err)
	}
	cfg, err := Parse(bytes.NewReader(data))
	if err != nil {
		return Config{}, fmt.Errorf("%s: %w", path, err)
	}
	return cfg, nil
}

// FeedByName returns the feed with the given name.
func (c Config) FeedByName(name string) (model.Feed, bool) {
	for _, f := range c.Feeds {
		if f.Name == name {
			return f, true
		}
	}
	return model.Feed{}, false
}

// OpenCommand returns the argv prefix of the opener for PDFs and URLs: the
// configured ui.open_cmd split on spaces, or the default of goos (pass
// runtime.GOOS): xdg-open on Linux and the BSDs, open on macOS and
// cmd /c start "" on Windows (the empty argument is start's window title,
// so a quoted target is not taken for one).
func OpenCommand(goos, openCmd string) []string {
	if args := strings.Fields(openCmd); len(args) > 0 {
		return args
	}
	switch goos {
	case "darwin":
		return []string{"open"}
	case "windows":
		return []string{"cmd", "/c", "start", ""}
	}
	return []string{"xdg-open"}
}

func ptr[T any](v T) *T { return &v }
