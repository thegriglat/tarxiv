package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/thegriglat/tarxiv/internal/model"
)

func (a *app) cacheCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "cache",
		Short: "Show cache statistics (PDFs, extracted text, job queue)",
		Long: `Show how many papers have their PDF and extracted text cached, how many
are missing or failed, the size of the cache on disk and the job queue.
Works offline.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			s, err := a.command(cmd)
			if err != nil {
				return err
			}
			defer s.Close()
			st, err := s.cacheStats(cmd.Context())
			if err != nil {
				return err
			}
			return st.print(a.env.Stdout, s.paths.CacheDir)
		},
	}
	cmd.AddCommand(a.cacheCleanCmd())
	return cmd
}

// cacheStats is the output of tarxiv cache.
type cacheStats struct {
	Papers, PDF, Text, Missing, Failed int
	PDFBytes, TextBytes                int64
	Jobs                               map[model.Stage]map[model.JobState]int
}

func (s *session) cacheStats(ctx context.Context) (cacheStats, error) {
	entries, err := s.st.CacheEntries(ctx)
	if err != nil {
		return cacheStats{}, err
	}
	var st cacheStats
	for _, e := range entries {
		st.Papers++
		pdf := e.PDFState == model.FileReady && fileExists(e.PDFPath)
		text := e.TextState == model.FileReady && fileExists(e.TextPath)
		failed := e.PDFState == model.FileError || e.TextState == model.FileError
		if pdf {
			st.PDF++
		}
		if text {
			st.Text++
		}
		switch {
		case failed:
			st.Failed++
		case !pdf && !text:
			st.Missing++
		}
	}
	st.PDFBytes = dirSize(s.paths.PDFDir)
	st.TextBytes = dirSize(s.paths.TextDir)
	if st.Jobs, err = s.st.JobCounts(ctx); err != nil {
		return cacheStats{}, err
	}
	return st, nil
}

func (st cacheStats) print(w io.Writer, dir string) error {
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintf(tw, "papers\t%d\n", st.Papers)
	fmt.Fprintf(tw, "  with PDF\t%d\n", st.PDF)
	fmt.Fprintf(tw, "  with text\t%d\n", st.Text)
	fmt.Fprintf(tw, "  missing\t%d\t(nothing cached)\n", st.Missing)
	fmt.Fprintf(tw, "  failed\t%d\t(no PDF or text extraction failed)\n", st.Failed)
	fmt.Fprintf(tw, "cache size\t%s\t(PDF %s, text %s)\n", humanBytes(st.PDFBytes+st.TextBytes), humanBytes(st.PDFBytes), humanBytes(st.TextBytes))
	fmt.Fprintf(tw, "cache dir\t%s\n", dir)
	fmt.Fprintf(tw, "jobs\tpending\trunning\tfailed\n")
	for _, stage := range model.JobStages {
		c := st.Jobs[stage]
		fmt.Fprintf(tw, "  %s\t%d\t%d\t%d\n", stage, c[model.JobPending], c[model.JobRunning], c[model.JobFailed])
	}
	return tw.Flush()
}

func fileExists(path string) bool {
	if path == "" {
		return false
	}
	fi, err := os.Stat(path)
	return err == nil && fi.Mode().IsRegular()
}

func dirSize(dir string) int64 {
	var n int64
	_ = filepath.WalkDir(dir, func(_ string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil //nolint:nilerr // unreadable entries are skipped
		}
		if fi, err := d.Info(); err == nil {
			n += fi.Size()
		}
		return nil
	})
	return n
}

func humanBytes(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for m := n / unit; m >= unit; m /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %ciB", float64(n)/float64(div), "KMGTPE"[exp])
}

func (a *app) cacheCleanCmd() *cobra.Command {
	var (
		dryRun    bool
		olderThan string
	)
	cmd := &cobra.Command{
		Use:   "clean",
		Short: "Delete cached PDFs and text older than cache.max_age_days",
		Long: `Delete cached PDFs and extracted text whose files are older than
cache.max_age_days (or --older-than), except for favourites and papers
with unfinished jobs. Summaries and embeddings stay in the database, so
search and the library are not affected; tarxiv fetch --fill-cache
downloads the files again.

tarxiv fetch runs the same cleanup at the end when cache.max_age_days > 0.
Deleted (or, with --dry-run, deletable) files are printed to stdout.`,
		Example: `  tarxiv cache clean --dry-run
  tarxiv cache clean --older-than 30d`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			s, err := a.command(cmd)
			if err != nil {
				return err
			}
			defer s.Close()
			var maxAge time.Duration
			switch {
			case olderThan != "":
				since, err := ParseSince(olderThan, s.env.Now())
				if err != nil {
					return fmt.Errorf("--older-than: %w", err)
				}
				maxAge = s.env.Now().Sub(since)
			case s.cfg.Cache.MaxAgeDays > 0:
				maxAge = time.Duration(s.cfg.Cache.MaxAgeDays) * 24 * time.Hour
			default:
				a.errf("tarxiv: cache.max_age_days is 0 (keep forever); use --older-than to clean anyway")
				return nil
			}
			if !dryRun {
				lock, err := AcquireLock(s.paths.StateDir, "cache-clean")
				if err != nil {
					return lockError(err)
				}
				defer lock.Release()
			}
			res, err := s.cleanCache(cmd.Context(), maxAge, dryRun, a.env.Stdout)
			if err != nil {
				return err
			}
			verb := "deleted"
			if dryRun {
				verb = "would delete"
			}
			a.errf("tarxiv: %s %d files, %s", verb, res.Files, humanBytes(res.Bytes))
			return nil
		},
	}
	fl := cmd.Flags()
	fl.BoolVar(&dryRun, "dry-run", false, "only print what would be deleted")
	fl.StringVar(&olderThan, "older-than", "", "override cache.max_age_days: 30d, 2w, …")
	return cmd
}

type cleanResult struct {
	Files int
	Bytes int64
}

// cleanCache deletes cached files older than maxAge (by modification
// time), keeping favourites and papers with pending or running jobs, and
// marks them as not cached. Paths are printed to w. The caller holds the
// pipeline lock (unless dryRun).
func (s *session) cleanCache(ctx context.Context, maxAge time.Duration, dryRun bool, w io.Writer) (cleanResult, error) {
	var res cleanResult
	entries, err := s.st.CacheEntries(ctx)
	if err != nil {
		return res, err
	}
	cutoff := s.env.Now().Add(-maxAge)
	for _, e := range entries {
		if e.Favorite || e.Busy {
			continue
		}
		for _, f := range []struct {
			path  string
			state model.FileState
			set   func(context.Context, string, model.FileState, string, string) error
		}{
			{e.PDFPath, e.PDFState, s.st.SetPDF},
			{e.TextPath, e.TextState, s.st.SetText},
		} {
			if f.state != model.FileReady || f.path == "" {
				continue
			}
			fi, err := os.Stat(f.path)
			if errors.Is(err, fs.ErrNotExist) {
				if !dryRun { // already gone: fix the state
					if err := f.set(ctx, e.PaperID, model.FileNone, "", ""); err != nil {
						return res, err
					}
				}
				continue
			}
			if err != nil || !fi.ModTime().Before(cutoff) {
				continue
			}
			fmt.Fprintln(w, f.path)
			res.Files++
			res.Bytes += fi.Size()
			if dryRun {
				continue
			}
			if err := os.Remove(f.path); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return res, err
			}
			if err := f.set(ctx, e.PaperID, model.FileNone, "", ""); err != nil {
				return res, err
			}
		}
	}
	s.log.Info("cache clean", "files", res.Files, "bytes", res.Bytes, "dry_run", dryRun)
	return res, nil
}

// lockError explains a held pipeline lock.
func lockError(err error) error {
	var le *LockedError
	if !errors.As(err, &le) {
		return err
	}
	if le.Holder.Mode == "tui" {
		return fmt.Errorf("%v; quit it first (the TUI fetches feeds on start and with R)", le)
	}
	return fmt.Errorf("%v; try again when it has finished", le)
}
