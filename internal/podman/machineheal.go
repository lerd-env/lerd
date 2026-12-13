package podman

import (
	"context"
	"fmt"
	"sync"
	"time"
)

// MachineHeal recovers a stalled Podman Machine (macOS post-sleep: VM+gvproxy
// suspended, so podman calls block forever). Wired by the darwin CLI; nil on
// Linux and in tests, where there is no machine VM to restart.
var MachineHeal func()

// MachineParked reports that the user lets the VM stay stopped because nothing
// needs it, so a stall probe must not boot it. Wired by the darwin CLI.
var MachineParked func() bool

// MachineAsleep reports that auto-stop has the VM stopped right now, so its
// image store cannot be read without booting it. Wired by the darwin CLI.
var MachineAsleep func() bool

// MachineWake boots a VM the user let stop, before a container start needs it,
// and holds off parking until release, called once the container runs. Wired by
// the darwin CLI; nil on Linux and in tests.
var MachineWake func(unit string) (release func(), err error)

// machineProbeTimeout bounds the "is the VM responsive" probe. A healthy machine
// answers `podman ps -q` in well under a second, so this only fires on a stall.
const machineProbeTimeout = 10 * time.Second

// healCooldown suppresses repeated stop/start cycles when the machine is
// genuinely dead, so a burst of MCP calls does not stop-start it in a loop.
const healCooldown = 2 * time.Minute

var (
	healMu     sync.Mutex
	lastHealAt time.Time
)

// EnsureMachineResponsive probes the VM before a caller shells into it (the FPM
// start path and the DNS watcher). On a stall it heals once (cooldown-guarded)
// and re-probes, turning a post-sleep freeze into a retry or a fast error.
func EnsureMachineResponsive() error {
	if MachineHeal == nil {
		return nil // no machine VM to stall or heal (Linux, tests): skip the probe
	}
	if MachineParked != nil && MachineParked() {
		return nil
	}
	// A start or stop owns the machine and keeps podman busy enough to fail the
	// probe; healing then restarts the VM under it and kills its containers.
	if LifecycleInFlight() {
		return nil
	}
	if machineResponds() {
		return nil
	}
	// The probe can take machineProbeTimeout, long enough for a start to take
	// the machine meanwhile; holding the lock through the heal closes that gap.
	release, ok, err := TryLockLifecycle()
	if err != nil {
		return fmt.Errorf("lifecycle lock: %w", err)
	}
	if !ok {
		return nil
	}
	defer release()
	if !healOnceWithinCooldown() {
		return fmt.Errorf("podman machine is not responding (try: lerd start)")
	}
	if machineResponds() {
		return nil
	}
	return fmt.Errorf("podman machine did not recover after a restart (try: lerd machine reset)")
}

// healOnceWithinCooldown runs MachineHeal unless one ran within healCooldown,
// returning whether a heal actually ran. Guards against stop-start loops when
// the machine stays dead across successive calls.
func healOnceWithinCooldown() bool {
	healMu.Lock()
	if !lastHealAt.IsZero() && time.Since(lastHealAt) < healCooldown {
		healMu.Unlock()
		return false
	}
	lastHealAt = time.Now()
	healMu.Unlock()
	MachineHeal()
	return true
}

// machineResponds reports whether `podman ps -q` returns within the probe
// timeout. Any failure (deadline, dead socket, missing machine) counts as
// unresponsive, which is exactly when a heal is warranted.
func machineResponds() bool {
	ctx, cancel := context.WithTimeout(context.Background(), machineProbeTimeout)
	defer cancel()
	return CmdContext(ctx, "ps", "-q").Run() == nil
}
