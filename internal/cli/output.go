package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"reflect"
	"strings"
	"time"

	"github.com/thegriglat/tarxiv/internal/model"
	"github.com/thegriglat/tarxiv/internal/store"
)

// palette colours output for a terminal; the zero value prints plain text.
type palette struct{ on bool }

// colors returns the palette for w: colours only on a terminal and when
// NO_COLOR is unset (https://no-color.org).
func (a *app) colors(w io.Writer) palette {
	return palette{on: a.env.IsTerminal(w) && a.env.Getenv("NO_COLOR") == ""}
}

func (p palette) wrap(code, s string) string {
	if !p.on || s == "" {
		return s
	}
	return "\x1b[" + code + "m" + s + "\x1b[0m"
}

func (p palette) bold(s string) string   { return p.wrap("1", s) }
func (p palette) dim(s string) string    { return p.wrap("2", s) }
func (p palette) green(s string) string  { return p.wrap("32", s) }
func (p palette) yellow(s string) string { return p.wrap("33", s) }
func (p palette) cyan(s string) string   { return p.wrap("36", s) }
func (p palette) red(s string) string    { return p.wrap("31", s) }

func (p palette) status(st model.Status) string {
	switch st {
	case model.StatusNew:
		return p.green(string(st))
	case model.StatusLater:
		return p.cyan(string(st))
	default:
		return p.dim(string(st))
	}
}

// PaperJSON is a paper as printed by list --json, show --json and
// available to list --format templates (Go field names).
type PaperJSON struct {
	ID         string    `json:"id"`
	Version    int       `json:"version"`
	Date       string    `json:"date"` // submission day, UTC
	Published  time.Time `json:"published"`
	Updated    time.Time `json:"updated"`
	Status     string    `json:"status"`
	Favorite   bool      `json:"favorite"`
	Title      string    `json:"title"`
	Authors    []string  `json:"authors"`
	PrimaryCat string    `json:"primary_category"`
	Categories []string  `json:"categories"`
	Tags       []string  `json:"tags"` // accepted tags
	URL        string    `json:"url"`
	PDFURL     string    `json:"pdf_url"`
	PDFState   string    `json:"pdf_state"`
	TextState  string    `json:"text_state"`
	PDFPath    string    `json:"pdf_path,omitempty"`
	TextPath   string    `json:"text_path,omitempty"`
	OneLiner   string    `json:"one_liner"`
	Abstract   string    `json:"abstract"`
	// Summary holds every summary field under its JSON name (problem,
	// approach, results, …) plus source, model, prompt_hash and
	// created_at; nil without a summary.
	Summary map[string]any `json:"summary"`
}

// loadPaper reads everything about a paper.
func (s *session) loadPaper(ctx context.Context, id string) (PaperJSON, *model.Summary, error) {
	p, err := s.st.GetPaper(ctx, id)
	if err != nil {
		return PaperJSON{}, nil, err
	}
	files, err := s.st.GetFiles(ctx, id)
	if err != nil {
		return PaperJSON{}, nil, err
	}
	tags, err := s.st.AcceptedTagsByPaper(ctx, []string{id})
	if err != nil {
		return PaperJSON{}, nil, err
	}
	out := PaperJSON{
		ID: p.ID, Version: p.Version, Date: p.Published.UTC().Format(time.DateOnly), Published: p.Published,
		Updated: p.Updated, Status: string(p.Status), Favorite: p.Favorite, Title: p.Title, Authors: p.Authors,
		PrimaryCat: p.PrimaryCat, Categories: p.Cats, Tags: tags[id], URL: absURL(p.ID, p.Version), PDFURL: p.PDFURL,
		PDFState: string(files.PDFState), TextState: string(files.TextState), Abstract: p.Abstract,
	}
	if files.PDFState == model.FileReady {
		out.PDFPath = files.PDFPath
	}
	if files.TextState == model.FileReady {
		out.TextPath = files.TextPath
	}
	if out.Authors == nil {
		out.Authors = []string{}
	}
	if out.Tags == nil {
		out.Tags = []string{}
	}
	sm, err := s.st.GetSummary(ctx, id)
	switch {
	case err == nil:
		out.OneLiner = sm.OneLiner
		out.Summary = summaryMap(sm)
		return out, &sm, nil
	case errors.Is(err, store.ErrNotFound):
		return out, nil, nil
	default:
		return PaperJSON{}, nil, err
	}
}

func absURL(id string, version int) string {
	if version > 0 {
		return fmt.Sprintf("https://arxiv.org/abs/%sv%d", id, version)
	}
	return "https://arxiv.org/abs/" + id
}

// summaryMap encodes the LLM fields of a summary by their JSON tags (so
// fields added to model.Summary appear without changes here) plus the
// metadata tarxiv records.
func summaryMap(sm model.Summary) map[string]any {
	m := map[string]any{}
	for _, f := range SummaryFields(sm) {
		m[f.Key] = f.Value
	}
	m["source"] = sm.Source
	m["model"] = sm.Model
	m["prompt_hash"] = sm.PromptHash
	m["created_at"] = sm.CreatedAt
	return m
}

// SummaryField is one LLM field of a summary.
type SummaryField struct {
	Key   string // JSON name, e.g. "read_if"
	Label string // "Read if"
	Value any    // string, []string or another JSON value
}

// SummaryFields lists the fields of model.Summary that carry a JSON tag
// (the tarxiv-summarizer output), in declaration order.
func SummaryFields(sm model.Summary) []SummaryField {
	v := reflect.ValueOf(sm)
	t := v.Type()
	var out []SummaryField
	for i := range t.NumField() {
		f := t.Field(i)
		key, _, _ := strings.Cut(f.Tag.Get("json"), ",")
		if key == "" || key == "-" || !f.IsExported() {
			continue
		}
		val := v.Field(i).Interface()
		if ss, ok := val.([]string); ok && ss == nil {
			val = []string{}
		}
		out = append(out, SummaryField{Key: key, Label: fieldLabel(key), Value: val})
	}
	return out
}

func fieldLabel(key string) string {
	s := strings.ReplaceAll(key, "_", " ")
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

// clean makes a value safe for one TSV cell.
func clean(s string) string {
	return strings.Join(strings.Fields(strings.ReplaceAll(s, "\t", " ")), " ")
}

func writeJSON(w io.Writer, v any) error {
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	return enc.Encode(v)
}
