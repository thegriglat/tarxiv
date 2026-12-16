package cli

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/thegriglat/tarxiv/internal/model"
	"github.com/thegriglat/tarxiv/internal/store"
)

func (a *app) cacheCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "cache",
		Short: "Show cache statistics (same as cache stat)",
		Long: `Show cache and library statistics; see tarxiv cache stat.
tarxiv cache clean prunes the library and the cache.`,
		Args: cobra.NoArgs,
		RunE: a.runCacheStat,
	}
	cmd.AddCommand(a.cacheStatCmd(), a.cacheCleanCmd())
	return cmd
}

func (a *app) cacheStatCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "stat",
		Short: "Show cache statistics (PDFs, extracted text, feeds, job queue)",
		Long: `Show how many papers have their PDF and extracted text cached, how many
are missing or failed, the size of the cache on disk, how many papers
each configured feed has, how many came only from feeds that are no
longer in the config (tarxiv cache clean deletes them) and the job queue.
Works offline.`,
		Args: cobra.NoArgs,
		RunE: a.runCacheStat,
	}
}

func (a *app) runCacheStat(cmd *cobra.Command, _ []string) error {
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
}

// arxivFeedNames returns the names of the configured arXiv feeds (tag
// feeds own no papers).
func (s *session) arxivFeedNames() []string {
	var names []string
	for _, f := range s.cfg.Feeds {
		if f.Kind() == model.FeedArxiv {
			names = append(names, f.Name)
		}
	}
	return names
}

// cacheStats is the output of tarxiv cache stat.
type cacheStats struct {
	Papers, PDF, Text, Missing, Failed int
	PDFBytes, TextBytes                int64
	Feeds                              []feedCount
	Outside, OutsideKept               int      // papers only from removed feeds; of them favourite/later
	OutsideBytes                       int64    // cached files of the deletable ones
	Removed                            []string // feeds in the library but not in the config
	Unlinked                           int      // papers added by id
	Jobs                               map[model.Stage]map[model.JobState]int
}

type feedCount struct {
	Name   string
	Papers int
	Tag    bool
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
	if err := s.feedStats(ctx, &st); err != nil {
		return cacheStats{}, err
	}
	if st.Jobs, err = s.st.JobCounts(ctx); err != nil {
		return cacheStats{}, err
	}
	return st, nil
}

func (s *session) feedStats(ctx context.Context, st *cacheStats) error {
	byFeed, unlinked, err := s.st.FeedPaperCounts(ctx)
	if err != nil {
		return err
	}
	st.Unlinked = unlinked
	configured := map[string]bool{}
	for _, f := range s.cfg.Feeds {
		configured[f.Name] = true
		st.Feeds = append(st.Feeds, feedCount{Name: f.Name, Papers: byFeed[f.Name], Tag: f.Kind() == model.FeedTag})
	}
	for name := range byFeed {
		if !configured[name] {
			st.Removed = append(st.Removed, name)
		}
	}
	sort.Strings(st.Removed)
	outside, err := s.st.PapersOutsideFeeds(ctx, s.arxivFeedNames())
	if err != nil {
		return err
	}
	for _, p := range outside {
		st.Outside++
		if p.Kept() {
			st.OutsideKept++
			continue
		}
		st.OutsideBytes += fileSize(p.PDFPath) + fileSize(p.TextPath)
	}
	return nil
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
	fmt.Fprintf(tw, "feeds\tpapers\n")
	for _, f := range st.Feeds {
		if f.Tag {
			fmt.Fprintf(tw, "  %s\t-\t(tag feed)\n", f.Name)
			continue
		}
		fmt.Fprintf(tw, "  %s\t%d\n", f.Name, f.Papers)
	}
	fmt.Fprintf(tw, "  added by id\t%d\n", st.Unlinked)
	if st.Outside > 0 || len(st.Removed) > 0 {
		fmt.Fprintf(tw, "  removed feeds\t%d\t(%s)\n", st.Outside, strings.Join(st.Removed, ", "))
		fmt.Fprintf(tw, "    kept\t%d\t(favourite or later)\n", st.OutsideKept)
		fmt.Fprintf(tw, "    to clean\t%d\t(%s cached; tarxiv cache clean deletes them)\n", st.Outside-st.OutsideKept, humanBytes(st.OutsideBytes))
	}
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

// fileSize is the size of a regular file, 0 if it is missing.
func fileSize(path string) int64 {
	if path == "" {
		return 0
	}
	fi, err := os.Stat(path)
	if err != nil || !fi.Mode().IsRegular() {
		return 0
	}
	return fi.Size()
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
		dryRun, yes bool
		olderThan   string
	)
	cmd := &cobra.Command{
		Use:   "clean",
		Short: "Delete papers outside the configured feeds and old cached files",
		Long: `Prune the library to the feeds in the config, then the cache by age.

1. Papers that came only from feeds no longer in the config (removed or
   renamed) are deleted from the library with their summaries, tags,
   embeddings, jobs and cached files. Favourites and papers marked
   "later" are kept, and so are papers added by id. Links to and fetch
   state of removed feeds are forgotten. Deleting papers asks for
   confirmation on a terminal; elsewhere pass --yes.

2. Cached PDFs and extracted text older than cache.max_age_days (or
   --older-than) are deleted, except for favourites and papers with
   unfinished jobs. Summaries and embeddings stay, so search and the
   library are not affected; tarxiv fetch --fill-cache downloads the
   files again. tarxiv fetch runs this step at the end when
   cache.max_age_days > 0.

Deleted (or, with --dry-run, deletable) papers ("id<TAB>title") and
files are printed to stdout.`,
		Example: `  tarxiv cache stat
  tarxiv cache clean --dry-run
  tarxiv cache clean --yes --older-than 30d`,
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
			}
			if !dryRun {
				lock, err := AcquireLock(s.paths.StateDir, "cache-clean")
				if err != nil {
					return lockError(err)
				}
				defer lock.Release()
			}
			pr, err := s.pruneFeeds(cmd.Context(), dryRun, yes, a.env.Stdout)
			if err != nil {
				return err
			}
			var res cleanResult
			if maxAge > 0 {
				if res, err = s.cleanCache(cmd.Context(), maxAge, dryRun, a.env.Stdout); err != nil {
					return err
				}
			}
			verb := "deleted"
			if dryRun {
				verb = "would delete"
			}
			msg := fmt.Sprintf("tarxiv: %s %d papers outside the configured feeds", verb, pr.Papers)
			if pr.Kept > 0 {
				msg += fmt.Sprintf(" (%d favourite/later kept)", pr.Kept)
			}
			msg += fmt.Sprintf(", %d files, %s", pr.Files+res.Files, humanBytes(pr.Bytes+res.Bytes))
			if len(pr.Feeds) > 0 {
				msg += "; removed feeds: " + strings.Join(pr.Feeds, ", ")
			}
			if maxAge == 0 {
				msg += "; no age cleanup: cache.max_age_days is 0 (use --older-than)"
			}
			a.errf("%s", msg)
			return nil
		},
	}
	fl := cmd.Flags()
	fl.BoolVar(&dryRun, "dry-run", false, "only print what would be deleted")
	fl.BoolVarP(&yes, "yes", "y", false, "delete papers outside the configured feeds without asking")
	fl.StringVar(&olderThan, "older-than", "", "override cache.max_age_days: 30d, 2w, …")
	return cmd
}

// pruneResult is what pruneFeeds deleted (or would delete).
type pruneResult struct {
	Papers, Kept, Files int
	Bytes               int64
	Feeds               []string // removed feeds that had papers or state
}

// pruneFeeds deletes papers that came only from feeds no longer in the
// config, except favourites and papers marked later, with their cached
// files, and forgets the removed feeds. Deleted papers are printed to w.
// The caller holds the pipeline lock (unless dryRun).
func (s *session) pruneFeeds(ctx context.Context, dryRun, yes bool, w io.Writer) (pruneResult, error) {
	var res pruneResult
	names := s.arxivFeedNames()
	if len(names) == 0 {
		// An empty or broken feed list would otherwise wipe the library.
		s.errf("tarxiv: the config has no arXiv feeds; not deleting papers")
		return res, nil
	}
	outside, err := s.st.PapersOutsideFeeds(ctx, names)
	if err != nil {
		return res, err
	}
	var del []store.OutsidePaper
	feeds := map[string]bool{}
	for _, p := range outside {
		for _, f := range p.Feeds {
			feeds[f] = true
		}
		if p.Kept() {
			res.Kept++
			continue
		}
		del = append(del, p)
	}
	if dryRun {
		byFeed, _, err := s.st.FeedPaperCounts(ctx)
		if err != nil {
			return res, err
		}
		configured := map[string]bool{}
		for _, n := range names {
			configured[n] = true
		}
		for f := range byFeed {
			if !configured[f] {
				feeds[f] = true
			}
		}
		res.Feeds = sortedKeys(feeds)
	}
	for _, p := range del {
		fmt.Fprintf(w, "%s\t%s\n", p.ID, clean(p.Title))
		for _, path := range []string{p.PDFPath, p.TextPath} {
			if fileExists(path) {
				res.Files++
				res.Bytes += fileSize(path)
			}
		}
	}
	res.Papers = len(del)
	if dryRun {
		return res, nil
	}
	if len(del) > 0 && !s.confirmPrune(len(del), yes) {
		return res, &ExitError{Code: ExitFatal, Msg: fmt.Sprintf(
			"not deleting %d papers outside the configured feeds; pass --yes (see them with --dry-run)", len(del))}
	}
	ids := make([]string, len(del))
	for i, p := range del {
		ids[i] = p.ID
	}
	if _, err := s.st.DeletePapers(ctx, ids); err != nil {
		return res, err
	}
	for _, p := range del {
		for _, path := range []string{p.PDFPath, p.TextPath} {
			if path == "" {
				continue
			}
			if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return res, err
			}
		}
	}
	if res.Feeds, err = s.st.ForgetFeeds(ctx, names); err != nil {
		return res, err
	}
	s.log.Info("cache prune", "papers", res.Papers, "kept", res.Kept, "files", res.Files, "bytes", res.Bytes, "feeds", res.Feeds)
	return res, nil
}

// confirmPrune asks before deleting papers; without a terminal only --yes
// allows it.
func (s *session) confirmPrune(n int, yes bool) bool {
	if yes {
		return true
	}
	if !s.env.IsTerminal(s.env.Stdin) || !s.env.IsTerminal(s.env.Stderr) {
		return false
	}
	fmt.Fprintf(s.env.Stderr, "delete %d papers with their summaries? [y/N] ", n)
	line, err := bufio.NewReader(s.env.Stdin).ReadString('\n')
	if err != nil && line == "" {
		return false
	}
	ans := strings.ToLower(strings.TrimSpace(line))
	return ans == "y" || ans == "yes"
}

func sortedKeys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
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
