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

// SweepPausedSites stops workers running on a paused site and returns how many.
// One is stopped only when the previous sweep (in seen) saw it too, since an
// unpause starts workers before it clears the paused flag.
func SweepPausedSites(seen map[string]bool) int {
	reg, err := config.LoadSites()
	if err != nil {
		return 0
	}
	now := map[string]bool{}
	stopped := 0
	for i := range reg.Sites {
		site := &reg.Sites[i]
		if !site.Paused || site.Ignored {
			continue
		}
		if strays := confirmedStrays(site.Name, collectRunningWorkers(site), seen, now); len(strays) > 0 {
			stopPausedStrays(site, strays)
			if err := config.AddPausedWorkers(site.Name, strays); err != nil {
				feedback.Warn("recording stopped workers for %s: %v", site.Name, err)
			}
			stopped += len(strays)
		}
		stopped += sweepPausedWorktrees(site, seen, now)
	}
	clear(seen)
	for k := range now {
		seen[k] = true
	}
	// Only after a stop, as pause does: on every tick this would also stop an FPM
	// a shim just started for a folder that is no site.
	if stopped > 0 {
		autoStopUnusedFPMs()
	}
	return stopped
}

// sweepPausedWorktrees stops a paused site's stray worktree workers. Nothing is
// recorded for them: unpause restarts a worktree's workers on its own.
func sweepPausedWorktrees(site *config.Site, seen, now map[string]bool) int {
	worktrees, err := gitpkg.DetectWorktrees(site.Path, site.PrimaryDomain())
	if err != nil {
		return 0
	}
	stopped := 0
	for _, wt := range worktrees {
		wtBase := config.WorktreeUnitSlug(filepath.Base(wt.Path))
		strays := confirmedStrays(site.Name+"/"+wtBase, collectRunningWorktreeWorkers(site, wt.Path), seen, now)
		for _, w := range strays {
			unit := "lerd-" + w + "-" + site.Name + "-" + wtBase
			if err := stopWorkerUnit(unit, w, site.Name+"/"+wtBase); err != nil {
				feedback.Warn("stopping %s: %v", unit, err)
				continue
			}
			stopped++
		}
	}
	return stopped
}

// confirmedStrays records every running worker under prefix in now and returns
// the ones seen already holds from the previous sweep.
func confirmedStrays(prefix string, running []string, seen, now map[string]bool) []string {
	var strays []string
	for _, w := range running {
		key := prefix + "|" + w
		now[key] = true
		if seen[key] {
			strays = append(strays, w)
		}
	}
	return strays
}
