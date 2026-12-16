package i18n

// Message keys. Every key must have a non-empty entry in every language
// table (i18n_test.go checks it). Keys starting with "n." are plural
// entries; the comments list the fmt verbs of pattern entries.
const (
	// Day separators and dates.
	DaySun Key = "day.sun"
	DayMon Key = "day.mon"
	DayTue Key = "day.tue"
	DayWed Key = "day.wed"
	DayThu Key = "day.thu"
	DayFri Key = "day.fri"
	DaySat Key = "day.sat"
	MonJan Key = "mon.jan"
	MonFeb Key = "mon.feb"
	MonMar Key = "mon.mar"
	MonApr Key = "mon.apr"
	MonMay Key = "mon.may"
	MonJun Key = "mon.jun"
	MonJul Key = "mon.jul"
	MonAug Key = "mon.aug"
	MonSep Key = "mon.sep"
	MonOct Key = "mon.oct"
	MonNov Key = "mon.nov"
	MonDec Key = "mon.dec"
	// NumThousandsSep separates digit groups: "2,381" / "2 381".
	NumThousandsSep Key = "num.thousands_sep"

	// Plural word forms.
	NPapers         Key = "n.papers"
	NNew            Key = "n.new"
	NErrors         Key = "n.errors"
	NDays           Key = "n.days"
	NJobs           Key = "n.jobs"
	NSummaries      Key = "n.summaries"      // "[answer] … · 7 summaries"
	NSummariesAfter Key = "n.summaries_from" // "— model · from 7 summaries" (Russian dative)

	// Common.
	Loading       Key = "common.loading"        // "Loading…"
	LoadingSuffix Key = "common.loading_suffix" // status line: "[paper] 2612.1 loading…"
	ErrorWord     Key = "common.error"          // a bare "error"
	ErrorF        Key = "common.error_f"        // "Error: %s"
	RetryHint     Key = "common.retry_hint"     // "r — retry"
	Offline       Key = "common.offline"        // offline label of a fetch/PDF stage
	Quoted        Key = "common.quoted"         // a quoted title: %s

	// Tabs and feeds.
	TabAll       Key = "tab.all"
	FeedAll      Key = "feed.all"
	FeedFav      Key = "feed.fav"
	FeedLater    Key = "feed.later"
	FeedTagDef   Key = "feed.tag_def" // "#%s (tag)"
	FeedsHdrName Key = "feeds.hdr_name"
	FeedsHdrNew  Key = "feeds.hdr_new"
	FeedsHdrAll  Key = "feeds.hdr_total"
	FeedsHdrTime Key = "feeds.hdr_updated"
	FeedsHdrDef  Key = "feeds.hdr_def"
	RefetchOnly  Key = "feeds.refetch_arxiv_only"
	RefetchFeed  Key = "feeds.refetch"   // "%s" feed
	FeedSaved    Key = "feeds.saved"     // "%s" feed
	FeedNameAsk  Key = "feeds.name_ask"  // prompt label
	FeedsErrorF  Key = "feeds.error"     // "%s" error (loading the feeds)
	FeedErrorF   Key = "feeds.one_error" // "%s" error (saving a feed)
	FeedNoTab    Key = "feeds.no_tab"    // "%s" feed
	FeedEmptyN   Key = "feeds.empty_name"
	QueryEmpty   Key = "feeds.query_empty"
	QueryOneLine Key = "feeds.query_one_line"
	FeedExists   Key = "feeds.exists" // "%s" feed

	// Paper list.
	HdrTitle2     Key = "list.hdr_title2"
	HdrTitle1     Key = "list.hdr_title1"
	HdrLevel      Key = "list.hdr_level"
	HdrTags       Key = "list.hdr_tags"
	ListQuerying  Key = "list.querying"
	ListSearching Key = "list.searching"
	ListAllSeen   Key = "list.all_seen" // %d hidden
	ArxivNone     Key = "list.arxiv_none"
	RagNone       Key = "list.rag_none"
	NoFeeds1      Key = "list.no_feeds1"
	NoFeeds2      Key = "list.no_feeds2"
	OfflineEmpty  Key = "list.offline_empty"
	FetchingFeeds Key = "list.fetching" // %d/%d
	FeedEmpty     Key = "list.feed_empty"
	FavEmpty      Key = "list.fav_empty"
	LaterEmpty    Key = "list.later_empty"
	ListEmpty     Key = "list.empty"
	LoadErrorF    Key = "list.load_error"
	ArxivLoaded   Key = "list.arxiv_loaded" // %s of %s
	SearchErrorF  Key = "list.search_error"
	CompactOn     Key = "list.compact_on"
	CompactOff    Key = "list.compact_off"
	SeenHidden    Key = "list.seen_hidden" // %d
	SeenShown     Key = "list.seen_shown"
	StHiddenSeen  Key = "status.hidden_seen" // " · … %d"
	StInLibrary   Key = "status.in_library"  // " · … %d"
	StFTSOnly     Key = "status.fts_only"
	StModel       Key = "status.model" // "model %d%%"

	// Paper card.
	KindMethod       Key = "kind.method"
	KindSystem       Key = "kind.system"
	KindBenchmark    Key = "kind.benchmark"
	KindSurvey       Key = "kind.survey"
	KindTheory       Key = "kind.theory"
	KindPosition     Key = "kind.position"
	CardReadIf       Key = "card.read_if"
	CardProblem      Key = "card.problem"
	CardApproach     Key = "card.approach"
	CardResults      Key = "card.results"
	CardPrereq       Key = "card.prereq"
	CardLevel        Key = "card.level"        // %d
	CardAuthorsMore  Key = "card.authors_more" // %s, %s, %d
	CardNoAbstract   Key = "card.no_abstract"
	CardLoadingText  Key = "card.loading_text"
	CardText         Key = "card.text"
	CardPages        Key = "card.pages" // %d
	CardPDFLoading   Key = "card.pdf_downloading"
	CardMB           Key = "card.mb"
	StageText        Key = "card.stage_text" // "text" stage (card, queue, op line)
	CardExtractErr   Key = "card.extract_error"
	CardExtracting   Key = "card.extracting"
	CardNoPDF        Key = "card.no_pdf"
	CardSuggested    Key = "card.suggested"
	CardNotInLib     Key = "card.not_in_library"
	CardAbstractOnly Key = "card.abstract_only"
	CardFailed       Key = "card.analysis_failed"
	CardOllamaDown   Key = "card.ollama_down"
	CardAnalysing    Key = "card.analysing"
	CardTypical      Key = "card.typical" // %s
	CardQueued       Key = "card.queued"
	CardPosition     Key = "card.position" // %d, %d
	CardAnalyseNow   Key = "card.analyse_now"
	CardNoSummary    Key = "card.no_summary"
	CardPage         Key = "card.page" // %d
	CardNoText       Key = "card.no_text"

	// Queue view.
	QHdrPaper    Key = "queue.hdr_paper"
	QHdrTitle    Key = "queue.hdr_title"
	QHdrAttempts Key = "queue.hdr_attempts"
	QHdrTime     Key = "queue.hdr_time"
	QEmpty       Key = "queue.empty"
	QIn          Key = "queue.in" // %s
	QErrorF      Key = "queue.error"
	QNoFailed    Key = "queue.no_failed"
	QRetryN      Key = "queue.retry_n" // %d %s
	QNotFailed   Key = "queue.not_failed"
	QRetryOne    Key = "queue.retry_one" // %s %s
	QBumped      Key = "queue.bumped"    // %s

	// Tags view.
	TagsHdrPapers   Key = "tags.hdr_papers"
	TagsHdrTag      Key = "tags.hdr_tag"
	TagsHdrRecent   Key = "tags.hdr_recent"
	TagsSuggested   Key = "tags.suggested" // %d
	TagsAccepted    Key = "tags.accepted"  // %d
	TagsRejected    Key = "tags.rejected"  // %d
	TagsEmpty       Key = "tags.empty"
	TagsErrorF      Key = "tags.error"
	TagAlready      Key = "tags.already"         // %s
	TagAcceptedN    Key = "tags.accepted_n"      // %s %d %s
	TagRejectedMsg  Key = "tags.rejected_msg"    // %s
	TagRenameAsk    Key = "tags.rename_ask"      // %s
	TagKebab        Key = "tags.kebab"           //
	TagTargetReject Key = "tags.target_rejected" // %s
	TagMergeAsk     Key = "tags.merge_ask"       // %s %d %s %d
	TagAlias        Key = "tags.alias"           // %s %s %s
	TagMerged       Key = "tags.merged"          // %s %s %d %s
	TagRenamed      Key = "tags.renamed"         // %s %s %d %s

	// Answer view.
	AnsThinking Key = "answer.thinking" // %s model
	AnsWriting  Key = "answer.writing"  // %s model
	AnsFooter   Key = "answer.footer"   // %s %d %s %.1f
	AnsNone     Key = "answer.none"

	// Prompt line and actions.
	HistoryErrF     Key = "prompt.history_error"
	HistoryBadF     Key = "prompt.history_corrupt"
	MsgFavOn        Key = "msg.fav_on"
	MsgFavOff       Key = "msg.fav_off"
	MsgLaterOn      Key = "msg.later_on"
	MsgLaterOff     Key = "msg.later_off"
	MsgSeenOn       Key = "msg.seen_on"
	MsgSeenOff      Key = "msg.seen_off"
	MsgOpenAbs      Key = "msg.open_abs"
	MsgPDFOpened    Key = "msg.pdf_opened"
	MsgPDFOpening   Key = "msg.pdf_opening" // %s
	MsgRefreshing   Key = "msg.refreshing"
	MsgNoNew        Key = "msg.no_new"
	MsgNextTab      Key = "msg.next_tab" // %s
	MsgOllamaDown   Key = "msg.ollama_down"
	MsgOllamaTail   Key = "msg.ollama_tail"
	MsgRefreshRep   Key = "msg.refresh_report" // %d %s %d %s
	MsgTooSmall     Key = "msg.too_small"      // %d %d
	MsgNoTab        Key = "msg.no_tab"         // %d
	MsgNoPrevView   Key = "msg.no_prev_view"
	MsgNoSource     Key = "msg.no_source" // %d
	MsgCancelled    Key = "msg.cancelled"
	MsgSearchFailed Key = "msg.search_failed" // %s
	MsgRagOllama    Key = "msg.rag_ollama_down"
	MsgStatusFailed Key = "msg.status_not_saved"
	MsgNotInLib     Key = "msg.not_in_library"
	MsgDayAllSeen   Key = "msg.day_all_seen" // %s
	MsgDayMarked    Key = "msg.day_marked"   // %d %s
	MsgFavFailed    Key = "msg.fav_not_saved"
	MsgOpenErrF     Key = "msg.open_error"
	MsgRetrying     Key = "msg.retrying" // %s
	MsgInLibrary    Key = "msg.in_library"
	MsgAdded        Key = "msg.added" // %s
	MsgNotAdded     Key = "msg.not_added"
	MsgRowsErrF     Key = "msg.rows_error"

	// Help view.
	HelpTitle   Key = "help.title"
	HelpLegend  Key = "help.legend"
	HelpGeneric Key = "help.generic"
	GroupTabs   Key = "group.tabs"
	GroupSwitch Key = "group.switch"
	GroupManip  Key = "group.layout"
	GroupCursor Key = "group.cursor"
	GroupScroll Key = "group.scroll"
	GroupSearch Key = "group.search"
	GroupStatus Key = "group.status"
	GroupAction Key = "group.action"
	GroupInput  Key = "group.input"

	// Glyph legend.
	LegNew     Key = "legend.new"
	LegFav     Key = "legend.fav"
	LegLater   Key = "legend.later"
	LegBusy    Key = "legend.busy"
	LegNoPDF   Key = "legend.no_pdf"
	LegQueued  Key = "legend.queued"
	LegRunning Key = "legend.running"
	LegDone    Key = "legend.done"
	LegFailed  Key = "legend.failed"
	LegPaused  Key = "legend.paused"
	LegEmbed   Key = "legend.embed"
	LegFetch   Key = "legend.fetch"
	LegAlias   Key = "legend.alias"
	LegNever   Key = "legend.never"

	// Key binding descriptions (help view).
	HTabNext     Key = "help.tab_next"
	HTabPrev     Key = "help.tab_prev"
	HTabNextList Key = "help.tab_next_list"
	HTabPrevList Key = "help.tab_prev_list"
	HTabGoto     Key = "help.tab_goto"
	HViewMain    Key = "help.view_main"
	HViewFeeds   Key = "help.view_feeds"
	HViewTags    Key = "help.view_tags"
	HViewQueue   Key = "help.view_queue"
	HViewHelp    Key = "help.view_help"
	HEnter       Key = "help.enter"
	HBack        Key = "help.back"
	HViewNext    Key = "help.view_next"
	HMaximize    Key = "help.maximize"
	HViewClose   Key = "help.view_close"
	HQuit        Key = "help.quit"
	HRedraw      Key = "help.redraw"
	HMoveDown    Key = "help.move_down"
	HMoveUp      Key = "help.move_up"
	HNext        Key = "help.next"
	HPrevious    Key = "help.previous"
	HPageDown    Key = "help.page_down"
	HPageUp      Key = "help.page_up"
	HHalfDown    Key = "help.half_down"
	HHalfUp      Key = "help.half_up"
	HFirst       Key = "help.first"
	HLast        Key = "help.last"
	HScrollDown  Key = "help.scroll_down"
	HScrollUp    Key = "help.scroll_up"
	HScrollLeft  Key = "help.scroll_left"
	HScrollRight Key = "help.scroll_right"
	HScrollFirst Key = "help.scroll_first"
	HSearch      Key = "help.search"
	HFindNext    Key = "help.find_next"
	HFindPrev    Key = "help.find_prev"
	HClear       Key = "help.clear"
	HArxivQuery  Key = "help.arxiv_query"
	HAsk         Key = "help.ask"
	HRefetch     Key = "help.refetch"
	HNextNew     Key = "help.next_new"
	HLater       Key = "help.later"
	HToggleSeen  Key = "help.toggle_seen"
	HSeenDay     Key = "help.seen_day"
	HFavorite    Key = "help.favorite"
	HCompact     Key = "help.compact"
	HHideSeen    Key = "help.hide_seen"
	HOpenPDF     Key = "help.open_pdf"
	HOpenAbs     Key = "help.open_abs"
	HAnalyzeNow  Key = "help.analyze_now"
	HRetry       Key = "help.retry"
	HLineDown    Key = "help.line_down"
	HLineUp      Key = "help.line_up"
	HNextSection Key = "help.next_section"
	HAbstract    Key = "help.abstract"
	HText        Key = "help.text"
	HTagAccept   Key = "help.tag_accept"
	HTagReject   Key = "help.tag_reject"
	HTagRename   Key = "help.tag_rename"
	HAdd         Key = "help.add"
	HSaveFeed    Key = "help.save_feed"
	HCite        Key = "help.cite"
)
