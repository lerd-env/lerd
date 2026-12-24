package watcher

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/geodro/lerd/internal/config"
	gitpkg "github.com/geodro/lerd/internal/git"
	"github.com/geodro/lerd/internal/idle"
	"github.com/geodro/lerd/internal/podman"
)

// stubUnitStatus reports the named units as running and everything else stopped,
// so a tick test can pin the ground-truth worker state behind podman.UnitStatus.
type stubUnitStatus struct{ active map[string]bool }

func (s stubUnitStatus) Start(string) error   { return nil }
func (s stubUnitStatus) Stop(string) error    { return nil }
func (s stubUnitStatus) Restart(string) error { return nil }
func (s stubUnitStatus) UnitStatus(name string) (string, error) {
	if s.active[name] {
		return "active", nil
	}
	return "inactive", nil
}
func (s stubUnitStatus) AllUnitStates() map[string]string { return nil }

// TestTick_pinnedSiteStillTicksWorktrees is the regression guard for a pinned
// site stranding its worktrees. Pinning used to `continue` past tickWorktrees, so
// a pinned site's worktree was never processed and a suspended one was never
// resumed. The tick must still walk it, proven here by the walk's own side effect:
// the stale slot of a worktree that no longer exists is pruned. Its domain
// resolving for the access feed no longer depends on the tick at all, since the
// index that answers that is refreshed for the daemon's whole life.
func TestTick_pinnedSiteStillTicksWorktrees(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())

	if err := config.AddSite(config.Site{
		Name: "myapp", Path: "/srv/myapp", PHPVersion: "8.4",
		Domains: []string{"myapp.test"}, Pinned: true,
		WorktreeIdleSuspended: map[string][]string{"gone": {"vite"}},
	}); err != nil {
		t.Fatalf("seed site: %v", err)
	}

	prevDetect, prevIndex := detectWorktrees, wtIndex
	detectWorktrees = func(string, string) ([]gitpkg.Worktree, error) {
		return []gitpkg.Worktree{{
			Branch: "feature-x", Path: "/srv/myapp/feature-x", Domain: "feature-x.myapp.test",
		}}, nil
	}
	wtIndex = newWorktreeIndex()
	t.Cleanup(func() { detectWorktrees, wtIndex = prevDetect, prevIndex })

	e := newIdleEngine(idle.NewTracker(nil))
	e.tick()
	e.wait() // a tick that does decide to act must not outlive this env

	reg, err := config.LoadSites()
	if err != nil {
		t.Fatalf("reload sites: %v", err)
	}
	if _, stale := reg.Sites[0].WorktreeIdleSuspended["gone"]; stale {
		t.Error("pinned site's worktrees were skipped by the tick")
	}
	if _, ok := wtIndex.lookup("feature-x.myapp.test"); !ok {
		t.Error("worktree domain missing from the index, so its requests would resolve to no site")
	}
}

// A proxy-only site (nginx forwards to a dev server the user runs themselves)
// has no lerd-supervised process, so idle-suspend must leave it alone rather than
// swap its vhost to the waking page and make a live site look asleep.
func TestTick_proxyOnlySiteIsNeverSuspended(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())

	cfg, err := config.LoadGlobal()
	if err != nil {
		t.Fatalf("load global: %v", err)
	}
	cfg.IdleSuspend.Enabled = true
	cfg.IdleSuspend.Timeout = "1s"
	if err := config.SaveGlobal(cfg); err != nil {
		t.Fatalf("save global: %v", err)
	}

	if err := config.AddSite(config.Site{
		Name: "nestapp", Path: "/srv/nestapp", Domains: []string{"nestapp.test"},
		HostPort: 3000,
	}); err != nil {
		t.Fatalf("seed site: %v", err)
	}

	prevDetect, prevSuspend := detectWorktrees, suspendWorkers
	detectWorktrees = func(string, string) ([]gitpkg.Worktree, error) { return nil, nil }
	suspended := false
	suspendWorkers = func(*config.Site) []string {
		suspended = true
		return nil
	}
	t.Cleanup(func() { detectWorktrees, suspendWorkers = prevDetect, prevSuspend })

	tr := idle.NewTracker(nil)
	tr.TouchSite("nestapp", time.Now().Add(-time.Hour))

	e := newIdleEngine(tr)
	e.tick()
	e.wait()

	if suspended {
		t.Error("proxy-only site was suspended; it has no supervised process to stop")
	}
	if e.suspended["nestapp"] {
		t.Error("proxy-only site should never be marked suspended")
	}
}

// TestPruneStaleWorktrees clears suspended state for a worktree that no longer
// exists while leaving a still-present one untouched, so a removed worktree stops
// showing as suspended forever.
func TestPruneStaleWorktrees(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())

	if err := config.AddSite(config.Site{
		Name: "myapp", Path: "/srv/myapp", PHPVersion: "8.4", Domains: []string{"myapp.test"},
		WorktreeIdleSuspended: map[string][]string{"gone": {"vite"}, "alive": {"vite"}},
	}); err != nil {
		t.Fatalf("seed site: %v", err)
	}

	e := newIdleEngine(idle.NewTracker(nil))
	goneKey := wtKey("myapp", "gone")
	aliveKey := wtKey("myapp", "alive")
	e.suspended[goneKey] = true
	e.suspended[aliveKey] = true

	// Only "alive" is detected this tick.
	e.pruneStaleWorktrees("myapp", map[string]bool{aliveKey: true})

	if e.suspended[goneKey] {
		t.Error("deleted worktree should be pruned from the suspended map")
	}
	if !e.suspended[aliveKey] {
		t.Error("still-present worktree must not be pruned")
	}
	reg, err := config.LoadSites()
	if err != nil {
		t.Fatalf("reload sites: %v", err)
	}
	s := reg.Sites[0]
	if _, ok := s.WorktreeIdleSuspended["gone"]; ok {
		t.Error("deleted worktree's persisted suspend slot should be cleared")
	}
	if _, ok := s.WorktreeIdleSuspended["alive"]; !ok {
		t.Error("present worktree's persisted suspend slot must remain")
	}
}

func TestWtKeyRoundTrip(t *testing.T) {
	key := wtKey("myapp", "feature-x")
	if key != "myapp/feature-x" {
		t.Fatalf("wtKey = %q, want myapp/feature-x", key)
	}
	site, wtBase, isWt := splitWtKey(key)
	if !isWt || site != "myapp" || wtBase != "feature-x" {
		t.Errorf("splitWtKey(%q) = (%q, %q, %v), want (myapp, feature-x, true)", key, site, wtBase, isWt)
	}
}

// TestTick_reconcilesStaleSuspendedCache is the regression guard for workers
// staying up on an idle site after an install. The engine boots from the
// persisted idle_suspended_workers list; if an install (re)started the workers it
// cleared that list, but the engine's in-memory cache still said suspended and it
// never re-suspended. The tick must trust the now-empty persisted list and drop
// the stale cache entry.
func TestTick_reconcilesStaleSuspendedCache(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())

	// Persisted list is empty (an install cleared it after starting the workers).
	if err := config.AddSite(config.Site{
		Name: "myapp", Path: "/srv/myapp", PHPVersion: "8.4", Domains: []string{"myapp.test"},
	}); err != nil {
		t.Fatalf("seed site: %v", err)
	}
	prev := detectWorktrees
	detectWorktrees = func(string, string) ([]gitpkg.Worktree, error) { return nil, nil }
	t.Cleanup(func() { detectWorktrees = prev })

	e := newIdleEngine(idle.NewTracker(nil))
	e.suspended["myapp"] = true // stale cache the install couldn't clear

	e.tick()
	e.wait()

	if e.suspended["myapp"] {
		t.Error("stale suspended cache should be reconciled to false against the empty persisted list")
	}
}

// TestTick_reconcilesStaleSuspendedListAgainstReality is the regression guard for
// the live wedge: workers up on an idle site after an install/boot restore that
// re-created and re-started them but left the persisted list intact. Here the list
// still says [queue] suspended while the unit is actually running. Trusting the
// list alone would keep believing the site asleep forever; the tick must verify
// reality, drop the stale list, and reconcile the cache to not-suspended.
func TestTick_reconcilesStaleSuspendedListAgainstReality(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("XDG_DATA_HOME", tmp)
	t.Setenv("XDG_CONFIG_HOME", tmp)

	dir := filepath.Join(tmp, "site")
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".lerd.yaml"), []byte("framework: laravel\n"), 0644); err != nil {
		t.Fatal(err)
	}
	proj, err := config.LoadProjectConfig(dir)
	if err != nil {
		t.Fatal(err)
	}
	proj.CustomWorkers = map[string]config.FrameworkWorker{"queue": {Command: "php artisan queue:work"}}
	if err := config.SaveProjectConfig(dir, proj); err != nil {
		t.Fatal(err)
	}

	// Persisted list still claims queue suspended (the restore path never cleared it).
	if err := config.AddSite(config.Site{
		Name: "myapp", Path: dir, PHPVersion: "8.4", Domains: []string{"myapp.test"},
		Framework: "laravel", IdleSuspendedWorkers: []string{"queue"},
	}); err != nil {
		t.Fatalf("seed site: %v", err)
	}
	prev := detectWorktrees
	detectWorktrees = func(string, string) ([]gitpkg.Worktree, error) { return nil, nil }
	t.Cleanup(func() { detectWorktrees = prev })

	// queue unit is actually running, contradicting the suspended claim.
	podman.UnitLifecycle = stubUnitStatus{active: map[string]bool{"lerd-queue-myapp": true}}
	t.Cleanup(func() { podman.UnitLifecycle = nil })

	e := newIdleEngine(idle.NewTracker(nil))
	e.suspended["myapp"] = true

	e.tick()
	e.wait()

	if e.suspended["myapp"] {
		t.Error("stale suspended list with a running worker must reconcile to not-suspended")
	}
	site, err := config.FindSite("myapp")
	if err != nil {
		t.Fatalf("reload: %v", err)
	}
	if len(site.IdleSuspendedWorkers) != 0 {
		t.Errorf("stale persisted list should be cleared, got %v", site.IdleSuspendedWorkers)
	}
}

// A worker started while its site sleeps leaves the rest still asleep, such as a
// dev server kept nowhere but on the record. Clearing the record would strand
// them, so the tick wakes them instead and the timer puts all to sleep together.
func TestTick_wakesTheRestWhenAWorkerStartsWhileAsleep(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("XDG_DATA_HOME", tmp)
	t.Setenv("XDG_CONFIG_HOME", tmp)
	dir := filepath.Join(tmp, "site")
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".lerd.yaml"), []byte("framework: laravel\n"), 0644); err != nil {
		t.Fatal(err)
	}
	proj, err := config.LoadProjectConfig(dir)
	if err != nil {
		t.Fatal(err)
	}
	proj.CustomWorkers = map[string]config.FrameworkWorker{
		"queue":   {Command: "php artisan queue:work"},
		"horizon": {Command: "php artisan horizon"},
	}
	if err := config.SaveProjectConfig(dir, proj); err != nil {
		t.Fatal(err)
	}
	if err := config.AddSite(config.Site{
		Name: "myapp", Path: dir, PHPVersion: "8.4", Domains: []string{"myapp.test"},
		Framework: "laravel", IdleSuspendedWorkers: []string{"queue"},
	}); err != nil {
		t.Fatalf("seed site: %v", err)
	}
	prev := detectWorktrees
	detectWorktrees = func(string, string) ([]gitpkg.Worktree, error) { return nil, nil }
	t.Cleanup(func() { detectWorktrees = prev })
	podman.UnitLifecycle = stubUnitStatus{active: map[string]bool{"lerd-horizon-myapp": true}}
	t.Cleanup(func() { podman.UnitLifecycle = nil })
	var woke []string
	prevResume := resumeWorkers
	t.Cleanup(func() { resumeWorkers = prevResume })
	resumeWorkers = func(_ *config.Site, workers []string) { woke = workers }

	e := newIdleEngine(idle.NewTracker(nil))
	e.suspended["myapp"] = true
	e.tick()
	e.wait()

	if len(woke) != 1 || woke[0] != "queue" {
		t.Errorf("woke %v, want the queue still asleep brought back", woke)
	}
}

// The reconcile must be skipped while a suspend/resume goroutine is mid-flight, so
// a slow build isn't second-guessed before it has persisted its result.
func TestTick_reconcileSkippedWhileInFlight(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())

	if err := config.AddSite(config.Site{
		Name: "myapp", Path: "/srv/myapp", PHPVersion: "8.4", Domains: []string{"myapp.test"},
	}); err != nil {
		t.Fatalf("seed site: %v", err)
	}
	prev := detectWorktrees
	detectWorktrees = func(string, string) ([]gitpkg.Worktree, error) { return nil, nil }
	t.Cleanup(func() { detectWorktrees = prev })

	e := newIdleEngine(idle.NewTracker(nil))
	e.suspended["myapp"] = true
	e.inFlight["myapp"] = true // a suspend goroutine is still running

	e.tick()

	if !e.suspended["myapp"] {
		t.Error("reconcile must not run while the site is in-flight")
	}
}

// A worktree whose persisted slot was cleared (its worker restarted outside the
// engine) must likewise have its stale suspended cache reconciled away.
func TestTickWorktrees_reconcilesStaleSuspendedCache(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())

	if err := config.AddSite(config.Site{
		Name: "myapp", Path: "/srv/myapp", PHPVersion: "8.4", Domains: []string{"myapp.test"},
	}); err != nil {
		t.Fatalf("seed site: %v", err)
	}
	prev := detectWorktrees
	detectWorktrees = func(string, string) ([]gitpkg.Worktree, error) {
		return []gitpkg.Worktree{{
			Branch: "feature-x", Path: "/srv/myapp/feature-x", Domain: "feature-x.myapp.test",
		}}, nil
	}
	t.Cleanup(func() { detectWorktrees = prev })

	e := newIdleEngine(idle.NewTracker(nil))
	key := wtKey("myapp", config.WorktreeUnitSlug("feature-x"))
	e.suspended[key] = true // stale: persisted WorktreeIdleSuspended has no entry

	e.tick()
	e.wait()

	if e.suspended[key] {
		t.Error("stale worktree suspended cache should be reconciled to false")
	}
}

// TestResumeAllSuspended_preservesInFlightList guards the toggle-off stranding
// bug: while a suspend is in-flight, ResumeAllSuspended must not clear its
// persisted list (resume no-ops on the inFlight guard and the drain retries).
func TestResumeAllSuspended_preservesInFlightList(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	podman.UnitLifecycle = stubUnitStatus{active: map[string]bool{}}
	t.Cleanup(func() { podman.UnitLifecycle = nil })

	if err := config.AddSite(config.Site{
		Name: "myapp", Path: "/srv/myapp", PHPVersion: "8.4", Domains: []string{"myapp.test"},
		IdleSuspendedWorkers: []string{"queue"},
	}); err != nil {
		t.Fatalf("seed site: %v", err)
	}

	e := newIdleEngine(idle.NewTracker(nil))
	e.mu.Lock()
	e.suspended["myapp"] = false // not yet set by the in-flight suspend
	e.inFlight["myapp"] = true
	e.mu.Unlock()

	e.ResumeAllSuspended()

	site, err := config.FindSite("myapp")
	if err != nil {
		t.Fatalf("reload: %v", err)
	}
	if len(site.IdleSuspendedWorkers) == 0 {
		t.Error("cleared an in-flight suspend's list, stranding it")
	}
}

// Every slow worker operation the engine backgrounds must run in a goroutine that
// wait() covers. One that doesn't goes on resolving systemd paths and shelling out
// after whatever started it has returned, which in a test is once the temp XDG
// environment is gone, so its units land in the developer's real home. Each case
// holds its operation open and proves wait() blocks until it is let go; revert any
// of the four to a bare `go` and wait() returns early and the case fails.
func TestSpawnedWork_isTrackedByWait(t *testing.T) {
	const wtBase = "feature-x"
	wtPath := "/srv/myapp/" + wtBase

	cases := []struct {
		name    string
		hold    func(t *testing.T, entered, release chan struct{})
		trigger func(e *idleEngine)
	}{
		{
			name: "suspend",
			hold: func(t *testing.T, entered, release chan struct{}) {
				prev := suspendWorkers
				suspendWorkers = func(*config.Site) []string { close(entered); <-release; return nil }
				t.Cleanup(func() { suspendWorkers = prev })
			},
			trigger: func(e *idleEngine) { e.suspend("myapp") },
		},
		{
			name: "resume",
			hold: func(t *testing.T, entered, release chan struct{}) {
				prev := resumeWorkers
				resumeWorkers = func(*config.Site, []string) { close(entered); <-release }
				t.Cleanup(func() { resumeWorkers = prev })
			},
			trigger: func(e *idleEngine) {
				e.suspended["myapp"] = true
				e.resume("myapp")
			},
		},
		{
			name: "suspend worktree",
			hold: func(t *testing.T, entered, release chan struct{}) {
				prev := suspendWorktreeWorkers
				suspendWorktreeWorkers = func(*config.Site, string) []string { close(entered); <-release; return nil }
				t.Cleanup(func() { suspendWorktreeWorkers = prev })
			},
			trigger: func(e *idleEngine) { e.suspendWorktree("myapp", wtBase, wtPath) },
		},
		{
			name: "resume worktree",
			hold: func(t *testing.T, entered, release chan struct{}) {
				prev := resumeWorktreeWorkers
				resumeWorktreeWorkers = func(*config.Site, string, []string) { close(entered); <-release }
				t.Cleanup(func() { resumeWorktreeWorkers = prev })
			},
			trigger: func(e *idleEngine) {
				e.suspended[wtKey("myapp", wtBase)] = true
				e.resumeWorktree("myapp", wtBase, wtPath)
			},
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Setenv("XDG_DATA_HOME", t.TempDir())
			t.Setenv("XDG_CONFIG_HOME", t.TempDir())
			if err := config.AddSite(config.Site{
				Name: "myapp", Path: "/srv/myapp", PHPVersion: "8.4", Domains: []string{"myapp.test"},
			}); err != nil {
				t.Fatalf("seed site: %v", err)
			}
			entered, release := make(chan struct{}), make(chan struct{})
			c.hold(t, entered, release)

			e := newIdleEngine(idle.NewTracker(nil))
			c.trigger(e)
			<-entered // the goroutine is now inside the operation we hold open

			returned := make(chan struct{})
			go func() { e.wait(); close(returned) }()
			select {
			case <-returned:
				t.Fatal("wait returned while the work was still running, so its goroutine is untracked")
			case <-time.After(50 * time.Millisecond):
			}

			close(release)
			select {
			case <-returned:
			case <-time.After(2 * time.Second):
				t.Fatal("wait did not return once the work finished")
			}
		})
	}
}

// The tick loop is waited on too, so a session's evaluations can't run on into a
// torn-down environment either. It ends only when the session is cancelled, which
// is what makes wait() the basis of a clean shutdown and not just a test aid.
func TestStart_tickLoopIsTrackedUntilCancelled(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	prev := detectWorktrees
	detectWorktrees = func(string, string) ([]gitpkg.Worktree, error) { return nil, nil }
	t.Cleanup(func() { detectWorktrees = prev })

	e := newIdleEngine(idle.NewTracker(nil))
	ctx, cancel := context.WithCancel(context.Background())
	e.start(ctx)

	returned := make(chan struct{})
	go func() { e.wait(); close(returned) }()
	select {
	case <-returned:
		t.Fatal("wait returned while the tick loop was still running, so it is untracked")
	case <-time.After(50 * time.Millisecond):
	}

	cancel()
	select {
	case <-returned:
	case <-time.After(2 * time.Second):
		t.Fatal("wait did not return once the session was cancelled")
	}
}

func TestSplitWtKey_mainSite(t *testing.T) {
	site, wtBase, isWt := splitWtKey("myapp")
	if isWt || site != "myapp" || wtBase != "" {
		t.Errorf("splitWtKey(myapp) = (%q, %q, %v), want (myapp, \"\", false)", site, wtBase, isWt)
	}
}

// Turning idle-suspend off wakes every sleeping site, but never a paused one: a
// sleep list a paused site still carries (from an older lerd that didn't hand it
// to the pause) goes into its paused workers for unpause to restart.
func TestResumeAllSuspended_leavesPausedSiteAsleep(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	if err := config.AddSite(config.Site{
		Name: "myapp", Path: "/srv/myapp", PHPVersion: "8.4", Domains: []string{"myapp.test"},
		Paused: true, PausedWorkers: []string{"queue"},
		IdleSuspendedWorkers:  []string{"schedule"},
		WorktreeIdleSuspended: map[string][]string{"feature-x": {"vite"}},
	}); err != nil {
		t.Fatalf("seed site: %v", err)
	}
	prevDetect, prevResume, prevResumeWt := detectWorktrees, resumeWorkers, resumeWorktreeWorkers
	t.Cleanup(func() { detectWorktrees, resumeWorkers, resumeWorktreeWorkers = prevDetect, prevResume, prevResumeWt })
	detectWorktrees = func(string, string) ([]gitpkg.Worktree, error) {
		return []gitpkg.Worktree{{Path: "/srv/myapp/feature-x"}}, nil
	}
	var woke []string
	resumeWorkers = func(_ *config.Site, w []string) { woke = append(woke, w...) }
	resumeWorktreeWorkers = func(_ *config.Site, _ string, w []string) { woke = append(woke, w...) }

	e := newIdleEngine(idle.NewTracker(nil))
	e.ResumeAllSuspended()
	e.wait()

	if len(woke) != 0 {
		t.Errorf("woke %v on a paused site", woke)
	}
	site, err := config.FindSite("myapp")
	if err != nil {
		t.Fatal(err)
	}
	if len(site.IdleSuspendedWorkers) != 0 || len(site.WorktreeIdleSuspended) != 0 {
		t.Errorf("sleep lists kept, the drain would retry them: %v %v", site.IdleSuspendedWorkers, site.WorktreeIdleSuspended)
	}
	if !slices.Contains(site.PausedWorkers, "schedule") || !slices.Contains(site.PausedWorkers, "queue") {
		t.Errorf("paused workers %v, want queue and schedule for unpause", site.PausedWorkers)
	}
}

// PHP answers normally while a site's workers are still restarting, so only the
// request that starts the resume counts as the wake, not the ones that follow.
func TestOnActivity_reportsAWakeOncePerResume(t *testing.T) {
	wt := gitpkg.Worktree{Branch: "feat", Path: "/srv/myapp/myapp-feat", Domain: "feat.myapp.test"}
	for _, key := range []string{"myapp", wtKey("myapp", "myapp-feat")} {
		t.Run(key, func(t *testing.T) {
			seedSiteWithWorktree(t, []gitpkg.Worktree{wt}, nil).refresh()
			entered, release := make(chan struct{}), make(chan struct{})
			prevSite, prevWt := resumeWorkers, resumeWorktreeWorkers
			resumeWorkers = func(*config.Site, []string) { close(entered); <-release }
			resumeWorktreeWorkers = func(*config.Site, string, []string) { close(entered); <-release }
			t.Cleanup(func() { resumeWorkers, resumeWorktreeWorkers = prevSite, prevWt })

			e := newIdleEngine(idle.NewTracker(nil))
			e.suspended[key] = true
			first := e.OnActivity(key)
			<-entered
			during := e.OnActivity(key)
			close(release)
			e.wait()

			if !first {
				t.Error("the request that started the resume was not reported as a wake")
			}
			if during {
				t.Error("a request during the same resume was reported as another wake")
			}
			if e.OnActivity(key) {
				t.Error("a request after the resume was reported as a wake")
			}
		})
	}
}
