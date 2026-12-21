//go:build darwin

package cli

import (
	"errors"
	"fmt"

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
	_ = podman.Cmd("machine", "stop", name).Run()
	if out, err := podman.Cmd("machine", "rm", "-f", name).CombinedOutput(); err != nil {
		return fmt.Errorf("podman machine rm %s: %v: %s", name, err, out)
	}
	return nil
}
