package config

import (
	"os"
	"path/filepath"
)

// LaunchAgentsDir returns the directory macOS keeps lerd's launchd units in.
// It follows HOME, which is why isolating only the XDG vars leaves it exposed.
func LaunchAgentsDir() string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return ""
	}
	return filepath.Join(home, "Library", "LaunchAgents")
}

// ProvidedEnvDir is empty on macOS: there is no tmpfs runtime dir to keep
// env_provider secrets off disk, so the feature is off.
func ProvidedEnvDir() string { return "" }

// defaultCARootDir is mkcert's macOS CAROOT.
func defaultCARootDir() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, "Library", "Application Support", "mkcert"), nil
}

// RunnerSocketPath is the unix socket the lerd-watcher's worker runner answers
// on for start, stop and status of the units it supervises.
func RunnerSocketPath() string {
	return filepath.Join(RunDir(), "lerd-runner.sock")
}

// ContainerUnitDir holds the podman run argv of each container lerd starts
// straight through podman rather than as a launchd job.
func ContainerUnitDir() string {
	return filepath.Join(DataDir(), "containers")
}

// RunnerUnitDir holds one unit file per worker the runner supervises; a file
// there is the user's wish for that worker to run.
func RunnerUnitDir() string {
	return filepath.Join(DataDir(), "runner")
}

// RunnerStateDir holds the runner's record of each running worker's pid, read
// back to adopt the workers a crashed watcher left running.
func RunnerStateDir() string {
	return filepath.Join(RunDir(), "runner")
}
