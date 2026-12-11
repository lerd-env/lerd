package cli

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/geodro/lerd/internal/config"
	"github.com/geodro/lerd/internal/podman"
)

// Pausing the last site on a PHP version stops that version's FPM, while one
// another active site runs on and the default stay up.
func TestPauseSite_stopsAnFPMNothingElseUses(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	stubResumePHP(t, nil, true)

	if err := os.MkdirAll(config.QuadletDir(), 0o755); err != nil {
		t.Fatal(err)
	}
	fake := &statefulLifecycle{active: map[string]bool{}}
	for _, u := range []string{"lerd-php83-fpm", "lerd-php84-fpm", "lerd-php85-fpm"} {
		if err := os.WriteFile(filepath.Join(config.QuadletDir(), u+".container"), nil, 0o644); err != nil {
			t.Fatal(err)
		}
		fake.active[u] = true
	}
	podman.UnitLifecycle = fake
	t.Cleanup(func() { podman.UnitLifecycle = nil })

	cfg, err := config.LoadGlobal()
	if err != nil {
		t.Fatal(err)
	}
	cfg.PHP.DefaultVersion = "8.5"
	if err := config.SaveGlobal(cfg); err != nil {
		t.Fatal(err)
	}
	for name, v := range map[string]string{"old": "8.3", "live": "8.4"} {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, ".php-version"), []byte(v+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := config.AddSite(config.Site{Name: name, Path: dir, Domains: []string{name + ".test"}, PHPVersion: v}); err != nil {
			t.Fatal(err)
		}
	}

	if err := PauseSite("old"); err != nil {
		t.Fatal(err)
	}
	for unit, want := range map[string]bool{"lerd-php83-fpm": false, "lerd-php84-fpm": true, "lerd-php85-fpm": true} {
		if fake.active[unit] != want {
			t.Errorf("%s active = %v, want %v", unit, fake.active[unit], want)
		}
	}
}

// A PHP version no site needs may still be running a command, a php call in a
// folder that is no site for one, so its container is left up until that ends.
func TestAutoStopUnusedFPMs_leavesAContainerRunningACommand(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	if err := os.MkdirAll(config.QuadletDir(), 0o755); err != nil {
		t.Fatal(err)
	}
	fake := &statefulLifecycle{active: map[string]bool{}}
	for _, u := range []string{"lerd-php82-fpm", "lerd-php83-fpm", "lerd-php85-fpm"} {
		if err := os.WriteFile(filepath.Join(config.QuadletDir(), u+".container"), nil, 0o644); err != nil {
			t.Fatal(err)
		}
		fake.active[u] = true
	}
	podman.UnitLifecycle = fake
	t.Cleanup(func() { podman.UnitLifecycle = nil })
	cfg, err := config.LoadGlobal()
	if err != nil {
		t.Fatal(err)
	}
	cfg.PHP.DefaultVersion = "8.5"
	if err := config.SaveGlobal(cfg); err != nil {
		t.Fatal(err)
	}
	prev := fpmRunsACommand
	fpmRunsACommand = func(container string) bool { return container == "lerd-php82-fpm" }
	t.Cleanup(func() { fpmRunsACommand = prev })

	autoStopUnusedFPMs()

	for unit, want := range map[string]bool{"lerd-php82-fpm": true, "lerd-php83-fpm": false, "lerd-php85-fpm": true} {
		if fake.active[unit] != want {
			t.Errorf("%s active = %v, want %v", unit, fake.active[unit], want)
		}
	}
}

// The versions lerd status counts as needed are the ones autoStopUnusedFPMs
// keeps: an active site's and the default, never a paused site's.
func TestPHPVersionsKept(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	cfg, err := config.LoadGlobal()
	if err != nil {
		t.Fatal(err)
	}
	cfg.PHP.DefaultVersion = "8.5"
	if err := config.SaveGlobal(cfg); err != nil {
		t.Fatal(err)
	}
	for name, v := range map[string]string{"live": "8.4", "asleep": "8.3"} {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, ".php-version"), []byte(v+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := config.AddSite(config.Site{Name: name, Path: dir, Domains: []string{name + ".test"}, PHPVersion: v, Paused: name == "asleep"}); err != nil {
			t.Fatal(err)
		}
	}

	kept := phpVersionsKept()

	for v, want := range map[string]bool{"8.5": true, "8.4": true, "8.3": false, "8.2": false} {
		if kept[v] != want {
			t.Errorf("kept[%s] = %v, want %v", v, kept[v], want)
		}
	}
}

// podman top prints php-fpm's own master and pools for an idle container; any
// other process is a command still running in it.
func TestFPMTopHasCommand(t *testing.T) {
	idle := "COMMAND\nphp-fpm: master process (/usr/local/etc/php-fpm.conf)\nphp-fpm: pool www\n"
	if fpmTopHasCommand(idle) {
		t.Error("an idle FPM counted as running a command")
	}
	if !fpmTopHasCommand(idle + "php artisan queue:work\n") {
		t.Error("a running artisan command was missed")
	}
	if fpmTopHasCommand("COMMAND\n") || fpmTopHasCommand("") {
		t.Error("empty output counted as a command")
	}
}
