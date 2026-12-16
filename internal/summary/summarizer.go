package summary

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"text/template"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/thegriglat/tarxiv/internal/latex"
	"github.com/thegriglat/tarxiv/internal/llm"
	"github.com/thegriglat/tarxiv/internal/model"
)

// Tag count bounds (REQUIREMENTS F5, prompts/summary.schema.json).
const (
	MinTags          = 3
	MaxTags          = 5
	MaxResults       = 4
	MaxPrerequisites = 4
)

// Recovery tunables (docs/PROMPTS.md "Retries and recovery").
const (
	// maxShrinks bounds how often the text is cut after Ollama silently
	// truncated the prompt.
	maxShrinks = 2
	// shrinkFactor is the share of the text kept by one shrink.
	shrinkFactor = 0.7
	// charsPerTokenHigh is the optimistic characters-per-token estimate used
	// to detect a truncated prompt: fewer than truncatedShare of the tokens
	// expected at this rate were evaluated.
	charsPerTokenHigh = 4.5
	truncatedShare    = 0.6
)

// Options configures LLMSummarizer. Modelfile, Template and Schema are the
// embedded ollama/summarizer.Modelfile, prompts/summary.tmpl and
// prompts/summary.schema.json.
type Options struct {
	Client    llm.Client
	Model     string // config ollama.summarizer_model, e.g. "tarxiv-summarizer"
	Modelfile string
	Template  string
	Schema    []byte
	Language  string // config summary.language: "ru", "en", … or a language name
	// ChatOptions are per-request Ollama options on top of the Modelfile
	// PARAMETERs (usually nil).
	ChatOptions map[string]any
	// KeepAlive for the summarizer model; nil = Ollama default.
	KeepAlive *time.Duration
	// Logger receives a debug record per recovery event (schema retry,
	// shrink, shorten); nil discards them.
	Logger *slog.Logger
}

// Stats counts the recovery steps of Summarize since the summarizer was
// created (docs/PROMPTS.md): how often the model needed help.
type Stats struct {
	Summaries     int64 // successful summaries
	SchemaRetries int64 // corrective retries with the JSON schema as format
	Shrinks       int64 // text cut by 30% after Ollama truncated the prompt
	Shortens      int64 // separate requests to shorten an overlong one_liner
	GenericTags   int64 // overly generic tags dropped (GenericTags)
}

// LLMSummarizer implements Summarizer over llm.Client.
type LLMSummarizer struct {
	opts       Options
	log        *slog.Logger
	tmpl       *template.Template
	hash       string
	numCtx     int // context window (Modelfile num_ctx or ChatOptions), 0 unknown
	numPredict int

	nSummaries, nRetries, nShrinks, nShortens, nGeneric atomic.Int64
}

// Stats returns the recovery counters (safe for concurrent use).
func (s *LLMSummarizer) Stats() Stats {
	return Stats{
		Summaries: s.nSummaries.Load(), SchemaRetries: s.nRetries.Load(), Shrinks: s.nShrinks.Load(),
		Shortens: s.nShortens.Load(), GenericTags: s.nGeneric.Load(),
	}
}

var _ Summarizer = (*LLMSummarizer)(nil)

// New parses the template and checks the schema.
func New(opts Options) (*LLMSummarizer, error) {
	if opts.Client == nil || opts.Model == "" {
		return nil, errors.New("summary: client and model are required")
	}
	if !json.Valid(opts.Schema) {
		return nil, errors.New("summary: schema is not valid JSON")
	}
	tmpl, err := template.New("summary").Option("missingkey=error").Parse(opts.Template)
	if err != nil {
		return nil, fmt.Errorf("summary: parse template: %w", err)
	}
	s := &LLMSummarizer{opts: opts, log: opts.Logger, tmpl: tmpl, hash: PromptHash(opts.Modelfile, opts.Template, string(opts.Schema))}
	if s.log == nil {
		s.log = slog.New(slog.DiscardHandler)
	}
	if mf, err := llm.ParseModelfile(opts.Modelfile); err == nil {
		s.numCtx, s.numPredict = intParam(mf.Parameters["num_ctx"]), intParam(mf.Parameters["num_predict"])
	}
	if v := intParam(opts.ChatOptions["num_ctx"]); v > 0 {
		s.numCtx = v
	}
	if v := intParam(opts.ChatOptions["num_predict"]); v > 0 {
		s.numPredict = v
	}
	return s, nil
}

func intParam(v any) int {
	switch x := v.(type) {
	case int:
		return x
	case int64:
		return int(x)
	case float64:
		return int(x)
	}
	return 0
}

// NumCtx returns the context window of the summarizer model (0 unknown).
func (s *LLMSummarizer) NumCtx() int { return s.numCtx }

// NumPredict returns the answer token limit of the summarizer model.
func (s *LLMSummarizer) NumPredict() int { return s.numPredict }

// PromptHash is the hash stored with every summary: hex sha256 (first 16
// bytes) of Modelfile, template and schema.
func PromptHash(modelfile, tmpl, schema string) string {
	h := sha256.New()
	for _, part := range []string{modelfile, tmpl, schema} {
		h.Write([]byte(part))
		h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil)[:16])
}

// PromptHash implements Summarizer.
func (s *LLMSummarizer) PromptHash() string { return s.hash }

// TemplateData is the variable contract of prompts/summary.tmpl.
type TemplateData struct {
	Title        string
	Categories   []string
	Abstract     string
	Text         string // empty → abstract-only prompt
	Truncated    bool
	AcceptedTags []string
	RejectedTags []string
	Language     string // human-readable, e.g. "Russian"
}

// LanguageName turns a config language code into the name used in
// prompts ("ru" → "Russian"); unknown values are returned as is.
func LanguageName(code string) string {
	switch strings.ToLower(strings.TrimSpace(code)) {
	case "", "ru", "rus", "russian":
		return "Russian"
	case "en", "eng", "english":
		return "English"
	case "de":
		return "German"
	case "fr":
		return "French"
	case "es":
		return "Spanish"
	case "uk":
		return "Ukrainian"
	}
	return code
}

// Render returns the user message for in. Title and abstract are cleaned
// of LaTeX ("$3\times$" → "3×"), otherwise the model copies the markup.
func (s *LLMSummarizer) Render(in Input) (string, error) {
	data := TemplateData{
		Title:        latex.Clean(in.Paper.Title),
		Categories:   in.Paper.Cats,
		Abstract:     latex.Clean(in.Paper.Abstract),
		Text:         strings.TrimSpace(in.Text),
		Truncated:    in.Truncated,
		AcceptedTags: in.AcceptedTags,
		RejectedTags: in.RejectedTags,
		Language:     LanguageName(s.opts.Language),
	}
	var b bytes.Buffer
	if err := s.tmpl.Execute(&b, data); err != nil {
		return "", fmt.Errorf("render summary prompt: %w", err)
	}
	return b.String(), nil
}

func (s *LLMSummarizer) chat(ctx context.Context, msgs []llm.Message, format json.RawMessage) (llm.ChatResponse, error) {
	think := false
	return s.opts.Client.Chat(ctx, llm.ChatRequest{
		Model: s.opts.Model, Messages: msgs, Format: format,
		Options: s.opts.ChatOptions, KeepAlive: s.opts.KeepAlive, Think: &think,
	}, nil)
}

// Summarize implements Summarizer (docs/PROMPTS.md "Calling the summarizer"):
//
//  1. the first request has no "format": constrained decoding in Ollama
//     garbles Cyrillic words, the template ends with a JSON skeleton and
//     the answer is parsed leniently;
//  2. if Ollama silently truncated the prompt (prompt_eval_count too small
//     or at the context limit) the text is cut by 30% and the request
//     repeated;
//  3. an invalid answer gets one corrective retry, this time with the JSON
//     schema as "format";
//  4. a one_liner over the limit is shortened by a separate small request,
//     and cut at a word boundary only if that fails.
func (s *LLMSummarizer) Summarize(ctx context.Context, in Input) (model.Summary, error) {
	text := strings.TrimSpace(in.Text)
	var (
		msgs []llm.Message
		resp llm.ChatResponse
	)
	for shrink := 0; ; shrink++ {
		in.Text = text
		prompt, err := s.Render(in)
		if err != nil {
			return model.Summary{}, err
		}
		msgs = []llm.Message{{Role: "user", Content: prompt}}
		resp, err = s.chat(ctx, msgs, nil)
		if err != nil {
			return model.Summary{}, fmt.Errorf("summarize %s: %w", in.Paper.ID, err)
		}
		if text == "" || shrink == maxShrinks || !s.PromptTruncated(resp.PromptTokens, prompt) {
			break
		}
		text, in.Truncated = ShrinkText(text, shrinkFactor), true
		s.nShrinks.Add(1)
		s.log.Debug("summarize: prompt truncated by Ollama, shrinking the text", "paper", in.Paper.ID,
			"prompt_tokens", resp.PromptTokens, "shrink", shrink+1)
	}

	sm, problems := Parse(resp.Content, in.RejectedTags)
	if resp.DoneReason == "length" {
		problems = append(problems, "the answer was cut off: keep every field short")
	}
	if len(problems) > 0 {
		s.nRetries.Add(1)
		s.log.Debug("summarize: invalid answer, retrying with the schema", "paper", in.Paper.ID,
			"problems", strings.Join(problems, "; "))
		msgs = append(msgs,
			llm.Message{Role: "assistant", Content: resp.Content},
			llm.Message{Role: "user", Content: correction(problems)})
		var err error
		resp, err = s.chat(ctx, msgs, s.opts.Schema)
		if err != nil {
			return model.Summary{}, fmt.Errorf("summarize %s: %w", in.Paper.ID, err)
		}
		if sm, problems = Parse(resp.Content, in.RejectedTags); len(problems) > 0 {
			return model.Summary{}, fmt.Errorf("summarize %s: %w: %s", in.Paper.ID, ErrInvalid, strings.Join(problems, "; "))
		}
	}

	before := len(sm.Tags)
	sm.Tags = DropGenericTags(sm.Tags, in.AcceptedTags)
	if n := before - len(sm.Tags); n > 0 {
		s.nGeneric.Add(int64(n))
		s.log.Debug("summarize: generic tags dropped", "paper", in.Paper.ID, "count", n)
	}
	if utf8.RuneCountInString(sm.OneLiner) > model.MaxOneLinerRunes {
		s.nShortens.Add(1)
		s.log.Debug("summarize: one_liner too long, shortening", "paper", in.Paper.ID,
			"runes", utf8.RuneCountInString(sm.OneLiner))
		short, err := s.Shorten(ctx, sm)
		if err != nil && ctx.Err() != nil {
			return model.Summary{}, fmt.Errorf("summarize %s: %w", in.Paper.ID, err)
		}
		if err == nil && short != "" {
			sm.OneLiner = short
		}
		sm.OneLiner = TrimOneLiner(sm.OneLiner, model.MaxOneLinerRunes)
	}
	sm.PaperID = in.Paper.ID
	sm.Source = model.SourcePDF
	if text == "" {
		sm.Source = model.SourceAbstract
	}
	sm.Model = s.opts.Model
	sm.PromptHash = s.hash
	s.nSummaries.Add(1)
	return sm, nil
}

// PromptTruncated reports whether Ollama evaluated noticeably fewer prompt
// tokens than the prompt has, or hit the context limit: Ollama cuts an
// overlong prompt without an error (docs/BENCH.md "Context overflow").
func (s *LLMSummarizer) PromptTruncated(promptTokens int, prompt string) bool {
	if promptTokens <= 0 {
		return false // not reported
	}
	expected := float64(utf8.RuneCountInString(prompt)) / charsPerTokenHigh
	if float64(promptTokens) < truncatedShare*expected {
		return true
	}
	return s.numCtx > 0 && promptTokens >= s.numCtx-s.numPredict
}

// ShrinkText keeps about keep (0..1) of text, cut at a space, and marks
// the cut with "[…]".
func ShrinkText(text string, keep float64) string {
	text = strings.TrimSuffix(strings.TrimSpace(text), "[…]")
	r := []rune(text)
	n := int(float64(len(r)) * keep)
	if n >= len(r) {
		return text
	}
	cut := r[:n]
	if i := lastSpace(cut); i > n/2 {
		cut = cut[:i]
	}
	return strings.TrimSpace(string(cut)) + "\n[…]"
}

// shortenTarget is the length asked for by Shorten: below the limit so
// that a slightly long rewrite still fits.
const shortenTarget = 75

// shortenSchema constrains the answer of the shorten request; safe for
// such a short string (docs/PROMPTS.md).
var shortenSchema = json.RawMessage(`{"type":"object","properties":{"one_liner":{"type":"string"}},"required":["one_liner"]}`)

// Shorten asks the model to rewrite an overlong one_liner (≈1 s, docs/BENCH.md).
// The result is normalised but may still be over the limit.
func (s *LLMSummarizer) Shorten(ctx context.Context, sm model.Summary) (string, error) {
	user := fmt.Sprintf("This one-line summary is %d characters long; the hard limit is %d. "+
		"Rewrite it in the same language to at most %d characters. Keep the main outcome and the key number, "+
		"drop method details. No trailing period.\n\nPaper results for reference: %s\n\nOne-line summary: %s",
		utf8.RuneCountInString(sm.OneLiner), model.MaxOneLinerRunes, shortenTarget, strings.Join(sm.Results, "; "), sm.OneLiner)
	resp, err := s.chat(ctx, []llm.Message{
		{Role: "system", Content: "You shorten one-line summaries of research papers. Reply with JSON only."},
		{Role: "user", Content: user},
	}, shortenSchema)
	if err != nil {
		return "", fmt.Errorf("shorten one_liner: %w", err)
	}
	var out struct {
		OneLiner string `json:"one_liner"`
	}
	if err := json.Unmarshal([]byte(ExtractJSON(resp.Content)), &out); err != nil {
		return "", fmt.Errorf("shorten one_liner: %w", err)
	}
	return cleanOneLiner(out.OneLiner), nil
}

func correction(problems []string) string {
	return "Your answer is invalid:\n- " + strings.Join(problems, "\n- ") +
		"\nFix these problems and reply with the corrected JSON object only, following the same schema."
}

// ExtractJSON returns the JSON object in a model answer: surrounding
// whitespace and a Markdown code fence are removed, then the text from the
// first "{" to the last "}" is taken. Without braces content is returned
// trimmed (the decoder then reports the error).
func ExtractJSON(content string) string {
	s := strings.TrimSpace(content)
	if strings.HasPrefix(s, "```") {
		s = strings.TrimPrefix(s, "```")
		if i := strings.IndexByte(s, '\n'); i >= 0 {
			s = s[i+1:] // drop the info string ("json")
		}
		s = strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(s), "```"))
	}
	i, j := strings.IndexByte(s, '{'), strings.LastIndexByte(s, '}')
	if i >= 0 && j > i {
		return s[i : j+1]
	}
	return s
}

// stringList decodes a JSON array of strings or a single string (models
// sometimes answer "prerequisites": "a, b").
type stringList []string

func (l *stringList) UnmarshalJSON(b []byte) error {
	var one string
	if err := json.Unmarshal(b, &one); err == nil {
		*l = stringList{one}
		return nil
	}
	var many []any
	if err := json.Unmarshal(b, &many); err != nil {
		return err
	}
	*l = (*l)[:0]
	for _, v := range many {
		switch x := v.(type) {
		case string:
			*l = append(*l, x)
		case float64:
			*l = append(*l, strconv.FormatFloat(x, 'f', -1, 64))
		}
	}
	return nil
}

// answer is the raw model answer; level is kept raw for lenient parsing.
type answer struct {
	Problem       string          `json:"problem"`
	Approach      string          `json:"approach"`
	Results       stringList      `json:"results"`
	Kind          string          `json:"kind"`
	Prerequisites stringList      `json:"prerequisites"`
	Level         json.RawMessage `json:"level"`
	Topic         string          `json:"topic"`
	ReadIf        string          `json:"read_if"`
	OneLiner      string          `json:"one_liner"`
	Tags          stringList      `json:"tags"`
}

// kindAliases maps near-miss kind values to the enum.
var kindAliases = map[string]string{
	"dataset": model.KindBenchmark, "empirical study": model.KindBenchmark, "empirical": model.KindBenchmark,
	"evaluation": model.KindBenchmark, "measurement": model.KindBenchmark,
	"review": model.KindSurvey, "overview": model.KindSurvey, "tutorial": model.KindSurvey,
	"theoretical": model.KindTheory, "position paper": model.KindPosition, "perspective": model.KindPosition,
	"vision": model.KindPosition, "software": model.KindSystem, "tool": model.KindSystem, "library": model.KindSystem,
	"algorithm": model.KindMethod, "model": model.KindMethod,
}

// Parse decodes a model answer leniently (ExtractJSON, unknown keys
// ignored, a string where a list is expected, level as a number or a
// string such as "4" or "4/5"), normalises it and lists what is still
// wrong with it. Normalisation: collapses whitespace and cleans LaTeX in
// text fields, drops empty and duplicate list items (results and
// prerequisites max 4), removes a trailing period of one_liner and topic
// and a leading evaluative word of topic («Эффективный…»),
// strips a leading "Читать, если"/"if" from read_if, lowercases kind and
// maps near-misses ("dataset" → benchmark), and turns tags into lowercase
// English kebab-case without duplicates and rejected tags (max 5). The
// one_liner length is not checked here (Summarize shortens it).
func Parse(content string, rejected []string) (model.Summary, []string) {
	var a answer
	dec := json.NewDecoder(strings.NewReader(ExtractJSON(content)))
	if err := dec.Decode(&a); err != nil {
		return model.Summary{}, []string{"the answer is not a valid JSON object: " + err.Error()}
	}
	sm := model.Summary{
		Problem: a.Problem, Approach: a.Approach, Topic: a.Topic, ReadIf: a.ReadIf, OneLiner: a.OneLiner,
	}
	var problems []string
	field := func(name string, v *string) {
		*v = latex.Clean(*v)
		if *v == "" {
			problems = append(problems, name+" is empty")
		}
	}
	field("problem", &sm.Problem)
	field("approach", &sm.Approach)
	field("topic", &sm.Topic)
	field("read_if", &sm.ReadIf)
	field("one_liner", &sm.OneLiner)
	sm.OneLiner = cleanOneLiner(sm.OneLiner)
	sm.Topic = cleanTopic(sm.Topic)
	sm.ReadIf = cleanReadIf(sm.ReadIf)

	sm.Results = cleanList(a.Results, MaxResults)
	if len(sm.Results) == 0 {
		problems = append(problems, "results is empty")
	}
	sm.Prerequisites = cleanList(a.Prerequisites, MaxPrerequisites)
	if len(sm.Prerequisites) == 0 {
		problems = append(problems, "prerequisites is empty")
	}

	sm.Kind = strings.ToLower(strings.Trim(strings.TrimSpace(a.Kind), `"'.`))
	if k, ok := kindAliases[sm.Kind]; ok {
		sm.Kind = k
	}
	if !slices.Contains(model.Kinds, sm.Kind) {
		problems = append(problems, fmt.Sprintf("kind %q is not one of %s", a.Kind, strings.Join(model.Kinds, ", ")))
	}
	var ok bool
	if sm.Level, ok = parseLevel(a.Level); !ok {
		problems = append(problems, fmt.Sprintf("level %s is not an integer from %d to %d", string(a.Level), model.MinLevel, model.MaxLevel))
	}

	sm.Tags = NormalizeTags(a.Tags, rejected)
	if len(sm.Tags) < MinTags {
		msg := fmt.Sprintf("tags: need %d–%d English kebab-case tags, got %d valid", MinTags, MaxTags, len(sm.Tags))
		if len(rejected) > 0 {
			msg += " (forbidden tags do not count)"
		}
		problems = append(problems, msg)
	}
	return sm, problems
}

// parseLevel accepts 4, 4.0, "4", "4/5", "level 4"; the first digit of
// a string counts. The result must be within MinLevel..MaxLevel.
func parseLevel(raw json.RawMessage) (int, bool) {
	var n float64
	if err := json.Unmarshal(raw, &n); err == nil {
		if n != float64(int(n)) || n < model.MinLevel || n > model.MaxLevel {
			return 0, false
		}
		return int(n), true
	}
	var s string
	if err := json.Unmarshal(raw, &s); err != nil {
		return 0, false
	}
	for _, r := range s {
		if r >= '0' && r <= '9' {
			v := int(r - '0')
			return v, v >= model.MinLevel && v <= model.MaxLevel
		}
	}
	return 0, false
}

// cleanList cleans LaTeX and whitespace of every item and drops empty
// items and duplicates; at most limit items are kept.
func cleanList(in []string, limit int) []string {
	out := make([]string, 0, len(in))
	for _, r := range in {
		if r = latex.Clean(r); r != "" && !slices.Contains(out, r) {
			out = append(out, r)
		}
	}
	if len(out) > limit {
		out = out[:limit]
	}
	return out
}

// evaluativeStem and evaluativeWords: first words a topic must not
// start with (the prompt forbids them, the model still writes
// «Эффективное обслуживание…»).
var (
	evaluativeStem  = []string{"эффективн", "улучшенн"}
	evaluativeWords = []string{"новый", "новая", "новое", "новые", "новых", "efficient", "novel", "improved", "new"}
)

// cleanTopic removes surrounding quotes and a trailing period, and drops
// a leading evaluative word ("Эффективный", "Novel") if at least two
// words remain; the next word is capitalised.
func cleanTopic(s string) string {
	s = strings.TrimSpace(strings.Trim(s, `"'«»“”. `))
	words := strings.Fields(s)
	if len(words) < 3 {
		return s
	}
	first := strings.ToLower(words[0])
	if !slices.Contains(evaluativeWords, first) &&
		!slices.ContainsFunc(evaluativeStem, func(p string) bool { return strings.HasPrefix(first, p) }) {
		return s
	}
	r := []rune(words[1])
	r[0] = unicode.ToUpper(r[0])
	words[1] = string(r)
	return strings.Join(words[1:], " ")
}

// readIfPrefixes are dropped from the start of read_if: the UI prints the
// "Read if" label itself.
var readIfPrefixes = []string{"читать, если", "читать если", "read if", "если", "if"}

// cleanReadIf strips a leading «Читать, если»/«Если»/"If" (then also
// lowercasing the next word unless it is an acronym) and a trailing
// period.
func cleanReadIf(s string) string {
	low := strings.ToLower(s)
	for _, p := range readIfPrefixes {
		if !strings.HasPrefix(low, p) {
			continue
		}
		rest := s[len(p):]
		if r, _ := utf8.DecodeRuneInString(rest); rest != "" && !unicode.IsSpace(r) && !unicode.IsPunct(r) {
			break // "Ifrit…": not a prefix
		}
		s = strings.TrimLeftFunc(rest, func(r rune) bool { return unicode.IsSpace(r) || r == ',' || r == ':' })
		if r := []rune(s); len(r) > 1 && unicode.IsUpper(r[0]) && unicode.IsLower(r[1]) {
			r[0] = unicode.ToLower(r[0])
			s = string(r)
		}
		break
	}
	for strings.HasSuffix(s, ".") && !strings.HasSuffix(s, "..") {
		s = strings.TrimSpace(strings.TrimSuffix(s, "."))
	}
	return s
}

// cleanOneLiner collapses whitespace and removes a trailing period (but
// not an ellipsis).
func cleanOneLiner(s string) string {
	s = latex.Clean(s)
	for strings.HasSuffix(s, ".") && !strings.HasSuffix(s, "..") {
		s = strings.TrimSpace(strings.TrimSuffix(s, "."))
	}
	return s
}

// NormalizeTags lowercases tags, converts separators to '-', drops
// non-ASCII characters, duplicates and rejected tags, and keeps at most
// MaxTags.
func NormalizeTags(tags, rejected []string) []string {
	skip := map[string]bool{}
	for _, r := range rejected {
		skip[NormalizeTag(r)] = true
	}
	out := make([]string, 0, len(tags))
	for _, t := range tags {
		t = NormalizeTag(t)
		if t == "" || skip[t] {
			continue
		}
		skip[t] = true
		out = append(out, t)
		if len(out) == MaxTags {
			break
		}
	}
	return out
}

// genericTags are tags too broad to help browsing: they would apply to
// most papers of a whole field. The prompt asks the model to avoid them
// (ollama/summarizer.Modelfile, rule "tags"); this list catches the rest.
// Keep it short and obviously generic: a specific tag must never be here.
var genericTags = map[string]bool{
	"ai": true, "artificial-intelligence": true, "machine-learning": true, "ml": true,
	"deep-learning": true, "neural-networks": true, "neural-network": true,
	"llm": true, "llms": true, "large-language-models": true, "large-language-model": true,
	"language-models": true, "generative-ai": true,
	"computer-science": true, "physics": true, "mathematics": true, "math": true, "statistics": true,
	"biology": true, "economics": true, "science": true, "research": true, "paper": true, "arxiv": true,
}

// IsGenericTag reports whether tag is on the generic-tag denylist.
func IsGenericTag(tag string) bool { return genericTags[NormalizeTag(tag)] }

// DropGenericTags removes overly generic tags (IsGenericTag), except
// those the user accepted into the vocabulary. Dropping may leave fewer
// than MinTags: that is better than a tag that matches everything.
func DropGenericTags(tags, accepted []string) []string {
	keep := make(map[string]bool, len(accepted))
	for _, a := range accepted {
		keep[NormalizeTag(a)] = true
	}
	out := tags[:0:0]
	for _, t := range tags {
		if IsGenericTag(t) && !keep[NormalizeTag(t)] {
			continue
		}
		out = append(out, t)
	}
	return out
}

// NormalizeTag returns tag as lowercase kebab-case [a-z0-9-], "" if
// nothing is left.
func NormalizeTag(tag string) string {
	var b strings.Builder
	dash := false
	for _, r := range strings.ToLower(strings.TrimSpace(tag)) {
		switch {
		case r >= 'a' && r <= 'z' || r >= '0' && r <= '9':
			if dash && b.Len() > 0 {
				b.WriteByte('-')
			}
			dash = false
			b.WriteRune(r)
		case r == '-' || r == '_' || r == '/' || r == '.' || unicode.IsSpace(r):
			dash = true
		}
	}
	return b.String()
}

// TrimOneLiner shortens s to at most limit runes, cutting at the last word
// boundary and appending "…".
func TrimOneLiner(s string, limit int) string {
	r := []rune(s)
	if len(r) <= limit {
		return s
	}
	cut := r[:limit-1]
	if i := lastSpace(cut); i > limit/2 {
		cut = cut[:i]
	}
	return strings.TrimRightFunc(string(cut), func(r rune) bool {
		return unicode.IsSpace(r) || unicode.IsPunct(r) && r != ')' && r != '%'
	}) + "…"
}

func lastSpace(r []rune) int {
	for i := len(r) - 1; i >= 0; i-- {
		if unicode.IsSpace(r[i]) {
			return i
		}
	}
	return -1
}
