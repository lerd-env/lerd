package services

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/geodro/lerd/internal/config"
)

func runnerUnitPath(name string) string {
	return filepath.Join(config.RunnerUnitDir(), name+".service")
}

// RunnerCommand resolves a runner unit to the command the watcher runs and the
// log file it writes, the same one the unit's plist used to log to.
func RunnerCommand(name string) (argv []string, logPath string, err error) {
	content, err := os.ReadFile(runnerUnitPath(name))
	if err != nil {
		return nil, "", fmt.Errorf("runner unit %s: %w", name, err)
	}
	argv, _, err = parseServiceUnit(name, string(content))
	if err != nil {
		return nil, "", err
	}
	return argv, filepath.Join(lerdLogsDir(), name+".log"), nil
}
