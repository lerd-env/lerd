//go:build darwin

package cli

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/geodro/lerd/internal/config"
	"github.com/geodro/lerd/internal/dns"
	"github.com/geodro/lerd/internal/feedback"
	"github.com/geodro/lerd/internal/podman"
)

// Seams so park and wake never reach the real Podman Machine from a test.
var (
	machineStateFn      = selectedMachineState
	runningContainersFn = func() (string, error) { return podman.Run("ps", "--format", "{{.Names}}") }
	stopMachineFn       = func(name string) error { return stopMachineAndWait(name, 2*time.Minute) }
	bootMachineFn       = func() error {
		if err := ensurePodmanMachineRunning(); err != nil {
			return err
		}
		recordMachineLastUp()
		return nil
	}
	// A start that parked the VM skipped the network, gone after a machine reset.
	ensureLerdNetworkFn = func() error {
		err := podman.EnsureNetwork("lerd", dns.ReadContainerDNS())
		if errors.Is(err, podman.ErrNetworkNeedsMigration) {
			return nil // it exists; lerd start warns about the schema
		}
		return err
	}
	wakeMu sync.Mutex
)

// pickMachineState reads `machine list` lines of name and running, preferring
// the default machine the way ensurePodmanMachineRunning does.
func pickMachineState(list string) (name string, running bool) {
	for _, line := range strings.Split(strings.TrimSpace(list), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		n, up := strings.TrimSuffix(fields[0], "*"), fields[1] == "true"
		if strings.HasSuffix(fields[0], "*") {
			return n, up
		}
		if name == "" {
			name, running = n, up
		}
	}
	return name, running
}

func selectedMachineState() (string, bool) {
	out, err := machineQuery("machine", "list", "--format", "{{.Name}}\t{{.Running}}")
	if err != nil {
		return "", false
	}
	return pickMachineState(string(out))
}

// lockMachinePark is shared by container starts across processes and taken
// alone by parking, so the VM is never stopped between a start's wake and its run.
// A lock that cannot be taken is skipped rather than blocking the start.
func lockMachinePark(how int) (release func()) {
	if err := os.MkdirAll(config.RunDir(), 0o755); err != nil {
		return func() {}
	}
	f, err := os.OpenFile(filepath.Join(config.RunDir(), "machine-park.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return func() {}
	}
	if err := syscall.Flock(int(f.Fd()), how); err != nil {
		_ = f.Close()
		return func() {}
	}
	return func() {
		_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
		_ = f.Close()
	}
}

// parkMachine stops the VM when it runs no container at all, lerd's or one of
// the user's own, which keeps it up.
func parkMachine() {
	defer lockMachinePark(syscall.LOCK_EX)()
	name, running := machineStateFn()
	if name == "" || !running {
		return
	}
	out, err := runningContainersFn()
	if err != nil {
		feedback.Warn("could not list the Podman Machine's containers, leaving it running: %v", err)
		return
	}
	if names := strings.Fields(out); len(names) > 0 {
		feedback.Note("The Podman Machine still runs " + strings.Join(names, ", ") + ", so it stays up")
		return
	}
	feedback.Line("Stopping the Podman Machine, no container is installed and unpaused…")
	if err := stopMachineFn(name); err != nil {
		feedback.Warn("%v", err)
	}
}

// machineAsleep is true while auto-stop is on and the VM is not running.
func machineAsleep() bool {
	if cfg, _ := config.LoadGlobal(); cfg == nil || !cfg.MachineAutoStop {
		return false
	}
	_, running := machineStateFn()
	return !running
}

// wakeStoppedMachine boots a VM auto-stop left down, before unit's container
// starts in it, and says so, holding off parking until release. Inert, without
// even a query, when auto-stop is off.
func wakeStoppedMachine(unit string) (release func(), err error) {
	if cfg, _ := config.LoadGlobal(); cfg == nil || !cfg.MachineAutoStop {
		return func() {}, nil
	}
	release = lockMachinePark(syscall.LOCK_SH)
	wakeMu.Lock()
	defer wakeMu.Unlock()
	if _, running := machineStateFn(); running {
		return release, nil
	}
	feedback.Note(fmt.Sprintf("Starting the Podman Machine for %s, auto-stop left it stopped while no container was installed and unpaused", unit))
	if err := bootMachineFn(); err != nil {
		release()
		return nil, err
	}
	if err := ensureLerdNetworkFn(); err != nil {
		release()
		return nil, fmt.Errorf("creating the lerd network after waking the Podman Machine: %w", err)
	}
	return release, nil
}
