//go:build linux

package cli

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/geodro/lerd/internal/config"
	"github.com/geodro/lerd/internal/podman"
	"github.com/geodro/lerd/internal/services"
)

// captureWriteMgr records every WriteServiceUnitIfChanged call so a test can
// assert which unit name and content the production code wrote.
type captureWriteMgr struct {
	stopTrackingMgr
	writes      []writeCall
	enabled     []string
	on          []string
	writeChange bool
}

type writeCall struct {
	name    string
	content string
}

func (c *captureWriteMgr) WriteServiceUnitIfChanged(name, content string) (bool, error) {
	c.writes = append(c.writes, writeCall{name: name, content: content})
	return c.writeChange, nil
}
func (c *captureWriteMgr) IsEnabled(name string) bool { return slices.Contains(c.on, name) }
func (c *captureWriteMgr) Enable(name string) error {
	c.enabled = append(c.enabled, name)
	return nil
}

func swapServiceMgr(t *testing.T, m services.ServiceManager) {
	t.Helper()
	prev := services.Mgr
	services.Mgr = m
	t.Cleanup(func() { services.Mgr = prev })
}

// TestRestoreWorker_parentPath_writesParentUnit pins the regression-free
// case: a parent-path restore should produce lerd-<worker>-<site> exactly
// like before the workerUnitName refactor.
func TestRestoreWorker_parentPath_writesParentUnit(t *testing.T) {
	registerSite(t, "ws", "/p/ws")
	mgr := &captureWriteMgr{writeChange: true}
	swapServiceMgr(t, mgr)

	w := config.FrameworkWorker{Command: "npm run dev", Host: true, Label: "Vite"}
	restoreWorker("ws", "/p/ws", "8.4", "vite", w)

	if len(mgr.writes) == 0 {
		t.Fatal("expected at least one WriteServiceUnitIfChanged call")
	}
	if got := mgr.writes[0].name; got != "lerd-vite-ws" {
		t.Errorf("got unit %q, want %q", got, "lerd-vite-ws")
	}
	if !strings.Contains(mgr.writes[0].content, "WorkingDirectory=/p/ws") {
		t.Errorf("expected WorkingDirectory=/p/ws in unit content, got %q", mgr.writes[0].content)
	}
}

// TestRestoreWorker_worktreePath_writesSuffixedUnit pins the fix: when
// restoreWorker is invoked for a worktree path under the parent site, the
// produced unit must be lerd-<worker>-<site>-<wtBase> with WorkingDirectory
// set to the worktree path. Pre-fix, restoreWorker built the parent-shaped
// unit name from siteName alone, so per-worktree workers couldn't survive
// a daemon restart cleanly.
func TestRestoreWorker_worktreePath_writesSuffixedUnit(t *testing.T) {
	registerSite(t, "ws", "/p/ws")
	mgr := &captureWriteMgr{writeChange: true}
	swapServiceMgr(t, mgr)

	w := config.FrameworkWorker{Command: "npm run dev", Host: true, Label: "Vite"}
	restoreWorker("ws", "/p/ws/main", "8.4", "vite", w)

	if len(mgr.writes) == 0 {
		t.Fatal("expected at least one WriteServiceUnitIfChanged call")
	}
	if got := mgr.writes[0].name; got != "lerd-vite-ws-main" {
		t.Errorf("got unit %q, want %q", got, "lerd-vite-ws-main")
	}
	if !strings.Contains(mgr.writes[0].content, "WorkingDirectory=/p/ws/main") {
		t.Errorf("expected WorkingDirectory=/p/ws/main in unit content, got %q", mgr.writes[0].content)
	}
	// The systemd Description should reflect the worktree label so users
	// can tell parent and worktree units apart in journalctl / systemctl.
	if !strings.Contains(mgr.writes[0].content, "ws/main") {
		t.Errorf("expected ws/main label in unit content for worktree, got %q", mgr.writes[0].content)
	}
}

// TestRestoreWorker_autostartDisabled_doesNotArmBoot pins issue #1531: a worker
// unit written while autostart is off must not be enabled. Enabling drops the
// default.target.wants symlink back in, so the next boot starts the worker with
// no lerd services behind it and systemd restarts it forever.
func TestRestoreWorker_autostartDisabled_doesNotArmBoot(t *testing.T) {
	registerSite(t, "ws", "/p/ws")
	setAutostart(t, false)
	mgr := &captureWriteMgr{writeChange: true}
	swapServiceMgr(t, mgr)

	restoreWorker("ws", "/p/ws", "8.4", "horizon", config.FrameworkWorker{Command: "php artisan horizon"})

	if len(mgr.enabled) != 0 {
		t.Errorf("enabled %v, want nothing enabled while autostart is off", mgr.enabled)
	}
}

// The gate must not swallow the normal case: with autostart on, a freshly
// written worker unit is still armed for login start.
func TestRestoreWorker_autostartEnabled_armsBoot(t *testing.T) {
	registerSite(t, "ws", "/p/ws")
	setAutostart(t, true)
	mgr := &captureWriteMgr{writeChange: true}
	swapServiceMgr(t, mgr)

	restoreWorker("ws", "/p/ws", "8.4", "horizon", config.FrameworkWorker{Command: "php artisan horizon"})

	if len(mgr.enabled) != 1 || mgr.enabled[0] != "lerd-horizon-ws" {
		t.Errorf("enabled %v, want [lerd-horizon-ws]", mgr.enabled)
	}
}

// TestRestoreWorker_devServer_keepsTheGeneratedConfig pins issue #1685: the
// unit `lerd start` rewrites must carry the dev server flags, or the worker
// comes back on its own port with no generated config and the site's page is
// refused every asset it asks for.
func TestRestoreWorker_devServer_keepsTheGeneratedConfig(t *testing.T) {
	site := t.TempDir()
	if err := os.MkdirAll(filepath.Join(site, "node_modules", "vite"), 0o755); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{
		"vite.config.js": "export default {};\n",
		"package.json":   `{"scripts":{"dev":"vite"}}`,
	} {
		if err := os.WriteFile(filepath.Join(site, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	registerSite(t, "ws", site)
	mgr := &captureWriteMgr{writeChange: true}
	swapServiceMgr(t, mgr)

	w := config.FrameworkWorker{Command: "npm run dev", Host: true, Label: "Vite"}
	restoreWorker("ws", site, "8.4", "vite", w)

	if len(mgr.writes) == 0 {
		t.Fatal("expected at least one WriteServiceUnitIfChanged call")
	}
	content := mgr.writes[0].content
	for _, want := range []string{"--config node_modules/.lerd/vite.config.mjs", "--port ", "--strictPort"} {
		if !strings.Contains(content, want) {
			t.Errorf("expected %q in unit content, got %q", want, content)
		}
	}
	if _, err := os.Stat(filepath.Join(site, "node_modules", ".lerd", "vite.config.mjs")); err != nil {
		t.Errorf("expected the generated config on disk: %v", err)
	}
}

// A worker saved in .lerd.yaml is stopped on lerd start once its rules stop
// holding, Horizon after the site moved off Redis, and written back once they
// hold again.
func TestRestoreSavedWorker_followsTheRules(t *testing.T) {
	dir := t.TempDir()
	registerSite(t, "hq", dir)
	if err := os.WriteFile(filepath.Join(dir, "composer.json"), []byte(`{"require": {"laravel/horizon": "^5.0"}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	horizon := config.FrameworkWorker{
		Command: "php artisan horizon",
		Check:   &config.FrameworkRule{Composer: "laravel/horizon", WhenEnv: "QUEUE_CONNECTION=redis"},
	}
	writeEnv := func(conn string) {
		if err := os.WriteFile(filepath.Join(dir, ".env"), []byte("QUEUE_CONNECTION="+conn+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	writeEnv("database")
	mgr := &captureWriteMgr{writeChange: true, on: []string{"lerd-horizon-hq"}}
	swapServiceMgr(t, mgr)
	if got := restoreSavedWorker("hq", dir, "8.4", "horizon", horizon); !slices.Equal(got, []string{"lerd-horizon-hq"}) {
		t.Errorf("horizon on database should be ruled out, got %v", got)
	}
	if !slices.Contains(mgr.disableCalls, "lerd-horizon-hq") {
		t.Errorf("a running horizon should be disabled, got %v", mgr.disableCalls)
	}
	if len(mgr.writes) != 0 {
		t.Errorf("no unit should be written for a ruled out worker, got %v", mgr.writes)
	}

	writeEnv("redis")
	mgr = &captureWriteMgr{writeChange: true}
	swapServiceMgr(t, mgr)
	if got := restoreSavedWorker("hq", dir, "8.4", "horizon", horizon); got != nil {
		t.Errorf("horizon on redis should not be ruled out, got %v", got)
	}
	if len(mgr.writes) == 0 || mgr.writes[0].name != "lerd-horizon-hq" {
		t.Errorf("horizon on redis should be written back, got %v", mgr.writes)
	}
}

// On an app with instances only the instances' units run, so a ruled-out
// worker is stopped and left down on each of them, the site's unit retired.
func TestRestoreSavedWorker_rulesOutEveryInstanceUnit(t *testing.T) {
	dir := instanceSite(t)
	if err := os.WriteFile(filepath.Join(dir, ".env"), []byte("QUEUE_CONNECTION=database\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	horizon := config.FrameworkWorker{Command: "php artisan horizon", Check: &config.FrameworkRule{WhenEnv: "QUEUE_CONNECTION=redis"}}
	mgr := &captureWriteMgr{on: []string{"lerd-horizon-acme-us"}}
	mgr.listResults = map[string][]string{
		"lerd-horizon-acme-eu": {"lerd-horizon-acme-eu"},
		"lerd-horizon-acme-us": {"lerd-horizon-acme-us"},
	}
	swapServiceMgr(t, mgr)
	prev := podman.DaemonReloadFn
	podman.DaemonReloadFn = func() error { return nil }
	t.Cleanup(func() { podman.DaemonReloadFn = prev })

	want := []string{"lerd-horizon-acme", "lerd-horizon-acme-eu", "lerd-horizon-acme-us"}
	if got := restoreSavedWorker("acme", dir, "8.4", "horizon", horizon); !slices.Equal(got, want) {
		t.Errorf("ruled out %v, want %v", got, want)
	}
	for _, unit := range want[1:] {
		if !slices.Contains(mgr.removeServiceCalls, unit) {
			t.Errorf("removed %v, want %s among them", mgr.removeServiceCalls, unit)
		}
	}
	if len(mgr.writes) != 0 {
		t.Errorf("no unit should be written for a ruled out worker, got %v", mgr.writes)
	}
}

// lerd start writes each unit that is not enabled, the main checkout's and each
// instance's, whatever another's state.
func TestRestoreSavedWorker_restoresEachMissingInstanceUnit(t *testing.T) {
	dir := instanceSite(t)
	if err := os.WriteFile(filepath.Join(dir, ".lerd.yaml"), []byte("workers: [queue]\ninstances:\n  eu:\n    workers: [queue]\n  us:\n    workers: [queue]\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	prev := podman.DaemonReloadFn
	podman.DaemonReloadFn = func() error { return nil }
	t.Cleanup(func() { podman.DaemonReloadFn = prev })
	queue := config.FrameworkWorker{Command: "php artisan queue:work"}
	for _, c := range []struct {
		on, want []string
	}{
		{[]string{"lerd-queue-acme-eu"}, []string{"lerd-queue-acme", "lerd-queue-acme-us"}},
		{[]string{"lerd-queue-acme"}, []string{"lerd-queue-acme-eu", "lerd-queue-acme-us"}},
	} {
		mgr := &captureWriteMgr{writeChange: true, on: c.on}
		swapServiceMgr(t, mgr)
		if got := restoreSavedWorker("acme", dir, "8.4", "queue", queue); got != nil {
			t.Errorf("on %v: ruled out %v, want none", c.on, got)
		}
		var written []string
		for _, w := range mgr.writes {
			written = append(written, w.name)
		}
		if !slices.Equal(written, c.want) {
			t.Errorf("on %v: wrote %v, want %v", c.on, written, c.want)
		}
	}
}

// An instance's own values decide its worker's rules before the checkout's .env,
// so lerd start brings horizon back on the instance that queues on Redis alone.
func TestRestoreSavedWorker_readsEachInstancesValues(t *testing.T) {
	dir := instanceSite(t)
	for name, body := range map[string]string{
		"composer.json": `{"require": {"laravel/horizon": "^5.0"}}`,
		".env":          "QUEUE_CONNECTION=database\n",
		".lerd.yaml":    "instances:\n  eu:\n    workers: [horizon]\n    env_overrides: {QUEUE_CONNECTION: redis}\n  us:\n    workers: [horizon]\n",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	prev := podman.DaemonReloadFn
	podman.DaemonReloadFn = func() error { return nil }
	t.Cleanup(func() { podman.DaemonReloadFn = prev })
	mgr := &captureWriteMgr{writeChange: true}
	swapServiceMgr(t, mgr)

	horizon := config.FrameworkWorker{Command: "php artisan horizon", Check: &config.FrameworkRule{Composer: "laravel/horizon", WhenEnv: "QUEUE_CONNECTION=redis"}}
	if got := restoreSavedWorker("acme", dir, "8.4", "horizon", horizon); !slices.Equal(got, []string{"lerd-horizon-acme-us"}) {
		t.Errorf("ruled out %v, want us's horizon alone", got)
	}
	if len(mgr.writes) != 1 || mgr.writes[0].name != "lerd-horizon-acme-eu" {
		t.Errorf("wrote %v, want eu's horizon", mgr.writes)
	}
}

// A saved worker every instance's workers: list turns off is stopped on each
// instance that still runs it, while the main checkout, which lists it, keeps its own.
func TestRestoreSavedWorker_everyInstanceTurnedItOff(t *testing.T) {
	dir := instanceSite(t)
	if err := os.WriteFile(filepath.Join(dir, ".lerd.yaml"), []byte("workers: [queue]\ninstances:\n  eu:\n    workers: []\n  us:\n    workers: []\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	prev := podman.DaemonReloadFn
	podman.DaemonReloadFn = func() error { return nil }
	t.Cleanup(func() { podman.DaemonReloadFn = prev })
	mgr := &captureWriteMgr{writeChange: true, on: []string{"lerd-queue-acme-eu"}}
	mgr.listResults = map[string][]string{"lerd-queue-acme-eu": {"lerd-queue-acme-eu"}}
	swapServiceMgr(t, mgr)

	queue := config.FrameworkWorker{Command: "php artisan queue:work"}
	if got := restoreSavedWorker("acme", dir, "8.4", "queue", queue); got != nil {
		t.Errorf("ruled out %v, want none", got)
	}
	if !slices.Contains(mgr.removeServiceCalls, "lerd-queue-acme-eu") {
		t.Errorf("removed %v, want eu's queue", mgr.removeServiceCalls)
	}
	if len(mgr.writes) != 1 || mgr.writes[0].name != "lerd-queue-acme" {
		t.Errorf("wrote %v, want the main checkout's queue alone", mgr.writes)
	}
}

// An instance whose workers: list drops a saved worker has its unit stopped on
// lerd start, while the instance that still runs it keeps its own.
func TestRestoreSavedWorker_stopsAnInstanceThatDroppedIt(t *testing.T) {
	dir := instanceSite(t)
	prev := podman.DaemonReloadFn
	podman.DaemonReloadFn = func() error { return nil }
	t.Cleanup(func() { podman.DaemonReloadFn = prev })
	mgr := &captureWriteMgr{writeChange: true, on: []string{"lerd-queue-acme-eu", "lerd-queue-acme-us"}}
	mgr.listResults = map[string][]string{
		"lerd-queue-acme-eu": {"lerd-queue-acme-eu"},
		"lerd-queue-acme-us": {"lerd-queue-acme-us"},
	}
	swapServiceMgr(t, mgr)

	if got := restoreSavedWorker("acme", dir, "8.4", "queue", config.FrameworkWorker{Command: "php artisan queue:work"}); got != nil {
		t.Errorf("ruled out %v, want none", got)
	}
	if !slices.Contains(mgr.removeServiceCalls, "lerd-queue-acme-us") || slices.Contains(mgr.removeServiceCalls, "lerd-queue-acme-eu") {
		t.Errorf("removed %v, want us's queue, which its workers: list dropped, and not eu's", mgr.removeServiceCalls)
	}
}

// Starting new stopped old on both instances, so lerd start must not restore
// old where new, which declares the conflict, also runs.
func TestRestoreSavedWorker_leavesDownAWorkerAConflictReplaced(t *testing.T) {
	dir := instanceSite(t)
	if err := config.SaveStoreFramework(&config.Framework{
		Name:   "acme",
		Detect: []config.FrameworkRule{{File: "acme.lock"}},
		Workers: map[string]config.FrameworkWorker{
			"new": {Command: "php artisan new", ConflictsWith: []string{"old"}},
			"old": {Command: "php artisan old"},
		},
	}); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{"acme.lock": "", ".lerd.yaml": "workers: [new, old]\ninstances:\n  eu:\n    workers: [new, old]\n  us:\n    workers: [new, old]\n"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := config.AddSite(config.Site{Name: "acme", Path: dir, Domains: []string{"acme.test"}, PHPVersion: "8.4", Framework: "acme"}); err != nil {
		t.Fatal(err)
	}
	prev := podman.DaemonReloadFn
	podman.DaemonReloadFn = func() error { return nil }
	t.Cleanup(func() { podman.DaemonReloadFn = prev })
	mgr := &captureWriteMgr{writeChange: true, on: []string{"lerd-old-acme-eu", "lerd-old-acme-us"}}
	mgr.listResults = map[string][]string{
		"lerd-old-acme-eu": {"lerd-old-acme-eu"},
		"lerd-old-acme-us": {"lerd-old-acme-us"},
	}
	swapServiceMgr(t, mgr)

	restoreSavedWorker("acme", dir, "8.4", "old", config.FrameworkWorker{Command: "php artisan old"})
	if len(mgr.writes) != 0 {
		t.Errorf("wrote %v, want old left down on both instances", mgr.writes)
	}
	for _, unit := range []string{"lerd-old-acme-eu", "lerd-old-acme-us"} {
		if !slices.Contains(mgr.removeServiceCalls, unit) {
			t.Errorf("removed %v, want %s among them", mgr.removeServiceCalls, unit)
		}
	}
}
