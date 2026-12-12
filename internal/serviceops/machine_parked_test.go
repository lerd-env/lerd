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

// `lerd link` reaches a bare built-in through EnsureServiceRunning, which must
// refuse a first install the same way, or its new unit reopens the store.
func TestEnsureServiceRunningRefusesAFirstInstallWhileMachineParked(t *testing.T) {
	withServiceHome(t)
	stubLifecycle(t)
	parkMachine(t)

	wantAutoStopHint(t, EnsureServiceRunning("mailpit"))
	if _, err := os.Stat(filepath.Join(config.QuadletDir(), "lerd-mailpit.container")); err == nil {
		t.Error("the refused ensure installed a mailpit unit")
	}
}

// A stopped VM answers no image, so it must boot before the image check, or a
// cached image reads as missing and the pull fails.
func TestStartServiceWakesTheMachineBeforeCheckingItsImage(t *testing.T) {
	withServiceHome(t)
	stubLifecycle(t)
	writeDepQuadlet(t, "lerd-mailpit")
	var order []string
	prevWake := podman.MachineWake
	podman.MachineWake = func(unit string) (func(), error) {
		order = append(order, "wake:"+unit)
		return func() {}, nil
	}
	t.Cleanup(func() { podman.MachineWake = prevWake })
	imageExistsFn = func(string) bool { order = append(order, "image"); return true }

	if err := StartService("mailpit"); err != nil {
		t.Fatalf("StartService: %v", err)
	}
	if len(order) < 2 || order[0] != "wake:lerd-mailpit" || order[1] != "image" {
		t.Errorf("order = %v, want the VM woken before the image check", order)
	}
}

// The CLI, MCP and dashboard check a service's image before StartService, so
// the wake (and the refusal for a never-installed one) must come first there.
func TestWakeForStartRefusesFirstAndWakesAnInstalledService(t *testing.T) {
	withServiceHome(t)
	stubLifecycle(t)
	parkMachine(t)
	var woke []string
	prevWake := podman.MachineWake
	podman.MachineWake = func(unit string) (func(), error) {
		woke = append(woke, unit)
		return func() {}, nil
	}
	t.Cleanup(func() { podman.MachineWake = prevWake })

	_, err := ActionDownload("mailpit", "start", "")
	wantAutoStopHint(t, err)
	if len(woke) != 0 {
		t.Fatalf("woke %v for a service the store refuses", woke)
	}

	writeDepQuadlet(t, "lerd-mailpit")
	release, err := WakeForStart("mailpit")
	if err != nil {
		t.Fatalf("WakeForStart of an installed service: %v", err)
	}
	release()
	if len(woke) != 1 || woke[0] != "lerd-mailpit" {
		t.Errorf("woke = %v, want lerd-mailpit", woke)
	}
}
