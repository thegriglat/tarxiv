package app

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/thegriglat/tarxiv/internal/config"
	"github.com/thegriglat/tarxiv/internal/i18n"
	"github.com/thegriglat/tarxiv/internal/latex"
	"github.com/thegriglat/tarxiv/internal/model"
	"github.com/thegriglat/tarxiv/internal/store"
)

// StoreAdapter implements Store over *store.Store.
type StoreAdapter struct{ c *core }

func (a *StoreAdapter) st() *store.Store { return a.c.deps.Store }

// TagError is a tag operation error with the message the TUI shows as is
// (docs/TUI.md §6.2). It unwraps to store.ErrTagRejected / ErrInvalidTag.
type TagError struct {
	Msg string
	Err error
}

func (e *TagError) Error() string { return e.Msg }
func (e *TagError) Unwrap() error { return e.Err }

// ListFeeds returns the pseudo-feeds "All", "Favorites" and "Later" (read
// later), then the config feeds in config order, with counters.
func (a *StoreAdapter) ListFeeds(ctx context.Context) ([]FeedInfo, error) {
	feeds := a.c.feedList()
	var lastAny time.Time
	lastFetch := make(map[string]time.Time, len(feeds))
	for _, f := range feeds {
		if f.Kind() != model.FeedArxiv {
			continue
		}
		st, err := a.st().GetFeedState(ctx, f.Name)
		if err != nil {
			return nil, err
		}
		lastFetch[f.Name] = st.LastFetchAt
		if st.LastFetchAt.After(lastAny) {
			lastAny = st.LastFetchAt
		}
	}
	count := func(fi *FeedInfo, f store.PaperFilter) error {
		c, err := a.st().CountPapers(ctx, f)
		fi.New, fi.Total = c.New, c.Total
		return err
	}
	out := []FeedInfo{
		{Kind: FeedAll, LastFetch: lastAny},
		{Kind: FeedFavorites, LastFetch: lastAny},
	}
	if err := count(&out[0], store.PaperFilter{}); err != nil {
		return nil, err
	}
	if err := count(&out[1], store.PaperFilter{FavoritesOnly: true}); err != nil {
		return nil, err
	}
	// Read later = not seen and not new: no status filter in the store, so
	// count the unseen papers and subtract the new ones.
	unseen, err := a.st().CountPapers(ctx, store.PaperFilter{HideSeen: true})
	if err != nil {
		return nil, err
	}
	out = append(out, FeedInfo{Kind: FeedLater, LastFetch: lastAny, Total: max(0, unseen.Total-unseen.New)})
	for _, f := range feeds {
		fi := FeedInfo{Name: f.Name, Def: feedDef(f, a.c.tr())}
		if f.Kind() == model.FeedTag {
			fi.Kind, fi.LastFetch = FeedTag, lastAny
			canonical, ok, err := a.st().CanonicalTag(ctx, f.Tag)
			if err != nil {
				return nil, err
			}
			if ok {
				if err := count(&fi, store.PaperFilter{Tag: canonical}); err != nil {
					return nil, err
				}
			}
		} else {
			fi.Kind, fi.LastFetch = FeedArxiv, lastFetch[f.Name]
			if err := count(&fi, store.PaperFilter{Feed: f.Name}); err != nil {
				return nil, err
			}
			msg, err := a.st().FeedError(ctx, f.Name)
			if err != nil {
				return nil, err
			}
			fi.LastErr = msg
		}
		out = append(out, fi)
	}
	return out, nil
}

// feedDef renders a feed definition for the feeds view.
func feedDef(f model.Feed, tr *i18n.Catalog) string {
	if f.Kind() == model.FeedTag {
		return tr.F(i18n.FeedTagDef, f.Tag)
	}
	def := strings.Join(f.Categories, " ")
	if q := strings.TrimSpace(f.Query); q != "" {
		if def != "" {
			def += " + "
		}
		def += q
	}
	return def
}

// ListPapers returns rows of a feed, tag filter or suggested-tag list,
// newest first. A tag feed from the config filters by its tag.
func (a *StoreAdapter) ListPapers(ctx context.Context, q PaperQuery) ([]PaperRow, error) {
	f := store.RowFilter{Tag: q.Tag, SuggestedTag: q.SuggestedTag, FavoritesOnly: q.Favorites}
	switch q.Feed {
	case "":
	default:
		if feed, ok := a.c.feed(q.Feed); ok && feed.Kind() == model.FeedTag {
			if f.Tag == "" {
				f.Tag = feed.Tag
			}
		} else {
			f.Feed = q.Feed
		}
	}
	rows, err := a.rows(ctx, f)
	if err != nil || !q.Later {
		return rows, err
	}
	later := rows[:0]
	for _, r := range rows {
		if r.Status == model.StatusLater {
			later = append(later, r)
		}
	}
	return later, nil
}

// PapersByIDs returns library rows of the given papers (unknown ids are
// skipped), newest first.
func (a *StoreAdapter) PapersByIDs(ctx context.Context, ids []string) ([]PaperRow, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	return a.rows(ctx, store.RowFilter{IDs: ids})
}

func (a *StoreAdapter) rows(ctx context.Context, f store.RowFilter) ([]PaperRow, error) {
	rs, err := a.st().ListRows(ctx, f)
	if err != nil {
		return nil, err
	}
	out := make([]PaperRow, len(rs))
	for i, r := range rs {
		out[i] = rowFromStore(r)
	}
	return out, nil
}

// Paper returns the detail of a library paper, or of a paper seen in an
// arXiv result (InLibrary = false, metadata and abstract only). Unknown ids
// yield an error wrapping store.ErrNotFound.
func (a *StoreAdapter) Paper(ctx context.Context, id string) (PaperDetail, error) {
	p, err := a.st().GetPaper(ctx, id)
	if errors.Is(err, store.ErrNotFound) {
		if cp, ok := a.c.cachedPaper(id); ok {
			return PaperDetail{Row: rowFromPaper(cp), Authors: cp.Authors, Cats: cp.Cats, Updated: cp.Updated,
				Abstract: latex.Clean(cp.Abstract), PDF: FileInfo{State: model.FileNone}, Text: FileInfo{State: model.FileNone}}, nil
		}
	}
	if err != nil {
		return PaperDetail{}, err
	}
	d := PaperDetail{Authors: p.Authors, Cats: p.Cats, Updated: p.Updated, Abstract: latex.Clean(p.Abstract)}
	rows, err := a.st().ListRows(ctx, store.RowFilter{IDs: []string{id}})
	if err != nil {
		return PaperDetail{}, err
	}
	if len(rows) == 1 {
		d.Row = rowFromStore(rows[0])
	}
	d.Row.AbstractLead = firstSentence(p.Abstract)

	switch sm, err := a.st().GetSummary(ctx, id); {
	case err == nil:
		d.Summary = &sm
	case !errors.Is(err, store.ErrNotFound):
		return PaperDetail{}, err
	}
	if _, d.Suggested, err = a.st().PaperTags(ctx, id); err != nil {
		return PaperDetail{}, err
	}
	files, err := a.st().GetFiles(ctx, id)
	if err != nil {
		return PaperDetail{}, err
	}
	d.PDF = fileInfo(files.PDFState, files.PDFPath, files.PDFError)
	d.Text = fileInfo(files.TextState, files.TextPath, files.TextError)
	if d.Text.State == model.FileReady {
		d.Text.Pages = countPages(d.Text.Path)
	}
	jobs, err := a.st().QueueJobs(ctx, id)
	if err != nil {
		return PaperDetail{}, err
	}
	for _, j := range jobs {
		d.Jobs = append(d.Jobs, jobRow(j, a.st().MaxAttempts()))
	}
	return d, nil
}

func fileInfo(state model.FileState, path, errMsg string) FileInfo {
	fi := FileInfo{State: state, Path: path, Err: errMsg}
	if state == model.FileReady && path != "" {
		if st, err := os.Stat(path); err == nil {
			fi.SizeBytes = st.Size()
		}
	}
	return fi
}

// countPages counts pdftotext pages (form-feed separated); 0 on error or
// when the text has no page breaks.
func countPages(path string) int {
	f, err := os.Open(path)
	if err != nil {
		return 0
	}
	defer f.Close()
	r := bufio.NewReader(f)
	pages, trailing := 0, false // trailing: non-space text after the last form feed
	for {
		b, err := r.ReadByte()
		if err != nil {
			break
		}
		switch b {
		case '\f':
			pages, trailing = pages+1, false
		case ' ', '\t', '\n', '\r':
		default:
			trailing = true
		}
	}
	if pages == 0 {
		return 0 // cleaned text without page breaks (pdf.Clean): unknown
	}
	if trailing {
		pages++
	}
	return pages
}

// PaperText returns the extracted text of a paper; an error wrapping
// store.ErrNotFound if the text is not ready.
func (a *StoreAdapter) PaperText(ctx context.Context, id string) (string, error) {
	files, err := a.st().GetFiles(ctx, id)
	if err != nil {
		return "", err
	}
	if files.TextState != model.FileReady || files.TextPath == "" {
		return "", fmt.Errorf("text %s (%s): %w", id, files.TextState, store.ErrNotFound)
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	f, err := os.Open(files.TextPath)
	if err != nil {
		return "", fmt.Errorf("text %s: %w", id, err)
	}
	defer f.Close()
	var b strings.Builder
	if _, err := io.Copy(&b, f); err != nil {
		return "", fmt.Errorf("text %s: %w", id, err)
	}
	return b.String(), nil
}

// SetStatus sets the reading status of papers.
func (a *StoreAdapter) SetStatus(ctx context.Context, ids []string, s Status) error {
	if len(ids) == 0 {
		return nil
	}
	return a.st().SetStatus(ctx, s, ids...)
}

// SetFavorite toggles the favorite flag.
func (a *StoreAdapter) SetFavorite(ctx context.Context, id string, on bool) error {
	return a.st().SetFavorite(ctx, id, on)
}

// TagStats returns the tags view: suggested by count desc, then accepted
// and aliases by name, then rejected by name. A suggested tag is listed only
// once it was suggested for tags.min_suggestions papers (default 3): one day
// of papers yields hundreds of one-off suggestions.
func (a *StoreAdapter) TagStats(ctx context.Context) ([]TagStat, error) {
	stats, err := a.st().TagStats(ctx)
	if err != nil {
		return nil, err
	}
	minSugg := a.c.deps.Config.Tags.MinSuggestions
	if minSugg < 1 {
		minSugg = config.DefaultMinTagSuggestions
	}
	out := make([]TagStat, 0, len(stats))
	for _, s := range stats {
		if s.State == model.TagPending && s.Count < minSugg {
			continue
		}
		ts := TagStat{Name: s.Name, AliasOf: s.AliasOf, Count: s.Count, RecentTitles: s.RecentTitles}
		switch {
		case s.State == model.TagRejected:
			ts.State = TagRejected
		case s.State == model.TagAccepted && s.AliasOf != "":
			ts.State = TagAlias
		case s.State == model.TagAccepted:
			ts.State = TagAccepted
		default:
			ts.State = TagSuggested
		}
		out = append(out, ts)
	}
	return out, nil
}

// AcceptTag accepts a tag (also un-rejects it) and returns how many papers
// now carry it.
func (a *StoreAdapter) AcceptTag(ctx context.Context, name string) (int, error) {
	if err := a.st().AcceptTag(ctx, name); err != nil {
		return 0, err
	}
	return a.st().TagPaperCount(ctx, name)
}

// RejectTag rejects a tag forever.
func (a *StoreAdapter) RejectTag(ctx context.Context, name string) error {
	return a.st().RejectTag(ctx, name)
}

// RenameTag merges from into an accepted tag or accepts it under a new
// name (store.RenameTag). Rejected targets and non-kebab names return a
// *TagError with the message of docs/TUI.md §6.2.
func (a *StoreAdapter) RenameTag(ctx context.Context, from, to string) (int, error) {
	n, err := a.st().RenameTag(ctx, from, to)
	switch {
	case errors.Is(err, store.ErrTagRejected):
		return 0, &TagError{Msg: a.c.tr().F(i18n.TagTargetReject, store.NormalizeTag(to)), Err: err}
	case errors.Is(err, store.ErrInvalidTag):
		return 0, &TagError{Msg: a.c.tr().T(i18n.TagKebab), Err: err}
	}
	return n, err
}

// Jobs returns unfinished jobs grouped by stage in pipeline order: running,
// failed, then queued in claim order.
func (a *StoreAdapter) Jobs(ctx context.Context) ([]JobRow, error) {
	jobs, err := a.st().QueueJobs(ctx, "")
	if err != nil {
		return nil, err
	}
	out := make([]JobRow, len(jobs))
	for i, j := range jobs {
		out[i] = jobRow(j, a.st().MaxAttempts())
	}
	return out, nil
}
