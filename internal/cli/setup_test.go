package cli

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/thegriglat/tarxiv/internal/llm"
	ollamamf "github.com/thegriglat/tarxiv/ollama"
)

// fakeOllama is an HTTP server with /api/version, /api/show, /api/pull and
// /api/create over an in-memory model list (name → LICENSE).
type fakeOllama struct {
	mu      sync.Mutex
	models  map[string]string
	pulled  []string
	created []string
}

func newFakeOllama(t *testing.T, models ...string) (*fakeOllama, string) {
	f := &fakeOllama{models: map[string]string{}}
	for _, m := range models {
		f.models[m] = ""
	}
	srv := httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(srv.Close)
	return f, srv.URL
}

func (f *fakeOllama) serve(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var req struct {
		Model   string   `json:"model"`
		License []string `json:"license"`
	}
	if r.Method == http.MethodPost {
		_ = json.NewDecoder(r.Body).Decode(&req)
	}
	name := req.Model
	if !strings.Contains(name, ":") && !strings.HasPrefix(name, "tarxiv") {
		name += ":latest"
	}
	enc := json.NewEncoder(w)
	switch r.URL.Path {
	case "/api/version":
		_ = enc.Encode(map[string]string{"version": "0.40.12"})
	case "/api/show":
		lic, ok := f.models[name]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			_ = enc.Encode(map[string]string{"error": fmt.Sprintf("model '%s' not found", req.Model)})
			return
		}
		_ = enc.Encode(map[string]string{"license": lic, "modelfile": "FROM x"})
	case "/api/pull":
		for _, st := range []map[string]any{
			{"status": "pulling manifest"},
			{"status": "pulling abc", "total": 1000, "completed": 500},
			{"status": "pulling abc", "total": 1000, "completed": 1000},
			{"status": "success"},
		} {
			_ = enc.Encode(st)
		}
		f.models[name] = ""
		f.pulled = append(f.pulled, req.Model)
	case "/api/create":
		_ = enc.Encode(map[string]any{"status": "creating"})
		_ = enc.Encode(map[string]any{"status": "success"})
		f.models[name] = strings.Join(req.License, "\n")
		f.created = append(f.created, req.Model)
	default:
		http.NotFound(w, r)
	}
}

func setupConfig(url string) string {
	return fmt.Sprintf("feeds:\n  - name: rag\n    categories: [cs.CL]\nollama:\n  url: %s\n  base_model: gemma4:12b\n", url)
}

// normalize replaces run-specific values for golden files.
func normalize(te *testEnv, url, s string) string {
	return strings.NewReplacer(te.home, "$HOME", url, "$OLLAMA").Replace(s)
}

func TestInit(t *testing.T) {
	ollama, url := newFakeOllama(t, "gemma4:12b")
	te := newTestEnv(t, "")
	te.llm = nil
	// --from: a config with the fake server; the embed model must be pulled.
	src := filepath.Join(t.TempDir(), "example.yml")
	if err := os.WriteFile(src, []byte(setupConfig(url)), 0o644); err != nil {
		t.Fatal(err)
	}

	// Not interactive and no --yes: no pull, the fix is printed, exit 1.
	code, out, _ := te.run("init", "--from", src)
	if code != ExitFatal || len(ollama.pulled) != 0 {
		t.Fatalf("exit %d, pulled %v\n%s", code, ollama.pulled, out)
	}
	golden(t, "init_missing_model", strings.ReplaceAll(normalize(te, url, out), src, "$SRC"))

	// --from over an existing config needs --force.
	if code, out, _ := te.run("init", "--from", src); code != ExitFatal || !strings.Contains(out, "--force") {
		t.Errorf("exit %d: %s", code, out)
	}

	code, out, errOut := te.run("init", "--yes")
	if code != 0 || len(ollama.pulled) != 1 || ollama.pulled[0] != "bge-m3" {
		t.Fatalf("exit %d, pulled %v\n%s\n%s", code, ollama.pulled, out, errOut)
	}
	golden(t, "init_ready", normalize(te, url, out))
	if !strings.Contains(errOut, "pull bge-m3: pulling abc") {
		t.Errorf("no pull progress: %q", errOut)
	}
	if len(ollama.created) != 2 {
		t.Errorf("created %v", ollama.created)
	}

	// Again: everything up to date, nothing created; --rebuild-models forces.
	_, out, _ = te.run("init")
	if len(ollama.created) != 2 || !strings.Contains(out, "tarxiv-summarizer (up to date)") {
		t.Errorf("second init created %v\n%s", ollama.created, out)
	}
	te.mustRun("init", "--rebuild-models", "--no-pull")
	if len(ollama.created) != 4 {
		t.Errorf("--rebuild-models created %v", ollama.created)
	}
	// The root --init flag is the same command.
	if out := te.mustRun("--init"); !strings.Contains(out, "Ready.") {
		t.Errorf("--init: %s", out)
	}

	t.Run("interactive prompt", func(t *testing.T) {
		ollama, url := newFakeOllama(t, "gemma4:12b")
		te := newTestEnv(t, setupConfig(url))
		te.llm, te.tty, te.stdin = nil, true, "n\n"
		code, _, errOut := te.run("init")
		if code != ExitFatal || !strings.Contains(errOut, "pull bge-m3 (~1.2 GB)? [Y/n]") || len(ollama.pulled) != 0 {
			t.Errorf("answer n: exit %d %q %v", code, errOut, ollama.pulled)
		}
		te.stdin = "\n"
		if code, _, _ := te.run("init"); code != 0 || len(ollama.pulled) != 1 {
			t.Errorf("answer default: exit %d %v", code, ollama.pulled)
		}
	})
}

func TestInitAndDoctorProblems(t *testing.T) {
	te := newTestEnv(t, setupConfig("http://127.0.0.1:1"))
	te.llm = nil
	te.tools = map[string]string{"dnf": "/usr/bin/dnf"} // no pdftotext, no opener
	code, out, _ := te.run("init")
	if code != ExitFatal {
		t.Errorf("exit %d", code)
	}
	golden(t, "init_offline", normalize(te, "http://127.0.0.1:1", out))
	code, out, _ = te.run("doctor")
	if code != ExitFatal {
		t.Errorf("doctor exit %d", code)
	}
	golden(t, "doctor_offline", normalize(te, "http://127.0.0.1:1", out))

	t.Run("no config", func(t *testing.T) {
		te := newTestEnv(t, "")
		code, out, _ := te.run("doctor")
		if code != ExitFatal || !strings.Contains(out, "fix: tarxiv init") {
			t.Errorf("exit %d: %s", code, out)
		}
		if fileExists(te.paths.ConfigFile) {
			t.Error("doctor wrote a config")
		}
	})
}

func TestDoctor(t *testing.T) {
	_, url := newFakeOllama(t, "gemma4:12b", "bge-m3:latest")
	te := newTestEnv(t, setupConfig(url))
	te.llm = nil
	te.seedLibrary()
	te.mustRun("init")

	// The summarizer Modelfile changed since: outdated is a warning.
	ollama2, url2 := newFakeOllama(t, "gemma4:12b", "bge-m3:latest")
	ollama2.models["tarxiv-summarizer"] = "tarxiv-hash: 0123456789abcdef"
	ollama2.models["tarxiv-ask"] = "tarxiv-hash: " + llm.ModelfileHash(withBaseModel(ollamamf.Ask, "gemma4:12b"))
	if err := os.WriteFile(te.paths.ConfigFile, []byte(setupConfig(url2)), 0o644); err != nil {
		t.Fatal(err)
	}
	code, out, _ := te.run("doctor")
	if code != 0 {
		t.Errorf("exit %d\n%s", code, out)
	}
	golden(t, "doctor", normalize(te, url2, out))

	code, out, _ = te.run("doctor", "--json")
	var r doctorReport
	if err := json.Unmarshal([]byte(out), &r); err != nil || code != 0 {
		t.Fatalf("exit %d: %v\n%s", code, err, out)
	}
	if !r.OK || r.Library == nil || r.Library.Papers != 5 || r.Library.Summarized != 3 || r.Library.Jobs["download"]["failed"] != 1 {
		t.Errorf("json = %+v %+v", r, r.Library)
	}
	var warn int
	for _, ch := range r.Checks {
		if ch.Status == statusWarn {
			warn++
		}
	}
	if warn != 1 {
		t.Errorf("warnings = %d: %+v", warn, r.Checks)
	}
	if len(ollama2.created) != 0 || len(ollama2.pulled) != 0 {
		t.Errorf("doctor changed models: %v %v", ollama2.created, ollama2.pulled)
	}
}
