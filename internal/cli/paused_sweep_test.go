package cli

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/geodro/lerd/internal/config"
	"github.com/geodro/lerd/internal/podman"
)

// sweepSites seeds a paused site and a running one, each with its Stripe
// listener up, and records what the sweep stops instead of tearing units down.
func sweepSites(t *testing.T) (*statefulLifecycle, *[]string) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	for _, s := range []config.Site{
		{Name: "asleep", Path: t.TempDir(), Domains: []string{"asleep.test"}, PHPVersion: "8.4", Paused: true, PausedWorkers: []string{"queue"}},
		{Name: "live", Path: t.TempDir(), Domains: []string{"live.test"}, PHPVersion: "8.4"},
	} {
		if err := config.AddSite(s); err != nil {
			t.Fatal(err)
		}
	}
	fake := &statefulLifecycle{active: map[string]bool{"lerd-stripe-asleep": true, "lerd-stripe-live": true}}
	podman.UnitLifecycle = fake
	t.Cleanup(func() { podman.UnitLifecycle = nil })

	var stopped []string
	prev := stopPausedStrays
	stopPausedStrays = func(site *config.Site, workers []string) {
		for _, w := range workers {
			stopped = append(stopped, site.Name+"/"+w)
			fake.active["lerd-"+w+"-"+site.Name] = false
		}
	}
	t.Cleanup(func() { stopPausedStrays = prev })
	return fake, &stopped
}

// A worker running on a paused site is stopped, and unpause gets it back; a
// running site's workers are never touched.
func TestSweepPausedSites_stopsAStray(t *testing.T) {
	_, stopped := sweepSites(t)

	if n := SweepPausedSites(); n != 1 || !slices.Equal(*stopped, []string{"asleep/stripe"}) {
		t.Fatalf("sweep stopped %v (n=%d), want only asleep/stripe", *stopped, n)
	}
	site, err := config.FindSite("asleep")
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(site.PausedWorkers, "stripe") || !slices.Contains(site.PausedWorkers, "queue") {
		t.Errorf("paused workers %v, want queue kept and stripe added for unpause", site.PausedWorkers)
	}
}

// An unpause starts workers before it clears the paused flag, however long its
// services take, so a site whose pause or unpause is under way is left alone.
func TestSweepPausedSites_leavesASiteBeingUnpausedAlone(t *testing.T) {
	_, stopped := sweepSites(t)
	unlock, ok := lockSitePause("asleep", true)
	if !ok {
		t.Fatal("could not take the pause lock")
	}
	defer unlock()

	SweepPausedSites()

	if len(*stopped) != 0 {
		t.Errorf("stopped %v while the site's unpause held its lock", *stopped)
	}
}

// The registry the sweep started from may be stale by the time it holds the
// lock: a site unpaused in between is left running.
func TestSweepPausedSites_rechecksThePauseUnderTheLock(t *testing.T) {
	_, stopped := sweepSites(t)
	prev := sweepLockSite
	sweepLockSite = func(name string) (func(), bool) {
		if err := config.SetSitePaused(name, false, nil); err != nil {
			t.Fatal(err)
		}
		return prev(name)
	}
	t.Cleanup(func() { sweepLockSite = prev })

	SweepPausedSites()

	if len(*stopped) != 0 {
		t.Errorf("stopped %v on a site unpaused before the sweep held it", *stopped)
	}
}

// Stopping a paused site's strays frees its PHP version the way the pause does:
// an FPM only the paused site needed stops, one a running site uses stays up.
func TestSweepPausedSites_stopsAnFPMOnlyTheStraysHeldUp(t *testing.T) {
	fake, _ := sweepSites(t)
	stubResumePHP(t, nil, true)
	if err := os.MkdirAll(config.QuadletDir(), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, u := range []string{"lerd-php83-fpm", "lerd-php84-fpm", "lerd-php85-fpm"} {
		if err := os.WriteFile(filepath.Join(config.QuadletDir(), u+".container"), nil, 0o644); err != nil {
			t.Fatal(err)
		}
		fake.active[u] = true
	}
	cfg, err := config.LoadGlobal()
	if err != nil {
		t.Fatal(err)
	}
	cfg.PHP.DefaultVersion = "8.5"
	if err := config.SaveGlobal(cfg); err != nil {
		t.Fatal(err)
	}
	for name, v := range map[string]string{"asleep": "8.3", "live": "8.4"} {
		site, err := config.FindSite(name)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(site.Path, ".php-version"), []byte(v+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		site.PHPVersion = v
		if err := config.AddSite(*site); err != nil {
			t.Fatal(err)
		}
	}

	SweepPausedSites()

	for unit, want := range map[string]bool{"lerd-php83-fpm": false, "lerd-php84-fpm": true, "lerd-php85-fpm": true} {
		if fake.active[unit] != want {
			t.Errorf("%s active = %v, want %v", unit, fake.active[unit], want)
		}
	}
}
