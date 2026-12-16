package cli

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/thegriglat/tarxiv/internal/arxiv"
	"github.com/thegriglat/tarxiv/internal/model"
	"github.com/thegriglat/tarxiv/internal/store"
)

// todayHelp documents --today; arXiv lags behind the calendar.
const todayHelp = "only the latest submission day that has papers (not the calendar day: arXiv lists papers 1–3 days late)"

const sinceHelp = "only papers submitted since DUR ago or DATE: 3d, 12h, 1w, 2026-12-10 (UTC)"

var durPart = regexp.MustCompile(`^(\d+(?:\.\d+)?)(w|d|h|m|s)`)

// ParseSince parses a --since value relative to now: a duration with
// units w, d, h, m, s ("3d", "1d12h", "90m"), a date "2006-01-02" (UTC
// midnight) or an RFC 3339 time.
func ParseSince(v string, now time.Time) (time.Time, error) {
	v = strings.TrimSpace(v)
	if v == "" {
		return time.Time{}, fmt.Errorf("empty --since")
	}
	if t, err := time.Parse(time.DateOnly, v); err == nil {
		return t, nil
	}
	if t, err := time.Parse(time.RFC3339, v); err == nil {
		return t, nil
	}
	var total time.Duration
	rest := strings.ToLower(v)
	for rest != "" {
		m := durPart.FindStringSubmatch(rest)
		if m == nil {
			return time.Time{}, fmt.Errorf("invalid --since %q: want a duration (3d, 12h, 1w) or a date (2026-12-10)", v)
		}
		n, _ := strconv.ParseFloat(m[1], 64)
		unit := map[string]time.Duration{"w": 7 * 24 * time.Hour, "d": 24 * time.Hour, "h": time.Hour, "m": time.Minute, "s": time.Second}[m[2]]
		total += time.Duration(n * float64(unit))
		rest = rest[len(m[0]):]
	}
	if total <= 0 {
		return time.Time{}, fmt.Errorf("invalid --since %q: must be positive", v)
	}
	return now.Add(-total), nil
}

// dayStart is the UTC midnight of t's UTC day.
func dayStart(t time.Time) time.Time {
	y, m, d := t.UTC().Date()
	return time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
}

// filterFlags are the paper filters shared by list and fetch --fill-cache.
type filterFlags struct {
	feeds              []string
	tag                string
	isNew, later, seen bool
	fav                bool
	since              string
	today              bool
	maxLevel           int    // list: only summaries with 1 ≤ level ≤ maxLevel; 0 = any
	kind               string // list: only summaries of this kind
}

func (f *filterFlags) register(cmd *cobra.Command, forFetch bool) {
	fl := cmd.Flags()
	if forFetch {
		fl.StringArrayVar(&f.feeds, "feed", nil, "fetch only this feed (repeatable); with --fill-cache: its papers")
		fl.StringVar(&f.tag, "tag", "", "--fill-cache: only papers with this accepted tag")
		fl.BoolVar(&f.later, "later", false, "--fill-cache: only papers marked read-later")
		fl.BoolVar(&f.fav, "fav", false, "--fill-cache: only favourites")
		fl.StringVar(&f.since, "since", "", "fetch papers submitted since DUR ago or DATE (3d, 12h, 1w, 2026-12-10 UTC) instead of the incremental window")
		fl.BoolVar(&f.today, "today", false, "fetch only the latest submission day of each feed (not the calendar day: arXiv lists papers 1–3 days late)")
		return
	}
	fl.StringArrayVar(&f.feeds, "feed", nil, "only papers of this feed (repeatable)")
	fl.StringVar(&f.tag, "tag", "", "only papers with this accepted tag")
	fl.BoolVar(&f.isNew, "new", false, "only unread papers (status new)")
	fl.BoolVar(&f.later, "later", false, "only papers marked read-later")
	fl.BoolVar(&f.seen, "seen", false, "only seen papers")
	fl.BoolVar(&f.fav, "fav", false, "only favourites")
	fl.StringVar(&f.since, "since", "", sinceHelp)
	fl.BoolVar(&f.today, "today", false, todayHelp)
	fl.IntVar(&f.maxLevel, "level", 0, fmt.Sprintf("only papers whose summary needs at most this background level (%d–%d)", model.MinLevel, model.MaxLevel))
	fl.StringVar(&f.kind, "kind", "", "only papers of this kind: "+strings.Join(model.Kinds, ", "))
}

// validate checks the summary filters.
func (f *filterFlags) validate() error {
	if f.maxLevel != 0 && (f.maxLevel < model.MinLevel || f.maxLevel > model.MaxLevel) {
		return fmt.Errorf("--level %d: want %d–%d", f.maxLevel, model.MinLevel, model.MaxLevel)
	}
	if f.kind != "" {
		f.kind = strings.ToLower(strings.TrimSpace(f.kind))
		if !contains(model.Kinds, f.kind) {
			return fmt.Errorf("--kind %q: want one of %s", f.kind, strings.Join(model.Kinds, ", "))
		}
	}
	return nil
}

// statuses returns the selected statuses (OR-ed); nil = any.
func (f *filterFlags) statuses() []model.Status {
	var out []model.Status
	if f.isNew {
		out = append(out, model.StatusNew)
	}
	if f.later {
		out = append(out, model.StatusLater)
	}
	if f.seen {
		out = append(out, model.StatusSeen)
	}
	return out
}

// selectRows returns the library rows matching the filters, newest first.
// --today keeps the newest submission day among the feed/tag selection,
// before the status filters (the "today" of a feed does not depend on what
// you have read).
func (s *session) selectRows(ctx context.Context, f filterFlags) ([]store.Row, error) {
	if err := f.validate(); err != nil {
		return nil, err
	}
	var since time.Time
	if f.since != "" {
		var err error
		if since, err = ParseSince(f.since, s.env.Now()); err != nil {
			return nil, err
		}
	}
	var base []store.RowFilter
	for _, name := range f.feeds {
		rf := store.RowFilter{Feed: name}
		if feed, ok := s.cfg.FeedByName(name); ok && feed.Kind() == model.FeedTag {
			rf = store.RowFilter{Tag: feed.Tag}
		} else if !ok {
			s.errf("warning: feed %q is not in the config", name)
		}
		base = append(base, rf)
	}
	if len(base) == 0 {
		base = []store.RowFilter{{}}
	}
	seen := map[string]bool{}
	var rows []store.Row
	for _, rf := range base {
		post := "" // a tag feed and --tag: both must hold
		if f.tag != "" {
			if rf.Tag == "" {
				rf.Tag = f.tag
			} else {
				post = store.NormalizeTag(f.tag)
			}
		}
		rf.FavoritesOnly = f.fav
		got, err := s.st.ListRows(ctx, rf)
		if err != nil {
			return nil, err
		}
		for _, r := range got {
			if post != "" && !contains(r.Tags, post) {
				continue
			}
			if !seen[r.ID] {
				seen[r.ID] = true
				rows = append(rows, r)
			}
		}
	}
	if len(base) > 1 {
		sort.SliceStable(rows, func(i, j int) bool {
			if !rows[i].Published.Equal(rows[j].Published) {
				return rows[i].Published.After(rows[j].Published)
			}
			return rows[i].ID > rows[j].ID
		})
	}
	if f.today && len(rows) > 0 {
		newest := rows[0].Published
		for _, r := range rows {
			if r.Published.After(newest) {
				newest = r.Published
			}
		}
		if day := dayStart(newest); day.After(since) {
			since = day
		}
	}
	statuses := f.statuses()
	out := rows[:0]
	for _, r := range rows {
		if !since.IsZero() && r.Published.Before(since) {
			continue
		}
		if len(statuses) > 0 && !containsStatus(statuses, r.Status) {
			continue
		}
		if f.maxLevel > 0 && (r.Level < model.MinLevel || r.Level > f.maxLevel) {
			continue
		}
		if f.kind != "" && r.Kind != f.kind {
			continue
		}
		out = append(out, r)
	}
	return out, nil
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

func containsStatus(list []model.Status, s model.Status) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

// ParseID normalizes an arXiv id or URL (abs, pdf or html page, "arXiv:"
// prefix, with or without version) to the bare library id.
func ParseID(s string) (string, error) {
	raw := strings.TrimSpace(s)
	if len(raw) > 6 && strings.EqualFold(raw[:6], "arxiv:") {
		raw = raw[6:]
	}
	for _, seg := range []string{"/pdf/", "/html/"} {
		if i := strings.Index(raw, seg); i >= 0 {
			raw = strings.TrimSuffix(raw[i+len(seg):], ".pdf")
		}
	}
	raw = strings.TrimSuffix(strings.SplitN(raw, "?", 2)[0], "/")
	id, _, err := arxiv.ParseID(raw)
	if err != nil {
		return "", fmt.Errorf("unrecognised arXiv id %q", s)
	}
	return id, nil
}

// readIDs expands the id arguments: a single "-" reads ids or URLs from
// stdin, one per line (blank lines and # comments are skipped). Invalid
// ids are reported on stderr and counted.
func (a *app) readIDs(args []string) (ids []string, bad int, err error) {
	if len(args) == 1 && args[0] == "-" {
		args, err = readLines(a.env.Stdin)
		if err != nil {
			return nil, 0, err
		}
	}
	seen := map[string]bool{}
	for _, arg := range args {
		id, err := ParseID(arg)
		if err != nil {
			a.errf("tarxiv: %v", err)
			bad++
			continue
		}
		if !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	return ids, bad, nil
}

func readLines(r io.Reader) ([]string, error) {
	var out []string
	sc := bufio.NewScanner(r)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		out = append(out, line)
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("read stdin: %w", err)
	}
	return out, nil
}
