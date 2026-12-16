package arxiv

import (
	"bytes"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestParseFeedSearchPage(t *testing.T) {
	page, err := parseFeed(bytes.NewReader(fixture(t, "search_page.xml")))
	if err != nil {
		t.Fatal(err)
	}
	if page.Total != 231 || page.Start != 0 || len(page.Papers) != 5 {
		t.Fatalf("total=%d start=%d papers=%d", page.Total, page.Start, len(page.Papers))
	}
	p := page.Papers[0]
	if p.ID != "2412.03775" || p.Version != 1 {
		t.Errorf("id = %s v%d", p.ID, p.Version)
	}
	if p.Title != "WithdrarXiv: A Large-Scale Dataset for Retraction Study" {
		t.Errorf("title = %q", p.Title)
	}
	if want := []string{"Delip Rao", "Jonathan Young", "Thomas Dietterich", "Chris Callison-Burch"}; !reflect.DeepEqual(p.Authors, want) {
		t.Errorf("authors = %v", p.Authors)
	}
	if want := []string{"cs.CL", "cs.DL", "cs.LG"}; p.PrimaryCat != "cs.CL" || !reflect.DeepEqual(p.Cats, want) {
		t.Errorf("primary = %s cats = %v", p.PrimaryCat, p.Cats)
	}
	if want := time.Date(2024, 12, 4, 23, 36, 23, 0, time.UTC); !p.Published.Equal(want) || !p.Updated.Equal(want) {
		t.Errorf("published = %v updated = %v", p.Published, p.Updated)
	}
	if p.PDFURL != "https://arxiv.org/pdf/2412.03775v1" {
		t.Errorf("pdf = %s", p.PDFURL)
	}
	if !strings.HasPrefix(p.Abstract, "Retractions play a vital role") || strings.Contains(p.Abstract, "\n") {
		t.Errorf("abstract = %.60q", p.Abstract)
	}

	last := page.Papers[4]
	if last.ID != "2412.03704" || last.Version != 3 || last.PrimaryCat != "cs.CV" || last.Cats[0] != "cs.CV" {
		t.Errorf("last = %s v%d primary %s cats %v", last.ID, last.Version, last.PrimaryCat, last.Cats)
	}
	for i := 1; i < len(page.Papers); i++ {
		if page.Papers[i].Published.After(page.Papers[i-1].Published) {
			t.Errorf("papers not sorted by submission date desc at %d", i)
		}
	}
}

func TestParseFeedIDList(t *testing.T) {
	page, err := parseFeed(bytes.NewReader(fixture(t, "id_list.xml")))
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]int{}
	for _, p := range page.Papers {
		got[p.ID] = p.Version
	}
	want := map[string]int{"2005.11401": 4, "hep-th/9901001": 3, "1706.03762": 5}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("ids = %v, want %v", got, want)
	}
	for _, p := range page.Papers {
		if p.ID == "hep-th/9901001" && p.PDFURL != "https://arxiv.org/pdf/hep-th/9901001v3" {
			t.Errorf("old-style pdf = %s", p.PDFURL)
		}
	}
}

func TestParseFeedLegacyFormat(t *testing.T) {
	page, err := parseFeed(bytes.NewReader(fixture(t, "legacy_format.xml")))
	if err != nil {
		t.Fatal(err)
	}
	if page.Total != 1234 || page.Start != 10 || len(page.Papers) != 2 {
		t.Fatalf("total=%d start=%d papers=%d", page.Total, page.Start, len(page.Papers))
	}
	a, b := page.Papers[0], page.Papers[1]
	if a.Title != "String Junctions and Their Duals in Heterotic String Theory" {
		t.Errorf("title = %q", a.Title)
	}
	if a.Abstract != "We study string junctions in heterotic string theory. Second line." {
		t.Errorf("abstract = %q", a.Abstract)
	}
	if !reflect.DeepEqual(a.Authors, []string{"Yosuke Imamura"}) || !reflect.DeepEqual(a.Cats, []string{"hep-th"}) {
		t.Errorf("authors = %q cats = %v", a.Authors, a.Cats)
	}
	if a.PDFURL != "http://arxiv.org/pdf/hep-th/9901001v1" {
		t.Errorf("pdf = %s", a.PDFURL)
	}
	if b.ID != "2412.00001" || b.Version != 0 || b.PDFURL != "https://arxiv.org/pdf/2412.00001" {
		t.Errorf("b = %s v%d %s", b.ID, b.Version, b.PDFURL)
	}
	if b.PrimaryCat != "cs.IR" || !reflect.DeepEqual(b.Cats, []string{"cs.IR", "cs.CL"}) {
		t.Errorf("b cats = %s %v", b.PrimaryCat, b.Cats)
	}
}

func TestParseFeedEmptyAndErrors(t *testing.T) {
	page, err := parseFeed(bytes.NewReader(fixture(t, "empty.xml")))
	if err != nil || page.Total != 0 || len(page.Papers) != 0 {
		t.Fatalf("empty: %+v %v", page, err)
	}
	for name, msg := range map[string]string{
		"error_400.xml":    "incorrect id format for not-an-id",
		"error_legacy.xml": "unknown field foo",
	} {
		_, err := parseFeed(bytes.NewReader(fixture(t, name)))
		var ae *apiError
		if !errors.As(err, &ae) || ae.msg != msg {
			t.Errorf("%s: err = %v, want api error %q", name, err, msg)
		}
	}
	if _, err := parseFeed(bytes.NewReader(fixture(t, "not_atom.html"))); err == nil {
		t.Error("html: want error")
	}
}

func TestParseID(t *testing.T) {
	tests := []struct {
		in      string
		id      string
		version int
		bad     bool
	}{
		{in: "http://arxiv.org/abs/2412.01234v2", id: "2412.01234", version: 2},
		{in: "https://arxiv.org/abs/0704.0001v1", id: "0704.0001", version: 1},
		{in: "http://arxiv.org/abs/hep-th/9901001v1", id: "hep-th/9901001", version: 1},
		{in: "math.GT/0309136v12", id: "math.GT/0309136", version: 12},
		{in: "2412.01234", id: "2412.01234"},
		{in: " cond-mat/0001001 ", id: "cond-mat/0001001"},
		{in: "http://arxiv.org/api/errors#x", bad: true},
		{in: "not-an-id", bad: true},
		{in: "", bad: true},
	}
	for _, tt := range tests {
		id, v, err := ParseID(tt.in)
		if tt.bad {
			if err == nil {
				t.Errorf("ParseID(%q) = %s v%d, want error", tt.in, id, v)
			}
			continue
		}
		if err != nil || id != tt.id || v != tt.version {
			t.Errorf("ParseID(%q) = %q, %d, %v; want %q, %d", tt.in, id, v, err, tt.id, tt.version)
		}
	}
}

func TestParseFeedSkipsBadEntries(t *testing.T) {
	const feed = `<feed xmlns="http://www.w3.org/2005/Atom">
<entry><id>http://arxiv.org/abs/garbage</id><title>x</title></entry>
<entry><id>http://arxiv.org/abs/2412.00002v1</id><published>yesterday</published></entry>
<entry><id>http://arxiv.org/abs/2412.00003v1</id><title>ok</title><published>2024-12-01T00:00:00Z</published></entry>
</feed>`
	page, err := parseFeed(strings.NewReader(feed))
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Papers) != 1 || page.Papers[0].ID != "2412.00003" {
		t.Fatalf("papers = %+v", page.Papers)
	}
}
