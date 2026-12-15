package siteops

import (
	"github.com/geodro/lerd/internal/config"
	gitpkg "github.com/geodro/lerd/internal/git"
)

// SyncEnvIfPrimaryChanged points the env URL keys of the site and its worktrees
// at a changed primary domain, and returns the first error to warn of. Failing to
// read the worktrees is not one, as the parent's sync already landed.
func SyncEnvIfPrimaryChanged(site *config.Site, oldPrimary string) error {
	newPrimary := site.PrimaryDomain()
	if newPrimary == oldPrimary {
		return nil
	}
	if err := config.SyncSiteURL(site.Path, newPrimary, site.Secured); err != nil {
		return err
	}
	worktrees, err := gitpkg.DetectWorktrees(site.Path, oldPrimary)
	if err != nil {
		return nil
	}
	var firstErr error
	for _, wt := range worktrees {
		newWTDomain := wt.Label + "." + newPrimary
		if err := gitpkg.SyncWorktreeURL(site.Path, wt.Path, newWTDomain, site.Secured); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}
