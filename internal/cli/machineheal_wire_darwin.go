//go:build darwin

package cli

import (
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/geodro/lerd/internal/config"
	"github.com/geodro/lerd/internal/podman"
)

// Wire the MCP/exec hot-path self-heal to the same machine restart the service
// start pass uses. On a post-sleep stall, podman.EnsureMachineResponsive calls
// this to stop+restart the VM and wait for its API socket, then retries once.
func init() {
	podman.MachineHeal = restartPodmanMachineForHeal
	// A VM stopped by choice is not healed, the next container start boots it.
	podman.MachineParked = machineStoppedByChoice
	podman.MachineWake = wakeStoppedMachine
	podman.MachineAsleep = machineAsleep
	podman.HostPathShared = machineSharesPath
}

// machineSharesPath reports whether the VM sees a path. A link counts only when
// both it and its target are shared, since the VM follows it on its own side.
func machineSharesPath(path string) bool {
	return pathUnderAll(machineRoots(), filepath.Clean(path), config.CanonicalPath(path))
}

// machineRoots are fixed when the VM is created, so they are asked for once.
var machineRoots = sync.OnceValue(func() []string {
	if roots, ok := machineMountSources(selectedMachineName()); ok {
		return roots
	}
	return requiredMachineMounts
})

func pathUnderAll(roots []string, paths ...string) bool {
	return !slices.ContainsFunc(paths, func(p string) bool {
		return !slices.ContainsFunc(roots, func(root string) bool { return strings.HasPrefix(p+"/", strings.TrimSuffix(root, "/")+"/") })
	})
}
