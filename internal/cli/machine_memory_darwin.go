//go:build darwin

package cli

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/geodro/lerd/internal/config"
	"github.com/geodro/lerd/internal/podman"
)

// MachineMemoryStatus reports the processes the VM's kernel killed for lack of
// memory since it booted, read from its serial console log on the host, so no
// call reaches the VM. The memory sizes are only looked up when there were kills.
// An error means the check could not run, which must not read as a healthy VM.
func MachineMemoryStatus() (MachineMemory, error) {
	name, err := selectedMachine()
	if err != nil {
		return MachineMemory{}, fmt.Errorf("listing Podman Machines: %w", err)
	}
	if name == "" {
		return MachineMemory{}, nil
	}
	b, err := os.ReadFile(machineConsoleLog(name))
	if err != nil {
		return MachineMemory{}, fmt.Errorf("reading the VM's console log: %w", err)
	}
	st := MachineMemory{Kills: podman.ParseOOMKills(string(b))}
	if len(st.Kills) == 0 {
		return st, nil
	}
	out, err := machineQuery("machine", "inspect", "--format", "{{.Resources.Memory}}", name)
	if err != nil {
		return st, nil
	}
	st.CurrentMiB, _ = strconv.ParseInt(strings.TrimSpace(string(out)), 10, 64)
	st.SuggestedMiB = raisedVMMemoryMiB(st.CurrentMiB, hostMemoryGiB())
	return st, nil
}

// MachineSizeStatus reads the VM's memory for the dashboard slider. It asks
// podman, so unlike MachineMemoryStatus it is read on demand, not polled.
func MachineSizeStatus() (MachineSize, error) {
	name, err := selectedMachine()
	if err != nil {
		return MachineSize{}, fmt.Errorf("listing Podman Machines: %w", err)
	}
	if name == "" {
		return MachineSize{}, nil
	}
	out, err := machineQuery("machine", "inspect", "--format", "{{.Resources.Memory}}", name)
	if err != nil {
		return MachineSize{}, fmt.Errorf("reading the VM's memory: %w", err)
	}
	current, err := strconv.ParseInt(strings.TrimSpace(string(out)), 10, 64)
	if err != nil || current <= 0 {
		return MachineSize{}, fmt.Errorf("unreadable VM memory %q", strings.TrimSpace(string(out)))
	}
	cfg, _ := config.LoadGlobal()
	execMode := cfg != nil && cfg.WorkerExecMode() != config.WorkerExecModeContainer
	return machineSizeFor(current, hostMemoryGiB(), execMode), nil
}

// machineConsoleLog is where podman keeps the VM's serial console, in the
// per-user temp dir. launchd jobs do not always carry TMPDIR, hence getconf.
func machineConsoleLog(name string) string {
	dir := os.Getenv("TMPDIR")
	if dir == "" {
		out, _ := exec.Command("getconf", "DARWIN_USER_TEMP_DIR").Output()
		dir = strings.TrimSpace(string(out))
	}
	return filepath.Join(dir, "podman", name+".log")
}

// ResizeMachineMemory restarts the VM with mib of memory, then runs the normal
// start so every container comes back with its port forwards.
func ResizeMachineMemory(mib int64, emit func(StartEvent), skip ...string) error {
	name := selectedMachineName()
	if name == "" {
		return fmt.Errorf("no Podman Machine found; run `lerd start` to create one")
	}
	if ceiling := int64(hostMemoryGiB()) * 1024 / 2; mib < minVMMemoryMiB || mib > ceiling {
		return fmt.Errorf("%d MB is outside %d to %d MB, half of this Mac's memory", mib, minVMMemoryMiB, ceiling)
	}
	release, err := podman.LockLifecycle()
	if err != nil {
		return fmt.Errorf("lifecycle lock: %w", err)
	}
	if emit != nil {
		emit(StartEvent{Phase: "step", Step: "machine"})
	}
	setErr := stopMachineAndWait(name, 2*time.Minute)
	if setErr == nil {
		if err := runMachineStreaming(machineQueryTimeout, "machine", "set", "--memory", strconv.FormatInt(mib, 10), name); err != nil {
			setErr = fmt.Errorf("podman machine set --memory: %w", err)
		}
	}
	if setErr == nil {
		setErr = config.UpdateGlobal(func(cfg *config.GlobalConfig) { cfg.MachineMemoryMiB = mib })
	}
	release()
	// Start even when the set failed: the VM is already down, and leaving it
	// there takes every site with it.
	startErr := RunStart(emit, skip...)
	if setErr != nil {
		return errors.Join(setErr, startErr)
	}
	return startErr
}
