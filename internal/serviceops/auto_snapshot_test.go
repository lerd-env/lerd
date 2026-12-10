package serviceops

import (
	"strings"
	"testing"
)

// An engine that declares no snapshots could never be dumped, so opting one of
// its databases in is refused up front rather than failing every hour.
func TestSetAutoSnapshotDatabase_refusesAnEngineWithoutSnapshots(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", tmp)
	t.Setenv("XDG_DATA_HOME", tmp)

	err := SetAutoSnapshotDatabase("nosuch-engine", "legacy", true)
	if err == nil || !strings.Contains(err.Error(), "nosuch-engine") {
		t.Fatalf("err = %v, want a refusal naming the engine", err)
	}
	// Opting out never needs the engine: it only drops the entry.
	if err := SetAutoSnapshotDatabase("nosuch-engine", "legacy", false); err != nil {
		t.Errorf("opting out: %v", err)
	}
}

// A name a snapshot can never be written for is refused when it is chosen,
// not on every scheduled run after.
func TestSetAutoSnapshotDatabase_refusesANameSnapshotsCannotUse(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", tmp)
	t.Setenv("XDG_DATA_HOME", tmp)

	err := SetAutoSnapshotDatabase("postgres", "legacy/app", true)
	if err == nil || !strings.Contains(err.Error(), "legacy/app") {
		t.Fatalf("err = %v, want the name refused", err)
	}
}
