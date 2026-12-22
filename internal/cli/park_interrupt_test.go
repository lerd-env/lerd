package cli

import (
	"context"
	"os"
	"path/filepath"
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
