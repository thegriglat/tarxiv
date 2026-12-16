// Package fake is an in-memory implementation of the tui ports (Store,
// Pipeline, Search, Env) with realistic sample data. It backs the teatest
// scenarios and the demo (go run ./internal/tui/cmd/demo).
package fake

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/thegriglat/tarxiv/internal/model"
	"github.com/thegriglat/tarxiv/internal/tui"
)

type paper struct {
	id          string
	version     int
	title       string
	authors     []string
	abstract    string
	cat         string
	cats        []string
	published   time.Time
	feeds       []string
	status      model.Status
	favorite    bool
	oneLiner    string
	planned     string // one-liner the simulated LLM will "write"
	about       about  // v2 summary fields (level 0: a summary made before v2)
	suggested   []string
	analysis    model.JobState
	analysisErr string
	attempts    int
	pdf         model.FileState
	pdfErr      string
	text        model.FileState
	sizeBytes   int64
	doneBytes   int64
	pages       int
	started     time.Time
	priority    int
}

type tagDecision struct {
	state   tui.TagState // TagAccepted, TagRejected, TagAlias
	aliasOf string
}

// Store is an in-memory tui.Store.
type Store struct {
	mu     sync.Mutex
	opts   Options
	papers []*paper // published desc, id desc
	byID   map[string]*paper
	feeds  []FeedDef
	tags   map[string]tagDecision
	now    func() time.Time

	calls []string
	added int // papers added by simulated fetches
	// FailWrites makes SetStatus/SetFavorite fail (rollback tests).
	failWrites error
}

// content is the language-dependent text of the library.
func (s *Store) content() *content { return contentFor(s.opts.Lang) }

// NewStore generates a library.
func NewStore(o Options) *Store {
	if o.Now.IsZero() {
		o.Now = time.Now()
	}
	s := &Store{opts: o, byID: map[string]*paper{}, tags: map[string]tagDecision{}}
	now := o.Now
	s.now = func() time.Time { return now }
	s.feeds = o.Feeds
	if s.feeds == nil {
		s.feeds = defaultFeeds(o.Now, contentFor(o.Lang))
	}
	s.papers = generate(o)
	s.sortPapers()
	for _, p := range s.papers {
		s.byID[p.id] = p
	}
	for _, t := range []string{"rag", "eval", "agents", "long-context", "moe"} {
		s.tags[t] = tagDecision{state: tui.TagAccepted}
	}
	s.tags["long-ctx"] = tagDecision{state: tui.TagAlias, aliasOf: "long-context"}
	s.tags["mixture-of-experts"] = tagDecision{state: tui.TagAlias, aliasOf: "moe"}
	s.tags["paper"] = tagDecision{state: tui.TagRejected}
	// One paper is being analysed right now.
	for _, p := range s.papers {
		if p.analysis == model.JobPending && p.pdf == model.FileReady {
			p.analysis = model.JobRunning
			p.started = now.Add(-42 * time.Second)
			break
		}
	}
	return s
}

// SetClock replaces the clock (the demo uses the wall clock).
func (s *Store) SetClock(now func() time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.now = now
}

func (s *Store) sortPapers() {
	sort.SliceStable(s.papers, func(i, j int) bool {
		a, b := s.papers[i], s.papers[j]
		if !a.published.Equal(b.published) {
			return a.published.After(b.published)
		}
		return a.id > b.id
	})
}

func (s *Store) record(format string, args ...any) {
	s.calls = append(s.calls, fmt.Sprintf(format, args...))
}

// Calls returns the recorded write calls ("SetStatus 2612.1 seen", …).
func (s *Store) Calls() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.calls...)
}

// FailWrites makes subsequent status/favourite writes fail with err (nil
// restores normal behaviour).
func (s *Store) FailWrites(err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.failWrites = err
}

// IDs returns paper ids in list order.
func (s *Store) IDs() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]string, len(s.papers))
	for i, p := range s.papers {
		out[i] = p.id
	}
	return out
}

// Mutate changes a paper under the lock (tests and the fake pipeline).
func (s *Store) Mutate(id string, fn func(p *Paper)) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	p, ok := s.byID[id]
	if !ok {
		return false
	}
	pp := Paper{Status: p.status, Analysis: p.analysis, OneLiner: p.oneLiner, Favorite: p.favorite, PDF: p.pdf}
	fn(&pp)
	p.status, p.analysis, p.oneLiner, p.favorite, p.pdf = pp.Status, pp.Analysis, pp.OneLiner, pp.Favorite, pp.PDF
	if p.pdf == model.FileReady {
		p.text = model.FileReady
	}
	return true
}

// Paper is the mutable part of a fake paper.
type Paper struct {
	Status   model.Status
	Analysis model.JobState
	OneLiner string
	Favorite bool
	PDF      model.FileState
}

func (s *Store) resolve(t string) (string, bool) {
	d, ok := s.tags[t]
	if !ok {
		return "", false
	}
	switch d.state {
	case tui.TagAccepted:
		return t, true
	case tui.TagAlias:
		return d.aliasOf, true
	}
	return "", false
}

func (s *Store) acceptedOf(p *paper) []string {
	var out []string
	for _, t := range p.suggested {
		if r, ok := s.resolve(t); ok {
			out = appendUniq(out, r)
		}
	}
	sort.Strings(out)
	return out
}

// ---- tui.Store ----

// ListFeeds implements tui.Store.
func (s *Store) ListFeeds(ctx context.Context) ([]tui.FeedInfo, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	last := time.Time{}
	for _, f := range s.feeds {
		if f.LastErr == "" && f.LastFetch.After(last) {
			last = f.LastFetch
		}
	}
	count := func(match func(*paper) bool) (n, total int) {
		for _, p := range s.papers {
			if match(p) {
				total++
				if p.status == model.StatusNew {
					n++
				}
			}
		}
		return
	}
	all := tui.FeedInfo{Kind: tui.FeedAll, LastFetch: last}
	all.New, all.Total = count(func(*paper) bool { return true })
	out := []tui.FeedInfo{all}
	if !s.opts.NoFavoritesFeed {
		fav := tui.FeedInfo{Kind: tui.FeedFavorites, LastFetch: last}
		fav.New, fav.Total = count(func(p *paper) bool { return p.favorite })
		out = append(out, fav)
	}
	if !s.opts.NoLaterFeed {
		later := tui.FeedInfo{Kind: tui.FeedLater, LastFetch: last}
		later.New, later.Total = count(func(p *paper) bool { return p.status == model.StatusLater })
		out = append(out, later)
	}
	for _, f := range s.feeds {
		fi := tui.FeedInfo{Name: f.Name, Kind: tui.FeedArxiv, Def: f.Def, LastFetch: f.LastFetch, LastErr: f.LastErr}
		if f.Tag != "" {
			fi.Kind = tui.FeedTag
		}
		fd := f
		fi.New, fi.Total = count(func(p *paper) bool { return s.inFeed(p, fd) })
		out = append(out, fi)
	}
	return out, nil
}

func (s *Store) inFeed(p *paper, f FeedDef) bool {
	if f.Tag != "" {
		for _, t := range s.acceptedOf(p) {
			if t == f.Tag {
				return true
			}
		}
		return false
	}
	for _, x := range p.feeds {
		if x == f.Name {
			return true
		}
	}
	return false
}

// ListPapers implements tui.Store.
func (s *Store) ListPapers(ctx context.Context, q tui.PaperQuery) ([]tui.PaperRow, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var fd *FeedDef
	if q.Feed != "" {
		for i := range s.feeds {
			if s.feeds[i].Name == q.Feed {
				fd = &s.feeds[i]
			}
		}
		if fd == nil {
			return nil, fmt.Errorf(s.content().noFeed, q.Feed)
		}
	}
	out := make([]tui.PaperRow, 0, len(s.papers))
	for _, p := range s.papers {
		switch {
		case fd != nil && !s.inFeed(p, *fd):
			continue
		case q.Favorites && !p.favorite:
			continue
		case q.Later && p.status != model.StatusLater:
			continue
		case q.Tag != "" && !contains(s.acceptedOf(p), q.Tag):
			continue
		case q.SuggestedTag != "" && !contains(p.suggested, q.SuggestedTag):
			continue
		}
		out = append(out, s.row(p))
	}
	return out, nil
}

func contains(ss []string, s string) bool {
	for _, x := range ss {
		if x == s {
			return true
		}
	}
	return false
}

// PapersByIDs implements tui.Store.
func (s *Store) PapersByIDs(ctx context.Context, ids []string) ([]tui.PaperRow, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []tui.PaperRow
	for _, id := range ids {
		if p, ok := s.byID[id]; ok {
			out = append(out, s.row(p))
		}
	}
	return out, nil
}

// ErrNotFound is returned for unknown papers.
var ErrNotFound = errors.New("not found")

// Paper implements tui.Store.
func (s *Store) Paper(ctx context.Context, id string) (tui.PaperDetail, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p, ok := s.byID[id]
	if !ok {
		return tui.PaperDetail{}, ErrNotFound
	}
	d := tui.PaperDetail{
		Row: s.row(p), Authors: p.authors, Cats: p.cats, Updated: p.published.Add(24 * time.Hour * time.Duration(p.version-1)),
		Abstract: p.abstract,
	}
	if p.analysis == model.JobDone && p.oneLiner != "" {
		d.Summary = summaryFor(p, s.now(), s.content())
	}
	if p.analysis == model.JobDone || p.analysis == model.JobFailed {
		for _, t := range p.suggested {
			if _, decided := s.tags[t]; !decided {
				d.Suggested = append(d.Suggested, t)
			}
		}
	}
	d.PDF = tui.FileInfo{State: p.pdf, SizeBytes: p.sizeBytes, DoneBytes: p.doneBytes, Err: p.pdfErr, Attempts: 2}
	if p.pdf == model.FileError {
		d.PDF.Attempts = 3
	}
	d.Text = tui.FileInfo{State: p.text, Pages: p.pages}
	d.Jobs = s.jobsOf(p)
	return d, nil
}

// PaperText implements tui.Store.
func (s *Store) PaperText(ctx context.Context, id string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p, ok := s.byID[id]
	if !ok {
		return "", ErrNotFound
	}
	return textFor(p), nil
}

// SetStatus implements tui.Store.
func (s *Store) SetStatus(ctx context.Context, ids []string, st model.Status) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.record("SetStatus %s %s", strings.Join(ids, ","), st)
	if s.failWrites != nil {
		return s.failWrites
	}
	for _, id := range ids {
		if p, ok := s.byID[id]; ok {
			p.status = st
		}
	}
	return nil
}

// SetFavorite implements tui.Store.
func (s *Store) SetFavorite(ctx context.Context, id string, on bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.record("SetFavorite %s %v", id, on)
	if s.failWrites != nil {
		return s.failWrites
	}
	if p, ok := s.byID[id]; ok {
		p.favorite = on
	}
	return nil
}

// TagStats implements tui.Store.
func (s *Store) TagStats(ctx context.Context) ([]tui.TagStat, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	stats := map[string]*tui.TagStat{}
	get := func(name string) *tui.TagStat {
		st, ok := stats[name]
		if !ok {
			st = &tui.TagStat{Name: name, State: tui.TagSuggested}
			if d, ok := s.tags[name]; ok {
				st.State, st.AliasOf = d.state, d.aliasOf
			}
			stats[name] = st
		}
		return st
	}
	for _, p := range s.papers {
		if p.analysis != model.JobDone {
			continue
		}
		for _, t := range p.suggested {
			st := get(t)
			st.Count++
			if len(st.RecentTitles) < 3 {
				st.RecentTitles = append(st.RecentTitles, p.title)
			}
		}
	}
	for name := range s.tags {
		get(name)
	}
	out := make([]tui.TagStat, 0, len(stats))
	for _, st := range stats {
		out = append(out, *st)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

func (s *Store) affected(name string) int {
	n := 0
	for _, p := range s.papers {
		if contains(p.suggested, name) {
			n++
		}
	}
	return n
}

// AcceptTag implements tui.Store.
func (s *Store) AcceptTag(ctx context.Context, name string) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.record("AcceptTag %s", name)
	s.tags[name] = tagDecision{state: tui.TagAccepted}
	return s.affected(name), nil
}

// RejectTag implements tui.Store.
func (s *Store) RejectTag(ctx context.Context, name string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.record("RejectTag %s", name)
	s.tags[name] = tagDecision{state: tui.TagRejected}
	return nil
}

// RenameTag implements tui.Store.
func (s *Store) RenameTag(ctx context.Context, from, to string) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.record("RenameTag %s %s", from, to)
	if d, ok := s.tags[to]; ok && d.state == tui.TagRejected {
		return 0, fmt.Errorf(s.content().rej, to)
	}
	if _, ok := s.tags[to]; !ok {
		s.tags[to] = tagDecision{state: tui.TagAccepted}
	}
	s.tags[from] = tagDecision{state: tui.TagAlias, aliasOf: to}
	return s.affected(from), nil
}

// ---- jobs ----

func (s *Store) jobsOf(p *paper) []tui.JobRow {
	var out []tui.JobRow
	for _, j := range s.jobsLocked() {
		if j.PaperID == p.id {
			out = append(out, j)
		}
	}
	return out
}

func jobID(id string, st model.Stage) int64 {
	var h int64
	for _, c := range id + string(st) {
		h = h*31 + int64(c)
	}
	if h < 0 {
		h = -h
	}
	return h
}

func (s *Store) jobsLocked() []tui.JobRow {
	now := s.now()
	var dl, sum []tui.JobRow
	for _, p := range s.papers {
		base := tui.JobRow{PaperID: p.id, Title: p.title, MaxAttempts: 3, Priority: p.priority}
		switch p.pdf {
		case model.FileDownloading:
			j := base
			j.ID, j.Stage, j.State, j.Attempts, j.StartedAt = jobID(p.id, model.StageDownload), model.StageDownload, model.JobRunning, 1, now.Add(-4*time.Second)
			dl = append(dl, j)
		case model.FileError:
			j := base
			j.ID, j.Stage, j.State, j.Attempts, j.Err, j.UpdatedAt = jobID(p.id, model.StageDownload), model.StageDownload, model.JobFailed, 3, p.pdfErr, now.Add(-3*time.Minute)
			dl = append(dl, j)
		case model.FileNone:
			if p.analysis == model.JobPending {
				j := base
				j.ID, j.Stage, j.State = jobID(p.id, model.StageDownload), model.StageDownload, model.JobPending
				dl = append(dl, j)
			}
		}
		j := base
		j.ID, j.Stage = jobID(p.id, model.StageSummarize), model.StageSummarize
		j.Typical = 70 * time.Second
		switch p.analysis {
		case model.JobRunning:
			j.State, j.Attempts, j.StartedAt = model.JobRunning, 1, p.started
			sum = append(sum, j)
		case model.JobFailed:
			j.State, j.Attempts, j.Err, j.UpdatedAt = model.JobFailed, 3, p.analysisErr, now.Add(-10*time.Minute)
			sum = append(sum, j)
		case model.JobPending:
			j.State = model.JobPending
			if p.attempts > 0 {
				j.Attempts, j.NextRunAt, j.Err = p.attempts, now.Add(80*time.Second), "ollama: invalid JSON (one_liner > 120)"
			}
			sum = append(sum, j)
		}
	}
	order := func(js []tui.JobRow) {
		sort.SliceStable(js, func(a, b int) bool { return js[a].Priority > js[b].Priority })
		pos, n := 0, 0
		for _, j := range js {
			if j.State == model.JobPending {
				n++
			}
		}
		for i := range js {
			if js[i].State == model.JobPending {
				pos++
				js[i].Position, js[i].QueueLen = pos, n
			}
		}
	}
	order(dl)
	order(sum)
	return append(dl, sum...)
}

// Jobs implements tui.Store.
func (s *Store) Jobs(ctx context.Context) ([]tui.JobRow, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.jobsLocked(), nil
}

var _ tui.Store = (*Store)(nil)

// AddNew simulates a fetch that brought n new papers (published now, not
// analysed yet) and returns their ids.
func (s *Store) AddNew(n int) []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.addNewLocked(n)
}

func (s *Store) addNewLocked(n int) []string {
	now := s.now()
	if len(s.papers) > 0 && s.papers[0].published.After(now) {
		now = s.papers[0].published // fetched papers are the newest
	}
	ids := make([]string, 0, n)
	for i := 0; i < n; i++ {
		s.added++
		k := s.added
		p := &paper{
			id:        fmt.Sprintf("2612.%05d", 20000+k),
			version:   1,
			title:     fmt.Sprintf("%s %s %s", wordsA[k%len(wordsA)], wordsB[(k*5)%len(wordsB)], wordsC[(k*3)%len(wordsC)]),
			authors:   []string{authors[k%len(authors)], authors[(k+3)%len(authors)]},
			cat:       cats[k%len(cats)],
			published: now.Add(time.Duration(i+1) * time.Second),
			feeds:     []string{"rag"},
			status:    model.StatusNew,
			analysis:  model.JobPending,
			pdf:       model.FileNone,
			text:      model.FileNone,
			sizeBytes: 1_500_000,
			pages:     12,
		}
		p.cats = []string{p.cat}
		c := s.content()
		p.planned = c.olSubjects[k%len(c.olSubjects)] + " " + fmt.Sprintf(c.olEffects[k%len(c.olEffects)], 2+k%5)
		p.abstract = abstractFor(p.title, p.planned)
		s.papers = append(s.papers, p)
		s.byID[p.id] = p
		ids = append(ids, p.id)
	}
	s.sortPapers()
	return ids
}
