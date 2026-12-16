package cli

import (
	"context"
	"fmt"
	"io"
	"os"

	"github.com/geodro/lerd/internal/feedback"
	"github.com/geodro/lerd/internal/tools"
	"github.com/spf13/cobra"
)

// NewToolsUpdateCmd returns the tools:update command.
func NewToolsUpdateCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "tools:update",
		Short: "Update composer, mise and other managed host tools to their pinned versions",
		Long:  "Re-downloads any managed host tool whose installed version differs from the pinned one. Tools that are not installed (e.g. mise on an nvm-managed setup) are left alone, and so is a mise lerd did not install itself.",
		RunE:  runToolsUpdate,
	}
}

func runToolsUpdate(_ *cobra.Command, _ []string) error {
	feedback.Begin()
	var pins pinnedTools
	updated, failed := 0, 0
	var firstErr error
	for _, s := range tools.StatusAll(context.Background()) {
		if s.External {
			feedback.Note(s.Name + " was not installed by lerd, leaving it alone")
			continue
		}
		if !s.Present {
			feedback.Note(s.Name + " is not installed, skipping")
			continue
		}
		if s.Installed != "" && !s.UpdateAvailable {
			feedback.Line(s.Name + " " + s.Installed + " already matches the pinned version")
			continue
		}
		step := feedback.Start("updating " + s.Name + " to " + s.Pinned)
		// One tool that cannot be updated, a bad pin or a published digest that
		// does not match, must not decide the fate of the others: each is an
		// independent download, so the rest are still attempted and the failure
		// is reported at the end.
		if err := updateToolFn(&pins, s.Name); err != nil {
			step.Fail(err)
			failed++
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		step.OK("")
		updated++
	}
	switch {
	case failed > 0:
		feedback.Warn("%d of %d tools could not be updated", failed, failed+updated)
		return firstErr
	case updated == 0:
		feedback.Done("all tools are up to date")
	default:
		feedback.Done("tools updated")
	}
	return nil
}

// updateToolFn is the per-tool install, a seam so the loop's failure handling
// can be tested without a network.
var updateToolFn = updateTool

// updateTool reinstalls one tool at its pinned version. fnm, mise and the
// shimmed tools go through their archive extract; composer is a plain binary swap.
func updateTool(pins *pinnedTools, name string) error {
	switch name {
	case "nginx":
		return upgradeHostNginx()
	case "fnm":
		return installFnm(pins, io.Discard)
	case "mise":
		home, err := os.UserHomeDir()
		if err != nil {
			return fmt.Errorf("mise update: %w", err)
		}
		return installMise(pins, home, io.Discard)
	default:
		if shim, ok := tools.ShimFor(name); ok {
			return installShimmedTool(pins, name, shim, io.Discard)
		}
		return replaceTool(pins, name, tools.Path(name), io.Discard)
	}
}

// UpdateOneTool reinstalls a single managed tool at its pinned version, for
// callers that apply one at a time and render the outcome themselves. The
// dashboard uses it: each tool card owns its own result, so a checksum that
// rejects one download says so on that card rather than failing a batch.
//
// The name is checked against the managed set rather than trusted, since it
// arrives from a request and decides which path gets written.
func UpdateOneTool(requested string) error {
	// Homebrew's nginx is listed with lerd's tools but is not one it downloads.
	if requested == "nginx" {
		var pins pinnedTools
		return updateToolFn(&pins, "nginx")
	}
	name, ok := tools.Managed(requested)
	if !ok {
		return fmt.Errorf("unknown tool %q", requested)
	}
	if !tools.LerdOwned(name) {
		return fmt.Errorf("%s was not installed by lerd, so lerd leaves it alone", name)
	}
	var pins pinnedTools
	return updateToolFn(&pins, name)
}
