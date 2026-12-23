package cli

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/geodro/lerd/internal/config"
	gitpkg "github.com/geodro/lerd/internal/git"
	"github.com/geodro/lerd/internal/podman"
	"github.com/geodro/lerd/internal/siteops"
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

func (u *unitStates) Stop(name string) error {
	delete(u.states, name)
	return nil
}

// addGitWorktree checks out a new branch of repo at wt with plain git, as a user
// does while the watcher is down.
func addGitWorktree(t *testing.T, repo, wt string) {
	t.Helper()
	if out, err := exec.Command("git", "-C", repo, "worktree", "add", "-q", "--detach", wt).CombinedOutput(); err != nil {
		t.Fatalf("git worktree add: %v\n%s", err, out)
	}
}

// The boot scan refreshes a running dev server and starts one never started, but
// leaves a stopped one down, or every idle branch would get a server at once. A
// worktree added again at the same path counts as never started.
func TestRestoreHostProxyWorktreeServer(t *testing.T) {
	const before, after = -time.Hour, time.Hour // the unit file's age against the worktree's

	for _, c := range []struct {
		name      string
		state     string
		started   bool // lerd marked it started
		recreated bool // removed and added again since the mark
		unit      time.Duration
		wantStart bool
		wantMark  bool
	}{
		{name: "running is refreshed", state: "active", started: true, unit: after, wantStart: true, wantMark: true},
		{name: "running from before the mark is refreshed", state: "active", unit: after, wantStart: true, wantMark: true},
		{name: "never started is started", wantStart: true},
		{name: "stopped by the user stays down", started: true, unit: after, wantMark: true},
		{name: "stopped and its unit removed stays down", started: true, wantMark: true},
		{name: "crashed stays down", state: "failed", started: true, unit: after, wantMark: true},
		{name: "unit from before the mark stays down and is marked", unit: after, wantMark: true},
		{name: "recreated is started", started: true, recreated: true, wantStart: true},
		{name: "recreated over a leftover unit is started", started: true, recreated: true, unit: before, wantStart: true},
		{name: "recreated under a leftover server is started anew", state: "active", started: true, recreated: true, unit: before, wantStart: true},
	} {
		t.Run(c.name, func(t *testing.T) {
			repo := gitRepo(t, "")
			if out, err := exec.Command("git", "-C", repo, "commit", "-q", "--allow-empty", "-m", "init").CombinedOutput(); err != nil {
				t.Fatalf("git commit: %v\n%s", err, out)
			}
			wt := filepath.Join(t.TempDir(), "myapp-feat")
			addGitWorktree(t, repo, wt)
			if c.started {
				if err := gitpkg.MarkDevServerStarted(repo, wt); err != nil {
					t.Fatal(err)
				}
			}
			if c.recreated {
				if out, err := exec.Command("git", "-C", repo, "worktree", "remove", wt).CombinedOutput(); err != nil {
					t.Fatalf("git worktree remove: %v\n%s", err, out)
				}
				addGitWorktree(t, repo, wt)
			}
			site := config.Site{Name: "myapp", Path: repo, HostPort: 3000}
			unit := WorkerUnitName("myapp", wt, hostProxyWorkerName)

			prevLife, prevStart, prevWritten := podman.UnitLifecycle, startHostProxyWorktreeServer, unitWrittenAt
			t.Cleanup(func() {
				podman.UnitLifecycle, startHostProxyWorktreeServer, unitWrittenAt = prevLife, prevStart, prevWritten
			})
			units := &unitStates{states: map[string]string{unit: c.state}}
			podman.UnitLifecycle = units
			unitWrittenAt = func(u string) time.Time {
				if u != unit || c.unit == 0 {
					return time.Time{}
				}
				return gitpkg.WorktreeCreatedAt(repo, wt).Add(c.unit)
			}
			started := false
			startHostProxyWorktreeServer = func(config.Site, string) error {
				started = true
				if c.unit == before && units.states[unit] == "active" {
					t.Error("the removed worktree's server was still running at the start")
				}
				return nil
			}

			if err := RestoreHostProxyWorktreeServer(site, wt); err != nil {
				t.Fatal(err)
			}
			if started != c.wantStart {
				t.Errorf("started = %v, want %v", started, c.wantStart)
			}
			if got := gitpkg.DevServerStarted(repo, wt); got != c.wantMark {
				t.Errorf("marked started = %v, want %v", got, c.wantMark)
			}
		})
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

// Unlinking and uninstalling remove the dev server's unit without the user
// stopping it, so a site linked again must get its worktrees' servers back.
func TestDevServerStartedMark_goesWithTheSite(t *testing.T) {
	for name, drop := range map[string]func(*config.Site){
		"unlink":    func(s *config.Site) { siteops.StopSiteWorkers(s) },
		"uninstall": func(*config.Site) { forgetWorktreeDevServers() },
	} {
		t.Run(name, func(t *testing.T) {
			_, site := siteProcessFixture(t)
			repo := gitRepo(t, "")
			if out, err := exec.Command("git", "-C", repo, "commit", "-q", "--allow-empty", "-m", "init").CombinedOutput(); err != nil {
				t.Fatalf("git commit: %v\n%s", err, out)
			}
			wt := filepath.Join(t.TempDir(), "myapp-feat")
			addGitWorktree(t, repo, wt)
			site.Path = repo
			if err := config.AddSite(*site); err != nil {
				t.Fatal(err)
			}
			if err := gitpkg.MarkDevServerStarted(repo, wt); err != nil {
				t.Fatal(err)
			}

			drop(site)
			if gitpkg.DevServerStarted(repo, wt) {
				t.Error("the worktree still counts as started, so its server never comes back")
			}
		})
	}
}
