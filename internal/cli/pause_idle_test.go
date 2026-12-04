package cli

import (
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
