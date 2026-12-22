package cli

import (
	"os"
	"path/filepath"
	"slices"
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

// A reconcile (the watcher's boot scan) refreshes a running worktree dev server
// and starts one lerd never started, but never brings back one lerd started that
// is now down: that started a dev server per idle branch at once.
func TestRestoreHostProxyWorktreeServer(t *testing.T) {
	unit := config.WorkerUnit(hostProxyWorkerName, "myapp", "myapp-feat")

	for _, c := range []struct {
		name         string
		state        string
		started      bool // lerd marked it started
		unitWritten  bool
		wantStart    bool
		wantMarkSeen bool
	}{
		{name: "running is refreshed", state: "active", started: true, unitWritten: true, wantStart: true, wantMarkSeen: true},
		{name: "never started is started", state: "inactive", wantStart: true},
		{name: "stopped by the user stays down", state: "inactive", started: true, unitWritten: true, wantMarkSeen: true},
		{name: "stopped and its unit removed stays down", state: "inactive", started: true, wantMarkSeen: true},
		{name: "crashed stays down", state: "failed", started: true, unitWritten: true, wantMarkSeen: true},
		{name: "unit from before the mark stays down and is marked", state: "inactive", unitWritten: true, wantMarkSeen: true},
	} {
		t.Run(c.name, func(t *testing.T) {
			registerSite(t, "myapp", "/srv/myapp")
			site := config.Site{Name: "myapp", Path: "/srv/myapp", HostPort: 3000}
			if c.started {
				site.WorktreeHostStarted = []string{"myapp-feat"}
				if err := config.MarkWorktreeHostStarted("myapp", "myapp-feat"); err != nil {
					t.Fatal(err)
				}
			}
			prevLife, prevStart, prevWritten := podman.UnitLifecycle, startHostProxyWorktreeServer, hostProxyUnitWritten
			t.Cleanup(func() {
				podman.UnitLifecycle, startHostProxyWorktreeServer, hostProxyUnitWritten = prevLife, prevStart, prevWritten
			})
			podman.UnitLifecycle = &unitStates{states: map[string]string{unit: c.state}}
			hostProxyUnitWritten = func(u string) bool { return c.unitWritten && u == unit }
			started := false
			startHostProxyWorktreeServer = func(config.Site, string) error { started = true; return nil }

			if err := RestoreHostProxyWorktreeServer(site, "/srv/myapp-feat"); err != nil {
				t.Fatal(err)
			}
			if started != c.wantStart {
				t.Errorf("started = %v, want %v", started, c.wantStart)
			}
			s, err := config.FindSite("myapp")
			if err != nil {
				t.Fatal(err)
			}
			if got := slices.Contains(s.WorktreeHostStarted, "myapp-feat"); got != c.wantMarkSeen {
				t.Errorf("marked started = %v, want %v", got, c.wantMarkSeen)
			}
		})
	}
}

// Removing a worktree forgets its started mark, so a new one of the same name
// added while the watcher is down still gets its dev server at the next boot.
func TestReleaseWorktreeHostPort_forgetsTheStartedMark(t *testing.T) {
	registerSite(t, "myapp", "/srv/myapp")
	for _, base := range []string{"myapp-feat", "myapp-other", "myapp-feat"} {
		if err := config.MarkWorktreeHostStarted("myapp", base); err != nil {
			t.Fatal(err)
		}
	}
	if err := config.ReleaseWorktreeHostPort("myapp", "myapp-feat"); err != nil {
		t.Fatal(err)
	}
	s, err := config.FindSite("myapp")
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(s.WorktreeHostStarted, []string{"myapp-other"}) {
		t.Errorf("WorktreeHostStarted = %v, want [myapp-other]", s.WorktreeHostStarted)
	}
}

// `lerd worker start app` in a host-proxy worktree starts that worktree's dev
// server; no framework declares the app worker, so the generic path refused it.
func TestRunWorkerStart_appInAHostProxyWorktree(t *testing.T) {
	mainRepo := t.TempDir()
	worktree := filepath.Join(t.TempDir(), "myapp-feat")
	wtMeta := filepath.Join(mainRepo, ".git", "worktrees", "feat")
	for _, d := range []string{wtMeta, worktree} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(wtMeta, "gitdir"), []byte(filepath.Join(worktree, ".git")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	registerSite(t, "myapp", mainRepo)
	if err := config.SetSiteHostPort("myapp", 3000, 0); err != nil {
		t.Fatal(err)
	}
	prev := startHostProxyWorktreeServer
	t.Cleanup(func() { startHostProxyWorktreeServer = prev })
	var startedAt string
	startHostProxyWorktreeServer = func(s config.Site, wtPath string) error {
		if s.Name != "myapp" {
			t.Errorf("started for site %q, want myapp", s.Name)
		}
		startedAt = wtPath
		return nil
	}

	t.Chdir(worktree)
	if err := runWorkerStart(hostProxyWorkerName, workerTarget{}, nil); err != nil {
		t.Fatal(err)
	}
	if !config.SamePath(startedAt, worktree) {
		t.Errorf("started at %q, want the worktree %q", startedAt, worktree)
	}

	cwd, _ := os.Getwd()
	for _, c := range []struct {
		name   string
		worker string
		target workerTarget
	}{
		{"another worker", "vite", workerTarget{}},
		{"one instance", hostProxyWorkerName, workerTarget{instance: "eu"}},
	} {
		if _, ok := hostProxyWorktreeApp(cwd, c.worker, c.target); ok {
			t.Errorf("%s: routed to the worktree dev server", c.name)
		}
	}
	if _, ok := hostProxyWorktreeApp(mainRepo, hostProxyWorkerName, workerTarget{}); ok {
		t.Error("the parent checkout routed to the worktree dev server")
	}
}
