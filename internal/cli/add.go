package cli

import (
	"errors"
	"fmt"

	"github.com/spf13/cobra"

	"github.com/thegriglat/tarxiv/internal/arxiv"
	"github.com/thegriglat/tarxiv/internal/model"
	"github.com/thegriglat/tarxiv/internal/store"
)

// addBatch is the number of ids per arXiv id_list request.
const addBatch = 50

func (a *app) addCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "add ID... | add -",
		Short: "Add papers by arXiv id or URL",
		Long: `Fetch the metadata of papers from the arXiv API, add them to the library
and queue them for download and analysis (done by the TUI or the next
tarxiv fetch). "-" reads ids or URLs from stdin, one per line.

Prints the ids that were added; papers already in the library are noted
on stderr. Exit code 2 if some ids could not be added.`,
		Example: `  tarxiv add 2412.01234 https://arxiv.org/abs/2411.00001v2
  xclip -o | tarxiv add -`,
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
			ctx := cmd.Context()

			var todo []string
			for _, id := range ids {
				switch _, err := s.st.GetPaper(ctx, id); {
				case err == nil:
					a.errf("tarxiv: %s: already in the library", id)
				case errors.Is(err, store.ErrNotFound):
					todo = append(todo, id)
				default:
					return err
				}
			}
			ax := s.arxivClient()
			failed := bad
			for start := 0; start < len(todo); start += addBatch {
				batch := todo[start:min(start+addBatch, len(todo))]
				page, err := ax.Query(ctx, arxiv.Query{IDs: batch, MaxResults: len(batch)})
				if err != nil {
					return fmt.Errorf("arXiv: %w", err)
				}
				found := map[string]model.Paper{}
				for _, p := range page.Papers {
					found[p.ID] = p
				}
				var papers []model.Paper
				for _, id := range batch {
					if p, ok := found[id]; ok {
						papers = append(papers, p)
					} else {
						a.errf("tarxiv: %s: not found on arXiv", id)
						failed++
					}
				}
				added, err := s.st.UpsertPapers(ctx, "", papers)
				if err != nil {
					return err
				}
				for _, id := range added {
					if _, err := s.st.EnqueueJob(ctx, id, model.StageDownload, 0); err != nil {
						return err
					}
					fmt.Fprintln(a.env.Stdout, id)
				}
				s.log.Info("added papers", "ids", added)
			}
			return idsFailed(failed, len(ids)+bad)
		},
	}
}
