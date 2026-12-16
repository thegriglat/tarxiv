package cli

import (
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/charmbracelet/x/ansi"
	"github.com/charmbracelet/x/term"

	"github.com/thegriglat/tarxiv/internal/model"
	"github.com/thegriglat/tarxiv/internal/pipeline"
)

// reporter prints fetch progress to stderr: one updating line on a
// terminal, otherwise one plain line per change (cron, journald).
type reporter struct {
	w   io.Writer
	tty bool

	hide map[model.Stage]bool // stages left out of the line (--no-analyze)

	mu    sync.Mutex
	last  string // last progress line
	shown bool   // tty: a progress line is on screen
}

func newReporter(w io.Writer, tty bool) *reporter { return &reporter{w: w, tty: tty} }

// progress renders a pipeline snapshot.
func (r *reporter) progress(p pipeline.Progress) {
	if len(r.hide) > 0 {
		var keep []model.StageProgress
		for _, sp := range p.Stages {
			if !r.hide[sp.Stage] {
				keep = append(keep, sp)
			}
		}
		p.Stages = keep
	}
	line := progressLine(p)
	r.mu.Lock()
	defer r.mu.Unlock()
	if line == r.last {
		return
	}
	r.last = line
	if r.tty {
		r.redraw()
		return
	}
	if line != "" {
		fmt.Fprintln(r.w, line)
	}
}

// redraw writes the progress line over the current one; r.mu is held.
func (r *reporter) redraw() {
	line := r.last
	if w := termWidth(r.w); w > 1 {
		line = ansi.Truncate(line, w-1, "…")
	}
	fmt.Fprint(r.w, "\r\x1b[K"+line)
	r.shown = line != ""
}

// println prints a message line; on a terminal the progress line is
// redrawn below it.
func (r *reporter) println(format string, args ...any) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.tty && r.shown {
		fmt.Fprint(r.w, "\r\x1b[K")
	}
	fmt.Fprintf(r.w, format+"\n", args...)
	if r.tty && r.last != "" {
		r.redraw()
	}
}

// finish removes the progress line.
func (r *reporter) finish() {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.tty && r.shown {
		fmt.Fprint(r.w, "\r\x1b[K")
		r.shown = false
	}
	r.last = ""
}

func termWidth(w io.Writer) int {
	f, ok := w.(*os.File)
	if !ok {
		return 0
	}
	width, _, err := term.GetSize(f.Fd())
	if err != nil {
		return 0
	}
	return width
}

// progressLine is "fetch 1/2 · download 3/10 · summarize 2/10 ~4m" over
// the stages that are not idle.
func progressLine(p pipeline.Progress) string {
	var parts []string
	for _, sp := range p.Stages {
		name := string(sp.Stage)
		switch sp.State {
		case model.StageActive:
			s := fmt.Sprintf("%s %d/%d", name, sp.Done, sp.Total)
			if sp.Failed > 0 {
				s += fmt.Sprintf(" (%d failed)", sp.Failed)
			}
			if sp.ETA > 0 {
				s += " ~" + shortDuration(sp.ETA)
			}
			parts = append(parts, s)
		case model.StagePaused:
			parts = append(parts, fmt.Sprintf("%s %d/%d paused", name, sp.Done, sp.Total))
		case model.StageCreating:
			parts = append(parts, fmt.Sprintf("%s: creating model %d%%", name, sp.Percent))
		case model.StageOffline:
			parts = append(parts, fmt.Sprintf("%s ✗ %s", name, offlineLabel(sp.Err)))
		}
	}
	return strings.Join(parts, " · ")
}

func shortDuration(d time.Duration) string {
	switch {
	case d >= time.Hour:
		return fmt.Sprintf("%dh%02dm", int(d.Hours()), int(d.Minutes())%60)
	case d >= time.Minute:
		return fmt.Sprintf("%dm", int(d.Round(time.Minute).Minutes()))
	default:
		return fmt.Sprintf("%ds", int(d.Round(time.Second).Seconds()))
	}
}
