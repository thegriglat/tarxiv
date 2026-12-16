package cli

import (
	"errors"
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/thegriglat/tarxiv/internal/llm"
	"github.com/thegriglat/tarxiv/internal/search"
	"github.com/thegriglat/tarxiv/internal/store"
)

// askResult is one retrieved paper in ask --json.
type askResult struct {
	N        int     `json:"n"`
	ID       string  `json:"id"`
	Title    string  `json:"title"`
	OneLiner string  `json:"one_liner"`
	Score    float64 `json:"score"`
	VecRank  int     `json:"vec_rank,omitempty"`
	FTSRank  int     `json:"fts_rank,omitempty"`
}

type askOutput struct {
	Question string      `json:"question"`
	Answer   string      `json:"answer"`
	FTSOnly  bool        `json:"fts_only"`
	Error    string      `json:"error,omitempty"`
	Results  []askResult `json:"results"`
}

func (a *app) askCmd() *cobra.Command {
	var (
		noAnswer, asJSON bool
		k                int
	)
	cmd := &cobra.Command{
		Use:   "ask QUESTION",
		Short: "Ask your library (RAG): answer with citations",
		Long: `Search the library with vector kNN over summary embeddings plus full-text
search, then stream a short answer from the local model that cites papers
as [n]. The cited papers follow as "[n] id  title".

Without Ollama the search falls back to full-text only and no answer is
generated (a note goes to stderr).`,
		Example: `  tarxiv ask "where did I read about chunking after the encoder?"
  tarxiv ask --no-answer -k 20 "speculative decoding" | cut -f2`,
		Args: cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			question := strings.TrimSpace(strings.Join(args, " "))
			if question == "" {
				return fmt.Errorf("empty question")
			}
			s, err := a.command(cmd)
			if err != nil {
				return err
			}
			defer s.Close()
			ctx := cmd.Context()
			if k <= 0 {
				k = max(s.cfg.RAG.TopK, 1)
			}
			client := s.llmClient()
			engine, err := s.searchEngine(client)
			if err != nil {
				return err
			}
			results, ftsOnly, err := engine.Hybrid(ctx, question, k)
			if err != nil {
				return err
			}
			out := askOutput{Question: question, FTSOnly: ftsOnly, Results: []askResult{}}
			for _, r := range results {
				p, err := s.st.GetPaper(ctx, r.PaperID)
				if err != nil {
					return err
				}
				ar := askResult{N: r.Rank, ID: r.PaperID, Title: clean(p.Title), Score: r.Score, VecRank: r.VecRank, FTSRank: r.FTSRank}
				if sm, err := s.st.GetSummary(ctx, r.PaperID); err == nil {
					ar.OneLiner = sm.OneLiner
				} else if !errors.Is(err, store.ErrNotFound) {
					return err
				}
				out.Results = append(out.Results, ar)
			}
			if ftsOnly {
				a.errf("tarxiv: ollama is unavailable: full-text search only, no answer")
			}
			if len(results) == 0 {
				a.errf("tarxiv: nothing found")
			}

			answer := !noAnswer && !ftsOnly && s.cfg.RAG.Answer && len(results) > 0
			c := a.colors(a.env.Stdout)
			stdout := a.env.Stdout
			if answer {
				ids := make([]string, len(results))
				for i, r := range results {
					ids[i] = r.PaperID
				}
				// The ask model is created by the pipeline; make sure it exists.
				if _, err := client.EnsureModel(ctx, s.cfg.Ollama.AskModel, s.askModelfile(), nil); err != nil {
					out.Error = err.Error()
					a.errf("tarxiv: no answer: %v", err)
					answer = false
				}
				var ch <-chan search.AnswerChunk
				if answer {
					ch, err = engine.Answer(ctx, question, ids)
					switch {
					case errors.Is(err, search.ErrNoSummaries):
						a.errf("tarxiv: no answer: none of the papers found has a summary yet")
					case err != nil:
						return err
					}
				}
				var b strings.Builder
				for chunk := range ch {
					if chunk.Err != nil {
						out.Error = chunk.Err.Error()
						if errors.Is(chunk.Err, llm.ErrUnavailable) {
							a.errf("\ntarxiv: ollama is unavailable: no answer")
						} else {
							a.errf("\ntarxiv: answer: %v", chunk.Err)
						}
						break
					}
					b.WriteString(chunk.Text)
					if !asJSON {
						fmt.Fprint(stdout, chunk.Text)
					}
				}
				out.Answer = strings.TrimSpace(b.String())
				if !asJSON && b.Len() > 0 {
					if !strings.HasSuffix(b.String(), "\n") {
						fmt.Fprintln(stdout)
					}
					fmt.Fprintln(stdout)
				}
			}
			if asJSON {
				return writeJSON(stdout, out)
			}
			for _, r := range out.Results {
				fmt.Fprintf(stdout, "%s\t%s\t%s\n", c.bold(fmt.Sprintf("[%d]", r.N)), c.yellow(r.ID), r.Title)
			}
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return nil
		},
	}
	fl := cmd.Flags()
	fl.BoolVar(&noAnswer, "no-answer", false, "only list the papers found")
	fl.BoolVar(&asJSON, "json", false, "print one JSON object: answer and results")
	fl.IntVarP(&k, "k", "k", 0, "number of papers to retrieve (default rag.top_k)")
	return cmd
}
