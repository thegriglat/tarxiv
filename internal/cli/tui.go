package cli

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"

	tea "github.com/charmbracelet/bubbletea"

	adapters "github.com/thegriglat/tarxiv/internal/app"
	"github.com/thegriglat/tarxiv/internal/tui"
)

// runTUI is the root command: the full-screen reader.
func (a *app) runTUI(ctx context.Context) error {
	s, err := a.open(ctx, openOptions{notices: a.env.Stdout})
	if err != nil {
		return err
	}
	defer s.Close()
	if _, err := s.st.VecVersion(ctx); err != nil {
		return err
	}

	client, ax := s.llmClient(), s.arxivClient()
	// The pipeline schedules the automatic fetch (fetch.refresh_interval):
	// on start only stale feeds, then relative to the last fetch by any
	// process; the TUI's own refresh timer is therefore switched off below.
	runner, err := s.runner(client, ax, runnerOptions{autoRefresh: true})
	if err != nil {
		return err
	}
	engine, err := s.searchEngine(client)
	if err != nil {
		return err
	}
	// The TUI owns the pipeline lock while it runs; if `tarxiv fetch` holds
	// it, the TUI shows that run's progress read-only and starts its own
	// pipeline when the lock is released.
	pipe := newLockedPipeline(runner, s.st, func() (*Lock, error) { return AcquireLock(s.paths.StateDir, "tui") },
		s.log, s.env.Now, s.env.PollInterval)
	ad := adapters.New(adapters.Deps{
		Config: s.cfg, ConfigPath: s.paths.ConfigFile, Store: s.st, Pipeline: pipe, Searcher: engine, Arxiv: ax,
		Logger: s.log, FeedAdded: runner.AddFeed,
	})
	uiCfg := tui.FromConfig(s.cfg, filepath.Join(s.paths.StateDir, "history.json"))
	uiCfg.RefreshInterval = 0 // the pipeline refreshes (runnerOptions.autoRefresh); R still forces a fetch
	ui, err := tui.New(tui.Deps{Store: ad.Store, Pipeline: ad.Pipeline, Search: ad.Search, Env: ad.Env}, uiCfg)
	if err != nil {
		return err
	}

	// Starting the pipeline only touches the database: the network and
	// Ollama are reached from its workers, after the first frame.
	if err := pipe.Start(ctx); err != nil {
		return fmt.Errorf("start pipeline: %w", err)
	}
	uiErr := a.env.RunUI(ctx, ui)
	if err := pipe.Stop(stopTimeout); err != nil {
		s.log.Warn("pipeline stop", "err", err)
	}
	if uiErr != nil && !errors.Is(uiErr, tea.ErrProgramKilled) && !errors.Is(uiErr, context.Canceled) {
		s.log.Error("ui", "err", uiErr)
		return uiErr
	}
	s.log.Info("exit")
	return nil
}
