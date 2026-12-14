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

// ProvidedEnvDir is NativeProvidedEnvDir under the native runtime. Otherwise it
// is empty: the files live in the Podman Machine's tmpfs, written over ssh.
func ProvidedEnvDir() string {
	if cfg, err := LoadGlobal(); err == nil && cfg.PHPRuntimeMode() == PHPRuntimeNative {
		return NativeProvidedEnvDir()
	}
	return ""
}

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
