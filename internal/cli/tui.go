package cli

import (
	"fmt"
	"os"

	"github.com/geodro/lerd/internal/tui"
	"github.com/geodro/lerd/internal/version"
	"github.com/spf13/cobra"
	"golang.org/x/term"
)

// NewTuiCmd returns the `lerd tui` command. Opens a btop-style dashboard in
// the terminal with live site / service / worker status and keybindings for
// common start / stop / restart actions.
func NewTuiCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "tui",
		Short: "Open a terminal dashboard for sites, services, and workers",
		RunE: func(_ *cobra.Command, _ []string) error {
			if !term.IsTerminal(int(os.Stdout.Fd())) {
				return fmt.Errorf("lerd tui requires an interactive terminal")
			}
			tui.KeptAwakeBy = IdleServicePinnedSites
			tui.VMMemory = vmMemoryForTUI(MachineMemoryStatus)
			return tui.Run(version.Version)
		},
	}
}

// vmMemoryForTUI gives the TUI dashboard the VM's out-of-memory kills and their
// fix. It stays quiet when the check cannot run, which `lerd doctor` reports.
func vmMemoryForTUI(status func() (MachineMemory, error)) func() (string, string) {
	return func() (string, string) {
		st, err := status()
		if err != nil || len(st.Kills) == 0 {
			return "", ""
		}
		return st.Summary(), st.Hint()
	}
}
