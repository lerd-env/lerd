package cli

import (
	"path/filepath"

	"github.com/geodro/lerd/internal/config"
	"github.com/geodro/lerd/internal/feedback"
	gitpkg "github.com/geodro/lerd/internal/git"
)

// stopPausedStrays stops a paused site's stray main-checkout workers; a seam so
// a test records the stop instead of tearing real units down.
var stopPausedStrays = func(site *config.Site, workers []string) { stopWorkersByName(site, workers) }

// sweepLockSite tries a site's pause lock without waiting; a seam for a test.
var sweepLockSite = func(name string) (func(), bool) { return lockSitePause(name, false) }

// SweepPausedSites stops workers running on a paused site and returns how many.
// A site whose pause or unpause is under way holds its lock and is skipped, since
// unpause starts workers before it clears the paused flag.
func SweepPausedSites() int {
	reg, err := config.LoadSites()
	if err != nil {
		return 0
	}
	stopped := 0
	for i := range reg.Sites {
		if reg.Sites[i].Paused && !reg.Sites[i].Ignored {
			stopped += sweepPausedSite(reg.Sites[i].Name)
		}
	}
	// Only after a stop, as pause does: on every tick this would also stop an FPM
	// a shim just started for a folder that is no site.
	if stopped > 0 {
		autoStopUnusedFPMs()
	}
	return stopped
}

// sweepPausedSite stops one site's strays under its pause lock, re-reading the
// site there since an unpause may have finished after the registry was loaded.
func sweepPausedSite(name string) int {
	unlock, ok := sweepLockSite(name)
	if !ok {
		return 0
	}
	defer unlock()
	site, err := config.FindSite(name)
	if err != nil || !site.Paused {
		return 0
	}
	stopped := 0
	if strays := collectRunningWorkers(site); len(strays) > 0 {
		stopPausedStrays(site, strays)
		if err := config.AddPausedWorkers(site.Name, "", strays); err != nil {
			feedback.Warn("recording stopped workers for %s: %v", site.Name, err)
		}
		stopped += len(strays)
	}
	return stopped + sweepPausedWorktrees(site)
}

// sweepPausedWorktrees stops a paused site's stray worktree workers, recording
// them for unpause to restart.
func sweepPausedWorktrees(site *config.Site) int {
	worktrees, err := gitpkg.DetectWorktrees(site.Path, site.PrimaryDomain())
	if err != nil {
		return 0
	}
	stopped := 0
	for _, wt := range worktrees {
		wtBase := config.WorktreeUnitSlug(filepath.Base(wt.Path))
		var done []string
		for _, w := range collectRunningWorktreeWorkers(site, wt.Path) {
			// Recorded when any of its units stopped, so unpause brings that one back.
			stopped := false
			for _, ref := range checkoutWorkerUnits(site.Name, wt.Path, w) {
				if err := stopWorkerUnit(ref.unit, ref.label, site.Name+"/"+wtBase); err != nil {
					feedback.Warn("stopping %s: %v", ref.unit, err)
					continue
				}
				stopped = true
			}
			if stopped {
				done = append(done, w)
			}
		}
		if err := config.AddPausedWorkers(site.Name, wtBase, done); err != nil {
			feedback.Warn("recording stopped workers for %s/%s: %v", site.Name, wtBase, err)
		}
		stopped += len(done)
	}
	return stopped
}
