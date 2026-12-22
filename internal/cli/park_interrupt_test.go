package cli

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/geodro/lerd/internal/config"
)

// Ctrl+C on a park of a new directory must leave nothing behind: the directory
// left on the parked list made the watcher keep linking its projects after the
// command was gone.
func TestPark_interruptedUnparksTheNewDirectoryAndUnlinksWhatItLinked(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("XDG_DATA_HOME", filepath.Join(home, ".local", "share"))

	parked := filepath.Join(home, "Projects")
	for _, name := range []string{"alpha", "beta"} {
		if err := os.MkdirAll(filepath.Join(parked, name), 0755); err != nil {
			t.Fatal(err)
		}
	}
	parked = config.CanonicalPath(parked)

	ctx, interrupt := context.WithCancel(context.Background())
	var linked, tornDown []string
	prevRegister, prevInterrupt := registerParkFn, parkInterruptFn
	prevTeardown, prevFinish := teardownSiteFn, finishSiteRemovalFn
	registerParkFn = func(dir string, _ *config.GlobalConfig, _ bool) (ParkOutcome, error) {
		name := filepath.Base(dir)
		linked = append(linked, name)
		if err := config.AddSite(config.Site{Name: name, Domains: []string{name + ".test"}, Path: dir, PHPVersion: "8.5"}); err != nil {
			t.Fatal(err)
		}
		interrupt() // Ctrl+C while the first project links
		return ParkOutcome{Name: name, Registered: true, PHPVersion: "8.5"}, nil
	}
	parkInterruptFn = func() (context.Context, context.CancelFunc) { return ctx, interrupt }
	teardownSiteFn = func(s *config.Site, _ []string) {
		tornDown = append(tornDown, s.Name)
		_ = config.RemoveSite(s.Name)
	}
	finishSiteRemovalFn = func() error { return nil }
	t.Cleanup(func() {
		registerParkFn, parkInterruptFn = prevRegister, prevInterrupt
		teardownSiteFn, finishSiteRemovalFn = prevTeardown, prevFinish
	})

	if err := runPark(nil, []string{parked}); err == nil {
		t.Error("an interrupted park reported success")
	}

	if len(linked) != 1 {
		t.Errorf("linked %v after the interrupt, want only the first project", linked)
	}
	if len(tornDown) != 1 || tornDown[0] != linked[0] {
		t.Errorf("tore down %v, want the site this park linked (%v)", tornDown, linked)
	}
	cfg, err := config.LoadGlobal()
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range cfg.ParkedDirectories {
		if config.SamePath(d, parked) {
			t.Errorf("%s is still parked after the interrupt", parked)
		}
	}
}

// parkFixture makes a home with Projects/alpha and Projects/beta and stubs
// the seams, returning the canonical Projects path and the interrupt to fire.
func parkFixture(t *testing.T) (string, context.CancelFunc) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("XDG_DATA_HOME", filepath.Join(home, ".local", "share"))
	parked := filepath.Join(home, "Projects")
	for _, name := range []string{"alpha", "beta"} {
		if err := os.MkdirAll(filepath.Join(parked, name), 0755); err != nil {
			t.Fatal(err)
		}
	}
	ctx, interrupt := context.WithCancel(context.Background())
	prevRegister, prevInterrupt := registerParkFn, parkInterruptFn
	prevTeardown, prevFinish := teardownSiteFn, finishSiteRemovalFn
	parkInterruptFn = func() (context.Context, context.CancelFunc) { return ctx, interrupt }
	teardownSiteFn = func(s *config.Site, _ []string) { _ = config.RemoveSite(s.Name) }
	finishSiteRemovalFn = func() error { return nil }
	t.Cleanup(func() {
		registerParkFn, parkInterruptFn = prevRegister, prevInterrupt
		teardownSiteFn, finishSiteRemovalFn = prevTeardown, prevFinish
	})
	return config.CanonicalPath(parked), interrupt
}

func siteNames(t *testing.T) []string {
	t.Helper()
	reg, err := config.LoadSites()
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, s := range reg.Sites {
		names = append(names, s.Name)
	}
	return names
}

// The watcher reads the parked list on its own; a directory on it mid-park is
// one it can start linking behind the park's back.
func TestPark_directoryIsNotParkedWhileItsProjectsLink(t *testing.T) {
	parked, interrupt := parkFixture(t)
	registerParkFn = func(dir string, _ *config.GlobalConfig, _ bool) (ParkOutcome, error) {
		cfg, err := config.LoadGlobal()
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range cfg.ParkedDirectories {
			if config.SamePath(d, parked) {
				t.Errorf("%s was already on the parked list while %s linked", parked, filepath.Base(dir))
			}
		}
		interrupt()
		return ParkOutcome{Name: filepath.Base(dir), Skipped: true, Reason: reasonNotPHP}, nil
	}
	_ = runPark(nil, []string{parked})
}

// A link that registered the site and then failed is still this park's to undo.
func TestPark_interruptedUnlinksASiteWhoseLinkFailedHalfway(t *testing.T) {
	parked, interrupt := parkFixture(t)
	registerParkFn = func(dir string, _ *config.GlobalConfig, _ bool) (ParkOutcome, error) {
		name := filepath.Base(dir)
		if err := config.AddSite(config.Site{Name: name, Domains: []string{name + ".test"}, Path: dir, PHPVersion: "8.5"}); err != nil {
			t.Fatal(err)
		}
		interrupt()
		return ParkOutcome{Name: name}, errors.New("vhost write failed")
	}
	_ = runPark(nil, []string{parked})
	if names := siteNames(t); len(names) != 0 {
		t.Errorf("sites %v survived the interrupted park", names)
	}
}

// The same directory reached through a symlink is the park already there, and
// an interrupt must leave it parked.
func TestPark_interruptedKeepsAParkSavedUnderAnotherSpelling(t *testing.T) {
	parked, interrupt := parkFixture(t)
	link := filepath.Join(filepath.Dir(parked), "Code")
	if err := os.Symlink(parked, link); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.LoadGlobal()
	if err != nil {
		t.Fatal(err)
	}
	cfg.ParkedDirectories = []string{link}
	if err := config.SaveGlobal(cfg); err != nil {
		t.Fatal(err)
	}
	registerParkFn = func(dir string, _ *config.GlobalConfig, _ bool) (ParkOutcome, error) {
		interrupt()
		return ParkOutcome{Name: filepath.Base(dir), Skipped: true, Reason: reasonNotPHP}, nil
	}
	_ = runPark(nil, []string{parked})
	cfg, err = config.LoadGlobal()
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.ParkedDirectories) != 1 || cfg.ParkedDirectories[0] != link {
		t.Errorf("parked list is %v after the interrupt, want the existing %s kept", cfg.ParkedDirectories, link)
	}
}

// A link made in another terminal while the park runs is not the park's to undo.
func TestPark_interruptedKeepsASiteLinkedElsewhereMeanwhile(t *testing.T) {
	parked, interrupt := parkFixture(t)
	nested := filepath.Join(parked, "beta", "nested")
	registerParkFn = func(dir string, _ *config.GlobalConfig, _ bool) (ParkOutcome, error) {
		name := filepath.Base(dir)
		for _, s := range []config.Site{
			{Name: name, Domains: []string{name + ".test"}, Path: dir, PHPVersion: "8.5"},
			{Name: "nested", Domains: []string{"nested.test"}, Path: nested, PHPVersion: "8.5"},
		} {
			if err := config.AddSite(s); err != nil {
				t.Fatal(err)
			}
		}
		interrupt()
		return ParkOutcome{Name: name, Registered: true, PHPVersion: "8.5"}, nil
	}
	_ = runPark(nil, []string{parked})
	if names := siteNames(t); len(names) != 1 || names[0] != "nested" {
		t.Errorf("sites after the interrupt are %v, want only the one linked elsewhere", names)
	}
}

// Linking saves settings of its own, such as what a first PHP build realised;
// parking the directory afterwards must not write an older copy over them.
func TestPark_savingTheDirectoryKeepsSettingsSavedWhileLinking(t *testing.T) {
	parked, _ := parkFixture(t)
	registerParkFn = func(dir string, _ *config.GlobalConfig, _ bool) (ParkOutcome, error) {
		cfg, err := config.LoadGlobal()
		if err != nil {
			t.Fatal(err)
		}
		cfg.Mounts = append(cfg.Mounts, "/srv/saved-while-linking")
		if err := config.SaveGlobal(cfg); err != nil {
			t.Fatal(err)
		}
		return ParkOutcome{Name: filepath.Base(dir), Skipped: true, Reason: reasonNotPHP}, nil
	}
	prevRewrite := rewriteFPMQuadletsFn
	rewriteFPMQuadletsFn = func() error { return nil }
	t.Cleanup(func() { rewriteFPMQuadletsFn = prevRewrite })
	if err := runPark(nil, []string{parked}); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.LoadGlobal()
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(cfg.Mounts, "/srv/saved-while-linking") {
		t.Errorf("mounts are %v, the one saved while linking was overwritten", cfg.Mounts)
	}
	if !slices.ContainsFunc(cfg.ParkedDirectories, func(d string) bool { return config.SamePath(d, parked) }) {
		t.Errorf("%s was not parked", parked)
	}
}
