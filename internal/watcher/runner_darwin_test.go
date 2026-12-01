//go:build darwin

package watcher

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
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
	})
	if want := []string{"lerd-queue-b", "lerd-vite-a"}; !reflect.DeepEqual(started, want) {
		t.Fatalf("started = %v, want %v", started, want)
	}
}

// After `lerd stop` the watcher may still come up (login, install); workers
// must stay down until `lerd start`.
func TestBootRunnerUnitsSkipsWhileStopped(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "lerd-vite-a.service"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	bootRunnerUnits(dir, true, func(name string) error {
		t.Fatalf("started %s while lerd is stopped", name)
		return nil
	})
}

func TestBootRunnerUnitsWithoutDirIsQuiet(t *testing.T) {
	bootRunnerUnits(filepath.Join(t.TempDir(), "missing"), false, func(name string) error {
		t.Fatalf("started %s from a missing dir", name)
		return nil
	})
}
