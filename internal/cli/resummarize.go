package cli

import (
	"errors"
	"fmt"

	"github.com/spf13/cobra"

	"github.com/thegriglat/tarxiv/internal/model"
	"github.com/thegriglat/tarxiv/internal/store"
)

func (a *app) resummarizeCmd() *cobra.Command {
	var all, stale bool
	cmd := &cobra.Command{
		Use:   "resummarize [--all | --stale | ID...]",
		Short: "Queue papers to be summarized again",
		Long: `Queue summaries to be made again, e.g. after a prompt or model change.
--stale selects papers whose summary was made with a different prompt
(Modelfile, template or schema) than the current one; --all selects every
summarized paper. The jobs run in the TUI or on the next tarxiv fetch.

Papers whose text is no longer cached are summarized from the abstract;
run tarxiv fetch --fill-cache first to avoid that.`,
		Example: `  tarxiv resummarize --stale && tarxiv fetch --feed rag`,
		RunE: func(cmd *cobra.Command, args []string) error {
			if all && stale || (all || stale) && len(args) > 0 || !all && !stale && len(args) == 0 {
				return fmt.Errorf("give either --all, --stale or paper ids")
			}
			s, err := a.command(cmd)
			if err != nil {
				return err
			}
			defer s.Close()
			ctx := cmd.Context()
			var ids []string
			bad := 0
			switch {
			case all:
				ids, err = s.st.SummarizedPapers(ctx)
			case stale:
				summ, serr := s.summarizer(s.llmClient())
				if serr != nil {
					return serr
				}
				ids, err = s.st.StaleSummaries(ctx, summ.PromptHash())
			default:
				ids, bad, err = a.readIDs(args)
			}
			if err != nil {
				return err
			}
			failed, noText := bad, 0
			queued := 0
			for _, id := range ids {
				if _, err := s.st.GetPaper(ctx, id); errors.Is(err, store.ErrNotFound) {
					a.errf("tarxiv: %s: not in the library", id)
					failed++
					continue
				} else if err != nil {
					return err
				}
				files, err := s.st.GetFiles(ctx, id)
				if err != nil {
					return err
				}
				if files.TextState != model.FileReady || !fileExists(files.TextPath) {
					noText++
				}
				if err := s.st.RequeueJob(ctx, id, model.StageSummarize, 0); err != nil {
					return err
				}
				queued++
			}
			a.errf("tarxiv: queued %d papers for summarizing", queued)
			if noText > 0 {
				a.errf("tarxiv: %d of them have no cached text and will be summarized from the abstract", noText)
			}
			s.log.Info("resummarize", "queued", queued, "no_text", noText)
			return idsFailed(failed, len(ids)+bad)
		},
	}
	fl := cmd.Flags()
	fl.BoolVar(&all, "all", false, "every paper that has a summary")
	fl.BoolVar(&stale, "stale", false, "papers summarized with another prompt version")
	return cmd
}
