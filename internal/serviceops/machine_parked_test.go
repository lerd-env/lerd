package serviceops

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/geodro/lerd/internal/config"
	"github.com/geodro/lerd/internal/podman"
)

func parkMachine(t *testing.T) {
	t.Helper()
	prev := podman.MachineParked
	podman.MachineParked = func() bool { return true }
	t.Cleanup(func() { podman.MachineParked = prev })
}

func wantAutoStopHint(t *testing.T, err error) {
	t.Helper()
	if err == nil || !strings.Contains(err.Error(), "lerd machine auto-stop off") {
		t.Fatalf("err = %v, want a refusal pointing at lerd machine auto-stop off", err)
	}
}

// A new container service would bring back the VM the user chose to stop, so
// the store is closed until auto-stop is turned off, on every surface alike.
func TestInstallPresetByNameRefusedWhileMachineParked(t *testing.T) {
	withServiceHome(t)
	stubLifecycle(t)
	parkMachine(t)

	_, err := InstallPresetByName("redis", "")
	wantAutoStopHint(t, err)
	if _, lerr := config.LoadCustomService("redis"); lerr == nil {
		t.Error("the refused install registered redis anyway")
	}
}

func TestInstallPresetStreamingRefusedWhileMachineParked(t *testing.T) {
	withServiceHome(t)
	stubLifecycle(t)
	parkMachine(t)

	_, err := InstallPresetStreaming("redis", "", func(PhaseEvent) {})
	wantAutoStopHint(t, err)
}

// `lerd service start mysql` on a machine that never had mysql installs it.
func TestStartServiceRefusesAFirstInstallWhileMachineParked(t *testing.T) {
	withServiceHome(t)
	stubLifecycle(t)
	parkMachine(t)

	wantAutoStopHint(t, StartService("mailpit"))
	if _, err := os.Stat(filepath.Join(config.QuadletDir(), "lerd-mailpit.container")); err == nil {
		t.Error("the refused start installed a mailpit unit")
	}
}

// A service already installed is the user's own, so starting it boots the VM
// with a notice instead of being refused.
func TestStartServiceStartsAnInstalledServiceWhileMachineParked(t *testing.T) {
	withServiceHome(t)
	stubLifecycle(t)
	writeDepQuadlet(t, "lerd-mailpit")
	parkMachine(t)

	if err := StartService("mailpit"); err != nil {
		t.Fatalf("StartService of an installed service: %v", err)
	}
}
