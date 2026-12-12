package siteinfo

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/geodro/lerd/internal/config"
)

// An app with instances runs its workers as one unit per instance: the site's
// queue reads as running while any instance's runs, and each instance lists
// its own copies, leaving out a worker it does not run or that runs once.
func TestEnrichInstances_foldsAndListsEachInstancesWorkers(t *testing.T) {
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

	if !e.QueueRunning || e.QueueFailing {
		t.Errorf("queue running=%v failing=%v, want running from eu's copy", e.QueueRunning, e.QueueFailing)
	}
	if !e.ScheduleFailing {
		t.Error("us's failed schedule should read as the site's schedule failing")
	}
	want := []InstanceInfo{
		{Name: "eu", Domain: "eu.acme.test", Workers: []WorkerInfo{
			{Name: "queue", Label: "Queue", Running: true},
			{Name: "schedule", Label: "Schedule"},
		}},
		{Name: "us", Domain: "us.acme.test", Workers: []WorkerInfo{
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

	got := enrichWorktreeInstanceWorkers(site, filepath.Join(t.TempDir(), "feat"), fw, workers)
	want := map[string][]WorkerInfo{
		"eu": {{Name: "queue", Label: "Queue", Running: true}, {Name: "schedule", Label: "Schedule"}},
		"us": {{Name: "schedule", Label: "Schedule"}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("worktree instance workers = %+v\nwant %+v", got, want)
	}
}
