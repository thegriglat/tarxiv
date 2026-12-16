package app

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"

	"github.com/thegriglat/tarxiv/internal/config"
	"github.com/thegriglat/tarxiv/internal/i18n"
	"github.com/thegriglat/tarxiv/internal/model"
	"gopkg.in/yaml.v3"
)

// ErrFeedExists is returned by SaveFeed when the name is taken.
var ErrFeedExists = errors.New("feed already exists")

// EnvAdapter implements Env: config.yml edits and opening files/URLs.
type EnvAdapter struct {
	c     *core
	mu    sync.Mutex                     // serializes config writes
	start func(*exec.Cmd) error          // starts a detached process
	done  func(target string, err error) // test hook: called after the opener exits
}

// SaveFeed appends the arXiv feed {name, query} to config.yml, keeping the
// rest of the file byte for byte (comments, alignment, order). The result
// is validated with config.Parse before it is written (atomically). A taken
// name returns ErrFeedExists. The new feed is visible to ListFeeds at once
// and handed to Deps.FeedAdded (the pipeline fetches it right away).
func (e *EnvAdapter) SaveFeed(name, query string) error {
	name, query = strings.TrimSpace(name), strings.TrimSpace(query)
	switch {
	case name == "":
		return errors.New(e.c.tr().T(i18n.FeedEmptyN))
	case query == "":
		return errors.New(e.c.tr().T(i18n.QueryEmpty))
	case strings.ContainsAny(query, "\r\n"):
		return errors.New(e.c.tr().T(i18n.QueryOneLine))
	}
	e.mu.Lock()
	defer e.mu.Unlock()

	path := e.c.deps.ConfigPath
	if path == "" {
		return errors.New("save feed: config path unknown")
	}
	if real, err := filepath.EvalSymlinks(path); err == nil {
		path = real
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("save feed: %w", err)
	}
	cur, err := config.Parse(bytes.NewReader(data))
	if err != nil {
		return fmt.Errorf("save feed: %w", err)
	}
	if _, ok := cur.FeedByName(name); ok {
		return fmt.Errorf("%s: %w", e.c.tr().F(i18n.FeedExists, name), ErrFeedExists)
	}
	if _, ok := e.c.feed(name); ok {
		return fmt.Errorf("%s: %w", e.c.tr().F(i18n.FeedExists, name), ErrFeedExists)
	}

	out, err := appendFeed(data, cur.Feeds, name, query)
	if err != nil {
		return fmt.Errorf("save feed: %w", err)
	}
	next, err := config.Parse(bytes.NewReader(out))
	if err != nil {
		return fmt.Errorf("save feed %q: %w", name, err)
	}
	if f, ok := next.FeedByName(name); !ok || f.Query != query || len(next.Feeds) != len(cur.Feeds)+1 {
		return fmt.Errorf("save feed %q: config.yml layout not understood; add the feed by hand", name)
	}
	if err := writeFileAtomic(path, out); err != nil {
		return fmt.Errorf("save feed: %w", err)
	}
	f := model.Feed{Name: name, Query: query}
	e.c.addFeed(f)
	if e.c.deps.FeedAdded != nil {
		e.c.deps.FeedAdded(f)
	}
	return nil
}

// appendFeed inserts a feed into the YAML text. A non-empty block sequence
// under the top-level "feeds" key gets the new item as text right after its
// last item, with the same indentation; a missing key is appended at the
// end together with the feeds in effect (current). Other layouts (flow style, empty or null feeds) fall back to
// re-encoding the document through yaml.v3 nodes, which keeps comments but
// may change spacing.
func appendFeed(data []byte, current []model.Feed, name, query string) ([]byte, error) {
	var doc yaml.Node
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return nil, err
	}
	var root *yaml.Node
	if doc.Kind == yaml.DocumentNode && len(doc.Content) == 1 && doc.Content[0].Kind == yaml.MappingNode {
		root = doc.Content[0]
	}
	if root == nil {
		if len(bytes.TrimSpace(data)) != 0 {
			return nil, errors.New("config.yml is not a YAML mapping")
		}
	}
	var key, val *yaml.Node
	if root != nil {
		for i := 0; i+1 < len(root.Content); i += 2 {
			if root.Content[i].Value == "feeds" {
				key, val = root.Content[i], root.Content[i+1]
			}
		}
	}
	nameLit := yamlScalar(name)
	queryLit := "'" + strings.ReplaceAll(query, "'", "''") + "'"

	if key == nil {
		// No feeds key: the built-in default feeds are in effect. Write them
		// out explicitly so that adding a feed does not drop them.
		out := append([]byte(nil), data...)
		if len(out) > 0 && out[len(out)-1] != '\n' {
			out = append(out, '\n')
		}
		out = append(out, "feeds:\n"...)
		for _, f := range current {
			out = appendFeedItem(out, f)
		}
		return fmt.Appendf(out, "  - name: %s\n    query: %s\n", nameLit, queryLit), nil
	}
	if val.Kind == yaml.SequenceNode && val.Style&yaml.FlowStyle == 0 && len(val.Content) > 0 {
		return insertAfterLastItem(data, val, nameLit, queryLit), nil
	}

	// Fallback: edit the node tree and re-encode.
	item := &yaml.Node{Kind: yaml.MappingNode, Content: []*yaml.Node{
		{Kind: yaml.ScalarNode, Value: "name"}, {Kind: yaml.ScalarNode, Value: name},
		{Kind: yaml.ScalarNode, Value: "query"}, {Kind: yaml.ScalarNode, Value: query, Style: yaml.SingleQuotedStyle},
	}}
	switch {
	case val.Kind == yaml.SequenceNode:
		val.Style = 0
		val.Content = append(val.Content, item)
	case val.Kind == yaml.ScalarNode && val.Tag == "!!null":
		*val = yaml.Node{Kind: yaml.SequenceNode, Content: []*yaml.Node{item},
			HeadComment: val.HeadComment, LineComment: val.LineComment, FootComment: val.FootComment}
	default:
		return nil, errors.New("feeds is not a list")
	}
	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(&doc); err != nil {
		return nil, err
	}
	if err := enc.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// appendFeedItem renders a feed as a block sequence item indented by 2.
func appendFeedItem(out []byte, f model.Feed) []byte {
	out = fmt.Appendf(out, "  - name: %s\n", yamlScalar(f.Name))
	if len(f.Categories) > 0 {
		out = fmt.Appendf(out, "    categories: [%s]\n", strings.Join(f.Categories, ", "))
	}
	if f.Query != "" {
		out = fmt.Appendf(out, "    query: '%s'\n", strings.ReplaceAll(f.Query, "'", "''"))
	}
	if f.Tag != "" {
		out = fmt.Appendf(out, "    tag: %s\n", f.Tag)
	}
	return out
}

// insertAfterLastItem adds "- name: …\n  query: …" after the last item of
// the block sequence seq, indented like that item.
func insertAfterLastItem(data []byte, seq *yaml.Node, nameLit, queryLit string) []byte {
	lines := strings.SplitAfter(string(data), "\n")
	last := seq.Content[len(seq.Content)-1]

	// Indentation: the text before the item's first key, e.g. "  - ".
	dashIndent, keyIndent := seq.Column-1, seq.Column+1
	if ln := last.Line - 1; ln >= 0 && ln < len(lines) {
		line := lines[ln]
		if col := last.Column - 1; col <= len(line) {
			prefix := line[:col]
			if d := strings.LastIndex(prefix, "-"); d >= 0 && strings.TrimSpace(prefix[:d]) == "" {
				dashIndent, keyIndent = d, col
			}
		}
	}

	// End of the last item: its deepest line, then any following lines
	// indented deeper than the dash (multi-line scalars); blank lines are
	// kept only if more item content follows them.
	end := maxLine(last) - 1
	for i := end + 1; i < len(lines); i++ {
		l := strings.TrimRight(lines[i], "\r\n")
		if strings.TrimSpace(l) == "" {
			continue
		}
		if indentOf(l) <= dashIndent {
			break
		}
		end = i
	}

	var b strings.Builder
	for i := 0; i <= end && i < len(lines); i++ {
		b.WriteString(lines[i])
	}
	if s := b.String(); s != "" && !strings.HasSuffix(s, "\n") {
		b.WriteByte('\n')
	}
	fmt.Fprintf(&b, "%s-%sname: %s\n%squery: %s\n", strings.Repeat(" ", dashIndent),
		strings.Repeat(" ", max(keyIndent-dashIndent-1, 1)), nameLit, strings.Repeat(" ", keyIndent), queryLit)
	for i := end + 1; i < len(lines); i++ {
		b.WriteString(lines[i])
	}
	return []byte(b.String())
}

func maxLine(n *yaml.Node) int {
	m := n.Line
	for _, c := range n.Content {
		m = max(m, maxLine(c))
	}
	return m
}

func indentOf(s string) int { return len(s) - len(strings.TrimLeft(s, " \t")) }

// yamlScalar writes s plain if YAML reads it back as the same string,
// single-quoted otherwise (e.g. "true", "1.0", "-x").
func yamlScalar(s string) string {
	var n yaml.Node
	if err := yaml.Unmarshal([]byte("k: "+s), &n); err == nil && len(n.Content) == 1 {
		if m := n.Content[0]; len(m.Content) == 2 && m.Content[1].Tag == "!!str" &&
			m.Content[1].Value == s && m.Content[1].Style == 0 {
			return s
		}
	}
	return "'" + strings.ReplaceAll(s, "'", "''") + "'"
}

// writeFileAtomic replaces path with data via a temp file in the same
// directory, keeping the file mode.
func writeFileAtomic(path string, data []byte) error {
	mode := os.FileMode(0o644)
	if st, err := os.Stat(path); err == nil {
		mode = st.Mode().Perm()
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".config-*.yml")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name()) // no-op after a successful rename
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Chmod(mode); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// Open opens a file or URL with ui.open_cmd (default: config.OpenCommand
// for runtime.GOOS: xdg-open, open on macOS, cmd /c start "" on Windows). The opener
// runs detached (own session, no terminal I/O, so it cannot disturb the
// TUI); a goroutine waits for it, so it never lingers as a zombie. Open
// returns once the process has started.
func (e *EnvAdapter) Open(target string) error {
	if strings.TrimSpace(target) == "" {
		return errors.New("open: empty target")
	}
	args := config.OpenCommand(runtime.GOOS, e.c.deps.Config.UI.OpenCmd)
	cmd := exec.Command(args[0], append(args[1:], target)...) //nolint:gosec // the user's configured opener
	if err := e.start(cmd); err != nil {
		return fmt.Errorf("open %s: %w", target, err)
	}
	go func() {
		err := cmd.Wait()
		if err != nil {
			e.c.deps.Logger.Warn("open", "cmd", args[0], "target", target, "err", err)
		}
		if e.done != nil {
			e.done(target, err)
		}
	}()
	return nil
}

// startDetached starts cmd with no stdio, in its own session where supported.
func startDetached(cmd *exec.Cmd) error {
	cmd.Stdin, cmd.Stdout, cmd.Stderr = nil, nil, nil
	detach(cmd)
	return cmd.Start()
}
