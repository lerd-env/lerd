package services

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/geodro/lerd/internal/config"
	"github.com/geodro/lerd/internal/runner"
)

func runnerUnitPath(name string) string {
	return filepath.Join(config.RunnerUnitDir(), name+".service")
}

// RunnerCommand resolves a runner unit to what the watcher runs: its command,
// the log the unit's plist used to write, and its Restart= policy.
func RunnerCommand(name string) (runner.Command, error) {
	content, err := os.ReadFile(runnerUnitPath(name))
	if err != nil {
		return runner.Command{}, fmt.Errorf("runner unit %s: %w", name, err)
	}
	return runnerCommand(name, string(content))
}

func runnerCommand(name, content string) (runner.Command, error) {
	argv, _, err := parseServiceUnit(name, content)
	if err != nil {
		return runner.Command{}, err
	}
	var restart string
	if v := parseSection(content, "Service")["Restart"]; len(v) > 0 {
		restart = v[0]
	}
	policy, err := runner.ParseRestart(restart)
	if err != nil {
		return runner.Command{}, fmt.Errorf("runner unit %s: %w", name, err)
	}
	return runner.Command{Argv: argv, Log: filepath.Join(lerdLogsDir(), name+".log"), Restart: policy}, nil
}

// runnerAsk and runnerStatus reach the watcher's runner, vars so tests can
// stand in for the socket.
var (
	runnerAsk    = func(verb, name string) error { return runner.Ask(config.RunnerSocketPath(), verb, name) }
	runnerStatus = func() (map[string]int, error) { return runner.Status(config.RunnerSocketPath()) }
)

// IsRunnerUnit reports whether name is supervised by the runner rather than
// launchd. The unit file is the route, so no caller has to know which.
func IsRunnerUnit(name string) bool {
	_, err := os.Stat(runnerUnitPath(name))
	return err == nil
}

// WriteRunnerUnit hands a worker to the watcher's runner. A launchd job left
// from before is booted out and its plist deleted, or both would run it.
func WriteRunnerUnit(name, content string) error {
	if _, err := runnerCommand(name, content); err != nil {
		return err
	}
	if err := os.MkdirAll(config.RunnerUnitDir(), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(runnerUnitPath(name), []byte(content), 0o644); err != nil {
		return err
	}
	if _, err := os.Stat(plistPath(name)); err == nil {
		bootout(name, uidDomain(), plistLabel(name)) //nolint:errcheck
		return removePlist(name)
	}
	return nil
}

// retireRunnerUnit stops and forgets a runner unit when name is going back to
// launchd, so the leftover file can't keep winning the route.
func retireRunnerUnit(name string) error {
	if !IsRunnerUnit(name) {
		return nil
	}
	if err := runnerAsk("stop", name); err != nil && !errors.Is(err, runner.ErrNoRunner) {
		return err
	}
	return os.Remove(runnerUnitPath(name))
}

// runnerUnitStatus maps the runner's view onto systemd's states: running is
// active, started but between restarts is failed, not started is inactive.
func runnerUnitStatus(name string) string {
	pids, _ := runnerStatus()
	return runnerState(pids, name)
}

func runnerState(pids map[string]int, name string) string {
	pid, started := pids[name]
	switch {
	case pid > 0:
		return "active"
	case started:
		return "failed"
	}
	return "inactive"
}

func runnerUnitNames(nameGlob string) []string {
	matches, _ := filepath.Glob(filepath.Join(config.RunnerUnitDir(), nameGlob+".service"))
	names := make([]string, 0, len(matches))
	for _, m := range matches {
		names = append(names, strings.TrimSuffix(filepath.Base(m), ".service"))
	}
	return names
}
