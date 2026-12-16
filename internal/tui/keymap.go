package tui

import (
	"fmt"
	"sort"
	"strings"

	"github.com/thegriglat/tarxiv/internal/i18n"
)

// ViewID identifies a view type.
type ViewID string

// View types (docs/TUI.md §10.1).
const (
	VMain   ViewID = "main"
	VPaper  ViewID = "paper"
	VFeeds  ViewID = "feeds"
	VTags   ViewID = "tags"
	VQueue  ViewID = "queue"
	VHelp   ViewID = "help"
	VRag    ViewID = "rag"
	VAnswer ViewID = "answer"
	VArxiv  ViewID = "arxiv"
)

// Action is a keymap action name (as in tig: "view-main", "move-down", …).
type Action string

// Actions (docs/TUI.md §7).
const (
	AViewMain    Action = "view-main"
	AViewFeeds   Action = "view-feeds"
	AViewTags    Action = "view-tags"
	AViewQueue   Action = "view-queue"
	AViewHelp    Action = "view-help"
	AEnter       Action = "enter"
	ABack        Action = "back"
	AViewNext    Action = "view-next"
	AMaximize    Action = "maximize"
	AViewClose   Action = "view-close"
	AQuit        Action = "quit"
	ARedraw      Action = "screen-redraw"
	AMoveDown    Action = "move-down"
	AMoveUp      Action = "move-up"
	ANext        Action = "next"
	APrevious    Action = "previous"
	APageDown    Action = "move-page-down"
	APageUp      Action = "move-page-up"
	AHalfDown    Action = "move-half-page-down"
	AHalfUp      Action = "move-half-page-up"
	AFirst       Action = "move-first-line"
	ALast        Action = "move-last-line"
	AScrollDown  Action = "scroll-line-down"
	AScrollUp    Action = "scroll-line-up"
	AScrollLeft  Action = "scroll-left"
	AScrollRight Action = "scroll-right"
	AScrollFirst Action = "scroll-first-col"
	ANextSection Action = "next-section"
	ATabNext     Action = "tab-next"
	ATabPrev     Action = "tab-prev"
	ATabGoto     Action = "tab-goto"
	ACompact     Action = "toggle-compact"
	AAbstract    Action = "toggle-abstract"
	AText        Action = "toggle-text"
	ACite        Action = "cite"
	ASearch      Action = "search"
	AFindNext    Action = "find-next"
	AFindPrev    Action = "find-prev"
	AClear       Action = "clear"
	AArxivQuery  Action = "arxiv-query"
	AAsk         Action = "ask"
	ALater       Action = "later"
	AToggleSeen  Action = "toggle-seen"
	ASeenDay     Action = "seen-day"
	AFavorite    Action = "favorite"
	AHideSeen    Action = "toggle-hide-seen"
	AOpenPDF     Action = "open-pdf"
	AOpenAbs     Action = "open-abs"
	AAnalyzeNow  Action = "analyze-now"
	ARetry       Action = "retry"
	ARefetch     Action = "refetch"
	ATagAccept   Action = "tag-accept"
	ATagReject   Action = "tag-reject"
	ATagRename   Action = "tag-rename"
	AAdd         Action = "add"
	ASaveFeed    Action = "save-feed"
	ANextNew     Action = "next-new"
	actionNone   Action = ""
)

// Binding is one keymap entry: the single source for key handling and help.
type Binding struct {
	Keys    []string // tea.KeyMsg.String() names
	Action  Action
	Help    i18n.Key // description in the help view
	Group   i18n.Key // help group
	Views   []ViewID // nil = all views
	Section string   // help section: "generic" or a view name
}

var (
	listViews    = []ViewID{VMain, VRag, VArxiv, VQueue, VFeeds, VTags, VHelp}
	mainLike     = []ViewID{VMain, VRag, VArxiv, VQueue}
	mainLikePlus = []ViewID{VMain, VRag, VArxiv, VQueue, VPaper}
	childViews   = []ViewID{VPaper, VAnswer}
	enterViews   = []ViewID{VMain, VRag, VArxiv, VQueue, VFeeds, VTags, VHelp, VAnswer, VPaper}
	paperLists   = []ViewID{VMain, VRag, VArxiv}
	notAnswer    = []ViewID{VMain, VPaper, VFeeds, VTags, VQueue, VHelp, VRag, VArxiv}
	// Space is "next new paper" in the morning flow (tab lists and the card),
	// a page down elsewhere.
	morningViews = []ViewID{VMain, VPaper}
	notMorning   = []ViewID{VFeeds, VTags, VQueue, VHelp, VRag, VAnswer, VArxiv}
)

// helpSections is the order of sections in the help view.
var helpSections = []string{sectionGeneric, string(VMain), string(VPaper), string(VFeeds),
	string(VTags), string(VQueue), string(VArxiv), string(VRag)}

func defaultBindings() []Binding {
	g := sectionGeneric
	return []Binding{
		{[]string{"tab"}, ATabNext, i18n.HTabNext, i18n.GroupTabs, nil, g},
		{[]string{"shift+tab"}, ATabPrev, i18n.HTabPrev, i18n.GroupTabs, nil, g},
		{[]string{"right"}, ATabNext, i18n.HTabNextList, i18n.GroupTabs, paperLists, g},
		{[]string{"left"}, ATabPrev, i18n.HTabPrevList, i18n.GroupTabs, paperLists, g},
		{[]string{"1", "2", "3", "4", "5", "6", "7", "8", "9"}, ATabGoto, i18n.HTabGoto, i18n.GroupTabs, notAnswer, g},
		{[]string{"m"}, AViewMain, i18n.HViewMain, i18n.GroupSwitch, nil, g},
		{[]string{"f"}, AViewFeeds, i18n.HViewFeeds, i18n.GroupSwitch, nil, g},
		{[]string{"T"}, AViewTags, i18n.HViewTags, i18n.GroupSwitch, nil, g},
		{[]string{"p"}, AViewQueue, i18n.HViewQueue, i18n.GroupSwitch, nil, g},
		{[]string{"h"}, AViewHelp, i18n.HViewHelp, i18n.GroupSwitch, nil, g},
		{[]string{"enter"}, AEnter, i18n.HEnter, i18n.GroupManip, enterViews, g},
		{[]string{"<"}, ABack, i18n.HBack, i18n.GroupManip, nil, g},
		{[]string{"ctrl+w"}, AViewNext, i18n.HViewNext, i18n.GroupManip, nil, g},
		{[]string{"O"}, AMaximize, i18n.HMaximize, i18n.GroupManip, nil, g},
		{[]string{"q"}, AViewClose, i18n.HViewClose, i18n.GroupManip, nil, g},
		{[]string{"Q", "ctrl+c"}, AQuit, i18n.HQuit, i18n.GroupManip, nil, g},
		{[]string{"ctrl+l"}, ARedraw, i18n.HRedraw, i18n.GroupManip, nil, g},
		{[]string{"j", "down"}, AMoveDown, i18n.HMoveDown, i18n.GroupCursor, listViews, g},
		{[]string{"k", "up"}, AMoveUp, i18n.HMoveUp, i18n.GroupCursor, listViews, g},
		{[]string{"J", "ctrl+n"}, ANext, i18n.HNext, i18n.GroupCursor, nil, g},
		{[]string{"K", "ctrl+p"}, APrevious, i18n.HPrevious, i18n.GroupCursor, nil, g},
		{[]string{"pgdown"}, APageDown, i18n.HPageDown, i18n.GroupCursor, nil, g},
		{[]string{" "}, APageDown, i18n.HPageDown, i18n.GroupCursor, notMorning, g},
		{[]string{"pgup", "-"}, APageUp, i18n.HPageUp, i18n.GroupCursor, nil, g},
		{[]string{"ctrl+d"}, AHalfDown, i18n.HHalfDown, i18n.GroupCursor, nil, g},
		{[]string{"ctrl+u"}, AHalfUp, i18n.HHalfUp, i18n.GroupCursor, nil, g},
		{[]string{"home"}, AFirst, i18n.HFirst, i18n.GroupCursor, nil, g},
		{[]string{"end"}, ALast, i18n.HLast, i18n.GroupCursor, nil, g},
		{[]string{"ctrl+e"}, AScrollDown, i18n.HScrollDown, i18n.GroupScroll, nil, g},
		{[]string{"ctrl+y"}, AScrollUp, i18n.HScrollUp, i18n.GroupScroll, nil, g},
		{[]string{"["}, AScrollLeft, i18n.HScrollLeft, i18n.GroupScroll, listViews, g},
		{[]string{"]"}, AScrollRight, i18n.HScrollRight, i18n.GroupScroll, listViews, g},
		{[]string{"|"}, AScrollFirst, i18n.HScrollFirst, i18n.GroupScroll, listViews, g},
		{[]string{"/"}, ASearch, i18n.HSearch, i18n.GroupSearch, nil, g},
		{[]string{"n"}, AFindNext, i18n.HFindNext, i18n.GroupSearch, nil, g},
		{[]string{"N"}, AFindPrev, i18n.HFindPrev, i18n.GroupSearch, nil, g},
		{[]string{"esc"}, AClear, i18n.HClear, i18n.GroupSearch, nil, g},
		{[]string{":"}, AArxivQuery, i18n.HArxivQuery, i18n.GroupInput, nil, g},
		{[]string{"?"}, AAsk, i18n.HAsk, i18n.GroupInput, nil, g},
		{[]string{"R"}, ARefetch, i18n.HRefetch, i18n.GroupAction, nil, g},

		{[]string{" "}, ANextNew, i18n.HNextNew, i18n.GroupCursor, morningViews, string(VMain)},
		{[]string{"l"}, ALater, i18n.HLater, i18n.GroupStatus, mainLikePlus, string(VMain)},
		{[]string{"s"}, AToggleSeen, "seen ⇄ new", i18n.GroupStatus, mainLikePlus, string(VMain)},
		{[]string{"S"}, ASeenDay, i18n.HSeenDay, i18n.GroupStatus, mainLike, string(VMain)},
		{[]string{"*"}, AFavorite, i18n.HFavorite, i18n.GroupStatus, mainLikePlus, string(VMain)},
		{[]string{"v"}, ACompact, i18n.HCompact, i18n.GroupManip, paperLists, string(VMain)},
		{[]string{"H"}, AHideSeen, i18n.HHideSeen, i18n.GroupStatus, []ViewID{VMain, VRag, VArxiv, VTags}, string(VMain)},
		{[]string{"ctrl+o"}, AOpenPDF, i18n.HOpenPDF, i18n.GroupAction, mainLikePlus, string(VMain)},
		{[]string{"o"}, AOpenAbs, i18n.HOpenAbs, i18n.GroupAction, mainLikePlus, string(VMain)},
		{[]string{"a"}, AAnalyzeNow, i18n.HAnalyzeNow, i18n.GroupAction, mainLikePlus, string(VMain)},
		{[]string{"r"}, ARetry, i18n.HRetry, i18n.GroupAction, append(append([]ViewID{}, mainLikePlus...), VFeeds), string(VMain)},

		{[]string{"j", "down"}, AMoveDown, i18n.HLineDown, i18n.GroupScroll, childViews, string(VPaper)},
		{[]string{"k", "up"}, AMoveUp, i18n.HLineUp, i18n.GroupScroll, childViews, string(VPaper)},
		{[]string{"@"}, ANextSection, i18n.HNextSection, i18n.GroupScroll, []ViewID{VPaper}, string(VPaper)},
		{[]string{"e"}, AAbstract, i18n.HAbstract, i18n.GroupManip, []ViewID{VPaper}, string(VPaper)},
		{[]string{"t"}, AText, i18n.HText, i18n.GroupManip, []ViewID{VPaper}, string(VPaper)},

		{[]string{"A"}, ATagAccept, i18n.HTagAccept, i18n.GroupAction, []ViewID{VTags}, string(VTags)},
		{[]string{"X"}, ATagReject, i18n.HTagReject, i18n.GroupAction, []ViewID{VTags}, string(VTags)},
		{[]string{"e"}, ATagRename, i18n.HTagRename, i18n.GroupAction, []ViewID{VTags}, string(VTags)},

		{[]string{"+"}, AAdd, i18n.HAdd, i18n.GroupAction, []ViewID{VArxiv, VRag}, string(VArxiv)},
		{[]string{"W"}, ASaveFeed, i18n.HSaveFeed, i18n.GroupAction, []ViewID{VArxiv}, string(VArxiv)},

		{[]string{"1", "2", "3", "4", "5", "6", "7", "8", "9", "0"}, ACite, i18n.HCite, i18n.GroupCursor, []ViewID{VAnswer}, string(VRag)},
	}
}

// Keymap resolves keys to actions per view.
type Keymap struct {
	Bindings []Binding
	byView   map[ViewID]map[string]Action
}

var allViews = []ViewID{VMain, VPaper, VFeeds, VTags, VQueue, VHelp, VRag, VAnswer, VArxiv}

// NewKeymap builds the keymap with user overrides (action -> keys) and
// checks for duplicate keys within a view.
func NewKeymap(overrides map[string][]string) (*Keymap, error) {
	bs := defaultBindings()
	known := map[Action]bool{}
	for _, b := range bs {
		known[b.Action] = true
	}
	var errs []string
	names := make([]string, 0, len(overrides))
	for a := range overrides {
		names = append(names, a)
	}
	sort.Strings(names)
	for _, a := range names {
		if !known[Action(a)] {
			errs = append(errs, fmt.Sprintf("ui.keys.%s: unknown action", a))
			continue
		}
		for i := range bs {
			if bs[i].Action == Action(a) {
				bs[i].Keys = append([]string(nil), overrides[a]...)
			}
		}
	}
	km := &Keymap{Bindings: bs, byView: map[ViewID]map[string]Action{}}
	for _, v := range allViews {
		m := map[string]Action{}
		for _, b := range bs {
			if !b.appliesTo(v) {
				continue
			}
			for _, k := range b.Keys {
				if prev, ok := m[k]; ok && prev != b.Action {
					errs = append(errs, fmt.Sprintf("ui.keys: key %q is bound to both %s and %s in view %s", k, prev, b.Action, v))
					continue
				}
				m[k] = b.Action
			}
		}
		km.byView[v] = m
	}
	if len(errs) > 0 {
		return nil, fmt.Errorf("%s", strings.Join(dedup(errs), "; "))
	}
	return km, nil
}

func dedup(ss []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, s := range ss {
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	return out
}

func (b Binding) appliesTo(v ViewID) bool {
	if b.Views == nil {
		return true
	}
	for _, x := range b.Views {
		if x == v {
			return true
		}
	}
	return false
}

// Lookup returns the action of key in view v.
func (k *Keymap) Lookup(v ViewID, key string) Action {
	return k.byView[v][key]
}

// keyLabel renders a key name tig-style: "Ctrl-N", "↓", "Space".
func keyLabel(k string) string {
	switch k {
	case " ":
		return "Space"
	case "pgdown":
		return "PgDn"
	case "pgup":
		return "PgUp"
	case "enter":
		return "Enter"
	case "tab":
		return "Tab"
	case "shift+tab":
		return "Shift-Tab"
	case "esc":
		return "Esc"
	case "up":
		return "↑"
	case "down":
		return "↓"
	case "left":
		return "←"
	case "right":
		return "→"
	case "home", "end":
		return strings.ToUpper(k[:1]) + k[1:]
	}
	if strings.HasPrefix(k, "ctrl+") {
		return "Ctrl-" + strings.ToUpper(strings.TrimPrefix(k, "ctrl+"))
	}
	return k
}

// keysLabel joins key labels of a binding, folding digit runs into "1-4".
func keysLabel(keys []string) string {
	digits := 0
	for _, k := range keys {
		if len(k) == 1 && k[0] >= '0' && k[0] <= '9' {
			digits++
		}
	}
	if digits == len(keys) && digits > 2 {
		return keys[0] + "-" + keys[len(keys)-1]
	}
	out := make([]string, len(keys))
	for i, k := range keys {
		out[i] = keyLabel(k)
	}
	return strings.Join(out, "/")
}
