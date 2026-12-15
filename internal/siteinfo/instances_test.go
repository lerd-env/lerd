package siteinfo

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/geodro/lerd/internal/config"
)

// The site's queue reads as the main's alone, and each instance offers its own
// copy of every worker run per instance, stopped where it does not run it,
// leaving out one that runs once.
func TestEnrichInstances_keepsTheMainsStateAndListsEachInstancesWorkers(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, ".lerd.yaml"), []byte("workers: [queue, schedule]\ninstances:\n  eu: {}\n  us:\n    workers: [schedule]\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	origUnit := unitStatusFn
	unitStatusFn = func(name string) (string, error) {
		switch name {
		case "lerd-queue-acme-eu":
			return "active", nil
		case "lerd-schedule-acme-us":
			return "failed", nil
		}
		return "inactive", nil
	}
	t.Cleanup(func() { unitStatusFn = origUnit })
	once := false
	fw := &config.Framework{Workers: map[string]config.FrameworkWorker{
		"queue":    {Label: "Queue", Command: "php artisan queue:work"},
		"schedule": {Label: "Schedule", Command: "php artisan schedule:work"},
		"vite":     {Label: "Vite", Command: "npm run dev", PerInstance: &once},
	}}
	site := config.Site{Name: "acme", Path: dir, Domains: []string{"acme.test"}}

	e := &EnrichedSite{Name: site.Name, Path: dir, Domains: site.Domains, instanceNames: config.DeclaredInstanceNames(dir), instanceWorkers: workersPerInstance(site, fw)}
	e.enrichWorkers(fw, true)
	e.enrichInstances(site, fw)

	if e.QueueRunning || e.QueueFailing {
		t.Errorf("queue running=%v failing=%v, want the main's stopped queue, not eu's copy", e.QueueRunning, e.QueueFailing)
	}
	if e.ScheduleFailing {
		t.Error("us's failed schedule should not read as the main's schedule failing")
	}
	want := []InstanceInfo{
		{Name: "eu", Domain: "eu.acme.test", Workers: []WorkerInfo{
			{Name: "queue", Label: "Queue", Running: true},
			{Name: "schedule", Label: "Schedule"},
		}},
		{Name: "us", Domain: "us.acme.test", Workers: []WorkerInfo{
			{Name: "queue", Label: "Queue"},
			{Name: "schedule", Label: "Schedule", Failing: true},
		}},
	}
	if !reflect.DeepEqual(e.Instances, want) {
		t.Errorf("instances = %+v\nwant %+v", e.Instances, want)
	}
}

// Each instance's own values decide whether it runs a worker, so Horizon shows
// on the instance that queues on Redis, and on the site beside eu's queue,
// which us's running Horizon does not hide, while .env queues on the database.
func TestEnrichInstances_readsEachInstancesValues(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	dir := t.TempDir()
	for name, body := range map[string]string{
		"composer.json": `{"require": {"laravel/horizon": "^5.0"}}`,
		".env":          "QUEUE_CONNECTION=database\n",
		".lerd.yaml":    "workers: [queue]\ninstances:\n  eu: {}\n  us:\n    workers: [horizon]\n    env_overrides: {QUEUE_CONNECTION: redis}\n",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	origUnit := unitStatusFn
	unitStatusFn = func(name string) (string, error) {
		if name == "lerd-horizon-acme-us" {
			return "active", nil
		}
		return "inactive", nil
	}
	t.Cleanup(func() { unitStatusFn = origUnit })
	redis := &config.FrameworkRule{Composer: "laravel/horizon", WhenEnv: "QUEUE_CONNECTION=redis"}
	fw := &config.Framework{Workers: map[string]config.FrameworkWorker{
		"queue":   {Label: "Queue", Command: "php artisan queue:work", ExcludeCheck: redis},
		"horizon": {Label: "Horizon", Command: "php artisan horizon", Check: redis, ConflictsWith: []string{"queue"}},
	}}
	site := config.Site{Name: "acme", Path: dir, Domains: []string{"acme.test"}}

	e := &EnrichedSite{Name: site.Name, Path: dir, Domains: site.Domains, instanceNames: config.DeclaredInstanceNames(dir), instanceWorkers: workersPerInstance(site, fw)}
	e.enrichWorkers(fw, true)
	e.enrichInstances(site, fw)

	if !e.HasHorizon || !e.HasQueueWorker {
		t.Errorf("horizon=%v queue=%v, want both offered, us running one and eu the other", e.HasHorizon, e.HasQueueWorker)
	}
	want := []InstanceInfo{
		{Name: "eu", Domain: "eu.acme.test", Workers: []WorkerInfo{{Name: "queue", Label: "Queue"}}},
		{Name: "us", Domain: "us.acme.test", Workers: []WorkerInfo{{Name: "horizon", Label: "Horizon", Running: true}}},
	}
	if !reflect.DeepEqual(e.Instances, want) {
		t.Errorf("instances = %+v\nwant %+v", e.Instances, want)
	}
}

// A worktree of an app with instances runs each instance's copy of a worker as
// its own unit, so each instance lists the worktree copies it runs.
func TestEnrichWorktreeInstanceWorkers_listsEachInstancesWorktreeCopies(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, ".lerd.yaml"), []byte("workers: [queue, schedule]\ninstances:\n  eu: {}\n  us:\n    workers: [schedule]\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	origUnit := unitStatusFn
	unitStatusFn = func(name string) (string, error) {
		if name == "lerd-queue-acme-eu-feat" {
			return "active", nil
		}
		return "inactive", nil
	}
	t.Cleanup(func() { unitStatusFn = origUnit })
	once := false
	fw := &config.Framework{Workers: map[string]config.FrameworkWorker{
		"queue":    {Label: "Queue", Command: "php artisan queue:work"},
		"schedule": {Label: "Schedule", Command: "php artisan schedule:work"},
		"vite":     {Label: "Vite", Command: "npm run dev", PerInstance: &once},
	}}
	site := config.Site{Name: "acme", Path: dir, Domains: []string{"acme.test"}}
	workers := []WorkerInfo{{Name: "queue", Label: "Queue"}, {Name: "schedule", Label: "Schedule"}, {Name: "vite", Label: "Vite"}}

	kept, got := enrichWorktreeInstanceWorkers(site, filepath.Join(t.TempDir(), "feat"), fw, workers, false)
	want := map[string][]WorkerInfo{
		"eu": {{Name: "queue", Label: "Queue", Running: true}, {Name: "schedule", Label: "Schedule"}},
		"us": {{Name: "schedule", Label: "Schedule"}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("worktree instance workers = %+v\nwant %+v", got, want)
	}
	if !reflect.DeepEqual(kept, workers) {
		t.Errorf("worktree workers = %+v, want all three kept", kept)
	}
}

// A worker the worktree runs per instance has no unit of its own there, so the
// worktree lists none when no instance runs it, rather than the unit the CLI
// never starts: every instance leaves it out, or the worktree is left out.
func TestEnrichWorktreeInstanceWorkers_dropsAWorkerNoInstanceRuns(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, ".lerd.yaml"), []byte("workers: [queue, schedule]\ninstances:\n  eu:\n    workers: [schedule]\n  us:\n    workers: [schedule]\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	origUnit := unitStatusFn
	unitStatusFn = func(string) (string, error) { return "inactive", nil }
	t.Cleanup(func() { unitStatusFn = origUnit })
	once := false
	fw := &config.Framework{Workers: map[string]config.FrameworkWorker{
		"queue":    {Label: "Queue", Command: "php artisan queue:work"},
		"schedule": {Label: "Schedule", Command: "php artisan schedule:work"},
		"vite":     {Label: "Vite", Command: "npm run dev", PerInstance: &once},
	}}
	site := config.Site{Name: "acme", Path: dir, Domains: []string{"acme.test"}}
	workers := []WorkerInfo{{Name: "queue", Label: "Queue"}, {Name: "schedule", Label: "Schedule"}, {Name: "vite", Label: "Vite"}}
	wt := filepath.Join(t.TempDir(), "feat")

	kept, _ := enrichWorktreeInstanceWorkers(site, wt, fw, workers, false)
	if want := []WorkerInfo{{Name: "schedule", Label: "Schedule"}, {Name: "vite", Label: "Vite"}}; !reflect.DeepEqual(kept, want) {
		t.Errorf("no instance runs queue, worktree workers = %+v\nwant %+v", kept, want)
	}

	kept, byInst := enrichWorktreeInstanceWorkers(site, wt, fw, workers, true)
	if want := []WorkerInfo{{Name: "vite", Label: "Vite"}}; !reflect.DeepEqual(kept, want) || byInst != nil {
		t.Errorf("a left out worktree runs only vite, got %+v and copies %+v", kept, byInst)
	}
}

// A copy stopped by a saved choice, the instance's own or the site's, still
// shows stopped with its toggle, as the site's stopped worker does.
func TestEnrichInstances_listsAStoppedCopy(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, ".lerd.yaml"), []byte("workers: [queue, schedule]\ninstances:\n  eu: {}\n  us:\n    workers: [schedule]\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(config.LocalOverridePath(dir), []byte("worker_overrides: {schedule: false}\ninstances:\n  eu:\n    worker_overrides: {queue: false}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	origUnit := unitStatusFn
	unitStatusFn = func(string) (string, error) { return "inactive", nil }
	t.Cleanup(func() { unitStatusFn = origUnit })
	fw := &config.Framework{Workers: map[string]config.FrameworkWorker{
		"queue":    {Label: "Queue", Command: "php artisan queue:work"},
		"schedule": {Label: "Schedule", Command: "php artisan schedule:work"},
	}}
	site := config.Site{Name: "acme", Path: dir, Domains: []string{"acme.test"}}
	e := &EnrichedSite{Name: site.Name, Path: dir, Domains: site.Domains, instanceNames: config.DeclaredInstanceNames(dir), instanceWorkers: workersPerInstance(site, fw)}
	e.enrichWorkers(fw, true)
	e.enrichInstances(site, fw)
	want := []InstanceInfo{
		{Name: "eu", Domain: "eu.acme.test", Workers: []WorkerInfo{{Name: "queue", Label: "Queue"}, {Name: "schedule", Label: "Schedule"}}},
		{Name: "us", Domain: "us.acme.test", Workers: []WorkerInfo{{Name: "queue", Label: "Queue"}, {Name: "schedule", Label: "Schedule"}}},
	}
	if !reflect.DeepEqual(e.Instances, want) {
		t.Errorf("instances = %+v\nwant %+v", e.Instances, want)
	}
	if !e.HasQueueWorker || e.QueueRunning {
		t.Errorf("site queue has=%v running=%v, want offered and stopped", e.HasQueueWorker, e.QueueRunning)
	}
}

// An instance answering on several domains lists them all, so whoever matches a
// host to an instance, such as a mail's sender, does not miss one.
func TestEnrichInstances_listsEveryDomain(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, ".lerd.yaml"), []byte("instances:\n  eu:\n    domains: [europe, emea]\n  us:\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	site := config.Site{Name: "acme", Domains: []string{"acme.test"}, Path: dir}
	e := &EnrichedSite{Name: site.Name, Path: dir, Domains: site.Domains, instanceNames: config.DeclaredInstanceNames(dir)}
	e.enrichInstances(site, nil)
	if len(e.Instances) != 2 || !reflect.DeepEqual(e.Instances[0].Domains, []string{"europe.test", "emea.test"}) || e.Instances[1].Domains != nil {
		t.Errorf("instances = %+v", e.Instances)
	}
}
