package cli

import (
	"bufio"
	"fmt"
	"strings"
	"text/template"
	"time"

	"github.com/spf13/cobra"
)

func (a *app) listCmd() *cobra.Command {
	var (
		f      filterFlags
		limit  int
		header bool
		asJSON bool
		format string
	)
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List papers of the library",
		Long: `List papers, newest first.

Default output is TSV, one paper per line:
  id <TAB> date <TAB> status <TAB> title <TAB> one_liner
(date is the UTC submission day; one_liner is empty until the summary is ready).

--json prints JSON Lines with the full record, summary fields included.
--format executes a Go template per paper over the same record with Go
field names: .ID .Version .Date .Published .Status .Favorite .Title
.Authors .PrimaryCat .Categories .Tags .URL .PDFURL .PDFState .TextState
.PDFPath .TextPath .OneLiner .Abstract .Summary (map by JSON name, e.g.
{{.Summary.problem}}). The function join is available: {{join .Tags ","}}.

--level N keeps papers whose summary needs background level at most N
(1 = general reader … 5 = niche expert); --kind K keeps one kind of paper
(method, system, benchmark, survey, theory, position). Both drop papers
without a summary and summaries made before these fields existed.

Status filters (--new, --later, --seen) are OR-ed; all others are AND-ed.
--today means the latest submission day that has papers in the selection,
not the calendar day: arXiv lists new papers 1–3 days late.`,
		Example: `  tarxiv list --today --new
  tarxiv list --feed rag --since 3d --json | jq .title
  tarxiv list --fav --format '{{.ID}} {{.Title}}'
  tarxiv list --since 1w --level 2 --kind survey
  tarxiv list --today --new | fzf --delimiter '\t' --with-nth 1,4,5 | cut -f1 | xargs -r tarxiv show`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if asJSON && format != "" {
				return fmt.Errorf("--json and --format are mutually exclusive")
			}
			var tmpl *template.Template
			if format != "" {
				var err error
				tmpl, err = template.New("format").Funcs(template.FuncMap{"join": strings.Join}).Parse(format)
				if err != nil {
					return fmt.Errorf("--format: %w", err)
				}
			}
			s, err := a.command(cmd)
			if err != nil {
				return err
			}
			defer s.Close()
			ctx := cmd.Context()
			rows, err := s.selectRows(ctx, f)
			if err != nil {
				return err
			}
			if limit > 0 && len(rows) > limit {
				rows = rows[:limit]
			}
			w := bufio.NewWriter(a.env.Stdout)
			defer w.Flush()
			if asJSON || tmpl != nil {
				for _, r := range rows {
					p, _, err := s.loadPaper(ctx, r.ID)
					if err != nil {
						return err
					}
					if asJSON {
						if err := writeJSON(w, p); err != nil {
							return err
						}
						continue
					}
					var b strings.Builder
					if err := tmpl.Execute(&b, p); err != nil {
						return fmt.Errorf("--format: %w", err)
					}
					out := b.String()
					if !strings.HasSuffix(out, "\n") {
						out += "\n"
					}
					if _, err := w.WriteString(out); err != nil {
						return err
					}
				}
				return nil
			}
			c := a.colors(a.env.Stdout)
			if header {
				fmt.Fprintln(w, c.bold("id\tdate\tstatus\ttitle\tone_liner"))
			}
			for _, r := range rows {
				title := clean(r.Title)
				if r.Favorite && c.on { // TSV for scripts stays plain
					title = c.yellow("★") + " " + title
				}
				fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\n", c.yellow(r.ID), c.dim(r.Published.UTC().Format(time.DateOnly)),
					c.status(r.Status), c.bold(title), clean(r.OneLiner))
			}
			return nil
		},
	}
	f.register(cmd, false)
	fl := cmd.Flags()
	fl.IntVarP(&limit, "limit", "n", 0, "print at most N papers (0 = all)")
	fl.BoolVar(&header, "header", false, "print a header line (TSV)")
	fl.BoolVar(&asJSON, "json", false, "print JSON Lines with all fields")
	fl.StringVar(&format, "format", "", "print each paper with a Go template")
	return cmd
}
