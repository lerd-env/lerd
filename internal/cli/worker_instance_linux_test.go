//go:build linux

package cli

import (
	"errors"
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/geodro/lerd/internal/config"
	"github.com/geodro/lerd/internal/podman"
	"github.com/geodro/lerd/internal/webserver"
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
	want := []string{"lerd-assets-acme", "lerd-queue-acme", "lerd-queue-acme-eu", "lerd-queue-acme-feat"}
	if !slices.Equal(got, want) {
		t.Fatalf("units = %v, want %v", got, want)
	}
	// The main checkout lists queue, so its own unit stays beside eu's.
	if len(mgr.removeServiceCalls) != 0 {
		t.Errorf("removed %v, want the main checkout's queue kept", mgr.removeServiceCalls)
	}
	eu := mgr.units["lerd-queue-acme-eu"]
	if !strings.Contains(eu, "--env=LERD_SITE=acme ") || !strings.Contains(eu, "--env=LERD_INSTANCE=eu ") {
		t.Errorf("eu's unit should name the site and the instance:\n%s", eu)
	}
	for _, name := range []string{"lerd-assets-acme", "lerd-queue-acme", "lerd-queue-acme-feat"} {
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

// Removing an instance stops the units it ran by their exact names, leaving
// another instance's alone, and site shop-acme's instance eu too.
func TestRemoveInstance_stopsItsWorkers(t *testing.T) {
	dir := instanceSite(t)
	acmeFramework(t, dir)
	if err := config.AddSite(config.Site{Name: "acme", Path: dir, Domains: []string{"acme.test"}, PHPVersion: "8.4", Framework: "acme"}); err != nil {
		t.Fatal(err)
	}
	mgr := &exactListMgr{stopTrackingMgr{listResults: map[string][]string{
		"lerd-*-acme-eu":       {"lerd-horizon-acme-eu", "lerd-queue-acme-eu", "lerd-queue-shop-acme-eu"},
		"lerd-horizon-acme-eu": {"lerd-horizon-acme-eu"},
		"lerd-queue-acme-eu":   {"lerd-queue-acme-eu"},
	}}}
	swapMgr(t, mgr)
	prev := podman.DaemonReloadFn
	podman.DaemonReloadFn = func() error { return nil }
	t.Cleanup(func() { podman.DaemonReloadFn = prev })

	site := config.Site{Name: "acme", Path: dir, Domains: []string{"acme.test"}}
	if err := removeInstance(&site, "eu"); err != nil {
		t.Fatal(err)
	}
	want := []string{"lerd-horizon-acme-eu", "lerd-queue-acme-eu"}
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

// A worker the user starts on the site is the main's: an instance without a
// workers: list runs none until one is started on it.
func TestWorkerStartForSite_leavesInstancesWithoutAListStopped(t *testing.T) {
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
	if !slices.Equal(got, []string{"lerd-reverb-acme"}) {
		t.Errorf("wrote %v, want the main checkout's reverb alone", got)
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
// though .env rules it out, and Horizon on us keeps eu's queue, off Redis, and
// the main checkout's, which lists it.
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
	if want := []string{"lerd-horizon-acme-us", "lerd-queue-acme", "lerd-queue-acme-eu"}; !slices.Equal(got, want) {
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

	if err := runWorkerStart("horizon", workerTarget{instance: "us"}, nil); err != nil {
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
		".lerd.yaml":    "workers: [queue]\ninstances:\n  eu:\n    workers: [queue]\n  us:\n    workers: [horizon]\n    env_overrides: {QUEUE_CONNECTION: redis}\n",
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

// An edit to .lerd.yaml's instances lerd did not make, such as a pull, is
// applied as lerd instance add and remove apply it: a removed instance's units
// stop, its worker_overrides go, and the vhosts follow every change.
func TestInstanceWatch_appliesAnEditLerdDidNotMake(t *testing.T) {
	dir := instanceSite(t)
	site, err := config.FindSite("acme")
	if err != nil {
		t.Fatal(err)
	}
	mgr := &exactListMgr{stopTrackingMgr{listResults: map[string][]string{"lerd-queue-acme-eu": {"lerd-queue-acme-eu"}}}}
	swapMgr(t, mgr)
	stubFPMEnsure(t)
	applied := 0
	prev := applyInstanceChangeFn
	t.Cleanup(func() { applyInstanceChangeFn = prev })
	applyInstanceChangeFn = func(*config.Site) error { applied++; return nil }

	var w InstanceWatch
	w.Seed(*site)
	if changed, _ := w.Apply(site); changed || applied != 0 {
		t.Fatalf("nothing changed, yet changed=%v applied=%d", changed, applied)
	}
	if err := os.WriteFile(config.LocalOverridePath(dir), []byte("instances:\n  eu:\n    worker_overrides: {queue: false}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".lerd.yaml"), []byte("workers: [queue]\ninstances:\n  apac:\n    workers: [queue]\n  us:\n    workers: [horizon]\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if changed, err := w.Apply(site); !changed || err != nil || applied != 1 {
		t.Errorf("rename of eu to apac: changed=%v err=%v applied=%d, want it applied once", changed, err, applied)
	}
	if local, _ := os.ReadFile(config.LocalOverridePath(dir)); strings.Contains(string(local), "eu:") {
		t.Errorf(".lerd.local.yaml = %q, want eu's worker_overrides gone with it", local)
	}
	if !slices.Equal(mgr.removeServiceCalls, []string{"lerd-queue-acme-eu"}) {
		t.Errorf("removed %v, want eu's queue", mgr.removeServiceCalls)
	}
}

// An edit undone before the watcher looks leaves the list as it was, yet lerd
// instance remove or add already changed what is served, so that is checked too.
func TestInstanceWatch_appliesAnEditUndoneBeforeItLooked(t *testing.T) {
	for _, c := range []struct {
		name, between string
		served        []string
	}{
		{"removed and restored", "framework: acme\ninstances:\n  us:\n    db: {database: shop_us}\n", []string{"db mysql/acme_eu", "apply"}},
		{"added and reverted", "framework: acme\ninstances:\n  eu: {}\n  apac: {}\n  us:\n    db: {database: shop_us}\n", []string{"apply"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			site := isolateInstanceSite(t)
			swapMgr(t, &exactListMgr{})
			stubFPMEnsure(t)
			prevApply, prevRun, prevCreate := applyInstanceChangeFn, ensureServiceRunning, createDatabase
			t.Cleanup(func() { applyInstanceChangeFn, ensureServiceRunning, createDatabase = prevApply, prevRun, prevCreate })
			var steps []string
			applyInstanceChangeFn = func(s *config.Site) error { steps = append(steps, "apply"); return webserver.ApplySite(*s) }
			ensureServiceRunning = func(string) error { return nil }
			createDatabase = func(svc, name string) (bool, error) { steps = append(steps, "db "+svc+"/"+name); return true, nil }
			yaml := filepath.Join(site.Path, ".lerd.yaml")
			declared, err := os.ReadFile(yaml)
			if err != nil {
				t.Fatal(err)
			}

			var w InstanceWatch
			w.Seed(site)
			for _, body := range []string{c.between, string(declared)} {
				if err := os.WriteFile(yaml, []byte(body), 0o644); err != nil {
					t.Fatal(err)
				}
				if body == c.between {
					if err := webserver.ApplySite(site); err != nil {
						t.Fatal(err)
					}
				}
			}
			if changed, err := w.Apply(&site); !changed || err != nil || !slices.Equal(steps, c.served) {
				t.Fatalf("changed=%v err=%v steps=%v, want %v", changed, err, steps, c.served)
			}
			got, _ := filepath.Glob(filepath.Join(config.NginxConfD(), "acme.test.instance-*.conf"))
			for i := range got {
				got[i] = filepath.Base(got[i])
			}
			if want := []string{"acme.test.instance-eu.conf", "acme.test.instance-us.conf"}; !slices.Equal(got, want) {
				t.Errorf("serves %v, want %v", got, want)
			}
			if changed, _ := w.Apply(&site); changed {
				t.Error("applied again with nothing left to change")
			}
		})
	}
}

// A change whose routes fail to apply is applied again on the next pass.
func TestInstanceWatch_retriesAFailedApply(t *testing.T) {
	dir := instanceSite(t)
	site, err := config.FindSite("acme")
	if err != nil {
		t.Fatal(err)
	}
	swapMgr(t, &exactListMgr{})
	stubFPMEnsure(t)
	fail := true
	applied := 0
	prev := applyInstanceChangeFn
	t.Cleanup(func() { applyInstanceChangeFn = prev })
	applyInstanceChangeFn = func(*config.Site) error {
		applied++
		if fail {
			return errors.New("nginx down")
		}
		return nil
	}

	var w InstanceWatch
	w.Seed(*site)
	if err := os.WriteFile(filepath.Join(dir, ".lerd.yaml"), []byte("workers: [queue]\ninstances:\n  eu:\n    workers: [queue]\n  us:\n    workers: [queue]\n  apac:\n    workers: [queue]\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if changed, err := w.Apply(site); !changed || err == nil {
		t.Fatalf("first pass: changed=%v err=%v, want the failure reported", changed, err)
	}
	fail = false
	if changed, err := w.Apply(site); !changed || err != nil || applied != 2 {
		t.Errorf("second pass: changed=%v err=%v applied=%d, want the change applied again", changed, err, applied)
	}
	if changed, _ := w.Apply(site); changed || applied != 2 {
		t.Errorf("third pass: changed=%v applied=%d, want nothing left to apply", changed, applied)
	}
}

// A db.database edit lerd did not make creates the database now named, as for
// a new instance, before its domain serves, so it never boots on none.
func TestInstanceWatch_createsAChangedDatabaseBeforeServing(t *testing.T) {
	site := isolateInstanceSite(t)
	swapMgr(t, &exactListMgr{})
	stubFPMEnsure(t)
	prevApply, prevRun, prevCreate := applyInstanceChangeFn, ensureServiceRunning, createDatabase
	t.Cleanup(func() { applyInstanceChangeFn, ensureServiceRunning, createDatabase = prevApply, prevRun, prevCreate })
	var steps []string
	applyInstanceChangeFn = func(*config.Site) error { steps = append(steps, "apply"); return nil }
	ensureServiceRunning = func(string) error { return nil }
	createDatabase = func(svc, name string) (bool, error) { steps = append(steps, "db "+svc+"/"+name); return true, nil }

	var w InstanceWatch
	w.Seed(site)
	if err := os.WriteFile(filepath.Join(site.Path, ".lerd.yaml"), []byte("framework: acme\ninstances:\n  eu: {}\n  us:\n    db: {database: shop_america}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if changed, err := w.Apply(&site); !changed || err != nil {
		t.Fatalf("changed=%v err=%v, want the edit applied", changed, err)
	}
	if want := []string{"db mysql/shop_america", "apply"}; !slices.Equal(steps, want) {
		t.Errorf("steps = %v, want us's new database alone, created before serving", steps)
	}
}

// A change to the checkout's .env alone rewrites each instance's values, whose
// DATABASE_URL carries the rest of the connection, before the workers restart.
func TestInstanceWatch_refreshesValuesFromTheCheckoutsEnv(t *testing.T) {
	site := isolateInstanceSite(t)
	def := "name: acme\nlabel: Acme\ndetect:\n  - file: acme.lock\nenv:\n  file: .env\n  services:\n    mysql:\n      detect:\n        - key: DATABASE_URL\n          value_prefix: mysql\n      vars: [\"DATABASE_URL=mysql://root:lerd@lerd-mysql:3306/{{site}}\"]\n"
	if err := os.WriteFile(filepath.Join(config.StoreFrameworksDir(), "acme.yaml"), []byte(def), 0o644); err != nil {
		t.Fatal(err)
	}
	env := filepath.Join(site.Path, ".env")
	if err := os.WriteFile(env, []byte("DATABASE_URL=mysql://root:lerd@lerd-mysql:3306/acme\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var w InstanceWatch
	w.Seed(site)
	if err := refreshProvidedEnv(site, false); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(env, []byte("DATABASE_URL=mysql://root:lerd@lerd-mysql-9-7:3306/acme?charset=utf8mb4\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if changed, err := w.Apply(&site); changed || err != nil {
		t.Fatalf("changed=%v err=%v, want no instance change", changed, err)
	}
	body, err := os.ReadFile(config.ProvidedEnvFile(config.ProvidedEnvKey("acme", "eu", "")))
	if want := `DATABASE_URL="mysql://root:lerd@lerd-mysql-9-7:3306/acme_eu?charset=utf8mb4"`; err != nil || !strings.Contains(string(body), want) {
		t.Errorf("eu's values = %q, %v; want %s", body, err, want)
	}
}

// A database isolation restarts a worktree's queue as each instance it runs as,
// never as the worktree's own unit, which an app with instances does not write.
func TestRestartRunningWorktreeWorkers_restartsEachInstancesUnit(t *testing.T) {
	site, wt := instanceWorktree(t)
	eu := "lerd-queue-acme-eu-" + config.WorktreeUnitSlug(filepath.Base(wt))
	swapMgr(t, &exactListMgr{stopTrackingMgr{listResults: map[string][]string{eu: {eu}}}})
	lc := &statefulLifecycle{active: map[string]bool{eu: true}}
	podman.UnitLifecycle = lc
	t.Cleanup(func() { podman.UnitLifecycle = nil })

	if err := restartRunningWorktreeWorkers(site, wt); err != nil {
		t.Fatal(err)
	}
	if want := []string{"restart " + eu}; !slices.Equal(lc.calls, want) {
		t.Errorf("calls = %v, want %v", lc.calls, want)
	}
}

// The paused sweep stops each instance's unit of a worktree worker and records
// the worker once, for unpause to start again.
func TestSweepPausedWorktrees_stopsEachInstancesUnit(t *testing.T) {
	site, wt := instanceWorktree(t)
	slug := config.WorktreeUnitSlug(filepath.Base(wt))
	eu, us := "lerd-queue-acme-eu-"+slug, "lerd-horizon-acme-us-"+slug
	site.Paused = true
	if err := config.AddSite(*site); err != nil {
		t.Fatal(err)
	}
	mgr := &exactListMgr{stopTrackingMgr{listResults: map[string][]string{eu: {eu}, us: {us}}}}
	swapMgr(t, mgr)
	podman.UnitLifecycle = &statefulLifecycle{active: map[string]bool{eu: true, us: true}}
	t.Cleanup(func() { podman.UnitLifecycle = nil })
	prev := podman.DaemonReloadFn
	podman.DaemonReloadFn = func() error { return nil }
	t.Cleanup(func() { podman.DaemonReloadFn = prev })

	if n := sweepPausedWorktrees(site); n != 2 {
		t.Errorf("stopped %d workers, want horizon and queue", n)
	}
	if got := slices.Sorted(slices.Values(mgr.removeServiceCalls)); !slices.Equal(got, []string{us, eu}) {
		t.Errorf("removed %v, want %v", got, []string{us, eu})
	}
	if s, _ := config.FindSite("acme"); !slices.Equal(slices.Sorted(slices.Values(s.PausedWorktreeWorkers[slug])), []string{"horizon", "queue"}) {
		t.Errorf("recorded %v, want horizon and queue", s.PausedWorktreeWorkers[slug])
	}
}

// A start in a worktree writes a unit per instance there, and the worktree keeps
// the choice to itself: neither of the main checkout's files records it.
func TestWorkerStartForSite_worktreeRunsEachInstanceAndKeepsTheList(t *testing.T) {
	site, wt := instanceWorktree(t)
	mgr := &unitCaptureMgr{units: map[string]string{}}
	swapMgr(t, mgr)
	stubStartAndReload(t)
	if err := WorkerStartForSite("acme", wt, "8.4", "reverb", config.FrameworkWorker{Command: "php artisan reverb:start"}, true); err != nil {
		t.Fatal(err)
	}
	slug := config.WorktreeUnitSlug(filepath.Base(wt))
	if got := slices.Sorted(maps.Keys(mgr.units)); !slices.Equal(got, []string{"lerd-reverb-acme-" + slug, "lerd-reverb-acme-eu-" + slug}) {
		t.Errorf("wrote %v, want the worktree's own reverb and eu's, since us's workers: list leaves it out", got)
	}
	for _, f := range []string{".lerd.yaml", ".lerd.local.yaml"} {
		if b, _ := os.ReadFile(filepath.Join(site.Path, f)); strings.Contains(string(b), "reverb") {
			t.Errorf("the main checkout's %s records reverb:\n%s", f, b)
		}
	}
}

// A worktree of an app with instances is still a checkout of its own, so
// restoring the queue there keeps the worktree's copy beside each instance's.
func TestRestoreWorker_worktreeKeepsItsOwnCopy(t *testing.T) {
	_, wt := instanceWorktree(t)
	plain := "lerd-queue-acme-" + config.WorktreeUnitSlug(filepath.Base(wt))
	mgr := &unitCaptureMgr{units: map[string]string{}}
	mgr.listResults = map[string][]string{plain: {plain}}
	swapMgr(t, mgr)
	stubStartAndReload(t)

	restoreWorker("acme", wt, "8.4", "queue", config.FrameworkWorker{Command: "php artisan queue:work"})
	if len(mgr.removeServiceCalls) != 0 {
		t.Errorf("removed %v, want the worktree's own %s kept", mgr.removeServiceCalls, plain)
	}
	if _, ok := mgr.units[plain]; !ok {
		t.Errorf("did not write %s, wrote %v", plain, slices.Sorted(maps.Keys(mgr.units)))
	}
}

// A worktree checked out in a directory named eu would run its own units as
// lerd-<worker>-acme-eu, instance eu's on the main checkout. It is left out:
// nothing starts there, and no stop, restart or removal reaches eu's unit.
func TestLeftOutWorktree_neverTouchesTheInstancesUnit(t *testing.T) {
	site, _ := instanceWorktree(t)
	eu := filepath.Join(t.TempDir(), "eu")
	if out, err := exec.Command("git", "-C", site.Path, "worktree", "add", "-q", "-b", "other", eu).CombinedOutput(); err != nil {
		t.Fatalf("git worktree add: %v (%s)", err, out)
	}
	mainEU := "lerd-queue-acme-eu"
	mgr := &unitCaptureMgr{units: map[string]string{}}
	mgr.listResults = map[string][]string{mainEU: {mainEU}, "lerd-*-acme-eu": {mainEU}}
	swapMgr(t, mgr)
	stubStartAndReload(t)
	lc := &statefulLifecycle{active: map[string]bool{mainEU: true}}
	podman.UnitLifecycle = lc
	queue := config.FrameworkWorker{Command: "php artisan queue:work"}

	if err := WorkerStartForSite("acme", eu, "8.4", "queue", queue, true); err != nil {
		t.Fatal(err)
	}
	_ = WorkerStopForSite("acme", eu, "queue")
	if err := restartRunningWorktreeWorkers(site, eu); err != nil {
		t.Fatal(err)
	}
	if err := StopAllWorkersForWorktree("acme", "eu"); err != nil {
		t.Fatal(err)
	}
	if len(mgr.units) > 0 || len(mgr.removeServiceCalls) > 0 || len(lc.calls) > 0 {
		t.Errorf("wrote %v, removed %v, called %v; want instance eu's unit left alone", slices.Sorted(maps.Keys(mgr.units)), mgr.removeServiceCalls, lc.calls)
	}
}

// A worktree runs its own queue beside each instance's copy, so a restart or a
// pause reaches both units, and only the own one where no copy is written.
func TestCheckoutWorkerUnits_listsTheOwnUnitBesideTheInstances(t *testing.T) {
	_, wt := instanceWorktree(t)
	slug := config.WorktreeUnitSlug(filepath.Base(wt))
	own, eu := "lerd-queue-acme-"+slug, "lerd-queue-acme-eu-"+slug
	mgr := &exactListMgr{}
	mgr.listResults = map[string][]string{own: {own}, eu: {eu}}
	swapMgr(t, mgr)

	var got []string
	for _, ref := range checkoutWorkerUnits("acme", wt, "queue") {
		got = append(got, ref.unit)
	}
	if want := []string{own, eu}; !slices.Equal(got, want) {
		t.Errorf("units = %v, want %v", got, want)
	}
}

// lerd worker stop queue --main stops the main checkout's own unit alone and
// keeps the instances' copies; -i beside it is refused.
func TestRunWorkerStop_mainStopsTheMainsUnitAlone(t *testing.T) {
	dir := instanceSite(t)
	acmeFramework(t, dir)
	if err := config.AddSite(config.Site{Name: "acme", Path: dir, Domains: []string{"acme.test"}, PHPVersion: "8.4", Framework: "acme"}); err != nil {
		t.Fatal(err)
	}
	mgr := &exactListMgr{}
	mgr.listResults = map[string][]string{"lerd-queue-acme-eu": {"lerd-queue-acme-eu"}}
	swapMgr(t, mgr)
	t.Chdir(dir)

	if err := runWorkerStop("queue", workerTarget{instance: "eu", main: true}); err == nil {
		t.Error("-i with --main was accepted")
	}
	if err := runWorkerStop("queue", workerTarget{main: true}); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(mgr.removeServiceCalls, []string{"lerd-queue-acme"}) {
		t.Errorf("stopped %v, want lerd-queue-acme alone", mgr.removeServiceCalls)
	}
}
