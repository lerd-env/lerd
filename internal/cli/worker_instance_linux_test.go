//go:build linux

package cli

import (
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/geodro/lerd/internal/config"
	"github.com/geodro/lerd/internal/podman"
)

// unitCaptureMgr keeps the body of every service unit written.
type unitCaptureMgr struct {
	exactListMgr
	units map[string]string
}

func (m *unitCaptureMgr) WriteServiceUnitIfChanged(name, content string) (bool, error) {
	m.units[name] = content
	return true, nil
}

// exactListMgr lists only the units registered under the exact pattern.
type exactListMgr struct{ stopTrackingMgr }

func (m *exactListMgr) ListServiceUnits(pattern string) []string { return m.listResults[pattern] }

// A per-instance worker gets a unit for each instance that runs it, carrying
// the instance beside the site; a worker the store runs once gets one unit.
func TestRestoreWorker_writesAUnitPerInstance(t *testing.T) {
	dir := instanceSite(t)
	mgr := &unitCaptureMgr{units: map[string]string{}}
	mgr.listResults = map[string][]string{"lerd-queue-acme": {"lerd-queue-acme"}}
	swapMgr(t, mgr)
	prev := podman.DaemonReloadFn
	podman.DaemonReloadFn = func() error { return nil }
	t.Cleanup(func() { podman.DaemonReloadFn = prev })
	once := false

	restoreWorker("acme", dir, "8.4", "queue", config.FrameworkWorker{Command: "php artisan queue:work"})
	restoreWorker("acme", dir, "8.4", "assets", config.FrameworkWorker{Command: "php artisan assets", PerInstance: &once})
	restoreWorker("acme", filepath.Join(dir, ".worktrees", "feat"), "8.4", "queue", config.FrameworkWorker{Command: "php artisan queue:work"})

	got := slices.Sorted(maps.Keys(mgr.units))
	want := []string{"lerd-assets-acme", "lerd-queue-acme-eu", "lerd-queue-acme-feat"}
	if !slices.Equal(got, want) {
		t.Fatalf("units = %v, want %v", got, want)
	}
	// The site's own queue unit, from before the app had instances, is retired.
	if !slices.Equal(mgr.removeServiceCalls, []string{"lerd-queue-acme"}) {
		t.Errorf("removed %v, want only the site's own lerd-queue-acme", mgr.removeServiceCalls)
	}
	eu := mgr.units["lerd-queue-acme-eu"]
	if !strings.Contains(eu, "--env=LERD_SITE=acme ") || !strings.Contains(eu, "--env=LERD_INSTANCE=eu ") {
		t.Errorf("eu's unit should name the site and the instance:\n%s", eu)
	}
	for _, name := range []string{"lerd-assets-acme", "lerd-queue-acme-feat"} {
		if strings.Contains(mgr.units[name], "LERD_INSTANCE") {
			t.Errorf("%s runs once, so it names no instance:\n%s", name, mgr.units[name])
		}
	}
}

// Stopping a worker stops every instance's unit, found by its file.
func TestWorkerStopForSite_stopsEveryInstanceUnit(t *testing.T) {
	dir := instanceSite(t)
	mgr := &stopTrackingMgr{listResults: map[string][]string{
		"lerd-queue-acme-eu": {"lerd-queue-acme-eu"},
		"lerd-queue-acme-us": {"lerd-queue-acme-us"},
	}}
	swapMgr(t, mgr)
	prev := podman.DaemonReloadFn
	podman.DaemonReloadFn = func() error { return nil }
	t.Cleanup(func() { podman.DaemonReloadFn = prev })

	_ = WorkerStopForSite("acme", dir, "queue")
	for _, unit := range []string{"lerd-queue-acme", "lerd-queue-acme-eu", "lerd-queue-acme-us"} {
		if !slices.Contains(mgr.removeServiceCalls, unit) {
			t.Errorf("removed %v, want %s among them", mgr.removeServiceCalls, unit)
		}
	}
}

// Removing an instance stops the units it ran and leaves the other's alone.
func TestRemoveInstance_stopsItsWorkers(t *testing.T) {
	dir := instanceSite(t)
	mgr := &stopTrackingMgr{listResults: map[string][]string{
		"lerd-*-acme-eu": {"lerd-queue-acme-eu", "lerd-schedule-acme-eu"},
	}}
	swapMgr(t, mgr)
	prev := podman.DaemonReloadFn
	podman.DaemonReloadFn = func() error { return nil }
	t.Cleanup(func() { podman.DaemonReloadFn = prev })

	site := config.Site{Name: "acme", Path: dir, Domains: []string{"acme.test"}}
	if err := removeInstance(&site, "eu"); err != nil {
		t.Fatal(err)
	}
	want := []string{"lerd-queue-acme-eu", "lerd-schedule-acme-eu"}
	if !slices.Equal(mgr.removeServiceCalls, want) {
		t.Errorf("removed %v, want %v", mgr.removeServiceCalls, want)
	}
}

// lerd status lists each instance's unit of a worker under its own label,
// beside the site's own unit, which an app with instances no longer runs.
func TestWorkerStatusUnits_listsEveryInstanceUnit(t *testing.T) {
	dir := instanceSite(t)
	swapMgr(t, &stopTrackingMgr{listResults: map[string][]string{
		"lerd-queue-acme-eu": {"lerd-queue-acme-eu"},
		"lerd-queue-acme-us": {"lerd-queue-acme-us"},
	}})

	got := workerStatusUnits(config.Site{Name: "acme", Path: dir}, "queue")
	want := []labeledUnit{
		{"acme/queue", "lerd-queue-acme"},
		{"acme/queue (eu)", "lerd-queue-acme-eu"},
		{"acme/queue (us)", "lerd-queue-acme-us"},
	}
	if !slices.Equal(got, want) {
		t.Errorf("units = %v, want %v", got, want)
	}
}

// lerd start restores a worker only an instance lists, on that instance alone.
func TestRestoreSiteInfrastructure_restoresAWorkerOnlyAnInstanceLists(t *testing.T) {
	dir := instanceSite(t)
	acmeFramework(t, dir)
	mgr := &unitCaptureMgr{units: map[string]string{}}
	swapMgr(t, mgr)
	stubFPMEnsure(t)

	restoreSiteInfrastructure()
	if _, ok := mgr.units["lerd-horizon-acme-us"]; !ok {
		t.Errorf("units = %v, want us's horizon, which only its workers: list names", slices.Sorted(maps.Keys(mgr.units)))
	}
	if _, ok := mgr.units["lerd-horizon-acme-eu"]; ok {
		t.Error("eu lists no workers, so it runs the site's queue and no horizon")
	}
}

func stubFPMEnsure(t *testing.T) {
	t.Helper()
	write, build, xdebug, start, restart, envDir, reload := writeFPMQuadlet, buildFPMImageTo, ensureXdebugIni, startUnitFn, restartUnitFn, ensureEnvDirFn, podman.DaemonReloadFn
	t.Cleanup(func() {
		writeFPMQuadlet, buildFPMImageTo, ensureXdebugIni, startUnitFn, restartUnitFn, ensureEnvDirFn, podman.DaemonReloadFn = write, build, xdebug, start, restart, envDir, reload
	})
	writeFPMQuadlet = func(string) (bool, error) { return false, nil }
	buildFPMImageTo = func(string, bool, io.Writer) (bool, error) { return false, nil }
	ensureXdebugIni = func(string) error { return nil }
	startUnitFn = func(string) error { return nil }
	restartUnitFn = func(string) error { return nil }
	ensureEnvDirFn = func() {}
	podman.DaemonReloadFn = func() error { return nil }
}

// A worker the user starts becomes the site's own, so it starts on every
// instance without a workers: list, as lerd start will restore it.
func TestWorkerStartForSite_startsANewWorkerOnInstancesWithoutAList(t *testing.T) {
	dir := instanceSite(t)
	mgr := &captureWriteMgr{writeChange: true}
	swapServiceMgr(t, mgr)
	stubStartAndReload(t)

	if err := WorkerStartForSite("acme", dir, "8.4", "reverb", config.FrameworkWorker{Command: "php artisan reverb:start"}, true); err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, w := range mgr.writes {
		got = append(got, w.name)
	}
	if !slices.Equal(got, []string{"lerd-reverb-acme-eu"}) {
		t.Errorf("wrote %v, want eu's reverb alone, since us's workers: list leaves it out", got)
	}
}

// An instance whose rules rule a worker out does not keep the next one from
// starting it, and the start names that instance in its error.
func TestWorkerStartForSite_triesEveryInstance(t *testing.T) {
	dir := instanceSite(t)
	for name, body := range map[string]string{
		"composer.json": `{"require": {"laravel/horizon": "^5.0"}}`,
		".env":          "QUEUE_CONNECTION=database\n",
		".lerd.yaml":    "instances:\n  eu:\n    workers: [horizon]\n  us:\n    workers: [horizon]\n    env_overrides: {QUEUE_CONNECTION: redis}\n",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	mgr := &captureWriteMgr{writeChange: true}
	swapServiceMgr(t, mgr)
	stubStartAndReload(t)

	horizon := config.FrameworkWorker{Command: "php artisan horizon", Check: &config.FrameworkRule{Composer: "laravel/horizon", WhenEnv: "QUEUE_CONNECTION=redis"}}
	err := WorkerStartForSite("acme", dir, "8.4", "horizon", horizon, false)
	if err == nil || !strings.HasPrefix(err.Error(), "instance eu: ") {
		t.Errorf("err = %v, want eu's rule failure under its name", err)
	}
	var got []string
	for _, w := range mgr.writes {
		got = append(got, w.name)
	}
	if !slices.Equal(got, []string{"lerd-horizon-acme-us"}) {
		t.Errorf("wrote %v, want us's horizon, which queues on Redis", got)
	}
}

// lerd link restores a saved worker on each instance whose values allow it,
// though .env rules it out, and Horizon on us keeps eu's queue, off Redis.
func TestStartWorkersForSite_followsEachInstancesValues(t *testing.T) {
	dir := instanceSite(t)
	site := horizonQueueSite(t, dir)
	mgr := &captureWriteMgr{writeChange: true}
	swapServiceMgr(t, mgr)
	stubStartAndReload(t)

	startWorkersForSite(site, []string{"horizon", "queue"}, "8.4")
	var got []string
	for _, w := range mgr.writes {
		got = append(got, w.name)
	}
	slices.Sort(got)
	if want := []string{"lerd-horizon-acme-us", "lerd-queue-acme-eu"}; !slices.Equal(got, want) {
		t.Errorf("wrote %v, want %v", got, want)
	}
}

// Starting Horizon where us runs it does not save the queue as off, since eu,
// off Redis, still runs it, and lerd start would leave eu without one.
func TestWorkerStartForSite_keepsAConflictAnotherInstanceRuns(t *testing.T) {
	dir := instanceSite(t)
	horizonQueueSite(t, dir)
	swapServiceMgr(t, &captureWriteMgr{writeChange: true})
	stubStartAndReload(t)

	fw, _ := config.GetFrameworkForDir("acme", dir)
	_ = WorkerStartForSite("acme", dir, "8.4", "horizon", fw.Workers["horizon"], true)
	proj, err := config.LoadProjectConfig(dir)
	if err != nil {
		t.Fatal(err)
	}
	if got := proj.RunWorkers(); !slices.Contains(got, "queue") || !slices.Contains(got, "horizon") {
		t.Errorf("saved workers = %v, want queue kept beside horizon", got)
	}
}

// Starting one instance's worker leaves the site's list alone, or every
// instance without a list would run what only that instance's list names.
func TestRunWorkerStart_anInstanceLeavesTheSitesListAlone(t *testing.T) {
	dir := instanceSite(t)
	acmeFramework(t, dir)
	if err := config.AddSite(config.Site{Name: "acme", Path: dir, Domains: []string{"acme.test"}, PHPVersion: "8.4", Framework: "acme"}); err != nil {
		t.Fatal(err)
	}
	swapServiceMgr(t, &captureWriteMgr{writeChange: true})
	stubStartAndReload(t)
	t.Chdir(dir)

	if err := runWorkerStart("horizon", "us", nil); err != nil {
		t.Fatal(err)
	}
	proj, err := config.LoadProjectConfig(dir)
	if err != nil {
		t.Fatal(err)
	}
	if got := proj.WantedWorkers(); !slices.Equal(got, []string{"queue"}) {
		t.Errorf("site's workers = %v, want [queue] untouched", got)
	}
}

// horizonQueueSite makes acme a site whose us instance queues on Redis through
// Horizon while eu, off Redis, runs the queue, as the .env reads.
func horizonQueueSite(t *testing.T, dir string) *config.Site {
	t.Helper()
	redis := &config.FrameworkRule{Composer: "laravel/horizon", WhenEnv: "QUEUE_CONNECTION=redis"}
	if err := config.SaveStoreFramework(&config.Framework{
		Name:   "acme",
		Detect: []config.FrameworkRule{{File: "acme.lock"}},
		Workers: map[string]config.FrameworkWorker{
			"horizon": {Command: "php artisan horizon", Check: redis, ConflictsWith: []string{"queue"}},
			"queue":   {Command: "php artisan queue:work", ExcludeCheck: redis},
		},
	}); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{
		"acme.lock":     "",
		"composer.json": `{"require": {"laravel/horizon": "^5.0"}}`,
		".env":          "QUEUE_CONNECTION=database\n",
		".lerd.yaml":    "workers: [queue]\ninstances:\n  eu: {}\n  us:\n    workers: [horizon]\n    env_overrides: {QUEUE_CONNECTION: redis}\n",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	site := &config.Site{Name: "acme", Path: dir, Domains: []string{"acme.test"}, PHPVersion: "8.4", Framework: "acme"}
	if err := config.AddSite(*site); err != nil {
		t.Fatal(err)
	}
	return site
}

func acmeFramework(t *testing.T, dir string) {
	t.Helper()
	if err := config.SaveStoreFramework(&config.Framework{
		Name:    "acme",
		Detect:  []config.FrameworkRule{{File: "acme.lock"}},
		Workers: map[string]config.FrameworkWorker{"horizon": {Command: "php artisan horizon"}, "queue": {Command: "php artisan queue:work"}},
	}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "acme.lock"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
}
