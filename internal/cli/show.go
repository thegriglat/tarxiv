package cli

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/muesli/reflow/wordwrap"
	"github.com/spf13/cobra"

	"github.com/thegriglat/tarxiv/internal/model"
	"github.com/thegriglat/tarxiv/internal/store"
)

func (a *app) showCmd() *cobra.Command {
	var abstract, text, asJSON bool
	cmd := &cobra.Command{
		Use:   "show ID...",
		Short: "Print the summary of papers",
		Long: `Print the metadata and the LLM summary of papers. IDs may be arXiv ids or
URLs; "-" reads them from stdin, one per line. Works offline.`,
		Example: `  tarxiv show 2412.01234
  tarxiv show --abstract https://arxiv.org/abs/2412.01234v2
  tarxiv list --today --new | cut -f1 | tarxiv show -`,
		Args: cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ids, bad, err := a.readIDs(args)
			if err != nil {
				return err
			}
			s, err := a.command(cmd)
			if err != nil {
				return err
			}
			defer s.Close()
			w := bufio.NewWriter(a.env.Stdout)
			defer w.Flush()
			c := a.colors(a.env.Stdout)
			failed := bad
			for i, id := range ids {
				p, sm, err := s.loadPaper(cmd.Context(), id)
				if errors.Is(err, store.ErrNotFound) {
					a.errf("tarxiv: %s: not in the library (tarxiv add %s)", id, id)
					failed++
					continue
				}
				if err != nil {
					return err
				}
				if asJSON {
					if err := writeJSON(w, p); err != nil {
						return err
					}
					continue
				}
				if i > 0 {
					fmt.Fprintln(w)
				}
				printPaper(w, c, p, sm, abstract)
				if text {
					if p.TextPath == "" {
						a.errf("tarxiv: %s: text is not cached (tarxiv fetch --fill-cache)", id)
						failed++
						continue
					}
					b, err := os.ReadFile(p.TextPath)
					if err != nil {
						a.errf("tarxiv: %s: %v", id, err)
						failed++
						continue
					}
					fmt.Fprintf(w, "\n%s\n%s", c.bold("Text"), b)
				}
			}
			return idsFailed(failed, len(ids)+bad)
		},
	}
	fl := cmd.Flags()
	fl.BoolVar(&abstract, "abstract", false, "also print the abstract")
	fl.BoolVar(&text, "text", false, "also print the extracted full text (from the cache)")
	fl.BoolVar(&asJSON, "json", false, "print JSON Lines with all fields")
	return cmd
}

const showWidth = 80

// printPaper renders a paper card: header, metadata, then every summary
// field that has a value (read generically from model.Summary).
func printPaper(w io.Writer, c palette, p PaperJSON, sm *model.Summary, abstract bool) {
	id := p.ID
	if p.Version > 0 {
		id = fmt.Sprintf("%sv%d", p.ID, p.Version)
	}
	fav := ""
	if p.Favorite {
		fav = " " + c.yellow("★")
	}
	fmt.Fprintf(w, "%s  %s%s\n", c.yellow(id), c.bold(clean(p.Title)), fav)
	if len(p.Authors) > 0 {
		authors := p.Authors
		more := ""
		if len(authors) > 8 {
			more = fmt.Sprintf(" (+%d more)", len(authors)-8)
			authors = authors[:8]
		}
		fmt.Fprint(w, indent(wrap(strings.Join(authors, ", ")+more, showWidth-2), "  "))
	}
	meta := []string{p.Date, p.PrimaryCat, c.status(model.Status(p.Status))}
	if len(p.Tags) > 0 {
		meta = append(meta, "tags: "+strings.Join(p.Tags, ", "))
	}
	fmt.Fprintf(w, "  %s\n  %s\n", strings.Join(meta, " · "), c.dim(p.URL))

	if sm == nil {
		fmt.Fprintf(w, "\n  %s\n", c.dim("(no summary yet)"))
	} else {
		printSummary(w, c, *sm)
		src := "summary from " + sm.Source
		if sm.Model != "" {
			src += ", " + sm.Model
		}
		if !sm.CreatedAt.IsZero() {
			src += ", " + sm.CreatedAt.UTC().Format(time.DateOnly)
		}
		fmt.Fprintf(w, "  %s\n", c.dim(src))
	}
	if abstract && p.Abstract != "" {
		fmt.Fprintf(w, "\n%s\n%s", c.cyan("Abstract"), indent(wrap(p.Abstract, showWidth-2), "  "))
	}
}

// aboutKeys are the summary fields shown together under the one-liner.
var aboutKeys = map[string]bool{"one_liner": true, "topic": true, "kind": true, "level": true, "prerequisites": true}

// printSummary prints the one-liner, the "about" lines (topic · kind ·
// level, prerequisites), then every other field that has a value, read
// generically from model.Summary: long text under a label, lists as
// bullets, short values (and suggested tags) on one trailing line. Level
// 0 means "unknown" (a summary made before the field existed).
func printSummary(w io.Writer, c palette, sm model.Summary) {
	fields := SummaryFields(sm)
	var about []string
	for _, f := range fields {
		switch v := f.Value.(type) {
		case string:
			if v = strings.TrimSpace(v); v == "" {
				continue
			}
			switch f.Key {
			case "one_liner":
				fmt.Fprintf(w, "\n%s", indent(wrap(c.bold(v), showWidth-2), "  "))
			case "topic", "kind":
				about = append(about, f.Label+": "+v)
			}
		case int:
			if f.Key == "level" && v > 0 {
				about = append(about, fmt.Sprintf("%s: %d/%d", f.Label, v, model.MaxLevel))
			}
		case []string:
			if f.Key == "prerequisites" && len(v) > 0 {
				if len(about) > 0 {
					fmt.Fprint(w, indent(wrap(strings.Join(about, " · "), showWidth-2), "  "))
					about = nil
				}
				fmt.Fprint(w, indent(wrap(f.Label+": "+strings.Join(v, ", "), showWidth-2), "  "))
			}
		}
	}
	if len(about) > 0 {
		fmt.Fprint(w, indent(wrap(strings.Join(about, " · "), showWidth-2), "  "))
	}

	var short []string
	for _, f := range fields {
		if aboutKeys[f.Key] {
			continue
		}
		switch v := f.Value.(type) {
		case string:
			v = strings.TrimSpace(v)
			switch {
			case v == "":
			case !strings.Contains(v, " ") && len(v) <= 40 || len(v) <= 30:
				short = append(short, f.Label+": "+v)
			default:
				fmt.Fprintf(w, "\n%s\n%s", c.cyan(f.Label), indent(wrap(v, showWidth-2), "  "))
			}
		case []string:
			if len(v) == 0 {
				continue
			}
			if f.Key == "tags" {
				short = append(short, "Suggested tags: "+strings.Join(v, ", "))
				continue
			}
			fmt.Fprintf(w, "\n%s\n", c.cyan(f.Label))
			for _, item := range v {
				fmt.Fprint(w, bullet(wrap(strings.TrimSpace(item), showWidth-4)))
			}
		case int:
			if v != 0 {
				short = append(short, fmt.Sprintf("%s: %d", f.Label, v))
			}
		default:
			if s := fmt.Sprint(v); s != "" {
				short = append(short, f.Label+": "+s)
			}
		}
	}
	fmt.Fprintln(w) // the trailing block: short fields, then the source line
	if len(short) > 0 {
		fmt.Fprint(w, indent(wrap(strings.Join(short, " · "), showWidth-2), "  "))
	}
}

// wrap word-wraps s at spaces only (not at hyphens: tags, numbers).
func wrap(s string, width int) string {
	w := wordwrap.NewWriter(width)
	w.Breakpoints = nil
	_, _ = w.Write([]byte(s))
	_ = w.Close()
	return w.String()
}

// indent prefixes every line and ends the text with a newline.
func indent(s, prefix string) string {
	lines := strings.Split(strings.TrimRight(s, "\n"), "\n")
	for i, l := range lines {
		lines[i] = prefix + l
	}
	return strings.Join(lines, "\n") + "\n"
}

func bullet(s string) string {
	lines := strings.Split(strings.TrimRight(s, "\n"), "\n")
	for i, l := range lines {
		if i == 0 {
			lines[i] = "  • " + l
		} else {
			lines[i] = "    " + l
		}
	}
	return strings.Join(lines, "\n") + "\n"
}
