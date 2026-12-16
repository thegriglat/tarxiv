package app

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/thegriglat/tarxiv/internal/config"
	"github.com/thegriglat/tarxiv/internal/model"
)

func newEnv(t *testing.T, content string) (*App, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.yml")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	return New(Deps{Config: cfg, ConfigPath: path}), path
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestSaveFeedDefaultConfigKeepsFormatting(t *testing.T) {
	a, path := newEnv(t, string(config.DefaultYAML))
	if err := a.Env.SaveFeed("late-chunk", `abs:"late chunking"`); err != nil {
		t.Fatal(err)
	}
	got := readFile(t, path)
	anchor := "    categories: [cs.LG, stat.ML]\n"
	want := strings.Replace(string(config.DefaultYAML), anchor,
		anchor+"  - name: late-chunk\n    query: 'abs:\"late chunking\"'\n", 1)
	if got != want {
		t.Errorf("config.yml:\n%s\nwant:\n%s", got, want)
	}
	cfg, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if f, ok := cfg.FeedByName("late-chunk"); !ok || f.Query != `abs:"late chunking"` {
		t.Errorf("feed = %+v %v", f, ok)
	}
	if st, _ := os.Stat(path); st.Mode().Perm() != 0o600 {
		t.Errorf("mode = %v", st.Mode())
	}

	// Duplicate: in the file and in memory.
	if err := a.Env.SaveFeed("late-chunk", "x"); !errors.Is(err, ErrFeedExists) {
		t.Errorf("duplicate: %v", err)
	}
	if err := a.Env.SaveFeed("rag", "x"); !errors.Is(err, ErrFeedExists) {
		t.Errorf("duplicate rag: %v", err)
	}
	// New feed is listed.
	if _, ok := a.Store.c.feed("late-chunk"); !ok {
		t.Error("feed not added in memory")
	}
	// Second save goes after the first, quotes escaped.
	if err := a.Env.SaveFeed("true", `ti:"it's"`); err != nil {
		t.Fatal(err)
	}
	cfg, err = config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	names := []string{}
	for _, f := range cfg.Feeds {
		names = append(names, f.Name)
	}
	if strings.Join(names, ",") != "rag,ml,late-chunk,true" {
		t.Errorf("feeds = %v", names)
	}
	if f, _ := cfg.FeedByName("true"); f.Query != `ti:"it's"` {
		t.Errorf("query = %q", f.Query)
	}
}

func TestSaveFeedLayouts(t *testing.T) {
	tests := []struct {
		name, in, want string
	}{
		{
			name: "no feeds key",
			in:   "ui:\n  open_cmd: xdg-open # opener",
			want: "ui:\n  open_cmd: xdg-open # opener\nfeeds:\n" +
				"  - name: rag\n    categories: [cs.CL, cs.IR]\n    query: 'abs:\"retrieval augmented\" OR abs:RAG'\n" +
				"  - name: ml\n    categories: [cs.LG, stat.ML]\n" +
				"  - name: n\n    query: 'cat:cs.CL'\n",
		},
		{
			name: "unindented sequence, comments after",
			in:   "feeds:\n- name: a   # first\n  categories: [cs.CL]\n\n# trailing\nfetch:\n  initial_days: 3\n",
			want: "feeds:\n- name: a   # first\n  categories: [cs.CL]\n- name: n\n  query: 'cat:cs.CL'\n\n# trailing\nfetch:\n  initial_days: 3\n",
		},
		{
			name: "multi-line scalar in last item",
			in:   "feeds:\n    -   name: a\n        query: >-\n          abs:x\n\n          OR abs:y\nui:\n  open_cmd: o\n",
			want: "feeds:\n    -   name: a\n        query: >-\n          abs:x\n\n          OR abs:y\n    -   name: n\n        query: 'cat:cs.CL'\nui:\n  open_cmd: o\n",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			a, path := newEnv(t, tt.in)
			if err := a.Env.SaveFeed("n", "cat:cs.CL"); err != nil {
				t.Fatal(err)
			}
			if got := readFile(t, path); got != tt.want {
				t.Errorf("got:\n%q\nwant:\n%q", got, tt.want)
			}
		})
	}
}

func TestSaveFeedFallbackAndErrors(t *testing.T) {
	// Flow-style and null feeds are re-encoded: still valid, comment kept.
	for _, in := range []string{"# head\nfeeds: [] # none yet\n", "# head\nfeeds:\nui:\n  open_cmd: o\n"} {
		a, path := newEnv(t, in)
		if err := a.Env.SaveFeed("n", "cat:cs.CL"); err != nil {
			t.Fatalf("%q: %v", in, err)
		}
		got := readFile(t, path)
		cfg, err := config.Load(path)
		if err != nil || len(cfg.Feeds) != 1 || !strings.Contains(got, "# head") {
			t.Errorf("%q -> %q (%v)", in, got, err)
		}
	}

	a, path := newEnv(t, string(config.DefaultYAML))
	for _, c := range []struct{ name, query string }{
		{"", "x"}, {"n", ""}, {"bad name", "x"}, {"n", "a\nb"},
	} {
		if err := a.Env.SaveFeed(c.name, c.query); err == nil {
			t.Errorf("SaveFeed(%q, %q) accepted", c.name, c.query)
		}
	}
	if got := readFile(t, path); got != string(config.DefaultYAML) {
		t.Error("failed saves modified config.yml")
	}
}

func TestOpen(t *testing.T) {
	dir := t.TempDir()
	out := filepath.Join(dir, "out")
	script := filepath.Join(dir, "opener.sh")
	if err := os.WriteFile(script, []byte("#!/bin/sh\nprintf '%s|%s' \"$1\" \"$2\" > "+out+"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	a := New(Deps{Config: config.Config{UI: config.UI{OpenCmd: script + " --flag"}}})
	exited := make(chan error, 1)
	a.Env.done = func(_ string, err error) { exited <- err }
	if err := a.Env.Open("https://arxiv.org/abs/2612.11873"); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-exited: // reaped by Wait: no zombie
		if err != nil {
			t.Fatalf("opener: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("opener did not exit")
	}
	if got := readFile(t, out); got != "--flag|https://arxiv.org/abs/2612.11873" {
		t.Errorf("args = %q", got)
	}

	a = New(Deps{Config: config.Config{UI: config.UI{OpenCmd: filepath.Join(dir, "missing")}}})
	if err := a.Env.Open("x"); err == nil {
		t.Error("missing opener: no error")
	}
	if err := a.Env.Open(" "); err == nil {
		t.Error("empty target: no error")
	}
}

func TestSaveFeedNotifiesPipeline(t *testing.T) {
	a, _ := newEnv(t, string(config.DefaultYAML))
	var got []model.Feed
	a.Env.c.deps.FeedAdded = func(f model.Feed) { got = append(got, f) }
	if err := a.Env.SaveFeed("late-chunk", `abs:"late chunking"`); err != nil {
		t.Fatal(err)
	}
	_ = a.Env.SaveFeed("late-chunk", "x") // duplicate: no notification
	if len(got) != 1 || got[0].Name != "late-chunk" || got[0].Query != `abs:"late chunking"` {
		t.Errorf("FeedAdded calls = %+v", got)
	}
}
