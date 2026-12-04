package cli

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/geodro/lerd/internal/config"
	"github.com/geodro/lerd/internal/podman"
)

// Pausing a site idle-suspend had put to sleep hands its sleeping workers to the
// pause, so turning idle-suspend off can't wake a paused site and unpause still
// brings them back.
func TestPauseSite_takesOverIdleSuspendedWorkers(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	stubResumePHP(t, nil, true)
	podman.UnitLifecycle = &statefulLifecycle{active: map[string]bool{}}
	t.Cleanup(func() { podman.UnitLifecycle = nil })

	if err := config.AddSite(config.Site{
		Name: "app", Path: t.TempDir(), Domains: []string{"app.test"}, PHPVersion: "8.4",
		IdleSuspendedWorkers:  []string{"schedule", "vite"},
		WorktreeIdleSuspended: map[string][]string{"app-feature": {"vite"}},
	}); err != nil {
		t.Fatal(err)
	}

	if err := PauseSite("app"); err != nil {
		t.Fatal(err)
	}

	site, err := config.FindSite("app")
	if err != nil {
		t.Fatal(err)
	}
	if len(site.IdleSuspendedWorkers) != 0 || len(site.WorktreeIdleSuspended) != 0 {
		t.Errorf("paused site still idle-suspended: %v %v", site.IdleSuspendedWorkers, site.WorktreeIdleSuspended)
	}
	for _, w := range []string{"schedule", "vite"} {
		if !slices.Contains(site.PausedWorkers, w) {
			t.Errorf("paused workers %v miss %q, unpause would never restart it", site.PausedWorkers, w)
		}
	}
}

// A worktree's sleeping worker is not one unpause starts on its own (only
// opted-in ones are), so the pause records it and unpause brings it back.
func TestPauseSite_worktreeWorkersComeBackOnUnpause(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	stubResumePHP(t, nil, true)
	stubInstalledPHP(t, "8.4")
	podman.UnitLifecycle = &statefulLifecycle{active: map[string]bool{}}
	t.Cleanup(func() { podman.UnitLifecycle = nil })

	site := filepath.Join(t.TempDir(), "app")
	wt := filepath.Join(t.TempDir(), "app-feature")
	makeWorktree(t, site, wt, "feature")
	if err := os.WriteFile(filepath.Join(site, ".git", "worktrees", "feature", "HEAD"), []byte("ref: refs/heads/feature\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := config.AddSite(config.Site{
		Name: "app", Path: site, Domains: []string{"app.test"}, PHPVersion: "8.4",
		WorktreeIdleSuspended: map[string][]string{"app-feature": {"queue"}},
	}); err != nil {
		t.Fatal(err)
	}
	type call struct {
		path    string
		workers []string
	}
	var resumed []call
	prev := resumePausedWorktree
	resumePausedWorktree = func(_ *config.Site, wtPath string, workers []string) {
		resumed = append(resumed, call{wtPath, workers})
	}
	t.Cleanup(func() { resumePausedWorktree = prev })

	if err := PauseSite("app"); err != nil {
		t.Fatal(err)
	}
	if err := UnpauseSite("app"); err != nil {
		t.Fatal(err)
	}

	if len(resumed) != 1 || resumed[0].path != wt || !slices.Equal(resumed[0].workers, []string{"queue"}) {
		t.Errorf("unpause resumed %+v, want queue in %s", resumed, wt)
	}
	s, err := config.FindSite("app")
	if err != nil {
		t.Fatal(err)
	}
	if len(s.PausedWorktreeWorkers) != 0 {
		t.Errorf("unpause left %v recorded", s.PausedWorktreeWorkers)
	}
}
