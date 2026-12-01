package cli

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/geodro/lerd/internal/config"
	"github.com/geodro/lerd/internal/podman"
)

// statefulLifecycle tracks which units run, and logs each call in order.
type statefulLifecycle struct {
	active map[string]bool
	calls  []string
}

func (f *statefulLifecycle) Start(name string) error {
	f.active[name] = true
	f.calls = append(f.calls, "start "+name)
	return nil
}
func (f *statefulLifecycle) Stop(name string) error {
	f.active[name] = false
	f.calls = append(f.calls, "stop "+name)
	return nil
}
func (f *statefulLifecycle) Restart(name string) error {
	f.calls = append(f.calls, "restart "+name)
	return nil
}
func (f *statefulLifecycle) UnitStatus(name string) (string, error) {
	if f.active[name] {
		return "active", nil
	}
	return "inactive", nil
}
func (f *statefulLifecycle) AllUnitStates() map[string]string { return nil }

// reinstallSite is devServerSite with vite and queue running, an npm install
// marker in place, and a HOME of its own, since a worker start on macOS writes
// its plist there.
func reinstallSite(t *testing.T) (string, *config.Site, *statefulLifecycle, string) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	dir := devServerSite(t, false)
	site, err := config.FindSite("myapp")
	if err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(dir, "node_modules", ".package-lock.json")
	if err := os.WriteFile(marker, []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	fake := &statefulLifecycle{active: map[string]bool{"lerd-vite-myapp": true, "lerd-queue-myapp": true}}
	podman.UnitLifecycle = fake
	t.Cleanup(func() { podman.UnitLifecycle = nil })
	return dir, site, fake, marker
}

func touchLater(t *testing.T, path string) {
	t.Helper()
	later := time.Now().Add(time.Minute)
	if err := os.Chtimes(path, later, later); err != nil {
		t.Fatal(err)
	}
}

// npm ci, from the dashboard or a terminal, replaces node_modules under a running
// vite, which keeps serving stale bundles. Once the install lands it is restarted;
// a container worker is left alone, and nothing repeats without a new install.
func TestDevServerInstallsRestartsADevServerAfterAReinstall(t *testing.T) {
	dir, site, fake, marker := reinstallSite(t)
	installs := NewDevServerInstalls()

	if err := installs.Check(site); err != nil {
		t.Fatal(err)
	}
	if len(fake.calls) != 0 {
		t.Fatalf("the first look only records the install; calls: %v", fake.calls)
	}

	// A unit written before the pre-start step existed has none until lerd start
	// rewrites it, so the restart must not count on it for the deleted config.
	if err := os.RemoveAll(filepath.Join(dir, "node_modules", ".lerd")); err != nil {
		t.Fatal(err)
	}
	touchLater(t, marker)
	if err := installs.Check(site); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(fake.calls, []string{"restart lerd-vite-myapp"}) {
		t.Errorf("want only vite restarted; calls: %v", fake.calls)
	}
	tool := config.DevServerToolInstalled(dir)
	if _, err := os.Stat(filepath.Join(dir, tool.WrapperPath)); err != nil {
		t.Errorf("generated dev server config not written back before the restart: %v", err)
	}

	if err := installs.Check(site); err != nil {
		t.Fatal(err)
	}
	if len(fake.calls) != 1 {
		t.Errorf("restarted again with no new install; calls: %v", fake.calls)
	}
}

// Yarn 1 writes no install-state file, only its integrity file in node_modules.
func TestDevServerInstallsSeesAYarnClassicInstall(t *testing.T) {
	dir, site, fake, marker := reinstallSite(t)
	if err := os.Remove(marker); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "yarn.lock"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	integrity := filepath.Join(dir, "node_modules", ".yarn-integrity")
	if err := os.WriteFile(integrity, []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	installs := NewDevServerInstalls()
	if err := installs.Check(site); err != nil {
		t.Fatal(err)
	}
	touchLater(t, integrity)
	if err := installs.Check(site); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(fake.calls, "restart lerd-vite-myapp") {
		t.Errorf("a yarn 1 install went unnoticed; calls: %v", fake.calls)
	}
}

// Mid-install the marker is gone: nothing is restarted until the install lands.
func TestDevServerInstallsWaitsWhileTheInstallRuns(t *testing.T) {
	_, site, fake, marker := reinstallSite(t)
	installs := NewDevServerInstalls()
	if err := installs.Check(site); err != nil {
		t.Fatal(err)
	}

	if err := os.Remove(marker); err != nil {
		t.Fatal(err)
	}
	if err := installs.Check(site); err != nil {
		t.Fatal(err)
	}
	if len(fake.calls) != 0 {
		t.Errorf("restarted while the install was still running; calls: %v", fake.calls)
	}
}

// A dev server that is not running is not started by an install.
func TestDevServerInstallsLeavesAStoppedDevServerStopped(t *testing.T) {
	_, site, fake, marker := reinstallSite(t)
	fake.active["lerd-vite-myapp"] = false
	installs := NewDevServerInstalls()
	if err := installs.Check(site); err != nil {
		t.Fatal(err)
	}
	touchLater(t, marker)
	if err := installs.Check(site); err != nil {
		t.Fatal(err)
	}
	if len(fake.calls) != 0 {
		t.Errorf("a stopped dev server was touched; calls: %v", fake.calls)
	}
}

// npm ci deletes the config a dev server's unit starts it with, so every start
// writes it back first; without that, the next restart fails on a missing file.
func TestRestoreDevServerFilesWritesBackTheDeletedConfig(t *testing.T) {
	dir, _, _, _ := reinstallSite(t)
	if err := os.RemoveAll(filepath.Join(dir, "node_modules", ".lerd")); err != nil {
		t.Fatal(err)
	}
	if err := RestoreDevServerFiles(dir); err != nil {
		t.Fatal(err)
	}
	tool := config.DevServerToolInstalled(dir)
	if _, err := os.Stat(filepath.Join(dir, tool.WrapperPath)); err != nil {
		t.Errorf("generated dev server config not written back: %v", err)
	}
}

func TestRestoreDevServerFilesRefusesAPathNoSiteOwns(t *testing.T) {
	reinstallSite(t)
	if err := RestoreDevServerFiles(t.TempDir()); err == nil {
		t.Error("want an error for a path no site owns")
	}
}

// The watcher can start mid-install, before any marker exists: the install that
// lands next is still one the running dev server has not seen.
func TestDevServerInstallsCatchesAnInstallRunningAtTheFirstLook(t *testing.T) {
	_, site, fake, marker := reinstallSite(t)
	if err := os.Remove(marker); err != nil {
		t.Fatal(err)
	}
	installs := NewDevServerInstalls()
	if err := installs.Check(site); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(marker, []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := installs.Check(site); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(fake.calls, "restart lerd-vite-myapp") {
		t.Errorf("the install running at the first look was missed; calls: %v", fake.calls)
	}
}

// A branch that drops the dev server worker leaves its unit running on the old
// packages; it still gets restarted, with its config written back.
func TestDevServerInstallsRestartsADevServerTheNewBranchDropped(t *testing.T) {
	dir, site, fake, marker := reinstallSite(t)
	installs := NewDevServerInstalls()
	if err := installs.Check(site); err != nil {
		t.Fatal(err)
	}

	if err := config.SaveFramework(&config.Framework{
		Name:    "testfw",
		Workers: map[string]config.FrameworkWorker{"queue": {Command: "php artisan queue:work"}},
	}); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(filepath.Join(dir, "node_modules", ".lerd")); err != nil {
		t.Fatal(err)
	}
	touchLater(t, marker)
	if err := installs.Check(site); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(fake.calls, "restart lerd-vite-myapp") {
		t.Errorf("the dropped dev server was not restarted; calls: %v", fake.calls)
	}
	tool := config.DevServerToolInstalled(dir)
	if _, err := os.Stat(filepath.Join(dir, tool.WrapperPath)); err != nil {
		t.Errorf("config not written back for the dropped dev server: %v", err)
	}
}

// The watcher checks every site every ten seconds, but a checkout's framework
// only changes when the files it is detected from do (composer update, a branch
// switch, an edit to .lerd.yaml), so it is detected again only then.
func TestDevServerInstallsDetectsAFrameworkOnlyWhenItsFilesChange(t *testing.T) {
	dir, site, _, _ := reinstallSite(t)
	detections := 0
	prev := detectFramework
	detectFramework = func(name, dir string) (*config.Framework, bool) { detections++; return prev(name, dir) }
	t.Cleanup(func() { detectFramework = prev })
	installs := NewDevServerInstalls()

	for range 3 {
		if err := installs.Check(site); err != nil {
			t.Fatal(err)
		}
	}
	if detections != 1 {
		t.Fatalf("detected %d times with nothing changed, want once", detections)
	}
	lock := filepath.Join(dir, "composer.lock")
	if err := os.WriteFile(lock, []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	touchLater(t, lock)
	if err := installs.Check(site); err != nil {
		t.Fatal(err)
	}
	if detections != 2 {
		t.Fatalf("detected %d times, want again after composer.lock changed", detections)
	}
}

// Everything the framework is resolved from moves the cache: the project's
// local overrides, the user's framework overlay, and the site's framework.
func TestDevServerInstallsRedetectsOnEveryFrameworkSource(t *testing.T) {
	dir, site, _, _ := reinstallSite(t)
	detections := 0
	prev := detectFramework
	detectFramework = func(name, dir string) (*config.Framework, bool) { detections++; return prev(name, dir) }
	t.Cleanup(func() { detectFramework = prev })
	installs := NewDevServerInstalls()
	check := func(want int, what string) {
		t.Helper()
		if err := installs.Check(site); err != nil {
			t.Fatal(err)
		}
		if detections != want {
			t.Fatalf("after %s: detected %d times, want %d", what, detections, want)
		}
	}
	check(1, "the first check")

	local := filepath.Join(dir, ".lerd.local.yaml")
	if err := os.WriteFile(local, []byte("custom_workers: {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	check(2, "adding .lerd.local.yaml")

	overlay := filepath.Join(config.FrameworksDir(), site.Framework+".yaml")
	if err := os.MkdirAll(filepath.Dir(overlay), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(overlay, []byte("name: "+site.Framework+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	check(3, "adding a user framework overlay")

	site.Framework = "other"
	check(4, "changing the site's framework")
}
