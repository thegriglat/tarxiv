package arxiv

import (
	"encoding/xml"
	"fmt"
	"io"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/thegriglat/tarxiv/internal/model"
)

type atomFeed struct {
	XMLName xml.Name    `xml:"http://www.w3.org/2005/Atom feed"` // rejects HTML error pages
	Total   int         `xml:"http://a9.com/-/spec/opensearch/1.1/ totalResults"`
	Start   int         `xml:"http://a9.com/-/spec/opensearch/1.1/ startIndex"`
	Entries []atomEntry `xml:"http://www.w3.org/2005/Atom entry"`
}

type atomEntry struct {
	ID        string `xml:"http://www.w3.org/2005/Atom id"`
	Title     string `xml:"http://www.w3.org/2005/Atom title"`
	Summary   string `xml:"http://www.w3.org/2005/Atom summary"`
	Published string `xml:"http://www.w3.org/2005/Atom published"`
	Updated   string `xml:"http://www.w3.org/2005/Atom updated"`
	Authors   []struct {
		Name string `xml:"http://www.w3.org/2005/Atom name"`
	} `xml:"http://www.w3.org/2005/Atom author"`
	Links []struct {
		Href  string `xml:"href,attr"`
		Rel   string `xml:"rel,attr"`
		Type  string `xml:"type,attr"`
		Title string `xml:"title,attr"`
	} `xml:"http://www.w3.org/2005/Atom link"`
	Categories []struct {
		Term string `xml:"term,attr"`
	} `xml:"http://www.w3.org/2005/Atom category"`
	Primary struct {
		Term string `xml:"term,attr"`
	} `xml:"http://arxiv.org/schemas/atom primary_category"`
}

// apiError is an error reported by arXiv inside the feed (an entry whose id
// points at .../api/errors).
type apiError struct{ msg string }

func (e *apiError) Error() string { return "arxiv api: " + e.msg }

// parseFeed decodes an Atom response. An arXiv error entry yields *apiError.
// Entries with an unrecognisable id or timestamp are skipped rather than
// failing the page, so one odd record cannot block a feed.
func parseFeed(r io.Reader) (Page, error) {
	var f atomFeed
	if err := xml.NewDecoder(r).Decode(&f); err != nil {
		return Page{}, fmt.Errorf("decode atom: %w", err)
	}
	page := Page{Total: f.Total, Start: f.Start}
	for _, e := range f.Entries {
		if strings.Contains(e.ID, "/api/errors") {
			msg := clean(e.Summary)
			if msg == "" {
				msg = e.ID
			}
			return Page{}, &apiError{msg: msg}
		}
		p, err := e.paper()
		if err != nil {
			continue
		}
		page.Papers = append(page.Papers, p)
	}
	return page, nil
}

func (e atomEntry) paper() (model.Paper, error) {
	id, version, err := parseID(e.ID)
	if err != nil {
		return model.Paper{}, err
	}
	p := model.Paper{
		ID:         id,
		Version:    version,
		Title:      clean(e.Title),
		Abstract:   clean(e.Summary),
		PrimaryCat: strings.TrimSpace(e.Primary.Term),
	}
	for _, a := range e.Authors {
		if name := clean(a.Name); name != "" {
			p.Authors = append(p.Authors, name)
		}
	}
	p.Cats = categories(p.PrimaryCat, e)
	if p.PrimaryCat == "" && len(p.Cats) > 0 {
		p.PrimaryCat = p.Cats[0]
	}
	if p.Published, err = parseTime(e.Published); err != nil {
		return model.Paper{}, fmt.Errorf("entry %s published: %w", e.ID, err)
	}
	if p.Updated, err = parseTime(e.Updated); err != nil {
		return model.Paper{}, fmt.Errorf("entry %s updated: %w", e.ID, err)
	}
	for _, l := range e.Links {
		if l.Title == "pdf" || l.Type == "application/pdf" {
			p.PDFURL = strings.TrimSpace(l.Href)
			break
		}
	}
	if p.PDFURL == "" {
		p.PDFURL = PDFURL(p.ID, p.Version)
	}
	return p, nil
}

// categories returns the entry's categories, primary first, deduplicated.
func categories(primary string, e atomEntry) []string {
	var cats []string
	seen := map[string]bool{}
	add := func(c string) {
		if c = strings.TrimSpace(c); c != "" && !seen[c] {
			seen[c] = true
			cats = append(cats, c)
		}
	}
	add(primary)
	for _, c := range e.Categories {
		add(c.Term)
	}
	return cats
}

// idRe splits "2412.01234v2" or "hep-th/9901001v1" into id and version.
var idRe = regexp.MustCompile(`^([a-z-]+(?:\.[A-Za-z-]+)?/\d{7}|\d{4}\.\d{4,5})(?:v(\d+))?$`)

// ParseID splits an arXiv id or abs URL ("http://arxiv.org/abs/2412.01234v2",
// "hep-th/9901001v1", "2412.01234") into the bare id and its version
// (0 when the input has none).
func ParseID(s string) (id string, version int, err error) { return parseID(s) }

func parseID(s string) (string, int, error) {
	raw := strings.TrimSpace(s)
	if i := strings.Index(raw, "/abs/"); i >= 0 {
		raw = raw[i+len("/abs/"):]
	}
	m := idRe.FindStringSubmatch(raw)
	if m == nil {
		return "", 0, fmt.Errorf("unrecognised arXiv id %q", s)
	}
	v := 0
	if m[2] != "" {
		v, _ = strconv.Atoi(m[2])
	}
	return m[1], v, nil
}

// PDFURL returns the canonical PDF URL of an id (version 0 = latest).
func PDFURL(id string, version int) string {
	if version > 0 {
		return fmt.Sprintf("https://arxiv.org/pdf/%sv%d", id, version)
	}
	return "https://arxiv.org/pdf/" + id
}

func parseTime(s string) (time.Time, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return time.Time{}, nil
	}
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		return time.Time{}, err
	}
	return t.UTC(), nil
}

// clean collapses all whitespace runs (including newlines) into one space.
func clean(s string) string { return strings.Join(strings.Fields(s), " ") }
