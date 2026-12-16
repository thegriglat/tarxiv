package config

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestDefaultYAMLMatchesDefault(t *testing.T) {
	cfg, err := Parse(bytes.NewReader(DefaultYAML))
	if err != nil {
		t.Fatalf("parse default.yml: %v", err)
	}
	if !reflect.DeepEqual(cfg, Default()) {
		t.Errorf("default.yml and Default() differ:\nyaml: %+v\ngo:   %+v", cfg, Default())
	}
}

func TestParse(t *testing.T) {
	tests := []struct {
		name    string
		yaml    string
		wantErr []string // substrings; nil = expect success
		check   func(t *testing.T, c Config)
	}{
		{name: "empty uses defaults", yaml: "", check: func(t *testing.T, c Config) {
			if c.Fetch.InitialDays != 3 || !c.RAG.Answer || len(c.Feeds) != 2 {
				t.Errorf("defaults not applied: %+v", c)
			}
		}},
		{name: "partial override keeps other defaults", yaml: "fetch:\n  initial_days: 7\nrag:\n  answer: false\n",
			check: func(t *testing.T, c Config) {
				if c.Fetch.InitialDays != 7 || c.Fetch.MaxResultsPerFeed != 200 || c.RAG.Answer {
					t.Errorf("got %+v %+v", c.Fetch, c.RAG)
				}
			}},
		{name: "feeds replace defaults", yaml: "feeds:\n  - name: moe\n    tag: mixture-of-experts\n",
			check: func(t *testing.T, c Config) {
				if len(c.Feeds) != 1 || c.Feeds[0].Tag != "mixture-of-experts" {
					t.Errorf("feeds = %+v", c.Feeds)
				}
			}},
		{name: "unknown key", yaml: "fetch:\n  initial_dayz: 1\n", wantErr: []string{"initial_dayz"}},
		{name: "bad yaml", yaml: "feeds: [", wantErr: []string{"parse config"}},
		{name: "duplicate feed", yaml: "feeds:\n  - {name: a, categories: [cs.CL]}\n  - {name: a, categories: [cs.IR]}\n",
			wantErr: []string{`feeds[1].name: duplicate feed "a"`}},
		{name: "tag and categories", yaml: "feeds:\n  - {name: a, categories: [cs.CL], tag: rag}\n",
			wantErr: []string{"feeds[0]: set either tag"}},
		{name: "empty feed", yaml: "feeds:\n  - {name: a}\n", wantErr: []string{"feeds[0]: set categories"}},
		{name: "bad category and tag", yaml: "feeds:\n  - {name: a, categories: [CS CL]}\n  - {name: b, tag: Not_Kebab}\n",
			wantErr: []string{"feeds[0].categories[0]", "feeds[1].tag"}},
		{name: "numeric limits", yaml: "fetch: {initial_days: 0, max_results_per_feed: 5000}\npipeline: {download_workers: 3, embed_batch: 0}\nrag: {top_k: 0}\ncache: {max_age_days: -1}\n",
			wantErr: []string{"fetch.initial_days", "fetch.max_results_per_feed", "pipeline.download_workers", "pipeline.embed_batch", "rag.top_k", "cache.max_age_days"}},
		{name: "ollama", yaml: "ollama: {url: 'localhost:11434', embed_model: '', input_token_budget: 10}\n",
			wantErr: []string{"ollama.url", "ollama.embed_model: required", "ollama.input_token_budget"}},
		{name: "ui language ru", yaml: "ui: {language: ru}\nsummary: {language: en}\n", check: func(t *testing.T, c Config) {
			if c.UI.Language != "ru" || c.Summary.Language != "en" {
				t.Errorf("ui.language %q, summary.language %q", c.UI.Language, c.Summary.Language)
			}
		}},
		{name: "ui language default en", yaml: "summary: {language: ru}\n", check: func(t *testing.T, c Config) {
			if c.UI.Language != "en" {
				t.Errorf("ui.language = %q, want en", c.UI.Language)
			}
		}},
		{name: "ui language unknown", yaml: "ui: {language: de}\n",
			wantErr: []string{`ui.language: "de" is not a supported UI language; use one of: en, ru`}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg, err := Parse(strings.NewReader(tt.yaml))
			if tt.wantErr == nil {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				if tt.check != nil {
					tt.check(t, cfg)
				}
				return
			}
			if err == nil {
				t.Fatal("expected error")
			}
			for _, w := range tt.wantErr {
				if !strings.Contains(err.Error(), w) {
					t.Errorf("error %q does not contain %q", err, w)
				}
			}
		})
	}
}

func TestWriteDefaultAndLoad(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sub", "config.yml")
	if _, err := Load(path); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("Load missing: want ErrNotExist, got %v", err)
	}
	created, err := WriteDefault(path)
	if err != nil || !created {
		t.Fatalf("WriteDefault = %v, %v", created, err)
	}
	if err := os.WriteFile(path, []byte("fetch:\n  initial_days: 5\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	created, err = WriteDefault(path)
	if err != nil || created {
		t.Fatalf("second WriteDefault must not overwrite: %v, %v", created, err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Fetch.InitialDays != 5 {
		t.Errorf("initial_days = %d", cfg.Fetch.InitialDays)
	}
}

func TestResolvePaths(t *testing.T) {
	env := func(m map[string]string) func(string) string {
		return func(k string) string { return m[k] }
	}
	tests := []struct {
		name    string
		env     map[string]string
		home    string
		want    Paths
		wantErr bool
	}{
		{name: "defaults", env: nil, home: "/home/u", want: Paths{
			ConfigFile: "/home/u/.config/tarxiv/config.yml",
			DataDir:    "/home/u/.local/share/tarxiv",
			DB:         "/home/u/.local/share/tarxiv/tarxiv.db",
			CacheDir:   "/home/u/.cache/tarxiv",
			PDFDir:     "/home/u/.cache/tarxiv/pdf",
			TextDir:    "/home/u/.cache/tarxiv/text",
			StateDir:   "/home/u/.local/state/tarxiv",
			LogFile:    "/home/u/.local/state/tarxiv/tarxiv.log",
		}},
		{name: "xdg env", home: "/home/u", env: map[string]string{
			"XDG_CONFIG_HOME": "/c", "XDG_DATA_HOME": "/d", "XDG_CACHE_HOME": "/k", "XDG_STATE_HOME": "relative/ignored",
		}, want: Paths{
			ConfigFile: "/c/tarxiv/config.yml",
			DataDir:    "/d/tarxiv",
			DB:         "/d/tarxiv/tarxiv.db",
			CacheDir:   "/k/tarxiv",
			PDFDir:     "/k/tarxiv/pdf",
			TextDir:    "/k/tarxiv/text",
			StateDir:   "/home/u/.local/state/tarxiv",
			LogFile:    "/home/u/.local/state/tarxiv/tarxiv.log",
		}},
		{name: "no home", env: map[string]string{"XDG_CONFIG_HOME": "/c"}, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := ResolvePaths(env(tt.env), tt.home)
			if (err != nil) != tt.wantErr {
				t.Fatalf("err = %v", err)
			}
			if !tt.wantErr && got != tt.want {
				t.Errorf("got  %+v\nwant %+v", got, tt.want)
			}
		})
	}
}

func TestCachePaths(t *testing.T) {
	p := Paths{PDFDir: "/p", TextDir: "/t"}
	if got := p.PDFPath("2412.01234", 2); got != "/p/2412.01234v2.pdf" {
		t.Errorf("PDFPath = %s", got)
	}
	if got := p.TextPath("hep-th/9901001", 1); got != "/t/hep-th_9901001v1.txt" {
		t.Errorf("TextPath = %s", got)
	}
}

func TestEnsureDirs(t *testing.T) {
	root := t.TempDir()
	p, err := ResolvePaths(func(string) string { return "" }, root)
	if err != nil {
		t.Fatal(err)
	}
	if err := p.EnsureDirs(); err != nil {
		t.Fatal(err)
	}
	for _, d := range []string{p.DataDir, p.PDFDir, p.TextDir, p.StateDir, filepath.Dir(p.ConfigFile)} {
		if st, err := os.Stat(d); err != nil || !st.IsDir() {
			t.Errorf("%s not created: %v", d, err)
		}
	}
}

func TestRefreshIntervalAndSplit(t *testing.T) {
	for _, tc := range []struct {
		yml   string
		want  *time.Duration
		split *bool
	}{
		{"fetch:\n  refresh_interval: 30m\nui:\n  split: false\n", ptr(30 * time.Minute), ptr(false)},
		{"fetch:\n  refresh_interval: 0s\n", ptr(time.Duration(0)), ptr(true)},
		{"fetch:\n  initial_days: 2\n", ptr(time.Hour), ptr(true)},
	} {
		c, err := Parse(strings.NewReader(tc.yml))
		if err != nil {
			t.Fatalf("%q: %v", tc.yml, err)
		}
		if c.Fetch.RefreshInterval == nil || *c.Fetch.RefreshInterval != *tc.want {
			t.Errorf("%q: refresh_interval = %v, want %v", tc.yml, c.Fetch.RefreshInterval, *tc.want)
		}
		if c.UI.Split == nil || *c.UI.Split != *tc.split {
			t.Errorf("%q: split = %v, want %v", tc.yml, c.UI.Split, *tc.split)
		}
	}
}

func TestOpenCommand(t *testing.T) {
	tests := []struct {
		goos, cfg string
		want      []string
	}{
		{"linux", "", []string{"xdg-open"}},
		{"freebsd", "", []string{"xdg-open"}},
		{"openbsd", "  ", []string{"xdg-open"}},
		{"darwin", "", []string{"open"}},
		{"windows", "", []string{"cmd", "/c", "start", ""}},
		{"linux", "firefox --new-tab", []string{"firefox", "--new-tab"}},
		{"darwin", "open -a Preview", []string{"open", "-a", "Preview"}},
	}
	for _, tt := range tests {
		if got := OpenCommand(tt.goos, tt.cfg); !reflect.DeepEqual(got, tt.want) {
			t.Errorf("OpenCommand(%q, %q) = %q, want %q", tt.goos, tt.cfg, got, tt.want)
		}
	}
	if Default().UI.OpenCmd != "" {
		t.Error("the default ui.open_cmd must be empty (OS default)")
	}
}
