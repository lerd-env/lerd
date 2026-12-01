package serviceops

import (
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
