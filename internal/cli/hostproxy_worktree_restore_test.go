package cli

import (
	"testing"

	"github.com/geodro/lerd/internal/config"
	"github.com/geodro/lerd/internal/podman"
)

// unitStates answers UnitStatus from a fixed map, inactive for anything else.
type unitStates struct {
	fakeUnitLifecycle
	states map[string]string
}

func (u *unitStates) UnitStatus(name string) (string, error) {
	if s, ok := u.states[name]; ok {
		return s, nil
	}
	return "inactive", nil
}

// A reconcile (the watcher's boot scan) must bring back only the worktree dev
// servers that were running, never start one for every worktree of every
// host-proxy site: that started a dev server per idle branch at once.
func TestRestoreHostProxyWorktreeServer_refreshesOnlyARunningServer(t *testing.T) {
	registerSite(t, "myapp", "/srv/myapp")
	site := config.Site{Name: "myapp", Path: "/srv/myapp", HostPort: 3000}
	unit := config.WorkerUnit(hostProxyWorkerName, "myapp", "myapp-feat")

	for _, c := range []struct {
		state     string
		wantStart bool
	}{
		{"inactive", false},
		{"failed", false},
		{"active", true},
	} {
		t.Run(c.state, func(t *testing.T) {
			prevLife, prevStart := podman.UnitLifecycle, startHostProxyWorktreeServer
			t.Cleanup(func() { podman.UnitLifecycle, startHostProxyWorktreeServer = prevLife, prevStart })
			podman.UnitLifecycle = &unitStates{states: map[string]string{unit: c.state}}
			started := false
			startHostProxyWorktreeServer = func(config.Site, string) error { started = true; return nil }

			if err := RestoreHostProxyWorktreeServer(site, "/srv/myapp-feat"); err != nil {
				t.Fatal(err)
			}
			if started != c.wantStart {
				t.Errorf("started = %v, want %v", started, c.wantStart)
			}
		})
	}
}
