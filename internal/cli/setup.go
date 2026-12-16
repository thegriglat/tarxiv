package cli

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"

	"github.com/spf13/cobra"

	"github.com/thegriglat/tarxiv/internal/config"
	"github.com/thegriglat/tarxiv/internal/llm"
	"github.com/thegriglat/tarxiv/internal/model"
	"github.com/thegriglat/tarxiv/internal/store"
)

// Check statuses.
const (
	statusOK   = "ok"
	statusWarn = "warn" // works, but something optional is missing or outdated
	statusFail = "fail" // essential: tarxiv cannot work until fixed
)

// Check is one line of tarxiv init / tarxiv doctor.
type Check struct {
	Name   string `json:"name"`
	Status string `json:"status"`
	Detail string `json:"detail"`
	Fix    string `json:"fix,omitempty"` // exact command or action
}

// setupClient is llm.HTTPClient's setup surface.
type setupClient interface {
	llm.Client
	Version(ctx context.Context) (string, error)
	Pull(ctx context.Context, name string, onProgress func(llm.PullProgress)) error
	RecreateModel(ctx context.Context, name, modelfile string, onProgress func(llm.CreateProgress)) error
}

func (s *session) setupClient() setupClient {
	if c, ok := s.env.Backends.LLM.(setupClient); ok {
		return c
	}
	return llm.New(llm.Options{BaseURL: s.cfg.Ollama.URL})
}

// approxSize helps the pull prompt for the default models.
var approxSize = map[string]string{"gemma4:12b": "~8 GB", "bge-m3": "~1.2 GB"}

// checker collects checks and prints them as they complete.
type checker struct {
	out    io.Writer // nil: collect only (--json)
	c      palette
	mu     sync.Mutex
	checks []Check
}

func (k *checker) add(ch Check) {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.checks = append(k.checks, ch)
	if k.out == nil {
		return
	}
	mark := k.c.green("✓")
	switch ch.Status {
	case statusWarn:
		mark = k.c.yellow("!")
	case statusFail:
		mark = k.c.red("✗")
	}
	fmt.Fprintf(k.out, "%s %-12s %s\n", mark, ch.Name, ch.Detail)
	if ch.Fix != "" {
		fmt.Fprintf(k.out, "  %-12s %s\n", "", k.c.bold("fix: "+ch.Fix))
	}
}

func (k *checker) ok() bool {
	k.mu.Lock()
	defer k.mu.Unlock()
	for _, ch := range k.checks {
		if ch.Status == statusFail {
			return false
		}
	}
	return true
}

type initOptions struct {
	force, yes, noPull, rebuild bool
	from                        string
}

func (a *app) initCmd() *cobra.Command {
	var o initOptions
	cmd := &cobra.Command{
		Use:   "init",
		Short: "Set up tarxiv: config, database, Ollama models, pdftotext",
		Long: `Prepare everything tarxiv needs, step by step:

  1. write the default config if missing (--force overwrites it, --from
     copies a file such as config.example.yml) and create the database;
  2. check that Ollama answers at ollama.url;
  3. check the base models (ollama.base_model, ollama.embed_model) and pull
     missing ones: asked on a terminal, --yes pulls, --no-pull never does;
  4. build tarxiv-summarizer and tarxiv-ask from the embedded Modelfiles
     (only when changed; --rebuild-models forces it);
  5. check pdftotext and the PDF opener (ui.open_cmd).

Running it again is safe. The TUI and tarxiv fetch still create the
tarxiv models on start if needed. Exit code 1 if something essential is
missing; the fix command is printed next to it. "tarxiv --init" is the
same as "tarxiv init".`,
		Example: `  tarxiv init
  tarxiv init --from config.example.yml --yes
  tarxiv init --rebuild-models`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error { return a.runInit(cmd.Context(), o) },
	}
	fl := cmd.Flags()
	fl.BoolVar(&o.force, "force", false, "overwrite an existing config (with the default or --from)")
	fl.StringVar(&o.from, "from", "", "copy the config from this file (e.g. config.example.yml)")
	fl.BoolVarP(&o.yes, "yes", "y", false, "pull missing models without asking")
	fl.BoolVar(&o.noPull, "no-pull", false, "never pull models")
	fl.BoolVar(&o.rebuild, "rebuild-models", false, "recreate tarxiv-summarizer and tarxiv-ask even if up to date")
	return cmd
}

// writeConfig is step 1: the config file. It returns the detail line.
func (a *app) writeConfig(paths config.Paths, o initOptions) (string, error) {
	exists := fileExists(paths.ConfigFile)
	switch {
	case o.from != "":
		if exists && !o.force {
			return "", fmt.Errorf("%s exists; add --force to overwrite it with %s", paths.ConfigFile, o.from)
		}
		if _, err := config.Load(o.from); err != nil {
			return "", err
		}
		b, err := os.ReadFile(o.from)
		if err != nil {
			return "", err
		}
		if err := os.WriteFile(paths.ConfigFile, b, 0o644); err != nil {
			return "", err
		}
		return paths.ConfigFile + " (copied from " + o.from + ")", nil
	case o.force && exists:
		if err := os.WriteFile(paths.ConfigFile, config.DefaultYAML, 0o644); err != nil {
			return "", err
		}
		return paths.ConfigFile + " (overwritten with the default)", nil
	}
	created, err := config.WriteDefault(paths.ConfigFile)
	if err != nil {
		return "", err
	}
	if created {
		return paths.ConfigFile + " (created)", nil
	}
	return paths.ConfigFile, nil
}

func (a *app) runInit(ctx context.Context, o initOptions) error {
	if o.yes && o.noPull {
		return fmt.Errorf("--yes and --no-pull are mutually exclusive")
	}
	env := a.env
	k := &checker{out: env.Stdout, c: a.colors(env.Stdout)}
	paths, err := config.ResolvePaths(env.Getenv, env.Home)
	if err != nil {
		return err
	}
	if a.configPath != "" {
		paths.ConfigFile = a.configPath
	}
	if err := paths.EnsureDirs(); err != nil {
		return err
	}
	detail, err := a.writeConfig(paths, o)
	if err != nil {
		k.add(Check{Name: "config", Status: statusFail, Detail: err.Error()})
		return &ExitError{Code: ExitFatal}
	}
	s, err := a.open(ctx, openOptions{notices: io.Discard, cmd: "init"})
	if err != nil {
		k.add(Check{Name: "config", Status: statusFail, Detail: err.Error(), Fix: "edit " + paths.ConfigFile + " or tarxiv init --force"})
		return &ExitError{Code: ExitFatal}
	}
	defer s.Close()
	k.add(Check{Name: "config", Status: statusOK, Detail: detail})
	vec, err := s.st.VecVersion(ctx)
	if err != nil {
		k.add(Check{Name: "database", Status: statusFail, Detail: err.Error()})
		return &ExitError{Code: ExitFatal}
	}
	k.add(Check{Name: "database", Status: statusOK, Detail: fmt.Sprintf("%s (sqlite-vec %s)", s.paths.DB, vec)})

	client := s.setupClient()
	if s.checkOllama(ctx, k, client) {
		s.initModels(ctx, k, client, o)
	}
	s.checkTools(k)
	return a.finish(k, "init")
}

// finish prints the verdict and next steps.
func (a *app) finish(k *checker, mode string) error {
	w := a.env.Stdout
	if k.ok() {
		fmt.Fprintln(w, "\nReady. Next: tarxiv fetch --since 2d   (or just: tarxiv)")
		return nil
	}
	again := "tarxiv " + mode
	fmt.Fprintf(w, "\nNot ready: fix the items marked ✗, then run %s again.\n", again)
	return &ExitError{Code: ExitFatal}
}

// checkOllama is step 2; it reports whether Ollama answered.
func (s *session) checkOllama(ctx context.Context, k *checker, client setupClient) bool {
	url := s.cfg.Ollama.URL
	ver, err := client.Version(ctx)
	if err != nil {
		detail := "not reachable at " + url
		if !errors.Is(err, llm.ErrUnavailable) {
			detail += ": " + err.Error()
		}
		k.add(Check{Name: "ollama", Status: statusFail, Detail: detail, Fix: s.ollamaFix()})
		return false
	}
	k.add(Check{Name: "ollama", Status: statusOK, Detail: "version " + ver + " at " + url})
	return true
}

func (s *session) ollamaFix() string {
	if _, err := s.env.LookPath("ollama"); err == nil {
		if s.env.GOOS == "linux" {
			return "ollama serve   (or: sudo systemctl start ollama)"
		}
		return "ollama serve   (or start the Ollama app)"
	}
	switch s.env.GOOS {
	case "linux":
		return "curl -fsSL https://ollama.com/install.sh | sh"
	case "darwin":
		return "brew install ollama   (or https://ollama.com/download)"
	}
	return "install Ollama from https://ollama.com/download"
}

// baseModels are the models pulled from the Ollama library: the FROM of
// the Modelfiles (ollama.base_model) and the embedding model.
func (s *session) baseModels() []string {
	var out []string
	for _, mf := range []string{s.summarizerModelfile(), s.askModelfile()} {
		if m, err := llm.ParseModelfile(mf); err == nil && m.From != "" && !contains(out, m.From) {
			out = append(out, m.From)
		}
	}
	if e := s.cfg.Ollama.EmbedModel; e != "" && !contains(out, e) {
		out = append(out, e)
	}
	return out
}

// tarxivModels are the models built from the embedded Modelfiles.
func (s *session) tarxivModels() [][2]string {
	return [][2]string{
		{s.cfg.Ollama.SummarizerModel, s.summarizerModelfile()},
		{s.cfg.Ollama.AskModel, s.askModelfile()},
	}
}

// initModels is steps 3–4.
func (s *session) initModels(ctx context.Context, k *checker, client setupClient, o initOptions) {
	basesOK := true
	for _, name := range s.baseModels() {
		_, err := client.Show(ctx, name)
		switch {
		case err == nil:
			k.add(Check{Name: "model", Status: statusOK, Detail: name})
			continue
		case !errors.Is(err, llm.ErrModelNotFound):
			k.add(Check{Name: "model", Status: statusFail, Detail: name + ": " + err.Error()})
			basesOK = false
			continue
		}
		if !s.confirmPull(name, o) {
			k.add(Check{Name: "model", Status: statusFail, Detail: name + " is missing", Fix: "ollama pull " + name})
			basesOK = false
			continue
		}
		bar := newBar(s.env.Stderr, s.env.IsTerminal(s.env.Stderr), "pull "+name)
		err = client.Pull(ctx, name, func(p llm.PullProgress) { bar.update(p.Status, p.Completed, p.Total) })
		bar.done()
		if err != nil {
			k.add(Check{Name: "model", Status: statusFail, Detail: name + ": pull failed: " + err.Error(), Fix: "ollama pull " + name})
			basesOK = false
			continue
		}
		k.add(Check{Name: "model", Status: statusOK, Detail: name + " (pulled)"})
	}
	if !basesOK {
		return
	}
	for _, m := range s.tarxivModels() {
		name, mf := m[0], m[1]
		bar := newBar(s.env.Stderr, s.env.IsTerminal(s.env.Stderr), "create "+name)
		progress := func(p llm.CreateProgress) {
			if p.Percent < 0 {
				bar.update(p.Status, 0, 0)
			} else {
				bar.update(p.Status, int64(p.Percent), 100)
			}
		}
		var (
			created bool
			err     error
		)
		if o.rebuild {
			err, created = client.RecreateModel(ctx, name, mf, progress), true
		} else {
			created, err = client.EnsureModel(ctx, name, mf, progress)
		}
		bar.done()
		switch {
		case err != nil:
			k.add(Check{Name: "model", Status: statusFail, Detail: name + ": " + err.Error(), Fix: "tarxiv init --rebuild-models"})
		case created:
			k.add(Check{Name: "model", Status: statusOK, Detail: name + " (built from the embedded Modelfile)"})
		default:
			k.add(Check{Name: "model", Status: statusOK, Detail: name + " (up to date)"})
		}
	}
}

// confirmPull decides whether to pull a missing model.
func (s *session) confirmPull(name string, o initOptions) bool {
	switch {
	case o.noPull:
		return false
	case o.yes:
		return true
	case !s.env.IsTerminal(s.env.Stdin) || !s.env.IsTerminal(s.env.Stderr):
		return false // not interactive: print the fix instead
	}
	size := ""
	if sz := approxSize[name]; sz != "" {
		size = " (" + sz + ")"
	}
	fmt.Fprintf(s.env.Stderr, "pull %s%s? [Y/n] ", name, size)
	line, err := bufio.NewReader(s.env.Stdin).ReadString('\n')
	if err != nil && line == "" {
		return false
	}
	ans := strings.ToLower(strings.TrimSpace(line))
	return ans == "" || ans == "y" || ans == "yes"
}

// checkTools is step 5: pdftotext (essential) and the opener (optional).
func (s *session) checkTools(k *checker) {
	if path, err := s.env.LookPath("pdftotext"); err == nil {
		k.add(Check{Name: "pdftotext", Status: statusOK, Detail: path})
	} else {
		k.add(Check{Name: "pdftotext", Status: statusFail, Detail: "not found (needed to read PDFs)", Fix: s.popplerFix()})
	}
	opener := config.OpenCommand(s.env.GOOS, s.cfg.UI.OpenCmd)
	bin := opener[0]
	if s.env.GOOS == "windows" && (bin == "start" || strings.TrimSpace(s.cfg.UI.OpenCmd) == "") {
		k.add(Check{Name: "opener", Status: statusOK, Detail: "start (cmd built-in)"})
		return
	}
	if path, err := s.env.LookPath(bin); err == nil {
		k.add(Check{Name: "opener", Status: statusOK, Detail: path})
		return
	}
	fix := "set ui.open_cmd in " + s.paths.ConfigFile
	switch s.env.GOOS {
	case "linux":
		if cmd := s.linuxInstall("xdg-utils", "xdg-utils"); cmd != "" {
			fix = cmd + "   (or " + fix + ")"
		}
	case "darwin":
		fix = "set ui.open_cmd: open in " + s.paths.ConfigFile
	}
	k.add(Check{Name: "opener", Status: statusWarn, Detail: bin + " not found: PDFs cannot be opened from the TUI", Fix: fix})
}

func (s *session) popplerFix() string {
	switch s.env.GOOS {
	case "darwin":
		return "brew install poppler"
	case "windows":
		return "choco install poppler   (or: scoop install poppler)"
	}
	if cmd := s.linuxInstall("poppler-utils", "poppler"); cmd != "" {
		return cmd
	}
	return "install poppler-utils with your package manager"
}

// linuxInstall is the install command of the first package manager found;
// arch is the package name on pacman/brew, deb elsewhere. "" if none.
func (s *session) linuxInstall(deb, arch string) string {
	for _, pm := range []struct{ bin, cmd string }{
		{"apt", "sudo apt install " + deb},
		{"dnf", "sudo dnf install " + deb},
		{"pacman", "sudo pacman -S " + arch},
		{"zypper", "sudo zypper install " + deb},
		{"apk", "sudo apk add " + deb},
		{"brew", "brew install " + arch},
	} {
		if _, err := s.env.LookPath(pm.bin); err == nil {
			return pm.cmd
		}
	}
	return ""
}

// ---------------------------------------------------------------- doctor

// doctorReport is tarxiv doctor --json.
type doctorReport struct {
	OK      bool         `json:"ok"`
	Checks  []Check      `json:"checks"`
	Library *libraryInfo `json:"library,omitempty"`
}

type libraryInfo struct {
	Papers     int                       `json:"papers"`
	New        int                       `json:"new"`
	Summarized int                       `json:"summarized"`
	Embedded   int                       `json:"embedded"`
	Jobs       map[string]map[string]int `json:"jobs"` // stage → state → count (unfinished states)
}

func (a *app) doctorCmd() *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "doctor",
		Short: "Check the setup without changing anything",
		Long: `Run the checks of tarxiv init without writing, pulling or building
anything: config, database, Ollama, base models, whether tarxiv-summarizer
and tarxiv-ask match the embedded Modelfiles, pdftotext and the opener;
plus library statistics. Exit code 1 if something essential is missing.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error { return a.runDoctor(cmd.Context(), asJSON) },
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "print one JSON object")
	return cmd
}

func (a *app) runDoctor(ctx context.Context, asJSON bool) error {
	env := a.env
	k := &checker{c: a.colors(env.Stdout)}
	if !asJSON {
		k.out = env.Stdout
	}
	report := func(lib *libraryInfo) error {
		if asJSON {
			k.mu.Lock()
			r := doctorReport{OK: true, Checks: k.checks, Library: lib}
			k.mu.Unlock()
			r.OK = k.ok()
			if err := writeJSON(env.Stdout, r); err != nil {
				return err
			}
			if !r.OK {
				return &ExitError{Code: ExitFatal}
			}
			return nil
		}
		if lib != nil {
			fmt.Fprintf(env.Stdout, "\nlibrary: %d papers (%d new), %d summarized, %d embedded", lib.Papers, lib.New, lib.Summarized, lib.Embedded)
			var parts []string
			for _, stage := range model.JobStages {
				c := lib.Jobs[string(stage)]
				if n := c["pending"] + c["running"]; n > 0 {
					parts = append(parts, fmt.Sprintf("%s %d", stage, n))
				}
				if n := c["failed"]; n > 0 {
					parts = append(parts, fmt.Sprintf("%s %d failed", stage, n))
				}
			}
			if len(parts) > 0 {
				fmt.Fprintf(env.Stdout, "; queue: %s", strings.Join(parts, ", "))
			}
			fmt.Fprintln(env.Stdout)
		}
		return a.finish(k, "doctor")
	}

	paths, err := config.ResolvePaths(env.Getenv, env.Home)
	if err != nil {
		return err
	}
	if a.configPath != "" {
		paths.ConfigFile = a.configPath
	}
	if !fileExists(paths.ConfigFile) {
		k.add(Check{Name: "config", Status: statusFail, Detail: paths.ConfigFile + " is missing", Fix: "tarxiv init"})
		return report(nil)
	}
	if _, err := config.Load(paths.ConfigFile); err != nil {
		k.add(Check{Name: "config", Status: statusFail, Detail: err.Error(), Fix: "edit " + paths.ConfigFile + " or tarxiv init --force"})
		return report(nil)
	}
	k.add(Check{Name: "config", Status: statusOK, Detail: paths.ConfigFile})
	if !fileExists(paths.DB) {
		k.add(Check{Name: "database", Status: statusFail, Detail: paths.DB + " is missing", Fix: "tarxiv init"})
		return report(nil)
	}
	s, err := a.open(ctx, openOptions{notices: io.Discard, noLog: true, readOnly: true})
	if err != nil {
		k.add(Check{Name: "database", Status: statusFail, Detail: err.Error()})
		return report(nil)
	}
	defer s.Close()
	vec, err := s.st.VecVersion(ctx)
	if err != nil {
		k.add(Check{Name: "database", Status: statusFail, Detail: err.Error()})
		return report(nil)
	}
	k.add(Check{Name: "database", Status: statusOK, Detail: fmt.Sprintf("%s (sqlite-vec %s)", s.paths.DB, vec)})

	client := s.setupClient()
	if s.checkOllama(ctx, k, client) {
		s.doctorModels(ctx, k, client)
	}
	s.checkTools(k)
	lib, err := s.libraryInfo(ctx)
	if err != nil {
		return err
	}
	return report(lib)
}

// doctorModels checks models read-only: base models present, tarxiv
// models present and built from the current Modelfiles.
func (s *session) doctorModels(ctx context.Context, k *checker, client setupClient) {
	for _, name := range s.baseModels() {
		_, err := client.Show(ctx, name)
		switch {
		case err == nil:
			k.add(Check{Name: "model", Status: statusOK, Detail: name})
		case errors.Is(err, llm.ErrModelNotFound):
			k.add(Check{Name: "model", Status: statusFail, Detail: name + " is missing", Fix: "tarxiv init   (or: ollama pull " + name + ")"})
		default:
			k.add(Check{Name: "model", Status: statusFail, Detail: name + ": " + err.Error()})
		}
	}
	for _, m := range s.tarxivModels() {
		name, mf := m[0], m[1]
		info, err := client.Show(ctx, name)
		switch {
		case errors.Is(err, llm.ErrModelNotFound):
			k.add(Check{Name: "model", Status: statusWarn, Detail: name + " is not built yet (built on the next start)", Fix: "tarxiv init"})
		case err != nil:
			k.add(Check{Name: "model", Status: statusFail, Detail: name + ": " + err.Error()})
		case info.Hash != llm.ModelfileHash(mf):
			k.add(Check{Name: "model", Status: statusWarn, Detail: name + " is outdated (rebuilt on the next start)", Fix: "tarxiv init"})
		default:
			k.add(Check{Name: "model", Status: statusOK, Detail: name + " (up to date)"})
		}
	}
}

func (s *session) libraryInfo(ctx context.Context) (*libraryInfo, error) {
	counts, err := s.st.CountPapers(ctx, store.PaperFilter{})
	if err != nil {
		return nil, err
	}
	summarized, err := s.st.SummarizedPapers(ctx)
	if err != nil {
		return nil, err
	}
	jobs, err := s.st.JobCounts(ctx)
	if err != nil {
		return nil, err
	}
	lib := &libraryInfo{Papers: counts.Total, New: counts.New, Summarized: len(summarized),
		Embedded: jobs[model.StageEmbed][model.JobDone], Jobs: map[string]map[string]int{}}
	for _, stage := range model.JobStages {
		m := map[string]int{}
		for _, state := range []model.JobState{model.JobPending, model.JobRunning, model.JobFailed} {
			m[string(state)] = jobs[stage][state]
		}
		lib.Jobs[string(stage)] = m
	}
	return lib, nil
}

// ---------------------------------------------------------------- progress bar

// bar is a one-line progress bar on stderr (a terminal), or status lines.
type bar struct {
	w     io.Writer
	tty   bool
	label string
	last  string
}

func newBar(w io.Writer, tty bool, label string) *bar { return &bar{w: w, tty: tty, label: label} }

func (b *bar) update(status string, done, total int64) {
	line := b.label + ": " + status
	if total > 0 {
		pct := min(max(int(done*100/total), 0), 100)
		const width = 24
		fill := pct * width / 100
		line = fmt.Sprintf("%s [%s%s] %3d%%", b.label, strings.Repeat("=", fill), strings.Repeat(" ", width-fill), pct)
		if total > 1000 {
			line += fmt.Sprintf(" %s/%s", humanBytes(done), humanBytes(total))
		}
	}
	if !b.tty {
		// Plain output: only status changes, not every byte count.
		if status != b.last {
			fmt.Fprintf(b.w, "%s: %s\n", b.label, status)
		}
		b.last = status
		return
	}
	b.last = line
	fmt.Fprint(b.w, "\r\x1b[K"+line)
}

func (b *bar) done() {
	if b.tty && b.last != "" {
		fmt.Fprint(b.w, "\r\x1b[K")
	}
}
