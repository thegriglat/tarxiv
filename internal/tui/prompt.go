package tui

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/cursor"
	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/thegriglat/tarxiv/internal/i18n"
)

// promptKind is an input mode of the prompt line (docs/TUI.md §4.1).
type promptKind int

const (
	pSearch promptKind = iota
	pArxiv
	pAsk
	pRename
	pSaveFeed
	pConfirm
)

// historyKey is the key of the per-prefix history in history.json.
func (k promptKind) historyKey() string {
	switch k {
	case pSearch:
		return "/"
	case pArxiv:
		return ":"
	case pAsk:
		return "?"
	case pRename:
		return "e"
	case pSaveFeed:
		return "W"
	}
	return ""
}

const historyMax = 100

type startPromptMsg struct {
	kind  promptKind
	label string
	data  string // rename: source tag; confirm: payload
	data2 string
}

// promptResult is what the prompt returns to the root on Enter.
type promptResult struct {
	kind   promptKind
	value  string
	data   string
	data2  string
	cancel bool
}

type prompt struct {
	active bool
	kind   promptKind
	label  string
	data   string
	data2  string
	ti     textinput.Model

	hist  map[string][]string
	hpos  int
	draft string

	complete  func(prefix string) []string
	compBase  string
	compCands []string
	compIdx   int
}

func newPrompt() *prompt {
	ti := textinput.New()
	ti.Prompt = ""
	ti.CharLimit = 1000
	ti.Cursor.SetMode(cursor.CursorStatic)
	return &prompt{ti: ti, hist: map[string][]string{}}
}

func (p *prompt) start(m startPromptMsg, complete func(string) []string) {
	p.active = true
	p.kind, p.label, p.data, p.data2 = m.kind, m.label, m.data, m.data2
	p.ti.SetValue("")
	p.ti.Focus()
	p.hpos = len(p.hist[m.kind.historyKey()])
	p.draft = ""
	p.complete = complete
	p.compCands = nil
}

func (p *prompt) stop() {
	p.active = false
	p.ti.Blur()
}

// key handles a key while the prompt is active. done is set when the
// prompt finished (submitted or cancelled).
func (p *prompt) key(k tea.KeyMsg) (res promptResult, done bool, cmd tea.Cmd) {
	res = promptResult{kind: p.kind, data: p.data, data2: p.data2}
	if p.kind == pConfirm {
		p.stop()
		res.value = k.String()
		return res, true, nil
	}
	if k.Type != tea.KeyTab {
		p.compCands = nil
	}
	switch k.String() {
	case "esc", "ctrl+g":
		p.stop()
		res.cancel = true
		return res, true, nil
	case "enter":
		p.stop()
		res.value = strings.TrimSpace(p.ti.Value())
		p.remember(res.value)
		return res, true, nil
	case "backspace":
		if p.ti.Value() == "" {
			p.stop()
			res.cancel = true
			return res, true, nil
		}
	case "ctrl+u":
		p.ti.SetValue("")
		return res, false, nil
	case "up", "down":
		h := p.hist[p.kind.historyKey()]
		if len(h) == 0 {
			return res, false, nil
		}
		if p.hpos == len(h) {
			p.draft = p.ti.Value()
		}
		if k.String() == "up" {
			p.hpos = max(0, p.hpos-1)
		} else {
			p.hpos = min(len(h), p.hpos+1)
		}
		if p.hpos == len(h) {
			p.ti.SetValue(p.draft)
		} else {
			p.ti.SetValue(h[p.hpos])
		}
		p.ti.CursorEnd()
		return res, false, nil
	case "tab":
		p.tab()
		return res, false, nil
	}
	p.ti, cmd = p.ti.Update(k)
	return res, false, cmd
}

// tab completes the last word (":" fields/categories) or the whole value
// (rename: accepted tags), cycling through candidates.
func (p *prompt) tab() {
	if p.complete == nil {
		return
	}
	if p.compCands == nil {
		val := p.ti.Value()
		word := val
		if p.kind == pArxiv {
			if i := strings.LastIndexAny(val, " (\""); i >= 0 {
				word = val[i+1:]
			}
		}
		p.compBase = val[:len(val)-len(word)]
		p.compCands = p.complete(word)
		p.compIdx = -1
		if len(p.compCands) == 0 {
			p.compCands = nil
			return
		}
	}
	p.compIdx = (p.compIdx + 1) % len(p.compCands)
	p.ti.SetValue(p.compBase + p.compCands[p.compIdx])
	p.ti.CursorEnd()
}

func (p *prompt) remember(v string) {
	key := p.kind.historyKey()
	if v == "" || key == "" {
		return
	}
	h := p.hist[key]
	if len(h) > 0 && h[len(h)-1] == v {
		return
	}
	h = append(h, v)
	if len(h) > historyMax {
		h = h[len(h)-historyMax:]
	}
	p.hist[key] = h
}

func (p *prompt) view(w int) string {
	p.ti.Width = max(1, w-sw(p.label)-1)
	return p.label + p.ti.View()
}

// completer returns candidates starting with prefix from a fixed list.
func completer(items []string) func(string) []string {
	return func(prefix string) []string {
		var out []string
		for _, it := range items {
			if strings.HasPrefix(it, prefix) && it != prefix {
				out = append(out, it)
			}
		}
		sort.Strings(out)
		return out
	}
}

var arxivFields = []string{"ti:", "au:", "abs:", "cat:", "all:"}

// ---- history persistence ----

func loadHistoryCmd(path string, tr *i18n.Catalog) tea.Cmd {
	if path == "" {
		return nil
	}
	return func() tea.Msg {
		data, err := os.ReadFile(path)
		if err != nil {
			if !errors.Is(err, fs.ErrNotExist) {
				return statusMsg{text: tr.F(i18n.HistoryErrF, err.Error()), level: LevelError}
			}
			return nil
		}
		h := map[string][]string{}
		if err := json.Unmarshal(data, &h); err != nil {
			return statusMsg{text: tr.F(i18n.HistoryBadF, err.Error()), level: LevelError}
		}
		return historyLoadedMsg{h: h}
	}
}

func saveHistoryCmd(path string, h map[string][]string, tr *i18n.Catalog) tea.Cmd {
	if path == "" {
		return nil
	}
	cp := make(map[string][]string, len(h))
	for k, v := range h {
		cp[k] = append([]string(nil), v...)
	}
	return func() tea.Msg {
		data, err := json.MarshalIndent(cp, "", "  ")
		if err == nil {
			err = os.MkdirAll(filepath.Dir(path), 0o755)
		}
		if err == nil {
			tmp := path + ".tmp"
			if err = os.WriteFile(tmp, data, 0o644); err == nil {
				err = os.Rename(tmp, path)
			}
		}
		if err != nil {
			return statusMsg{text: tr.F(i18n.HistoryErrF, err.Error()), level: LevelError}
		}
		return nil
	}
}

// ---- messages ----

// messageLine holds the info/error message of the prompt line (§4.3).
type messageLine struct {
	text  string
	level Level
	seq   int
}

const (
	errorTTL = 15 * time.Second
	infoTTL  = 5 * time.Second
	flashTTL = 3 * time.Second // feedback on a key: "✶ added"
)

func (m *messageLine) set(text string, level Level) tea.Cmd {
	ttl := infoTTL
	if level == LevelError {
		ttl = errorTTL
	}
	return m.setTTL(text, level, ttl)
}

// flash shows a short-lived info message (action feedback).
func (m *messageLine) flash(text string) tea.Cmd { return m.setTTL(text, LevelInfo, flashTTL) }

func (m *messageLine) setTTL(text string, level Level, ttl time.Duration) tea.Cmd {
	m.text, m.level = text, level
	m.seq++
	seq := m.seq
	return tea.Tick(ttl, func(time.Time) tea.Msg { return clearMsgTick{seq: seq} })
}

func (m *messageLine) clear() {
	m.text = ""
	m.seq++
}
