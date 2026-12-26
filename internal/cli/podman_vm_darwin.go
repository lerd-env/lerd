//go:build darwin

package cli

import (
	"errors"
	"fmt"
	"strings"

	"github.com/geodro/lerd/internal/config"
	"github.com/geodro/lerd/internal/podman"
)

// PodmanVMDiskBytes is the disk the Podman Machine still holds on the Mac while
// services run on Apple's runtime, 0 when there is none or Podman is in use.
func PodmanVMDiskBytes() int64 {
	if !config.AppleContainers() {
		return 0
	}
	name := selectedMachineName()
	if name == "" {
		return 0
	}
	n, err := machineImageBytes(name)
	if err != nil {
		return 0
	}
	return n
}

// RemovePodmanVM deletes the Podman Machine and its disk while every service
// runs on Apple's runtime. Data lives on the Mac and survives; switching back
// to podman creates a fresh machine.
func RemovePodmanVM() error {
	if !config.AppleContainers() {
		return errors.New("services run on podman, which needs its machine")
	}
	return removeLerdsMachine()
}

// removeLerdsMachine deletes the Podman Machine and its disk, refusing one that
// holds anything lerd did not create.
func removeLerdsMachine() error {
	name := selectedMachineName()
	if name == "" {
		return nil
	}
	// Removing the machine deletes everything in it, so it must hold only lerd's.
	// Started as it is: ensurePodmanMachineRunning may recreate one to repair it.
	started, err := startMachineAsIs(name)
	if err != nil {
		return fmt.Errorf("starting the Podman Machine to check what it holds: %w", err)
	}
	if started {
		waitForMachineReady()
	}
	if err := holdsOnlyLerds(podman.Run); err != nil {
		if started {
			_ = podman.Cmd("machine", "stop", name).Run()
		}
		return err
	}
	_ = podman.Cmd("machine", "stop", name).Run()
	if out, err := podman.Cmd("machine", "rm", "-f", name).CombinedOutput(); err != nil {
		return fmt.Errorf("podman machine rm %s: %v: %s", name, err, out)
	}
	rememberMachine("")
	return nil
}

// startMachineAsIs boots a stopped machine without changing it, and reports
// whether it had to.
func startMachineAsIs(name string) (started bool, err error) {
	state, err := machineQuery("machine", "inspect", "--format", "{{.State}}", name)
	if err != nil || strings.TrimSpace(string(state)) == "running" {
		return false, err
	}
	return true, runMachineStreaming(machineStartTimeout, "machine", "start", name)
}

// notLerds names the containers and volumes lerd did not create, all of which
// carry its lerd- prefix.
func notLerds(containers, volumes []string) []string {
	var out []string
	for _, c := range containers {
		if !strings.HasPrefix(c, "lerd-") {
			out = append(out, "container "+c)
		}
	}
	for _, v := range volumes {
		if !strings.HasPrefix(v, "lerd-") {
			out = append(out, "volume "+v)
		}
	}
	return out
}

// holdsOnlyLerds refuses when the machine has containers or volumes lerd did not
// create. A failed listing proves nothing about what is there, so it refuses too.
func holdsOnlyLerds(run func(...string) (string, error)) error {
	containers, err := run("ps", "-a", "--format", "{{.Names}}")
	if err != nil {
		return fmt.Errorf("listing the Podman Machine's containers: %w", err)
	}
	volumes, err := run("volume", "ls", "--format", "{{.Name}}")
	if err != nil {
		return fmt.Errorf("listing the Podman Machine's volumes: %w", err)
	}
	unused, err := run("volume", "ls", "--filter", "dangling=true", "--format", "{{.Name}} {{.Anonymous}}")
	if err != nil {
		return fmt.Errorf("listing the Podman Machine's unused volumes: %w", err)
	}
	if others := notLerds(strings.Fields(containers), withoutUnusedAnonymous(strings.Fields(volumes), unused)); len(others) > 0 {
		return fmt.Errorf("the Podman Machine also holds %s, which lerd did not create: remove them first or keep the VM", strings.Join(others, ", "))
	}
	return nil
}

// withoutUnusedAnonymous drops anonymous volumes no container uses: an image's
// VOLUME leaves them behind, and nothing can reach their data any more.
func withoutUnusedAnonymous(volumes []string, unused string) []string {
	skip := map[string]bool{}
	for _, line := range strings.Split(unused, "\n") {
		if f := strings.Fields(line); len(f) == 2 && f[1] == "true" {
			skip[f[0]] = true
		}
	}
	var out []string
	for _, v := range volumes {
		if !skip[v] {
			out = append(out, v)
		}
	}
	return out
}
