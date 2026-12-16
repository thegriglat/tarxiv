// Package cli is the tarxiv command line: the root command starts the TUI,
// subcommands (fetch, list, show, ask, add, mark, cache, resummarize) make
// the library scriptable.
//
// Conventions: data goes to stdout, messages, errors and progress to
// stderr; diagnostics also go to the log file. Exit codes: 0 ok, 1 fatal,
// 2 partial failure (some feeds, papers or ids failed; the rest is done).
package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"os/exec"
	"runtime"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/mattn/go-isatty"
	"github.com/spf13/cobra"

	"github.com/thegriglat/tarxiv/internal/arxiv"
	"github.com/thegriglat/tarxiv/internal/config"
	"github.com/thegriglat/tarxiv/internal/llm"
	"github.com/thegriglat/tarxiv/internal/pdf"
	"github.com/thegriglat/tarxiv/internal/store"
)

// Exit codes.
const (
	ExitOK      = 0
	ExitFatal   = 1
	ExitPartial = 2
)

// Env is the process context, injectable for tests.
type Env struct {
	Getenv         func(string) string
	Home           string
	Stdin          io.Reader
	Stdout, Stderr io.Writer
	Version        string
	// Now is the clock (default time.Now).
	Now func() time.Time
	// IsTerminal reports whether stdin/stdout/stderr is a terminal (colours, progress line).
	IsTerminal func(stream any) bool
	// RunUI runs the TUI (default: full screen; tests return at once).
	RunUI func(ctx context.Context, m tea.Model) error
	// ArxivURL overrides the arXiv API endpoint ("" = default; tests).
	ArxivURL string
	// Backends replaces the network clients (tests); nil fields = real ones.
	Backends Backends
	// LookPath finds executables (default exec.LookPath).
	LookPath func(string) (string, error)
	// GOOS selects OS-specific advice (default runtime.GOOS).
	GOOS string
	// PollInterval is how often fetch checks for a drained queue and the
	// read-only TUI polls the store (default 500 ms / 2 s).
	PollInterval time.Duration
}

// Backends are the external collaborators of the pipeline and search.
type Backends struct {
	Arxiv      arxiv.Client
	LLM        llm.Client
	Downloader pdf.Downloader
	Extractor  pdf.Extractor
}

func (e *Env) defaults() {
	if e.Getenv == nil {
		e.Getenv = os.Getenv
	}
	if e.Stdin == nil {
		e.Stdin = os.Stdin
	}
	if e.Stdout == nil {
		e.Stdout = os.Stdout
	}
	if e.Stderr == nil {
		e.Stderr = os.Stderr
	}
	if e.Version == "" {
		e.Version = "dev"
	}
	if e.Now == nil {
		e.Now = time.Now
	}
	if e.IsTerminal == nil {
		e.IsTerminal = isTerminal
	}
	if e.LookPath == nil {
		e.LookPath = exec.LookPath
	}
	if e.GOOS == "" {
		e.GOOS = runtime.GOOS
	}
	if e.RunUI == nil {
		e.RunUI = runProgram
	}
}

func isTerminal(stream any) bool {
	f, ok := stream.(*os.File)
	return ok && (isatty.IsTerminal(f.Fd()) || isatty.IsCygwinTerminal(f.Fd()))
}

// runProgram runs the TUI full screen until it quits or ctx is cancelled.
func runProgram(ctx context.Context, m tea.Model) error {
	_, err := tea.NewProgram(m, tea.WithAltScreen(), tea.WithContext(ctx)).Run()
	return err
}

// ExitError carries an exit code. An empty message prints nothing (the
// command already reported the details).
type ExitError struct {
	Code int
	Msg  string
}

func (e *ExitError) Error() string { return e.Msg }

func partial(format string, args ...any) error {
	return &ExitError{Code: ExitPartial, Msg: fmt.Sprintf(format, args...)}
}

// Main runs tarxiv with args (without the program name) and returns the
// exit code.
func Main(ctx context.Context, args []string, env Env) int {
	env.defaults()
	root := newRoot(&env)
	if args == nil {
		args = []string{} // cobra reads os.Args for nil
	}
	root.SetArgs(args)
	root.SetIn(env.Stdin)
	root.SetOut(env.Stdout)
	root.SetErr(env.Stderr)
	err := root.ExecuteContext(ctx)
	if err == nil {
		return ExitOK
	}
	var ee *ExitError
	if errors.As(err, &ee) {
		if ee.Msg != "" {
			fmt.Fprintln(env.Stderr, "tarxiv:", ee.Msg)
		}
		return ee.Code
	}
	fmt.Fprintln(env.Stderr, "tarxiv:", err)
	return ExitFatal
}

// app holds the global flags shared by all commands.
type app struct {
	env        *Env
	configPath string
}

func newRoot(env *Env) *cobra.Command {
	a := &app{env: env}
	var initOnly bool
	root := &cobra.Command{
		Use:   "tarxiv",
		Short: "A keyboard-driven terminal reader for arXiv with local LLM summaries",
		Long: `tarxiv is a tig-style terminal reader for arXiv with local LLM summaries
and a searchable memory (RAG) of everything you have skimmed.

Without a command it starts the TUI. The commands below make the library
scriptable: data goes to stdout, messages and progress to stderr.

Exit codes: 0 ok, 1 fatal error, 2 partial failure.`,
		Version:       env.Version,
		Args:          cobra.NoArgs,
		SilenceUsage:  true,
		SilenceErrors: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if initOnly {
				return a.runInit(cmd.Context(), initOptions{})
			}
			return a.runTUI(cmd.Context())
		},
	}
	root.SetVersionTemplate("tarxiv {{.Version}}\n")
	root.PersistentFlags().StringVar(&a.configPath, "config", "", "config file (default $XDG_CONFIG_HOME/tarxiv/config.yml)")
	root.Flags().BoolVar(&initOnly, "init", false, "same as tarxiv init: set up config, database and models, then exit")
	root.SetFlagErrorFunc(func(cmd *cobra.Command, err error) error {
		return fmt.Errorf("%w (see %s --help)", err, cmd.CommandPath())
	})
	root.AddCommand(
		a.fetchCmd(), a.listCmd(), a.showCmd(), a.askCmd(), a.addCmd(), a.markCmd(),
		a.cacheCmd(), a.resummarizeCmd(), a.initCmd(), a.doctorCmd(),
	)
	return root
}

// session is an opened library: config, paths, database and log.
type session struct {
	*app
	paths   config.Paths
	cfg     config.Config
	st      *store.Store
	log     *slog.Logger
	logFile *os.File
}

// openOptions tune session setup.
type openOptions struct {
	// notices receives "created config: …" (stdout for the TUI as before,
	// stderr for commands so it never mixes with data).
	notices io.Writer
	// noLog skips opening the log file.
	noLog bool
	// readOnly creates no directories and no config (doctor).
	readOnly bool
	cmd      string // logged command name
}

// open resolves the paths, writes the default config on the first run,
// loads it and opens the database.
func (a *app) open(ctx context.Context, o openOptions) (*session, error) {
	env := a.env
	paths, err := config.ResolvePaths(env.Getenv, env.Home)
	if err != nil {
		return nil, err
	}
	if a.configPath != "" {
		paths.ConfigFile = a.configPath
	}
	if !o.readOnly {
		if err := paths.EnsureDirs(); err != nil {
			return nil, err
		}
		created, err := config.WriteDefault(paths.ConfigFile)
		if err != nil {
			return nil, err
		}
		if created {
			fmt.Fprintln(o.notices, "created config:", paths.ConfigFile)
		}
	}
	cfg, err := config.Load(paths.ConfigFile)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("config %s not found; run tarxiv --init", paths.ConfigFile)
	}
	if err != nil {
		return nil, err
	}
	st, err := store.Open(ctx, paths.DB, store.WithClock(env.Now))
	if err != nil {
		return nil, err
	}
	s := &session{app: a, paths: paths, cfg: cfg, st: st, log: slog.New(slog.DiscardHandler)}
	if !o.noLog {
		f, err := os.OpenFile(paths.LogFile, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
		if err != nil {
			_ = st.Close()
			return nil, fmt.Errorf("open log: %w", err)
		}
		s.logFile = f
		s.log = slog.New(slog.NewTextHandler(f, &slog.HandlerOptions{Level: slog.LevelInfo}))
		args := []any{"version", env.Version, "config", paths.ConfigFile, "feeds", len(cfg.Feeds)}
		if o.cmd != "" {
			args = append(args, "cmd", o.cmd)
		}
		s.log.Info("start", args...)
	}
	return s, nil
}

func (s *session) Close() {
	_ = s.st.Close()
	if s.logFile != nil {
		_ = s.logFile.Close()
	}
}

// command opens a session for a subcommand.
func (a *app) command(cmd *cobra.Command) (*session, error) {
	return a.open(cmd.Context(), openOptions{notices: a.env.Stderr, cmd: cmd.Name()})
}

// stderr/stdout shortcuts.
func (a *app) errf(format string, args ...any) { fmt.Fprintf(a.env.Stderr, format+"\n", args...) }

// idsFailed is the error for commands over ids: 1 if every id failed,
// 2 if only some did, nil if none.
func idsFailed(failed, total int) error {
	switch {
	case failed == 0:
		return nil
	case failed >= total:
		return &ExitError{Code: ExitFatal}
	default:
		return &ExitError{Code: ExitPartial}
	}
}
