package cli

import "testing"

// Linux only: on macOS these reach the real Podman Machine and LaunchAgents.
func TestEnsurePodmanMachineRunning_linux(t *testing.T) {
	_ = ensurePodmanMachineRunning()
}

func TestMigrateExecWorkerPlists_linux(t *testing.T) {
	migrateExecWorkerPlists()
}
