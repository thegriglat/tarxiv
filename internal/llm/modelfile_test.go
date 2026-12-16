package llm

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestParseModelfile(t *testing.T) {
	mf, err := ParseModelfile(testModelfile)
	if err != nil {
		t.Fatal(err)
	}
	want := Modelfile{
		From:       "gemma4:12b",
		System:     "You are a helper.\n\nRules:\n- be \"brief\".",
		License:    []string{"MIT"},
		Parameters: map[string]any{"num_ctx": int64(16384), "temperature": 0.2, "stop": []string{"<end>", "<eos>"}},
	}
	if !reflect.DeepEqual(mf, want) {
		t.Errorf("got  %#v\nwant %#v", mf, want)
	}
}

func TestParseModelfileForms(t *testing.T) {
	src := "from base\r\nTEMPLATE \"\"\"{{ .Prompt }}\"\"\"\nSYSTEM one line\nMESSAGE user \"hi\"\nMESSAGE assistant hello there\nSYSTEM \"\"\"\nmulti\n\"\"\"\n"
	mf, err := ParseModelfile(src)
	if err != nil {
		t.Fatal(err)
	}
	if mf.From != "base" || mf.Template != "{{ .Prompt }}" || mf.System != "\nmulti\n" ||
		!reflect.DeepEqual(mf.Messages, []Message{{"user", "hi"}, {"assistant", "hello there"}}) {
		t.Errorf("got %#v", mf)
	}
}

func TestParseModelfileErrors(t *testing.T) {
	for _, src := range []string{
		"SYSTEM hi",                   // no FROM
		"FROM x\nSYSTEM \"\"\"open",   // unterminated
		"FROM x\nADAPTER ./lora.gguf", // unsupported
		"FROM x\nPARAMETER num_ctx",   // no value
		"FROM x\nMESSAGE user",        // no content
	} {
		if _, err := ParseModelfile(src); err == nil {
			t.Errorf("%q: want error", src)
		}
	}
}

// The real embedded Modelfiles must parse.
func TestParseRepoModelfiles(t *testing.T) {
	paths, _ := filepath.Glob(filepath.Join("..", "..", "ollama", "*.Modelfile"))
	for _, p := range paths {
		b, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		mf, err := ParseModelfile(string(b))
		if err != nil {
			t.Errorf("%s: %v", p, err)
			continue
		}
		if mf.From == "" || mf.System == "" || len(mf.Parameters) == 0 || strings.Contains(mf.System, `"""`) {
			t.Errorf("%s: parsed %#v", p, mf)
		}
	}
}

func TestModelfileHash(t *testing.T) {
	a := ModelfileHash("FROM x\nSYSTEM hi\n")
	if len(a) != 32 {
		t.Errorf("len %d", len(a))
	}
	if b := ModelfileHash("FROM x  \r\nSYSTEM hi"); b != a {
		t.Error("hash must ignore line endings and trailing whitespace")
	}
	if c := ModelfileHash("FROM x\nSYSTEM hello\n"); c == a {
		t.Error("hash must change with content")
	}
	if h := findHash("Apache\n\ntarxiv-hash: " + a); h != a {
		t.Errorf("findHash %q", h)
	}
	if h := findHash("MIT", "LICENSE \"\"\"tarxiv-hash: "+a+"\"\"\""); h != a {
		t.Errorf("findHash in modelfile %q", h)
	}
	if h := findHash("MIT", ""); h != "" {
		t.Errorf("findHash %q", h)
	}
}
