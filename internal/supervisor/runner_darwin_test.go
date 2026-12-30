//go:build darwin

package supervisor

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/geodro/lerd/internal/config"
	"github.com/geodro/lerd/internal/runner"
)

func TestBootRunnerUnitsStartsEveryUnitFile(t *testing.T) {
	dir := t.TempDir()
	for _, f := range []string{"lerd-vite-a.service", "lerd-queue-b.service", "notes.txt"} {
		if err := os.WriteFile(filepath.Join(dir, f), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	var started []string
	bootRunnerUnits(dir, false, func(name string) error {
		started = append(started, name)
		return nil
	}, func(name string) error {
		t.Fatalf("adopt-only used for %s while lerd runs", name)
		return nil
	})
	if want := []string{"lerd-queue-b", "lerd-vite-a"}; !reflect.DeepEqual(started, want) {
		t.Fatalf("started = %v, want %v", started, want)
	}
}

// After `lerd stop` the supervisor may still come up (login, install); nothing
// starts until `lerd start`, but what still runs is taken over.
func TestBootRunnerUnitsOnlyAdoptsWhileStopped(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "lerd-vite-a.service"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	var adopted []string
	bootRunnerUnits(dir, true, func(name string) error {
		t.Fatalf("started %s while lerd is stopped", name)
		return nil
	}, func(name string) error {
		adopted = append(adopted, name)
		return nil
	})
	if !reflect.DeepEqual(adopted, []string{"lerd-vite-a"}) {
		t.Fatalf("adopted = %v", adopted)
	}
}

func TestBootRunnerUnitsWithoutDirIsQuiet(t *testing.T) {
	never := func(name string) error {
		t.Fatalf("started %s from a missing dir", name)
		return nil
	}
	bootRunnerUnits(filepath.Join(t.TempDir(), "missing"), false, never, never)
}

// A runner worker has no plist, so the sweep must not take its guard script.
func TestSweepOrphanWorkerArtifactsKeepsRunnerUnits(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("XDG_DATA_HOME", filepath.Join(tmp, "data"))
	workersDir := filepath.Join(config.RunDir(), "workers")
	for _, d := range []string{workersDir, config.RunnerUnitDir()} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	sh := filepath.Join(workersDir, "lerd-vite-acme.sh")
	for _, p := range []string{sh, filepath.Join(config.RunnerUnitDir(), "lerd-vite-acme.service")} {
		if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	sweepOrphanWorkerArtifacts()
	if _, err := os.Stat(sh); err != nil {
		t.Fatalf("guard script of a runner worker was swept: %v", err)
	}
}

// A container-mode or legacy worker still has its plist; its artifacts stay.
// Once nothing owns the unit, the sweep clears them.
func TestSweepOrphanWorkerArtifactsKeepsPlistUnitsAndClearsOrphans(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("XDG_DATA_HOME", filepath.Join(tmp, "data"))
	workersDir := filepath.Join(config.RunDir(), "workers")
	laDir := filepath.Join(tmp, "Library", "LaunchAgents")
	for _, d := range []string{workersDir, laDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	const unit = "lerd-horizon-acme"
	arts := []string{
		filepath.Join(workersDir, unit+".sh"),
		filepath.Join(workersDir, unit+".pid"),
		filepath.Join(workersDir, unit+".reap"),
	}
	for _, p := range append(arts, filepath.Join(laDir, unit+".plist")) {
		if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	sweepOrphanWorkerArtifacts()
	for _, p := range arts {
		if _, err := os.Stat(p); err != nil {
			t.Fatalf("%s swept while its plist exists", filepath.Base(p))
		}
	}
	if err := os.Remove(filepath.Join(laDir, unit+".plist")); err != nil {
		t.Fatal(err)
	}
	sweepOrphanWorkerArtifacts()
	for _, p := range arts {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Fatalf("%s survived with nothing owning it", filepath.Base(p))
		}
	}
}

// How each unit boots: run-once daemons only at a login, workers the idle
// engine put to sleep only taken over if still running, the rest started.
func TestBootActionFor(t *testing.T) {
	autostart := runner.Command{Daemon: true, Restart: runner.RestartNever}
	worker := runner.Command{Restart: runner.RestartAlways}
	for _, c := range []struct {
		name            string
		cmd             runner.Command
		handover, sleep bool
		want            bootAction
	}{
		{"autostart on a handover", autostart, true, false, bootSkip},
		{"autostart at login", autostart, false, false, bootStart},
		{"a restarting daemon", runner.Command{Daemon: true, Restart: runner.RestartOnFailure}, true, false, bootStart},
		{"a worker", worker, true, false, bootStart},
		{"an idle-suspended worker", worker, false, true, bootAdoptRunning},
	} {
		if got := bootActionFor(c.cmd, c.handover, c.sleep, false); got != c.want {
			t.Errorf("%s: got %v, want %v", c.name, got, c.want)
		}
	}
}

// A unit the user disabled (`lerd tray off`) is never started at boot, but
// one still running is taken over rather than left unsupervised.
func TestBootOnlyAdoptsADisabledUnit(t *testing.T) {
	if got := bootActionFor(runner.Command{Daemon: true, Restart: runner.RestartOnFailure}, false, false, true); got != bootAdoptRunning {
		t.Errorf("got %v, want bootAdoptRunning", got)
	}
}

// With start at login off, a login boot starts nothing; a restart is no login.
func TestALoginBootHoldsBackWithStartAtLoginOff(t *testing.T) {
	for _, c := range []struct {
		handover, autostartOn, want bool
	}{{false, false, true}, {false, true, false}, {true, false, false}, {true, true, false}} {
		if got := heldAtLogin(c.handover, c.autostartOn); got != c.want {
			t.Errorf("handover=%v autostart=%v: %v", c.handover, c.autostartOn, got)
		}
	}
}
