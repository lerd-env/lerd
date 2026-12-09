//go:build darwin

package cli

import (
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/geodro/lerd/internal/config"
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

// parkMachine stops the VM when it runs no container at all, lerd's or one of
// the user's own, which keeps it up.
func parkMachine() {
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
	feedback.Line("Stopping the Podman Machine, nothing needs it…")
	if err := stopMachineFn(name); err != nil {
		feedback.Warn("%v", err)
	}
}

// wakeStoppedMachine boots a VM auto-stop left down, before unit's container
// starts in it, and says so. Inert, without even a query, when auto-stop is off.
func wakeStoppedMachine(unit string) error {
	if cfg, _ := config.LoadGlobal(); cfg == nil || !cfg.MachineAutoStop {
		return nil
	}
	wakeMu.Lock()
	defer wakeMu.Unlock()
	if _, running := machineStateFn(); running {
		return nil
	}
	feedback.Note(fmt.Sprintf("Starting the Podman Machine for %s, auto-stop left it stopped while nothing needed it", unit))
	return bootMachineFn()
}
