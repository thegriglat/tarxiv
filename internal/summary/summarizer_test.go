package summary

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/thegriglat/tarxiv/internal/llm"
	"github.com/thegriglat/tarxiv/internal/model"
)

func repoFile(t *testing.T, parts ...string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(append([]string{"..", ".."}, parts...)...))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// fakeLLM answers Chat with queued contents and records requests.
type fakeLLM struct {
	llm.Client
	answers []string
	// prompt returns prompt_eval_count for a request (nil: 0, not reported).
	prompt func(req llm.ChatRequest) int
	err    error
	reqs   []llm.ChatRequest
}

func (f *fakeLLM) Chat(_ context.Context, req llm.ChatRequest, _ func(string)) (llm.ChatResponse, error) {
	f.reqs = append(f.reqs, req)
	if f.err != nil {
		return llm.ChatResponse{}, f.err
	}
	a := f.answers[0]
	f.answers = f.answers[1:]
	resp := llm.ChatResponse{Content: a}
	if f.prompt != nil {
		resp.PromptTokens = f.prompt(req)
	}
	return resp, nil
}

func newTestSummarizer(t *testing.T, c llm.Client) *LLMSummarizer {
	t.Helper()
	s, err := New(Options{
		Client: c, Model: "tarxiv-summarizer", Language: "ru",
		Modelfile: repoFile(t, "ollama", "summarizer.Modelfile"),
		Template:  repoFile(t, "prompts", "summary.tmpl"),
		Schema:    []byte(repoFile(t, "prompts", "summary.schema.json")),
	})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

var testPaper = model.Paper{
	ID: "2612.11873", Title: "Late-Chunking Retrieval", Abstract: "We embed chunks after the encoder.",
	Cats: []string{"cs.CL", "cs.IR"},
}

func validJSON(mut func(m map[string]any)) string {
	m := map[string]any{
		"problem":       "Чанкинг до энкодера теряет контекст.",
		"approach":      "Пулинг чанков после энкодера.",
		"results":       []string{"+4.1 nDCG@10 на BEIR", "без дообучения энкодера"},
		"kind":          "method",
		"prerequisites": []string{"dense retrieval", "чанкинг документов"},
		"level":         3,
		"topic":         "Чанкинг документов для dense retrieval",
		"read_if":       "строите RAG по длинным документам",
		"one_liner":     "Late chunking даёт +4.1 nDCG на BEIR без дообучения",
		"tags":          []string{"late-chunking", "dense-retrieval", "rag"},
	}
	if mut != nil {
		mut(m)
	}
	b, _ := json.Marshal(m)
	return string(b)
}

func TestRender(t *testing.T) {
	s := newTestSummarizer(t, &fakeLLM{})
	full, err := s.Render(Input{Paper: testPaper, Text: "Body text here.", Truncated: true,
		AcceptedTags: []string{"rag", "kv-cache"}, RejectedTags: []string{"llm"}})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Late-Chunking Retrieval", "We embed chunks after the encoder.", "cs.CL, cs.IR",
		"Body text here.", "truncated", "rag, kv-cache", "llm", "Russian"} {
		if !strings.Contains(full, want) {
			t.Errorf("prompt lacks %q:\n%s", want, full)
		}
	}
	abs, err := s.Render(Input{Paper: testPaper})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(abs, "<paper>") || strings.Contains(abs, "Forbidden") || strings.Contains(abs, "vocabulary") {
		t.Errorf("abstract-only prompt:\n%s", abs)
	}
}

func TestSummarize(t *testing.T) {
	f := &fakeLLM{answers: []string{validJSON(nil)}}
	s := newTestSummarizer(t, f)
	sm, err := s.Summarize(context.Background(), Input{Paper: testPaper, Text: "body"})
	if err != nil {
		t.Fatal(err)
	}
	if sm.PaperID != testPaper.ID || sm.Source != model.SourcePDF || sm.Model != "tarxiv-summarizer" ||
		sm.PromptHash != s.PromptHash() || len(sm.PromptHash) != 32 || sm.Kind != model.KindMethod || sm.Level != 3 {
		t.Errorf("summary %+v", sm)
	}
	req := f.reqs[0]
	if req.Model != "tarxiv-summarizer" || req.Think == nil || *req.Think || req.Format != nil || len(req.Messages) != 1 {
		t.Errorf("request %+v", req)
	}

	// Abstract-only.
	f.answers = []string{validJSON(nil)}
	sm, err = s.Summarize(context.Background(), Input{Paper: testPaper, Text: "  "})
	if err != nil || sm.Source != model.SourceAbstract {
		t.Errorf("abstract: %v %+v", err, sm)
	}
}

func TestSummarizeRetry(t *testing.T) {
	bad := validJSON(func(m map[string]any) { m["kind"] = "huge"; m["tags"] = []string{"rag"} })
	f := &fakeLLM{answers: []string{bad, validJSON(nil)}}
	s := newTestSummarizer(t, f)
	sm, err := s.Summarize(context.Background(), Input{Paper: testPaper})
	if err != nil {
		t.Fatal(err)
	}
	if sm.Kind != model.KindMethod || len(f.reqs) != 2 {
		t.Errorf("summary %+v, %d calls", sm, len(f.reqs))
	}
	if st := s.Stats(); st != (Stats{Summaries: 1, SchemaRetries: 1}) {
		t.Errorf("stats %+v", st)
	}
	if f.reqs[0].Format != nil || !json.Valid(f.reqs[1].Format) {
		t.Error("only the corrective retry must send the schema as format")
	}
	msgs := f.reqs[1].Messages
	if len(msgs) != 3 || msgs[1].Role != "assistant" || msgs[1].Content != bad ||
		!strings.Contains(msgs[2].Content, "kind") || !strings.Contains(msgs[2].Content, "tags") {
		t.Errorf("retry messages %+v", msgs)
	}

	// Still invalid → ErrInvalid.
	f = &fakeLLM{answers: []string{"not json", bad}}
	s = newTestSummarizer(t, f)
	if _, err := s.Summarize(context.Background(), Input{Paper: testPaper}); !errors.Is(err, ErrInvalid) {
		t.Errorf("err %v", err)
	}
}

func TestSummarizeLLMError(t *testing.T) {
	s := newTestSummarizer(t, &fakeLLM{err: llm.ErrUnavailable})
	if _, err := s.Summarize(context.Background(), Input{Paper: testPaper}); !errors.Is(err, llm.ErrUnavailable) {
		t.Errorf("err %v", err)
	}
}

func TestParse(t *testing.T) {
	tests := []struct {
		name     string
		in       string
		problems int
		check    func(t *testing.T, sm model.Summary)
	}{
		{"normalises", validJSON(func(m map[string]any) {
			m["tags"] = []string{"Late Chunking", "dense_retrieval", "RAG", "rag", "плохой", "llm", "a/b", "x", "y"}
			m["results"] = []string{" a ", "", "b", "a", "c", "d", "e"}
			m["prerequisites"] = []string{"x", " x ", "", "y", "z", "w", "v"}
			m["kind"] = " Method "
			m["problem"] = " two\n lines "
			m["topic"] = "«Квантизация MoE-моделей»."
			m["read_if"] = "Если выбираете квантизацию."
			m["one_liner"] = "Ускорение в $3\\times$ на BEIR."
		}), 0, func(t *testing.T, sm model.Summary) {
			if want := []string{"late-chunking", "dense-retrieval", "rag", "a-b", "x"}; !reflect.DeepEqual(sm.Tags, want) {
				t.Errorf("tags %q", sm.Tags)
			}
			if want := []string{"a", "b", "c", "d"}; !reflect.DeepEqual(sm.Results, want) {
				t.Errorf("results %q", sm.Results)
			}
			if want := []string{"x", "y", "z", "w"}; !reflect.DeepEqual(sm.Prerequisites, want) {
				t.Errorf("prerequisites %q", sm.Prerequisites)
			}
			if sm.Kind != model.KindMethod || sm.Problem != "two lines" || sm.OneLiner != "Ускорение в 3× на BEIR" ||
				sm.Topic != "Квантизация MoE-моделей" || sm.ReadIf != "выбираете квантизацию" {
				t.Errorf("%+v", sm)
			}
		}},
		{"long one_liner kept for Summarize", validJSON(func(m map[string]any) { m["one_liner"] = strings.Repeat("слово ", 40) }), 0,
			func(t *testing.T, sm model.Summary) {
				if utf8.RuneCountInString(sm.OneLiner) < 200 {
					t.Errorf("one_liner cut in Parse: %q", sm.OneLiner)
				}
			}},
		{"kind alias", validJSON(func(m map[string]any) { m["kind"] = "Dataset" }), 0, func(t *testing.T, sm model.Summary) {
			if sm.Kind != model.KindBenchmark {
				t.Errorf("kind %q", sm.Kind)
			}
		}},
		{"level as string", validJSON(func(m map[string]any) { m["level"] = "4/5" }), 0, func(t *testing.T, sm model.Summary) {
			if sm.Level != 4 {
				t.Errorf("level %d", sm.Level)
			}
		}},
		{"level as float", validJSON(func(m map[string]any) { m["level"] = 5.0 }), 0, func(t *testing.T, sm model.Summary) {
			if sm.Level != 5 {
				t.Errorf("level %d", sm.Level)
			}
		}},
		{"lists as strings", validJSON(func(m map[string]any) {
			m["prerequisites"] = "марковские цепи"
			m["results"] = "одна строка"
		}), 0, func(t *testing.T, sm model.Summary) {
			if len(sm.Prerequisites) != 1 || len(sm.Results) != 1 {
				t.Errorf("%+v", sm)
			}
		}},
		{"markdown fence and leading text", "Вот ответ:\n```json\n" + validJSON(nil) + "\n```\n", 0,
			func(t *testing.T, sm model.Summary) {
				if sm.Level != 3 || sm.Topic == "" {
					t.Errorf("%+v", sm)
				}
			}},
		{"unknown and removed keys ignored", strings.Replace(validJSON(nil), "{", `{"extra": 1, "novelty": "solid", "evidence": "theory", `, 1), 0,
			func(t *testing.T, sm model.Summary) {
				if sm.Level != 3 || sm.Kind == "" {
					t.Errorf("%+v", sm)
				}
			}},
		{"empty fields", validJSON(func(m map[string]any) {
			m["problem"] = " "
			m["read_if"] = ""
			m["topic"] = ""
			m["results"] = []string{""}
			m["prerequisites"] = []string{}
		}), 5, nil},
		{"missing level and kind", validJSON(func(m map[string]any) { delete(m, "level"); delete(m, "kind") }), 2, nil},
		{"bad enums", validJSON(func(m map[string]any) { m["kind"] = "vibes"; m["level"] = 7 }), 2, nil},
		{"fractional level", validJSON(func(m map[string]any) { m["level"] = 2.5 }), 1, nil},
		{"level without digit", validJSON(func(m map[string]any) { m["level"] = "high" }), 1, nil},
		{"rejected tags leave too few", validJSON(nil), 1, nil},
		{"not json", "```json\n{", 1, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var rejected []string
			if tt.name == "rejected tags leave too few" {
				rejected = []string{"RAG"}
			} else {
				rejected = []string{"llm"}
			}
			sm, problems := Parse(tt.in, rejected)
			if len(problems) != tt.problems {
				t.Errorf("problems %q, want %d", problems, tt.problems)
			}
			if tt.check != nil {
				tt.check(t, sm)
			}
		})
	}
}

func TestCleanTopic(t *testing.T) {
	for in, want := range map[string]string{
		"«Квантизация MoE-моделей».":                        "Квантизация MoE-моделей",
		"Эффективное обслуживание LLM с длинным контекстом": "Обслуживание LLM с длинным контекстом",
		"Новые методы конформного прогнозирования":          "Методы конформного прогнозирования",
		"Efficient long-context serving":                    "Long-context serving",
		"Эффективный инференс":                              "Эффективный инференс", // too short to cut
		"Новостные рекомендательные системы":                "Новостные рекомендательные системы",
		"Newtonian fluid dynamics":                          "Newtonian fluid dynamics",
	} {
		if got := cleanTopic(in); got != want {
			t.Errorf("cleanTopic(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestCleanReadIf(t *testing.T) {
	for in, want := range map[string]string{
		"Если вы строите RAG.":               "вы строите RAG",
		"Читать, если выбираете квантизацию": "выбираете квантизацию",
		"If you build RAG":           "you build RAG",
		"выбираете serving":          "выбираете serving",
		"KV-кэш не помещается в GPU": "KV-кэш не помещается в GPU",
		"Ifrit fans":                 "Ifrit fans",
		"Если Вы строите RAG":        "вы строите RAG",
	} {
		if got := cleanReadIf(in); got != want {
			t.Errorf("cleanReadIf(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestExtractJSON(t *testing.T) {
	for in, want := range map[string]string{
		`{"a":1}`:                           `{"a":1}`,
		"  ```json\n{\"a\":1}\n```  ":       `{"a":1}`,
		"```\n{\"a\":1}\n```":               `{"a":1}`,
		`Sure! {"a":{"b":2}} hope it helps`: `{"a":{"b":2}}`,
		"no json":                           "no json",
	} {
		if got := ExtractJSON(in); got != want {
			t.Errorf("ExtractJSON(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestSummarizeShortensOneLiner(t *testing.T) {
	long := strings.Repeat("длинное ", 20) + "окончание" // 169 runes
	f := &fakeLLM{answers: []string{
		validJSON(func(m map[string]any) { m["one_liner"] = long }),
		`{"one_liner": "Короткая версия с цифрой 3×."}`,
	}}
	s := newTestSummarizer(t, f)
	sm, err := s.Summarize(context.Background(), Input{Paper: testPaper, Text: "body"})
	if err != nil {
		t.Fatal(err)
	}
	if sm.OneLiner != "Короткая версия с цифрой 3×" {
		t.Errorf("one_liner %q", sm.OneLiner)
	}
	if st := s.Stats(); st != (Stats{Summaries: 1, Shortens: 1}) {
		t.Errorf("stats %+v", st)
	}
	if len(f.reqs) != 2 {
		t.Fatalf("%d requests", len(f.reqs))
	}
	sh := f.reqs[1]
	if len(sh.Messages) != 2 || sh.Messages[0].Role != "system" || !json.Valid(sh.Format) ||
		!strings.Contains(sh.Messages[1].Content, long) || !strings.Contains(sh.Messages[1].Content, "169 characters") ||
		!strings.Contains(sh.Messages[1].Content, "limit is 90") {
		t.Errorf("shorten request %+v", sh)
	}

	// The shortened one is still too long: cut at a word boundary.
	f = &fakeLLM{answers: []string{validJSON(func(m map[string]any) { m["one_liner"] = long }), `{"one_liner": "` + long + `"}`}}
	sm, err = newTestSummarizer(t, f).Summarize(context.Background(), Input{Paper: testPaper, Text: "body"})
	if err != nil {
		t.Fatal(err)
	}
	if n := utf8.RuneCountInString(sm.OneLiner); n > model.MaxOneLinerRunes || !strings.HasSuffix(sm.OneLiner, "длинное…") {
		t.Errorf("one_liner %q (%d)", sm.OneLiner, n)
	}
}

func TestSummarizeShrinksTruncatedPrompt(t *testing.T) {
	text := strings.Repeat("word ", 20000) // 100k chars
	var lens []int
	f := &fakeLLM{answers: []string{validJSON(nil), validJSON(nil), validJSON(nil)}}
	f.prompt = func(req llm.ChatRequest) int {
		n := utf8.RuneCountInString(req.Messages[0].Content)
		lens = append(lens, n)
		if n > 60000 {
			return 4099 // Ollama kept only part of the prompt
		}
		return n / 4
	}
	s := newTestSummarizer(t, f)
	sm, err := s.Summarize(context.Background(), Input{Paper: testPaper, Text: text})
	if err != nil {
		t.Fatal(err)
	}
	if len(f.reqs) != 3 || lens[1] >= lens[0] || lens[2] >= lens[1] {
		t.Fatalf("prompt lengths %v", lens)
	}
	if !strings.Contains(f.reqs[1].Messages[0].Content, "truncated to fit") || sm.Source != model.SourcePDF {
		t.Error("shrunk prompt must say the text is truncated")
	}
	if st := s.Stats(); st != (Stats{Summaries: 1, Shrinks: 2}) {
		t.Errorf("stats %+v", st)
	}
}

func TestPromptTruncated(t *testing.T) {
	s := newTestSummarizer(t, &fakeLLM{})
	if s.NumCtx() != 24576 || s.NumPredict() != 1024 {
		t.Fatalf("modelfile params %d %d", s.NumCtx(), s.NumPredict())
	}
	prompt := strings.Repeat("x", 45000) // ≥ 10000 tokens at 4.5 chars/token
	for tokens, want := range map[int]bool{0: false, 15000: false, 5000: true, 23552: true, 24000: true} {
		if got := s.PromptTruncated(tokens, prompt); got != want {
			t.Errorf("PromptTruncated(%d) = %v", tokens, got)
		}
	}
}

func TestShrinkText(t *testing.T) {
	got := ShrinkText(strings.Repeat("abc ", 100)+"\n[…]", 0.5)
	if !strings.HasSuffix(got, "abc\n[…]") || utf8.RuneCountInString(got) > 210 {
		t.Errorf("%q", got)
	}
}

func TestTrimOneLiner(t *testing.T) {
	if got := TrimOneLiner("short", 120); got != "short" {
		t.Error(got)
	}
	if got := TrimOneLiner("aaaa bbbb, cccc", 12); got != "aaaa bbbb…" {
		t.Errorf("%q", got)
	}
	if got := TrimOneLiner(strings.Repeat("x", 200), 120); utf8.RuneCountInString(got) != 120 {
		t.Errorf("%d", utf8.RuneCountInString(got))
	}
}

func TestPromptHash(t *testing.T) {
	a := PromptHash("m", "t", "s")
	if a == PromptHash("m", "t", "s2") || a == PromptHash("mt", "", "s") || a != PromptHash("m", "t", "s") {
		t.Error("hash must depend on every part")
	}
}

func TestLanguageName(t *testing.T) {
	for in, want := range map[string]string{"ru": "Russian", "": "Russian", "EN": "English", "Italian": "Italian"} {
		if got := LanguageName(in); got != want {
			t.Errorf("%q → %q", in, got)
		}
	}
}

// End to end through the real HTTP client and a fake Ollama server.
func TestSummarizeHTTP(t *testing.T) {
	fixture := repoFile(t, "testdata", "ollama", "chat_summary.json")
	var got map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(b, &got)
		_, _ = io.WriteString(w, fixture)
	}))
	defer srv.Close()
	s := newTestSummarizer(t, llm.New(llm.Options{BaseURL: srv.URL}))
	sm, err := s.Summarize(context.Background(), Input{Paper: testPaper, Text: "body"})
	if err != nil {
		t.Fatal(err)
	}
	if sm.Kind != model.KindMethod || sm.Level != 3 || len(sm.Tags) != 3 || !strings.HasPrefix(sm.OneLiner, "Late chunking") {
		t.Errorf("summary %+v", sm)
	}
	if _, hasFormat := got["format"]; got["stream"] != false || got["think"] != false || hasFormat {
		t.Errorf("request %v", got)
	}
}

func TestGenericTagsDropped(t *testing.T) {
	answer := validJSON(func(m map[string]any) {
		m["tags"] = []string{"Large Language Models", "late-chunking", "machine-learning", "llm", "dense-retrieval"}
	})
	// Generic tags count for validation (no retry), then they are dropped,
	// unless the user accepted one into the vocabulary.
	f := &fakeLLM{answers: []string{answer}}
	s := newTestSummarizer(t, f)
	sm, err := s.Summarize(context.Background(), Input{Paper: testPaper, AcceptedTags: []string{"llm"}})
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"late-chunking", "llm", "dense-retrieval"}; !reflect.DeepEqual(sm.Tags, want) || len(f.reqs) != 1 {
		t.Errorf("tags %v, %d requests", sm.Tags, len(f.reqs))
	}
	if st := s.Stats(); st.GenericTags != 2 || st.SchemaRetries != 0 {
		t.Errorf("stats %+v", st)
	}
	if !IsGenericTag("Deep Learning") || IsGenericTag("mixture-of-experts") {
		t.Error("IsGenericTag")
	}
}

func TestPromptForbidsGenericTags(t *testing.T) {
	mf := repoFile(t, "ollama", "summarizer.Modelfile")
	if !strings.Contains(mf, "would apply to most papers of the field") {
		t.Error("the tags rule must ask for specific tags")
	}
}
