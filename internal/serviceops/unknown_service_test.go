package serviceops

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/geodro/lerd/internal/config"
)

// A typo is the usual way to name a service that is not there. Remove refuses
// it the way start does, and writes nothing that would outlive the typo.
func TestRemoveService_RefusesAnUnknownService(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("XDG_DATA_HOME", tmp)
	t.Setenv("XDG_CONFIG_HOME", tmp)
	rec := stubPodmanRemove(t)

	err := RemoveService("msyql", RemoveOptions{}, func(PhaseEvent) {})
	if err == nil || !strings.Contains(err.Error(), `unknown service "msyql"`) {
		t.Fatalf("RemoveService(msyql) = %v, want unknown service", err)
	}
	if config.ServiceIsRemoved("msyql") {
		t.Error("an unknown service was recorded as removed")
	}
	if len(rec.removed)+len(rec.removedQuadlets) != 0 {
		t.Errorf("removing an unknown service touched podman: %+v", rec)
	}
}

func TestStopService_RefusesAnUnknownService(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("XDG_DATA_HOME", tmp)
	t.Setenv("XDG_CONFIG_HOME", tmp)

	err := StopService("msyql")
	if err == nil || !strings.Contains(err.Error(), `unknown service "msyql"`) {
		t.Fatalf("StopService(msyql) = %v, want unknown service", err)
	}
	if config.ServiceIsPaused("msyql") {
		t.Error("an unknown service was recorded as paused")
	}
}

// A plain remove keeps the data and says --purge wipes it, by which point the
// config and quadlet are gone. That follow-up still has to work.
func TestRemoveService_PurgesTheDataAPlainRemoveKept(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("XDG_DATA_HOME", tmp)
	t.Setenv("XDG_CONFIG_HOME", tmp)
	stubPodmanRemove(t)
	mkTestQuadlet(t, "mariadb-11-8")
	dir := mkTestDataDir(t, "mariadb-11-8", "user-data")

	if err := RemoveService("mariadb-11-8", RemoveOptions{}, nil); err != nil {
		t.Fatalf("plain remove: %v", err)
	}
	// The podman seams are stubbed, so take the quadlet away as the real remove does.
	if err := os.Remove(filepath.Join(config.QuadletDir(), "lerd-mariadb-11-8.container")); err != nil {
		t.Fatal(err)
	}
	if err := RemoveService("mariadb-11-8", RemoveOptions{RemoveData: true, SkipSnapshot: true}, nil); err != nil {
		t.Fatalf("remove --purge after a plain remove: %v", err)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Errorf("the kept data was not moved aside: %v", err)
	}
}

// Data alone does not make a name a service lerd removed.
func TestRemoveService_PurgeStillRefusesAnUnknownNameWithAFolder(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("XDG_DATA_HOME", tmp)
	t.Setenv("XDG_CONFIG_HOME", tmp)
	stubPodmanRemove(t)
	dir := mkTestDataDir(t, "msyql", "not lerd's")

	err := RemoveService("msyql", RemoveOptions{RemoveData: true, SkipSnapshot: true}, nil)
	if err == nil || !strings.Contains(err.Error(), `unknown service "msyql"`) {
		t.Fatalf("RemoveService(msyql, purge) = %v, want unknown service", err)
	}
	if _, err := os.Stat(dir); err != nil {
		t.Errorf("a folder lerd never owned was touched: %v", err)
	}
}

func TestRequireRemovable_onlyPurgeReachesAKeptRemoval(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("XDG_DATA_HOME", tmp)
	t.Setenv("XDG_CONFIG_HOME", tmp)
	mkTestDataDir(t, "mariadb-11-8", "user-data")
	if err := config.SetServiceRemoved("mariadb-11-8", true); err != nil {
		t.Fatal(err)
	}
	if err := RequireRemovable("mariadb-11-8", true); err != nil {
		t.Errorf("purge of a removed service with kept data refused: %v", err)
	}
	if err := RequireRemovable("mariadb-11-8", false); err == nil {
		t.Error("a plain remove of an already removed service was accepted")
	}
}
