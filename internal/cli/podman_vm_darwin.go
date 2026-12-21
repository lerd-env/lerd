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
	name := selectedMachineName()
	if name == "" {
		return nil
	}
	// Removing the machine deletes everything in it, so it must hold only lerd's.
	if err := ensurePodmanMachineRunning(); err != nil {
		return fmt.Errorf("starting the Podman Machine to check what it holds: %w", err)
	}
	containers, _ := podman.Run("ps", "-a", "--format", "{{.Names}}")
	volumes, _ := podman.Run("volume", "ls", "--format", "{{.Name}}")
	if others := notLerds(strings.Fields(containers), strings.Fields(volumes)); len(others) > 0 {
		return fmt.Errorf("the Podman Machine also holds %s, which lerd did not create: remove them first or keep the VM", strings.Join(others, ", "))
	}
	_ = podman.Cmd("machine", "stop", name).Run()
	if out, err := podman.Cmd("machine", "rm", "-f", name).CombinedOutput(); err != nil {
		return fmt.Errorf("podman machine rm %s: %v: %s", name, err, out)
	}
	return nil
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
