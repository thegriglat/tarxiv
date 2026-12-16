// Command demo runs the tarxiv TUI over the in-memory fake backend, so the
// interface can be tried without SQLite, arXiv or Ollama:
//
//	go run ./internal/tui/cmd/demo [--lang en|ru]
//
// --lang sets the UI language (ui.language) and the language of the demo
// summaries; default en.
//
// Environment: TARXIV_DEMO_OLLAMA_DOWN=1 simulates an unavailable Ollama,
// TARXIV_DEMO_NOSPLIT=1 turns the card next to the list off (ui.split: false),
// TARXIV_DEMO_REFRESH=2m sets the auto-refresh interval.
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/thegriglat/tarxiv/internal/i18n"
	"github.com/thegriglat/tarxiv/internal/tui"
	"github.com/thegriglat/tarxiv/internal/tui/fake"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "demo:", err)
		os.Exit(1)
	}
}

func run() error {
	langFlag := flag.String("lang", string(i18n.Default), "UI and demo content language: en or ru")
	flag.Parse()
	lang, err := i18n.Parse(*langFlag)
	if err != nil {
		return err
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	deps := fake.New(fake.Options{Now: time.Now(), Seed: 1, Lang: lang})
	deps.Store.SetClock(time.Now)
	if os.Getenv("TARXIV_DEMO_OLLAMA_DOWN") != "" {
		deps.Pipeline.SetOllamaDown(true)
		deps.Search.FTSOnly = true
	}
	deps.Pipeline.Simulate(ctx, 500*time.Millisecond)

	cfg := tui.DefaultConfig()
	cfg.Split = os.Getenv("TARXIV_DEMO_NOSPLIT") == ""
	if d, err := time.ParseDuration(os.Getenv("TARXIV_DEMO_REFRESH")); err == nil {
		cfg.RefreshInterval = d
	}
	cfg.Language = string(lang)
	cfg.Categories = []string{"cs.CL", "cs.IR", "cs.LG", "stat.ML"}
	cfg.HistoryPath = filepath.Join(os.TempDir(), "tarxiv-demo-history.json")

	app, err := tui.New(deps.Ports(), cfg)
	if err != nil {
		return err
	}
	_, err = tea.NewProgram(app, tea.WithAltScreen(), tea.WithContext(ctx)).Run()
	return err
}
