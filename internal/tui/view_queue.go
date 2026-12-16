package tui

import (
	"fmt"
	"strconv"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/thegriglat/tarxiv/internal/i18n"
	"github.com/thegriglat/tarxiv/internal/model"
)

const queueTitleW = 40

// stageLabel names a stage group: PDF, text, LLM, emb.
func stageLabel(tr *i18n.Catalog, st model.Stage) string {
	switch st {
	case model.StageDownload:
		return "PDF"
	case model.StageExtract:
		return tr.T(i18n.StageText)
	case model.StageSummarize:
		return "LLM"
	case model.StageEmbed:
		return "emb"
	}
	return ""
}

// queueView shows pipeline jobs grouped by stage (docs/TUI.md §6.3).
type queueView struct {
	simpleList
	jobs     []JobRow
	lineJob  []int         // line -> job index, -1 header
	lineSt   []model.Stage // line -> stage
	loaded   bool
	loading  bool
	lastLoad time.Time
	pending  bool // a throttled reload is scheduled
}

const queueMinInterval = 250 * time.Millisecond

func newQueueView(sh *shared) *queueView {
	v := &queueView{simpleList: newSimpleList(sh)}
	tr := sh.tr
	v.empty = tr.T(i18n.Loading)
	v.setHeader(segs{{"  " + "   " + pad(trunc(tr.T(i18n.QHdrPaper), 10), 10) + "  " +
		pad(trunc(tr.T(i18n.QHdrTitle), queueTitleW), queueTitleW) + "  " +
		pad(tr.T(i18n.QHdrAttempts), 7) + "  " + tr.T(i18n.QHdrTime), cDim}})
	return v
}

func (v *queueView) ID() ViewID    { return VQueue }
func (v *queueView) Init() tea.Cmd { return v.load() }

func (v *queueView) load() tea.Cmd {
	v.loading = true
	v.lastLoad = v.sh.now()
	key, st, ctx := v.key, v.sh.deps.Store, v.sh.ctx
	return func() tea.Msg {
		jobs, err := st.Jobs(ctx)
		return jobsLoadedMsg{key: key, jobs: jobs, err: err}
	}
}

// onPipeline reloads at most 4 times per second.
func (v *queueView) onPipeline() tea.Cmd {
	if v.pending || v.loading {
		return nil
	}
	wait := queueMinInterval - v.sh.now().Sub(v.lastLoad)
	if wait <= 0 {
		return v.load()
	}
	v.pending = true
	key := v.key
	return tea.Tick(wait, func(time.Time) tea.Msg { return queueReloadTick{key: key} })
}

func (v *queueView) SetSize(w, h int) {
	changed := w != v.w
	v.simpleList.SetSize(w, h)
	if changed {
		v.rebuild()
	}
}

func (v *queueView) rebuild() {
	if !v.loaded {
		return
	}
	now := v.sh.now()
	var lines []segs
	var sel []bool
	v.lineJob, v.lineSt = v.lineJob[:0], v.lineSt[:0]
	for _, st := range model.JobStages {
		var running, failed, queued []int
		for i, j := range v.jobs {
			if j.Stage != st {
				continue
			}
			switch j.State {
			case model.JobRunning:
				running = append(running, i)
			case model.JobFailed:
				failed = append(failed, i)
			case model.JobPending:
				queued = append(queued, i)
			}
		}
		if len(running)+len(failed)+len(queued) == 0 {
			continue
		}
		sp := v.sh.snap.Get(st)
		title := stageLabel(v.sh.tr, st)
		if sp.Total > 0 {
			title += fmt.Sprintf(" %d/%d", sp.Done, sp.Total)
		}
		nf := max(sp.Failed, len(failed))
		if nf > 0 {
			title += " " + v.sh.th.g.Failed + strconv.Itoa(nf)
		}
		if st == model.StageSummarize && sp.ETA > 0 {
			title += " ~" + short(sp.ETA, false)
		}
		lines = append(lines, sectionLine(title, v.w))
		sel = append(sel, true)
		v.lineJob = append(v.lineJob, -1)
		v.lineSt = append(v.lineSt, st)
		for _, group := range [][]int{running, failed, queued} {
			for _, i := range group {
				lines = append(lines, v.jobLine(&v.jobs[i], now))
				sel = append(sel, true)
				v.lineJob = append(v.lineJob, i)
				v.lineSt = append(v.lineSt, st)
			}
		}
	}
	v.empty = ""
	if len(lines) == 0 {
		v.empty = v.sh.tr.T(i18n.QEmpty)
	}
	v.setLines(lines, sel)
}

func (v *queueView) jobLine(j *JobRow, now time.Time) segs {
	g := v.sh.th.g
	var marker seg
	waitingRetry := j.State == model.JobPending && j.Attempts > 0 && j.NextRunAt.After(now)
	switch {
	case j.State == model.JobRunning:
		marker = seg{v.sh.spinner(), cAccent}
	case j.State == model.JobFailed:
		marker = seg{g.Failed, cError}
	case waitingRetry:
		marker = seg{g.Later, cDim}
	case j.State == model.JobDone:
		marker = seg{g.Done, cDim}
	default:
		marker = seg{g.Queued, cDim}
	}
	l := segs{marker, {"  ", ""}, {pad(j.PaperID, 10), cDim}, {"  ", ""},
		{fit(j.Title, queueTitleW), cTitle}, {"  ", ""}, {pad(fmt.Sprintf("%d/%d", j.Attempts, maxAttempts(j)), 7), cDim}}
	switch {
	case j.State == model.JobRunning && !j.StartedAt.IsZero():
		l = append(l, seg{"  " + clock(now.Sub(j.StartedAt)), cDim})
	case j.State == model.JobFailed:
		e := j.Err
		if !j.UpdatedAt.IsZero() {
			e += " (" + j.UpdatedAt.Local().Format("15:04") + ")"
		}
		l = append(l, seg{"  " + e, cError})
	case waitingRetry:
		s := "  " + v.sh.tr.F(i18n.QIn, short(j.NextRunAt.Sub(now), true))
		if j.Err != "" {
			s += " · " + j.Err
		}
		l = append(l, seg{s, cDim})
	}
	return l
}

func (v *queueView) job() *JobRow {
	if v.lc.cur < 0 || v.lc.cur >= len(v.lineJob) || v.lineJob[v.lc.cur] < 0 {
		return nil
	}
	return &v.jobs[v.lineJob[v.lc.cur]]
}

func (v *queueView) handles(a Action) bool { return a == ARetry || a == AAnalyzeNow }

func (v *queueView) Update(msg tea.Msg) (View, tea.Cmd) {
	switch m := msg.(type) {
	case jobsLoadedMsg:
		if m.key != v.key {
			return v, nil
		}
		v.loading = false
		if m.err != nil {
			v.empty = v.sh.tr.F(i18n.ErrorF, m.err.Error())
			return v, errCmd(v.sh.tr.F(i18n.QErrorF, m.err.Error()))
		}
		var keep int64 = -1
		if j := v.job(); j != nil {
			keep = j.ID
		}
		v.jobs = m.jobs
		v.loaded = true
		v.rebuild()
		if keep >= 0 {
			for i, ji := range v.lineJob {
				if ji >= 0 && v.jobs[ji].ID == keep {
					v.lc.set(i)
					break
				}
			}
		}
	case queueReloadTick:
		if m.key == v.key {
			v.pending = false
			return v, v.load()
		}
	case clockTick:
		v.rebuild()
	case actionMsg:
		if v.lc.apply(m.a) {
			return v, nil
		}
		return v, v.action(m.a)
	}
	return v, nil
}

func (v *queueView) action(a Action) tea.Cmd {
	p, tr := v.sh.deps.Pipeline, v.sh.tr
	j := v.job()
	switch a {
	case ARetry:
		if j == nil {
			// Header: retry all failed jobs of the group.
			if v.lc.cur >= len(v.lineSt) {
				return nil
			}
			st := v.lineSt[v.lc.cur]
			var ids []int64
			for _, x := range v.jobs {
				if x.Stage == st && x.State == model.JobFailed {
					ids = append(ids, x.ID)
				}
			}
			if len(ids) == 0 {
				return infoCmd(tr.T(i18n.QNoFailed))
			}
			return tea.Batch(func() tea.Msg {
				for _, id := range ids {
					p.Retry(id)
				}
				return nil
			}, infoCmd(tr.F(i18n.QRetryN, len(ids), tr.N(i18n.NJobs, len(ids)))))
		}
		if j.State != model.JobFailed {
			return infoCmd(tr.T(i18n.QNotFailed))
		}
		id := j.ID
		return tea.Batch(func() tea.Msg { p.Retry(id); return nil },
			infoCmd(tr.F(i18n.QRetryOne, j.Stage, j.PaperID)))
	case AAnalyzeNow:
		if j == nil {
			return nil
		}
		pid := j.PaperID
		return tea.Batch(func() tea.Msg { p.Prioritize(pid); return nil },
			infoCmd(tr.F(i18n.QBumped, pid)))
	}
	return nil
}

func (v *queueView) enter() tea.Msg {
	if j := v.job(); j != nil {
		return openPaperMsg{id: j.PaperID}
	}
	return nil
}

func (v *queueView) View() string { return v.render() }

func (v *queueView) Status() StatusLine {
	sl := StatusLine{ShowPipeline: true}
	njobs := 0
	for _, x := range v.lineJob {
		if x >= 0 {
			njobs++
		}
	}
	j := v.job()
	switch {
	case !v.loaded:
		sl.Left = "[queue] " + v.sh.tr.T(i18n.LoadingSuffix)
	case njobs == 0:
		sl.Left = "[queue] 0/0"
	case j == nil:
		st := ""
		if v.lc.cur < len(v.lineSt) {
			st = string(v.lineSt[v.lc.cur])
		}
		sl.Left = fmt.Sprintf("[queue] %s %d", st, njobs)
	default:
		n := 0
		for i := 0; i <= v.lc.cur; i++ {
			if v.lineJob[i] >= 0 {
				n++
			}
		}
		sl.Left = fmt.Sprintf("[queue] %s %s %d/%d", j.Stage, j.PaperID, n, njobs)
		sl.Short = fmt.Sprintf("[queue] %d/%d", n, njobs)
	}
	return sl
}

func (v *queueView) Selected() (string, bool) {
	if j := v.job(); j != nil {
		return j.PaperID, true
	}
	return "", false
}
