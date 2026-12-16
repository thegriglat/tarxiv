package cli

import (
	"errors"
	"fmt"

	"github.com/spf13/cobra"

	"github.com/thegriglat/tarxiv/internal/model"
	"github.com/thegriglat/tarxiv/internal/store"
)

var markActions = []string{"seen", "later", "new", "fav", "unfav"}

func (a *app) markCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "mark seen|later|new|fav|unfav ID... | -",
		Short: "Set the reading status or the favourite flag",
		Long: `Set the reading status (seen, later, new) or the favourite flag (fav,
unfav) of papers. "-" reads ids or URLs from stdin, one per line.
Exit code 1 if some ids are not in the library.`,
		Example: `  tarxiv mark seen 2412.01234 2412.01235
  tarxiv list --today --new | cut -f1 | tarxiv mark seen -`,
		Args:      cobra.MinimumNArgs(2),
		ValidArgs: markActions,
		RunE: func(cmd *cobra.Command, args []string) error {
			action := args[0]
			if !contains(markActions, action) {
				return fmt.Errorf("unknown action %q: want one of seen, later, new, fav, unfav", action)
			}
			ids, bad, err := a.readIDs(args[1:])
			if err != nil {
				return err
			}
			s, err := a.command(cmd)
			if err != nil {
				return err
			}
			defer s.Close()
			ctx := cmd.Context()
			failed := bad
			for _, id := range ids {
				switch action {
				case "fav", "unfav":
					err = s.st.SetFavorite(ctx, id, action == "fav")
				default:
					err = s.st.SetStatus(ctx, model.Status(action), id)
				}
				if errors.Is(err, store.ErrNotFound) {
					a.errf("tarxiv: %s: not in the library", id)
					failed++
					continue
				}
				if err != nil {
					return err
				}
			}
			return idsFailed(failed, len(ids)+bad)
		},
	}
}
