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

// A worker running on a paused site is stopped once a second sweep still finds
// it, and unpause gets it back; a running site's workers are never touched.
func TestSweepPausedSites_stopsAStrayFoundTwice(t *testing.T) {
	_, stopped := sweepSites(t)
	seen := map[string]bool{}

	if n := SweepPausedSites(seen); n != 0 || len(*stopped) != 0 {
		t.Fatalf("first sweep stopped %v, want a second look first", *stopped)
	}
	if n := SweepPausedSites(seen); n != 1 || !slices.Equal(*stopped, []string{"asleep/stripe"}) {
		t.Fatalf("second sweep stopped %v (n=%d), want only asleep/stripe", *stopped, n)
	}
	site, err := config.FindSite("asleep")
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(site.PausedWorkers, "stripe") || !slices.Contains(site.PausedWorkers, "queue") {
		t.Errorf("paused workers %v, want queue kept and stripe added for unpause", site.PausedWorkers)
	}
}

// An unpause starts the workers before it clears the paused flag, so one seen
// once and then on a site that is no longer paused must be left running.
func TestSweepPausedSites_leavesAnUnpauseInProgressAlone(t *testing.T) {
	_, stopped := sweepSites(t)
	seen := map[string]bool{}

	SweepPausedSites(seen)
	if err := config.SetSitePaused("asleep", false, nil); err != nil {
		t.Fatal(err)
	}
	SweepPausedSites(seen)
	SweepPausedSites(seen)

	if len(*stopped) != 0 {
		t.Errorf("stopped %v on a site that was unpaused", *stopped)
	}
}

// A stray that stops on its own between sweeps is forgotten, so a later one
// with the same name gets its own two looks.
func TestSweepPausedSites_forgetsAStrayThatWentAway(t *testing.T) {
	fake, stopped := sweepSites(t)
	seen := map[string]bool{}

	SweepPausedSites(seen)
	fake.active["lerd-stripe-asleep"] = false
	SweepPausedSites(seen)
	fake.active["lerd-stripe-asleep"] = true
	SweepPausedSites(seen)

	if len(*stopped) != 0 {
		t.Errorf("stopped %v on its first sighting since it came back", *stopped)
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

	seen := map[string]bool{}
	SweepPausedSites(seen)
	SweepPausedSites(seen)

	for unit, want := range map[string]bool{"lerd-php83-fpm": false, "lerd-php84-fpm": true, "lerd-php85-fpm": true} {
		if fake.active[unit] != want {
			t.Errorf("%s active = %v, want %v", unit, fake.active[unit], want)
		}
	}
}
