package i18n

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode"
)

// declaredKeys parses keys.go and returns every Key constant value.
func declaredKeys(t *testing.T) map[Key]string {
	t.Helper()
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "keys.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	out := map[Key]string{}
	for _, d := range f.Decls {
		gd, ok := d.(*ast.GenDecl)
		if !ok || gd.Tok != token.CONST {
			continue
		}
		for _, sp := range gd.Specs {
			vs := sp.(*ast.ValueSpec)
			for i, n := range vs.Names {
				lit, ok := vs.Values[i].(*ast.BasicLit)
				if !ok {
					t.Fatalf("%s: not a string literal", n.Name)
				}
				v, err := strconv.Unquote(lit.Value)
				if err != nil {
					t.Fatal(err)
				}
				if prev, dup := out[Key(v)]; dup {
					t.Errorf("key %q declared twice (%s, %s)", v, prev, n.Name)
				}
				out[Key(v)] = n.Name
			}
		}
	}
	if len(out) < 100 {
		t.Fatalf("only %d keys parsed", len(out))
	}
	return out
}

// TestCatalogComplete: every declared key has a non-empty entry in every
// language, and no table has keys that are not declared.
func TestCatalogComplete(t *testing.T) {
	keys := declaredKeys(t)
	for _, l := range Languages() {
		tab := tables[l]
		for k, name := range keys {
			s, ok := tab[k]
			switch {
			case !ok:
				t.Errorf("%s: missing %s (%q)", l, name, k)
			case s == "":
				t.Errorf("%s: empty %s (%q)", l, name, k)
			}
		}
		for k := range tab {
			if _, ok := keys[k]; !ok {
				t.Errorf("%s: undeclared key %q", l, k)
			}
		}
	}
}

var verbRe = regexp.MustCompile(`%[-+# 0]*[0-9]*(\.[0-9]+)?[a-zA-Z%]`)

// TestCatalogFormats: every language uses the same fmt verbs in the same
// order, and plural entries have the right number of forms.
func TestCatalogFormats(t *testing.T) {
	for k, want := range en {
		wv := verbRe.FindAllString(want, -1)
		for _, l := range Languages() {
			s := tables[l][k]
			if strings.HasPrefix(string(k), "n.") {
				if n := len(strings.Split(s, "|")); n != PluralForms(l) {
					t.Errorf("%s %q: %d plural forms, want %d", l, k, n, PluralForms(l))
				}
				continue
			}
			if strings.Contains(s, "|") {
				t.Errorf("%s %q: '|' outside a plural entry", l, k)
			}
			if got := verbRe.FindAllString(s, -1); strings.Join(got, " ") != strings.Join(wv, " ") {
				t.Errorf("%s %q: verbs %v, want %v (as in en)", l, k, got, wv)
			}
		}
	}
}

func TestPlural(t *testing.T) {
	ru, en := For(RU), For(EN)
	for n, want := range map[int]string{0: "статей", 1: "статья", 2: "статьи", 5: "статей", 11: "статей", 12: "статей", 21: "статья", 42: "статьи", 111: "статей"} {
		if got := ru.N(NPapers, n); got != want {
			t.Errorf("ru %d: %q, want %q", n, got, want)
		}
	}
	for n, want := range map[int]string{0: "papers", 1: "paper", 2: "papers", 21: "papers"} {
		if got := en.N(NPapers, n); got != want {
			t.Errorf("en %d: %q, want %q", n, got, want)
		}
	}
}

func TestDatesAndNumbers(t *testing.T) {
	d := time.Date(2026, 12, 16, 23, 0, 0, 0, time.UTC)
	if got := For(EN).DayLabel(d); got != "Wed 16 Dec" {
		t.Errorf("en: %q", got)
	}
	if got := For(RU).DayLabel(d); got != "ср 16 дек" {
		t.Errorf("ru: %q", got)
	}
	if got := For(RU).ShortDay(d); got != "16 дек" {
		t.Errorf("ru short: %q", got)
	}
	for n, want := range map[int]string{50: "50", 2381: "2,381", 1234567: "1,234,567", -1234: "-1,234"} {
		if got := For(EN).Thousands(n); got != want {
			t.Errorf("en %d: %q, want %q", n, got, want)
		}
	}
	if got := For(RU).Thousands(1234567); got != "1 234 567" {
		t.Errorf("ru: %q", got)
	}
}

func TestParse(t *testing.T) {
	for in, want := range map[string]Lang{"": EN, "en": EN, "ru": RU, " ru ": RU} {
		got, err := Parse(in)
		if err != nil || got != want {
			t.Errorf("Parse(%q) = %q, %v", in, got, err)
		}
	}
	for _, in := range []string{"de", "RU", "english"} {
		if _, err := Parse(in); err == nil || !strings.Contains(err.Error(), "en, ru") {
			t.Errorf("Parse(%q): %v", in, err)
		}
	}
	if For("xx").Lang() != EN {
		t.Error("unknown language must fall back to en")
	}
	if got := For(RU).T(Key("no.such.key")); got != "no.such.key" {
		t.Errorf("missing key: %q", got)
	}
}

// TestNoCyrillicInSources: the UI text of internal/tui and internal/app
// lives in the catalogue. Russian may remain only in the ru table, in
// tests (they run the Russian goldens and check Russian output) and in the
// fake backend's demo data (it stands for LLM summary content, which is
// in summary.language, not in the UI language).
func TestNoCyrillicInSources(t *testing.T) {
	allowed := func(path string) bool {
		slash := filepath.ToSlash(path)
		return strings.HasSuffix(slash, "_test.go") ||
			strings.Contains(slash, "/tui/fake/") ||
			strings.HasSuffix(slash, "/i18n/ru.go")
	}
	n := 0
	for _, dir := range []string{"../tui", "../app", "."} {
		err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() || !strings.HasSuffix(path, ".go") {
				return nil
			}
			n++
			abs, _ := filepath.Abs(path)
			if allowed(abs) {
				return nil
			}
			data, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			for i, line := range strings.Split(string(data), "\n") {
				for _, r := range line {
					if unicode.Is(unicode.Cyrillic, r) {
						t.Errorf("%s:%d: Cyrillic outside the ru catalogue: %s", path, i+1, strings.TrimSpace(line))
						break
					}
				}
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	if n < 20 {
		t.Fatalf("only %d files scanned", n)
	}
}
