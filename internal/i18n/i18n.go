// Package i18n is the message catalogue of the user interface (config
// ui.language). Every user-visible TUI string lives here, keyed by a Key
// constant (keys.go), with one table per language (en.go, ru.go).
//
// Plural entries (keys starting with "n.") hold the word forms separated by
// "|": two forms in English (one|other), three in Russian (one|few|many).
// Format entries are fmt patterns; every language must use the same verbs in
// the same order (the tests check it).
//
// The language of LLM summaries (summary.language) is independent of the UI
// language and is not handled here.
package i18n

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

// Lang is a UI language code.
type Lang string

// Supported languages.
const (
	EN Lang = "en"
	RU Lang = "ru"
)

// Default is the UI language when none is configured.
const Default = EN

// Key identifies a message.
type Key string

// Languages lists the supported languages.
func Languages() []Lang { return []Lang{EN, RU} }

// Parse validates a language code. The empty string is the default.
func Parse(s string) (Lang, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return Default, nil
	}
	for _, l := range Languages() {
		if string(l) == s {
			return l, nil
		}
	}
	names := make([]string, 0, len(Languages()))
	for _, l := range Languages() {
		names = append(names, string(l))
	}
	return "", fmt.Errorf("unsupported language %q (supported: %s)", s, strings.Join(names, ", "))
}

var tables = map[Lang]map[Key]string{EN: en, RU: ru}

// Catalog resolves keys for one language.
type Catalog struct {
	lang Lang
	m    map[Key]string
}

// For returns the catalogue of l; an unknown language falls back to English.
func For(l Lang) *Catalog {
	m, ok := tables[l]
	if !ok {
		l, m = EN, en
	}
	return &Catalog{lang: l, m: m}
}

// Lang returns the catalogue language.
func (c *Catalog) Lang() Lang { return c.lang }

// T returns the message k. A key missing from the language falls back to
// English, then to the key itself (the tests keep every table complete).
func (c *Catalog) T(k Key) string {
	if s, ok := c.m[k]; ok {
		return s
	}
	if s, ok := en[k]; ok {
		return s
	}
	return string(k)
}

// F formats the message pattern k with args.
func (c *Catalog) F(k Key, args ...any) string {
	return fmt.Sprintf(c.T(k), args...)
}

// N returns the word form of the plural entry k for the count n.
func (c *Catalog) N(k Key, n int) string {
	forms := strings.Split(c.T(k), "|")
	i := pluralIndex(c.lang, n)
	if i >= len(forms) {
		i = len(forms) - 1
	}
	return forms[i]
}

// pluralIndex picks the plural form: English one/other; Russian one
// (1, 21, 101), few (2–4, 22–24) and many (0, 5–20, 25–30, 111).
func pluralIndex(l Lang, n int) int {
	if n < 0 {
		n = -n
	}
	if l != RU {
		if n == 1 {
			return 0
		}
		return 1
	}
	n %= 100
	if n >= 11 && n <= 14 {
		return 2
	}
	switch n % 10 {
	case 1:
		return 0
	case 2, 3, 4:
		return 1
	}
	return 2
}

// PluralForms is the number of word forms a plural entry has in l.
func PluralForms(l Lang) int {
	if l == RU {
		return 3
	}
	return 2
}

var weekdayKeys = [...]Key{DaySun, DayMon, DayTue, DayWed, DayThu, DayFri, DaySat}

var monthKeys = [...]Key{MonJan, MonFeb, MonMar, MonApr, MonMay, MonJun, MonJul, MonAug, MonSep, MonOct, MonNov, MonDec}

// Weekday returns the short weekday name ("Wed").
func (c *Catalog) Weekday(d time.Weekday) string { return c.T(weekdayKeys[d]) }

// Month returns the short month name ("Dec").
func (c *Catalog) Month(m time.Month) string { return c.T(monthKeys[m-1]) }

// ShortDay formats a date as "16 Dec" (UTC).
func (c *Catalog) ShortDay(t time.Time) string {
	t = t.UTC()
	return strconv.Itoa(t.Day()) + " " + c.Month(t.Month())
}

// DayLabel formats a day separator label: "Wed 16 Dec" (UTC).
func (c *Catalog) DayLabel(t time.Time) string {
	return c.Weekday(t.UTC().Weekday()) + " " + c.ShortDay(t)
}

// Thousands formats 2381 as "2,381" (en) or "2 381" (ru).
func (c *Catalog) Thousands(n int) string {
	s := strconv.Itoa(n)
	neg := strings.HasPrefix(s, "-")
	s = strings.TrimPrefix(s, "-")
	if len(s) <= 3 {
		if neg {
			return "-" + s
		}
		return s
	}
	sep := c.T(NumThousandsSep)
	var b strings.Builder
	if neg {
		b.WriteByte('-')
	}
	pre := len(s) % 3
	if pre > 0 {
		b.WriteString(s[:pre])
	}
	for i := pre; i < len(s); i += 3 {
		if i > 0 {
			b.WriteString(sep)
		}
		b.WriteString(s[i : i+3])
	}
	return b.String()
}
