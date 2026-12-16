package cli

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/thegriglat/tarxiv/internal/model"
)

func TestParseSince(t *testing.T) {
	for _, tt := range []struct {
		in   string
		want time.Time
		err  bool
	}{
		{in: "3d", want: testNow.Add(-72 * time.Hour)},
		{in: "12h", want: testNow.Add(-12 * time.Hour)},
		{in: "1w", want: testNow.Add(-7 * 24 * time.Hour)},
		{in: "1d12h", want: testNow.Add(-36 * time.Hour)},
		{in: "90m", want: testNow.Add(-90 * time.Minute)},
		{in: "1.5d", want: testNow.Add(-36 * time.Hour)},
		{in: "2026-12-10", want: day(10, 0)},
		{in: "2026-12-10T08:00:00Z", want: day(10, 8)},
		{in: "", err: true},
		{in: "3", err: true},
		{in: "3x", err: true},
		{in: "0d", err: true},
		{in: "yesterday", err: true},
		{in: "2026-13-01", err: true},
	} {
		got, err := ParseSince(tt.in, testNow)
		if (err != nil) != tt.err || !got.Equal(tt.want) {
			t.Errorf("ParseSince(%q) = %v, %v; want %v, err %v", tt.in, got, err, tt.want, tt.err)
		}
	}
}

func TestParseID(t *testing.T) {
	for in, want := range map[string]string{
		"2412.01234":                            "2412.01234",
		"2412.01234v3":                          "2412.01234",
		"arXiv:2412.01234":                      "2412.01234",
		"https://arxiv.org/abs/2412.01234v2":    "2412.01234",
		"https://arxiv.org/pdf/2412.01234v2":    "2412.01234",
		"https://arxiv.org/pdf/2412.01234.pdf":  "2412.01234",
		"https://arxiv.org/html/2412.01234v1/":  "2412.01234",
		"http://arxiv.org/abs/hep-th/9901001v1": "hep-th/9901001",
		" 2412.01234 ":                          "2412.01234",
	} {
		if got, err := ParseID(in); err != nil || got != want {
			t.Errorf("ParseID(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	for _, bad := range []string{"", "hello", "https://example.com/x"} {
		if _, err := ParseID(bad); err == nil {
			t.Errorf("ParseID(%q): no error", bad)
		}
	}
}

func TestList(t *testing.T) {
	te := newTestEnv(t, testConfig)
	te.seedLibrary()
	for _, tt := range []struct {
		name string
		args []string
	}{
		{"list_all", []string{"list", "--header"}},
		// The newest submission day is 2026-12-14 although "now" is 12-16.
		{"list_today", []string{"list", "--today"}},
		{"list_today_new", []string{"list", "--today", "--new"}},
		{"list_feed_sys", []string{"list", "--feed", "sys"}},
		{"list_feeds_union_limit", []string{"list", "--feed", "sys", "--feed", "rag", "--limit", "3"}},
		{"list_tag_feed", []string{"list", "--feed", "evals"}},
		{"list_tag", []string{"list", "--tag", "rag", "--later"}},
		{"list_fav", []string{"list", "--fav"}},
		{"list_since", []string{"list", "--since", "3d", "--new", "--seen"}},
		{"list_since_date", []string{"list", "--since", "2026-12-10"}},
		{"list_format", []string{"list", "--today", "--format", `{{.ID}} {{.Date}} {{join .Tags ","}} {{.Summary.kind}} {{.Summary.level}}`}},
		{"list_level", []string{"list", "--level", "2"}},
		{"list_level_kind", []string{"list", "--level", "3", "--kind", "Method"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			golden(t, tt.name, te.mustRun(tt.args...))
		})
	}

	t.Run("json", func(t *testing.T) {
		out := te.mustRun("list", "--fav", "--json")
		lines := strings.Split(strings.TrimSpace(out), "\n")
		if len(lines) != 1 {
			t.Fatalf("lines = %q", lines)
		}
		var p map[string]any
		if err := json.Unmarshal([]byte(lines[0]), &p); err != nil {
			t.Fatal(err)
		}
		sm, _ := p["summary"].(map[string]any)
		if p["id"] != "2612.00004" || p["favorite"] != true || p["status"] != "later" || sm["kind"] != "benchmark" || sm["level"] != 2.0 ||
			sm["read_if"] == "" || p["pdf_state"] != "ready" || p["date"] != "2026-12-14" {
			t.Errorf("json = %s", lines[0])
		}
	})

	t.Run("colours only on a terminal without NO_COLOR", func(t *testing.T) {
		te.tty = true
		defer func() { te.tty = false; delete(te.vars, "NO_COLOR") }()
		if out := te.mustRun("list", "--fav"); !strings.Contains(out, "\x1b[") || !strings.Contains(out, "★") {
			t.Errorf("no colours on a tty: %q", out)
		}
		te.vars["NO_COLOR"] = "1"
		if out := te.mustRun("list", "--fav"); strings.Contains(out, "\x1b[") {
			t.Errorf("colours with NO_COLOR: %q", out)
		}
	})

	t.Run("errors", func(t *testing.T) {
		for _, args := range [][]string{
			{"list", "--since", "soon"},
			{"list", "--json", "--format", "x"},
			{"list", "--format", "{{.Nope"},
			{"list", "extra"},
			{"list", "--bogus"},
			{"list", "--level", "6"},
			{"list", "--kind", "novel"},
		} {
			if code, _, _ := te.run(args...); code != ExitFatal {
				t.Errorf("%v: exit %d, want 1", args, code)
			}
		}
	})
}

func TestShow(t *testing.T) {
	te := newTestEnv(t, testConfig)
	te.seedLibrary()
	golden(t, "show", te.mustRun("show", "2612.00005", "https://arxiv.org/abs/2612.00003v1"))
	golden(t, "show_abstract_text", te.mustRun("show", "--abstract", "--text", "2612.00005"))
	// A summary made before prompt v2: no topic/kind/level line.
	golden(t, "show_old_summary", te.mustRun("show", "2612.00002"))

	out := te.mustRun("show", "--json", "2612.00004")
	var p PaperJSON
	if err := json.Unmarshal([]byte(out), &p); err != nil {
		t.Fatal(err)
	}
	if p.ID != "2612.00004" || p.Title != "Evaluating\tRAG with\nLLM Judges" || p.Summary["one_liner"] == "" ||
		len(p.Tags) != 2 || p.Summary["prompt_hash"] != "oldhash" {
		t.Errorf("show --json = %+v", p)
	}

	// Every JSON-tagged summary field is shown, in declaration order.
	fields := SummaryFields(testSummary("x", "y"))
	var keys []string
	for _, f := range fields {
		keys = append(keys, f.Key)
	}
	if got := strings.Join(keys, ","); got != "one_liner,topic,kind,level,prerequisites,problem,approach,results,read_if,tags" {
		t.Errorf("summary fields = %s", got)
	}

	t.Run("stdin and partial failure", func(t *testing.T) {
		te.stdin = "# ids\n2612.00002\n\n9999.99999\nnot-an-id\n"
		defer func() { te.stdin = "" }()
		code, out, errOut := te.run("show", "-")
		if code != ExitPartial || !strings.Contains(out, "2612.00002") ||
			!strings.Contains(errOut, "9999.99999: not in the library") || !strings.Contains(errOut, `"not-an-id"`) {
			t.Errorf("exit %d\n%s\n%s", code, out, errOut)
		}
	})
	t.Run("all missing", func(t *testing.T) {
		if code, _, _ := te.run("show", "9999.99999"); code != ExitFatal {
			t.Errorf("exit %d", code)
		}
	})
	t.Run("text not cached", func(t *testing.T) {
		code, _, errOut := te.run("show", "--text", "2612.00001")
		if code != ExitFatal || !strings.Contains(errOut, "--fill-cache") {
			t.Errorf("exit %d: %s", code, errOut)
		}
	})
}

func TestCache(t *testing.T) {
	te := newTestEnv(t, testConfig)
	te.seedLibrary()
	out := te.mustRun("cache")
	golden(t, "cache", strings.ReplaceAll(out, te.paths.CacheDir, "$CACHE"))

	if out2 := te.mustRun("cache", "stat"); out2 != out {
		t.Errorf("cache stat differs from cache:\n%s", out2)
	}

	t.Run("clean without max_age_days deletes no files", func(t *testing.T) {
		code, out, errOut := te.run("cache", "clean")
		if code != 0 || out != "" || !strings.Contains(errOut, "deleted 0 papers") || !strings.Contains(errOut, "max_age_days is 0") {
			t.Errorf("exit %d %q %q", code, out, errOut)
		}
	})
	t.Run("dry run", func(t *testing.T) {
		code, out, errOut := te.run("cache", "clean", "--dry-run", "--older-than", "60d")
		// 2612.00004 is a favourite, 2612.00002's text is new.
		want := te.paths.PDFPath("2612.00005", 1) + "\n" + te.paths.TextPath("2612.00005", 1) + "\n"
		if code != 0 || out != want || !strings.Contains(errOut, "would delete 0 papers outside the configured feeds, 2 files, 2.0 KiB") {
			t.Errorf("exit %d\n%q\nwant %q\n%s", code, out, want, errOut)
		}
		if !fileExists(te.paths.PDFPath("2612.00005", 1)) {
			t.Error("dry run deleted a file")
		}
	})
	t.Run("clean", func(t *testing.T) {
		code, _, errOut := te.run("cache", "clean", "--older-than", "60d")
		if code != 0 || !strings.Contains(errOut, ", 2 files") {
			t.Fatalf("exit %d: %s", code, errOut)
		}
		if fileExists(te.paths.PDFPath("2612.00005", 1)) || !fileExists(te.paths.PDFPath("2612.00004", 1)) {
			t.Error("wrong files deleted")
		}
		st := te.store()
		f, err := st.GetFiles(context.Background(), "2612.00005")
		if err != nil || f.PDFState != model.FileNone || f.TextState != model.FileNone {
			t.Errorf("files = %+v, %v", f, err)
		}
	})
	t.Run("lock held", func(t *testing.T) {
		lock, err := AcquireLock(te.paths.StateDir, "tui")
		if err != nil {
			t.Fatal(err)
		}
		defer lock.Release()
		code, _, errOut := te.run("cache", "clean", "--older-than", "1d")
		if code != ExitFatal || !strings.Contains(errOut, "the tarxiv TUI (pid") || !strings.Contains(errOut, "quit it first") {
			t.Errorf("exit %d: %s", code, errOut)
		}
	})
}

func TestCachePrune(t *testing.T) {
	te := newTestEnv(t, testConfig)
	te.seedLibrary()
	// The rag feed is removed from the config.
	cfg := strings.Replace(testConfig, "  - name: rag\n    categories: [cs.CL, cs.IR]\n    query: 'abs:RAG'\n", "", 1)
	if cfg == testConfig {
		t.Fatal("rag feed not removed")
	}
	if err := os.WriteFile(te.paths.ConfigFile, []byte(cfg), 0o644); err != nil {
		t.Fatal(err)
	}
	squash := func(s string) string { return strings.Join(strings.Fields(s), " ") }
	out := squash(te.mustRun("cache", "stat"))
	for _, want := range []string{"removed feeds 3 (rag)", "kept 1 (favourite or later)", "to clean 2 (2.0 KiB cached;"} {
		if !strings.Contains(out, want) {
			t.Errorf("stat lacks %q:\n%s", want, out)
		}
	}

	t.Run("dry run", func(t *testing.T) {
		code, out, errOut := te.run("cache", "clean", "--dry-run")
		// 2612.00004 is a favourite.
		want := "2612.00005\tLate Chunking for Long-Context Retrieval\n2612.00002\tSparse Retrieval Revisited\n"
		if code != 0 || out != want || !strings.Contains(errOut, "would delete 2 papers outside the configured feeds (1 favourite/later kept), 3 files") ||
			!strings.Contains(errOut, "removed feeds: rag") {
			t.Errorf("exit %d\n%q\nwant %q\n%s", code, out, want, errOut)
		}
	})
	t.Run("not a terminal needs --yes", func(t *testing.T) {
		code, _, errOut := te.run("cache", "clean")
		if code != ExitFatal || !strings.Contains(errOut, "pass --yes") {
			t.Errorf("exit %d: %s", code, errOut)
		}
		if !fileExists(te.paths.PDFPath("2612.00005", 1)) {
			t.Error("deleted without --yes")
		}
	})
	t.Run("terminal answer no", func(t *testing.T) {
		te.tty, te.stdin = true, "n\n"
		defer func() { te.tty, te.stdin = false, "" }()
		code, _, errOut := te.run("cache", "clean")
		if code != ExitFatal || !strings.Contains(errOut, "delete 2 papers with their summaries? [y/N]") {
			t.Errorf("exit %d: %s", code, errOut)
		}
	})
	t.Run("clean", func(t *testing.T) {
		code, _, errOut := te.run("cache", "clean", "--yes")
		if code != 0 || !strings.Contains(errOut, "deleted 2 papers") {
			t.Fatalf("exit %d: %s", code, errOut)
		}
		if fileExists(te.paths.PDFPath("2612.00005", 1)) || fileExists(te.paths.TextPath("2612.00002", 1)) ||
			!fileExists(te.paths.PDFPath("2612.00004", 1)) {
			t.Error("wrong files deleted")
		}
		st := te.store()
		ctx := context.Background()
		for id, want := range map[string]bool{"2612.00005": false, "2612.00002": false, "2612.00004": true, "2612.00003": true} {
			if _, err := st.GetPaper(ctx, id); (err == nil) != want {
				t.Errorf("%s present = %v", id, err == nil)
			}
		}
		out := squash(te.mustRun("cache", "stat"))
		if strings.Contains(out, "removed feeds") || !strings.Contains(out, "added by id 1") {
			t.Errorf("stat after clean:\n%s", out)
		}
	})
}

func TestMark(t *testing.T) {
	te := newTestEnv(t, testConfig)
	te.seedLibrary()
	te.mustRun("mark", "seen", "2612.00005", "https://arxiv.org/abs/2612.00002v1")
	te.stdin = "2612.00001\n"
	te.mustRun("mark", "fav", "-")
	te.stdin = ""
	te.mustRun("mark", "unfav", "2612.00004")
	if got := te.mustRun("list", "--seen"); !strings.Contains(got, "2612.00005") || !strings.Contains(got, "2612.00002") {
		t.Errorf("seen:\n%s", got)
	}
	if got := te.mustRun("list", "--fav", "--format", "{{.ID}}"); got != "2612.00001\n" {
		t.Errorf("fav = %q", got)
	}
	for _, tt := range []struct {
		args []string
		code int
	}{
		{[]string{"mark", "read", "2612.00001"}, ExitFatal},
		{[]string{"mark", "seen"}, ExitFatal},
		{[]string{"mark", "seen", "9999.99999"}, ExitFatal},
		{[]string{"mark", "seen", "9999.99999", "2612.00001"}, ExitPartial},
	} {
		if code, _, _ := te.run(tt.args...); code != tt.code {
			t.Errorf("%v: exit %d, want %d", tt.args, code, tt.code)
		}
	}
}

func TestAdd(t *testing.T) {
	te := newTestEnv(t, testConfig)
	te.seedLibrary()
	te.arxiv.papers = []model.Paper{paper("2612.00010", day(15, 1), "New One"), paper("2612.00011", day(15, 2), "New Two")}
	te.stdin = "https://arxiv.org/abs/2612.00010v1\n2612.00005\n"
	code, out, errOut := te.run("add", "-")
	if code != 0 || out != "2612.00010\n" || !strings.Contains(errOut, "2612.00005: already in the library") {
		t.Errorf("exit %d %q %q", code, out, errOut)
	}
	te.stdin = ""
	code, out, errOut = te.run("add", "2612.00011", "2612.00099")
	if code != ExitPartial || out != "2612.00011\n" || !strings.Contains(errOut, "2612.00099: not found on arXiv") {
		t.Errorf("exit %d %q %q", code, out, errOut)
	}
	st := te.store()
	j, err := st.PaperJob(context.Background(), "2612.00011", model.StageDownload)
	if err != nil || j.State != model.JobPending {
		t.Errorf("job = %+v, %v", j, err)
	}
}

func TestResummarize(t *testing.T) {
	te := newTestEnv(t, testConfig)
	te.seedLibrary()
	ctx := context.Background()
	state := func(id string) model.JobState {
		st := te.store()
		j, err := st.PaperJob(ctx, id, model.StageSummarize)
		_ = st.Close()
		if err != nil {
			return ""
		}
		return j.State
	}
	code, _, errOut := te.run("resummarize", "2612.00004")
	if code != 0 || state("2612.00004") != model.JobPending || !strings.Contains(errOut, "1 of them have no cached text") {
		t.Errorf("ids: exit %d %s", code, errOut)
	}
	// All summaries were made with another prompt hash: --stale takes all three.
	if _, _, errOut := te.run("resummarize", "--stale"); !strings.Contains(errOut, "queued 3 papers") {
		t.Errorf("stale: %s", errOut)
	}
	if _, _, errOut := te.run("resummarize", "--all"); !strings.Contains(errOut, "queued 3 papers") {
		t.Errorf("all: %s", errOut)
	}
	for _, args := range [][]string{{"resummarize"}, {"resummarize", "--all", "--stale"}, {"resummarize", "--all", "2612.00004"}} {
		if code, _, _ := te.run(args...); code != ExitFatal {
			t.Errorf("%v: exit %d", args, code)
		}
	}
}

func TestAsk(t *testing.T) {
	te := newTestEnv(t, testConfig)
	te.seedLibrary()
	out := te.mustRun("ask", "late chunking")
	if !strings.HasPrefix(out, "Late chunking is described in [1].\n\n[1]\t2612.00005\tLate Chunking") {
		t.Errorf("ask:\n%s", out)
	}
	out = te.mustRun("ask", "--no-answer", "-k", "1", "chunking")
	if out != "[1]\t2612.00005\tLate Chunking for Long-Context Retrieval\n" {
		t.Errorf("--no-answer: %q", out)
	}
	var res askOutput
	if err := json.Unmarshal([]byte(te.mustRun("ask", "--json", "late chunking")), &res); err != nil {
		t.Fatal(err)
	}
	if res.Answer != "Late chunking is described in [1]." || len(res.Results) == 0 || res.Results[0].ID != "2612.00005" || res.FTSOnly {
		t.Errorf("--json = %+v", res)
	}

	te.llm.down = true
	code, out, errOut := te.run("ask", "late chunking")
	if code != 0 || !strings.Contains(errOut, "full-text search only") || !strings.HasPrefix(out, "[1]\t2612.00005") {
		t.Errorf("offline: exit %d\n%s\n%s", code, out, errOut)
	}
}

func TestRootTUI(t *testing.T) {
	te := newTestEnv(t, "")
	if out := te.mustRun("--version"); out != "tarxiv test\n" {
		t.Errorf("--version = %q", out)
	}
	// --init is tarxiv init; Ollama is unreachable here, so it exits 1
	// after creating the config and the database.
	_, out, _ := te.run("--init")
	if !strings.Contains(out, "config.yml (created)") || !strings.Contains(out, "sqlite-vec v") {
		t.Errorf("--init = %q", out)
	}
	if _, out, _ := te.run("--init"); strings.Contains(out, "created") || !strings.Contains(out, "✓ database") {
		t.Errorf("second --init = %q", out)
	}
	te.mustRun()
	if te.uiRuns != 1 {
		t.Errorf("UI ran %d times", te.uiRuns)
	}
	custom := filepath.Join(t.TempDir(), "custom.yml")
	if err := os.WriteFile(custom, []byte("fetch:\n  initial_days: 0\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if code, _, errOut := te.run("--config", custom); code != ExitFatal || !strings.Contains(errOut, "fetch.initial_days") {
		t.Errorf("invalid config: exit %d %s", code, errOut)
	}
	if code, _, errOut := te.run("x"); code != ExitFatal || !strings.Contains(errOut, `unknown command "x"`) {
		t.Errorf("extra args: exit %d %s", code, errOut)
	}
	if code, _, _ := te.run("--nope"); code != ExitFatal {
		t.Errorf("bad flag: exit %d", code)
	}
	for _, p := range []string{"config/tarxiv/config.yml", "data/tarxiv/tarxiv.db", "cache/tarxiv/pdf", "state/tarxiv/tarxiv.log"} {
		if _, err := os.Stat(filepath.Join(te.home, p)); err != nil {
			t.Errorf("%s: %v", p, err)
		}
	}
	if out := te.mustRun("completion", "bash"); !strings.Contains(out, "tarxiv") {
		t.Error("no bash completion")
	}
}

func TestWithBaseModel(t *testing.T) {
	mf := "# c\nFROM gemma4:12b\nSYSTEM x"
	if got := withBaseModel(mf, "qwen3:8b"); got != "# c\nFROM qwen3:8b\nSYSTEM x" {
		t.Errorf("%q", got)
	}
	if got := withBaseModel(mf, ""); got != mf {
		t.Errorf("%q", got)
	}
}
