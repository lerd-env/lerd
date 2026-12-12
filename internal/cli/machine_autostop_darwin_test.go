//go:build darwin

package cli

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/geodro/lerd/internal/config"
)

func TestPickMachineStatePrefersTheDefault(t *testing.T) {
	name, running := pickMachineState("other\ttrue\npodman-machine-default*\tfalse\n")
	if name != "podman-machine-default" || running {
		t.Errorf("got %q running=%v, want the default machine, stopped", name, running)
	}
	name, running = pickMachineState("only\ttrue\n")
	if name != "only" || !running {
		t.Errorf("got %q running=%v, want the only machine, running", name, running)
	}
	if name, _ := pickMachineState(""); name != "" {
		t.Errorf("got %q, want no machine", name)
	}
}

// fakeMachine replaces every seam park and wake reach for, so no test asks the
// real Podman Machine to stop or start.
func fakeMachine(t *testing.T, running bool, containers string) (stops, boots *int) {
	t.Helper()
	prevState, prevPs, prevStop, prevBoot, prevNet := machineStateFn, runningContainersFn, stopMachineFn, bootMachineFn, ensureLerdNetworkFn
	t.Cleanup(func() {
		machineStateFn, runningContainersFn, stopMachineFn, bootMachineFn, ensureLerdNetworkFn = prevState, prevPs, prevStop, prevBoot, prevNet
	})
	ensureLerdNetworkFn = func() error { return nil }
	stops, boots = new(int), new(int)
	machineStateFn = func() (string, bool) { return "podman-machine-default", running }
	runningContainersFn = func() (string, error) { return containers, nil }
	stopMachineFn = func(string) error { *stops++; return nil }
	bootMachineFn = func() error { *boots++; return nil }
	return stops, boots
}

func TestParkMachineStopsAnIdleVM(t *testing.T) {
	stops, _ := fakeMachine(t, true, "")
	parkMachine()
	if *stops != 1 {
		t.Errorf("stops = %d, want the idle VM stopped once", *stops)
	}
}

// A container lerd does not know about, the user's own, keeps the VM up.
func TestParkMachineLeavesAVMRunningContainers(t *testing.T) {
	stops, _ := fakeMachine(t, true, "my-own-postgres\n")
	parkMachine()
	if *stops != 0 {
		t.Error("parked a VM that still runs a container")
	}
}

func TestParkMachineLeavesAStoppedVMAlone(t *testing.T) {
	stops, _ := fakeMachine(t, false, "")
	parkMachine()
	if *stops != 0 {
		t.Error("stopped a VM that was already stopped")
	}
}

func useMachineAutoStop(t *testing.T, on bool) {
	t.Helper()
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	cfg, err := config.LoadGlobal()
	if err != nil {
		t.Fatal(err)
	}
	cfg.MachineAutoStop = on
	if err := config.SaveGlobal(cfg); err != nil {
		t.Fatal(err)
	}
}

func TestWakeStoppedMachineBootsAParkedVM(t *testing.T) {
	useMachineAutoStop(t, true)
	_, boots := fakeMachine(t, false, "")
	release, err := wakeStoppedMachine("lerd-mysql")
	if err != nil {
		t.Fatal(err)
	}
	release()
	if *boots != 1 {
		t.Errorf("boots = %d, want the VM started once for the container", *boots)
	}
}

func TestWakeStoppedMachineLeavesARunningVM(t *testing.T) {
	useMachineAutoStop(t, true)
	_, boots := fakeMachine(t, true, "")
	release, err := wakeStoppedMachine("lerd-mysql")
	if err != nil {
		t.Fatal(err)
	}
	release()
	if *boots != 0 {
		t.Error("booted a VM that was already running")
	}
}

// With the setting off nothing changes, not even a query of the VM.
func TestWakeStoppedMachineIsInertWhenOff(t *testing.T) {
	useMachineAutoStop(t, false)
	fakeMachine(t, false, "")
	queried := false
	machineStateFn = func() (string, bool) { queried = true; return "x", false }
	release, err := wakeStoppedMachine("lerd-mysql")
	if err != nil {
		t.Fatal(err)
	}
	release()
	if queried {
		t.Error("the VM was queried with auto-stop off")
	}
}

func TestWakeStoppedMachineReportsABootFailure(t *testing.T) {
	useMachineAutoStop(t, true)
	fakeMachine(t, false, "")
	bootMachineFn = func() error { return errors.New("vfkit crashed") }
	if _, err := wakeStoppedMachine("lerd-mysql"); err == nil {
		t.Error("a VM that would not boot was reported as woken")
	}
}

// After a machine reset the parked start never made the lerd network, so the
// wake makes it before the container that needs it starts.
func TestWakeStoppedMachineMakesTheLerdNetwork(t *testing.T) {
	useMachineAutoStop(t, true)
	_, boots := fakeMachine(t, false, "")
	var order []string
	bootMachineFn = func() error { *boots++; order = append(order, "boot"); return nil }
	ensureLerdNetworkFn = func() error { order = append(order, "network"); return nil }
	release, err := wakeStoppedMachine("lerd-mysql")
	if err != nil {
		t.Fatal(err)
	}
	release()
	if strings.Join(order, ",") != "boot,network" {
		t.Errorf("order = %v, want the network made after the boot", order)
	}

	ensureLerdNetworkFn = func() error { return errors.New("netavark failed") }
	if _, err := wakeStoppedMachine("lerd-mysql"); err == nil || !strings.Contains(err.Error(), "netavark failed") {
		t.Errorf("err = %v, want the network failure reported", err)
	}
}

// A start in another process holds parking off from its wake until its
// container runs, so the VM is not stopped under a container about to start.
func TestParkMachineWaitsForAStartBetweenWakeAndRun(t *testing.T) {
	useMachineAutoStop(t, true)
	stops, _ := fakeMachine(t, true, "")
	release, err := wakeStoppedMachine("lerd-mysql")
	if err != nil {
		t.Fatal(err)
	}
	parked := make(chan struct{})
	go func() { parkMachine(); close(parked) }()
	select {
	case <-parked:
		t.Fatal("parking ran while a container start was between its wake and its run")
	case <-time.After(200 * time.Millisecond):
	}
	release()
	<-parked
	if *stops != 1 {
		t.Errorf("stops = %d, want the idle VM parked once the start let go", *stops)
	}
}

// Only a VM auto-stop holds down reads as asleep; a stop with the setting off is not ours.
func TestMachineAsleepOnlyWhileAutoStopHoldsItDown(t *testing.T) {
	useMachineAutoStop(t, true)
	fakeMachine(t, false, "")
	if !machineAsleep() {
		t.Error("a stopped VM with auto-stop on should read as asleep")
	}
	machineStateFn = func() (string, bool) { return "podman-machine-default", true }
	if machineAsleep() {
		t.Error("a running VM read as asleep")
	}
	useMachineAutoStop(t, false)
	machineStateFn = func() (string, bool) { return "podman-machine-default", false }
	if machineAsleep() {
		t.Error("a VM stopped with auto-stop off read as asleep")
	}
}
