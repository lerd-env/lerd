package cli

import (
	"errors"
	"fmt"
	"runtime"
	"slices"
	"strings"

	"github.com/geodro/lerd/internal/config"
	"github.com/geodro/lerd/internal/dns"
	"github.com/geodro/lerd/internal/feedback"
	"github.com/geodro/lerd/internal/lifecycle"
	"github.com/geodro/lerd/internal/podman"
	"github.com/spf13/cobra"
)

// machineNeeds keeps the units that run as containers, which are what need the
// Podman Machine. lerd-dns always runs on the host, nginx does once moved, and
// a unit on Apple's runtime runs in its own VM.
func machineNeeds(units []string, nginxOnHost bool) []string {
	var out []string
	for _, u := range units {
		if u == "lerd-dns" || (u == podman.WebServerUnit && nginxOnHost) || podman.AppleUnitFn(u) || slices.Contains(out, u) {
			continue
		}
		out = append(out, u)
	}
	return out
}

// machineAutoStopRefusal says why auto-stop cannot apply on this install, or ""
// when it can: there is a VM to stop only on macOS, and only native PHP leaves
// it with nothing to run.
func machineAutoStopRefusal(goos string, native bool) string {
	switch {
	case goos != "darwin":
		return "only macOS runs containers in a Podman Machine VM, Linux runs them without one, so there is no VM to stop"
	case !native:
		return "the container PHP runtime serves every site from the VM, so it can only stay stopped under native PHP (lerd php:runtime native)"
	}
	return ""
}

// machineParked reports whether the VM is meant to stay stopped right now.
func machineParked(on bool, refusal string, needs []string) bool {
	return on && refusal == "" && len(needs) == 0
}

func machineAutoStopSummary(on bool, refusal string, needs []string) string {
	switch {
	case !on:
		return "auto-stop is off: lerd start keeps the Podman Machine running"
	case refusal != "":
		return "auto-stop is on but does nothing here: " + refusal
	case len(needs) > 0:
		return "auto-stop is on, the Podman Machine stays up for these installed, unpaused containers: " + strings.Join(needs, ", ")
	}
	return "auto-stop is on: no container service or site is installed and unpaused, so lerd leaves the Podman Machine stopped"
}

// liveMachineNeeds lists what lerd would run as a container right now.
func liveMachineNeeds() []string {
	units := append(lifecycle.CoreUnits(), lifecycle.InstalledServiceUnits()...)
	units = append(units, lifecycle.InstalledCustomContainerUnits()...)
	return machineNeeds(units, config.NginxOnHost())
}

func liveMachineAutoStop(cfg *config.GlobalConfig) (on bool, refusal string) {
	native := cfg.PHPRuntimeMode() == config.PHPRuntimeNative
	// Apple's runtime replaces the Podman Machine, so it stops whenever idle there.
	on = cfg != nil && (cfg.MachineAutoStop || cfg.ContainerRuntimeMode() == config.ContainerRuntimeApple)
	return on, machineAutoStopRefusal(runtime.GOOS, native)
}

// machineStoppedByChoice reports that the user lets the VM stay stopped and
// nothing lerd runs needs it, so its being down is not a failure.
func machineStoppedByChoice() bool {
	cfg, _ := config.LoadGlobal()
	on, refusal := liveMachineAutoStop(cfg)
	if !on || refusal != "" {
		return false
	}
	return len(liveMachineNeeds()) == 0
}

// machineParkedFn is machineStoppedByChoice behind a seam for tests.
var machineParkedFn = machineStoppedByChoice

// MachineStoppedByChoice reports the state lerd status shows as stopped by
// choice, for the dashboard to close what would need the VM. On Apple's
// runtime services never need it, so nothing is closed.
func MachineStoppedByChoice() bool { return machineParkedFn() && !servicesOnAppleFn() }

// refuseContainerRuntimeWhileParked keeps a switch to container PHP from
// needing a VM auto-stop holds down.
func refuseContainerRuntimeWhileParked(mode string) error {
	if mode != config.PHPRuntimeContainer || !machineParkedFn() {
		return nil
	}
	return fmt.Errorf("container PHP runs every site in the Podman Machine, which auto-stop keeps stopped while no container is installed and unpaused; run `lerd machine auto-stop off` first")
}

// SetMachineAutoStop saves the setting, refusing to turn it on where it cannot
// apply, and stops the VM at once when it is on and no container is installed and unpaused.
func SetMachineAutoStop(on bool) error {
	cfg, err := config.LoadGlobal()
	if err != nil {
		return fmt.Errorf("reading config: %w", err)
	}
	if _, refusal := liveMachineAutoStop(cfg); on && refusal != "" {
		return fmt.Errorf("auto-stop is not available here: %s", refusal)
	}
	cfg.MachineAutoStop = on
	if err := config.SaveGlobal(cfg); err != nil {
		return fmt.Errorf("saving config: %w", err)
	}
	if on && len(liveMachineNeeds()) == 0 {
		parkMachine()
	}
	return nil
}

// podmanUnreachableFinding is the doctor's line for a podman that does not
// answer, which is the setting working when the VM is stopped by choice.
func podmanUnreachableFinding(parked bool) (status, msg, hint string) {
	if parked {
		return "info", "Podman Machine stopped by choice, nothing lerd runs needs it (lerd machine auto-stop)", ""
	}
	return "fail", "podman info failed, daemon not running?", podmanDaemonHint()
}

// podmanMissingFinding is the doctor's line for no podman at all, which is fine
// while everything runs on Apple containers.
func podmanMissingFinding(unneeded bool) (status, msg, hint string) {
	if unneeded {
		return "info", "not installed, nothing lerd runs needs it", ""
	}
	return "fail", "not found in PATH", "install podman: https://podman.io/docs/installation"
}

func newMachineAutoStopCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "auto-stop [on|off]",
		Short: "Let the Podman Machine VM stay stopped while no container is installed and unpaused (macOS, native PHP)",
		Long: `Let the Podman Machine VM stay stopped while nothing lerd runs needs it.

Under native PHP the VM only runs containers: services, FrankenPHP and custom
container sites, nginx when it stays in its container, and the FPM containers
of FrankenPHP worktrees. With auto-stop on and none of those installed and
enabled, lerd start leaves the VM stopped, and turning it on stops a VM that
runs no container. Starting anything that needs the VM boots it first, with a
notice. With no argument the command reports the setting and what needs the VM.`,
		Args:      cobra.MaximumNArgs(1),
		ValidArgs: []string{"on", "off"},
		RunE: func(_ *cobra.Command, args []string) error {
			if len(args) == 1 {
				if args[0] != "on" && args[0] != "off" {
					return fmt.Errorf("expected on or off, got %q", args[0])
				}
				if err := SetMachineAutoStop(args[0] == "on"); err != nil {
					return err
				}
			}
			cfg, _ := config.LoadGlobal()
			on, refusal := liveMachineAutoStop(cfg)
			feedback.Begin()
			feedback.Note(machineAutoStopSummary(on, refusal, liveMachineNeeds()))
			return nil
		},
	}
}

// restoredUnitsNeedMachine reports that a start which left the VM down has since
// restored a unit that runs in it, as after a reinstall dropped the unit files.
func restoredUnitsNeedMachine(parked bool) bool {
	return parked && !machineParkedFn()
}

func warnLerdNetwork(err error) {
	switch {
	case err == nil:
	case errors.Is(err, podman.ErrNetworkNeedsMigration):
		fmt.Println("  WARN: lerd network schema doesn't match host IPv6 support; run 'lerd install' to recreate")
	default:
		fmt.Printf("  WARN: ensure lerd network: %v\n", err)
	}
}

// The lerd network and the hosts file probes live in the VM, so a start that
// leaves it stopped skips them; the next start that boots it brings them in step.
func ensureNetworkUnlessParked(parked bool, containerDNS []string) error {
	if parked {
		return nil
	}
	return podman.EnsureNetwork("lerd", containerDNS)
}

func writeContainerHostsUnlessParked(parked bool) error {
	if parked {
		return nil
	}
	return podman.WriteContainerHosts()
}

func ensureNetworkDNSUnlessParked(parked bool) error {
	if parked {
		return nil
	}
	return podman.EnsureNetworkDNS("lerd", dns.ReadContainerDNS())
}
