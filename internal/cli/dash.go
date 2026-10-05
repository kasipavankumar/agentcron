package cli

import (
	"errors"
	"os"

	"github.com/charmbracelet/x/term"
	"github.com/spf13/cobra"

	"github.com/kasipavankumar/agentcron/internal/tui"
)

func dashCmd() *cobra.Command {
	return &cobra.Command{
		Use:     "dash",
		Aliases: []string{"dashboard", "ui"},
		Short:   "Live terminal dashboard of all jobs",
		Long: `Open a full-screen dashboard of every job: status, last and next run,
recent health, run history and state, refreshed every 2 seconds.

Keys: ↑/↓ select · enter last run transcript · s state · i prompt and inbox ·
r run now · p pause/resume · n leave a note · / filter · q quit`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if !term.IsTerminal(os.Stdout.Fd()) {
				return errors.New("dash needs an interactive terminal; use 'agentcron status' or 'agentcron list --all --json' instead")
			}
			return tui.Run()
		},
	}
}
