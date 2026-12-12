package services

import (
	"errors"
	"fmt"
	"github.com/geodro/lerd/internal/podman"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/geodro/lerd/internal/config"
	"github.com/geodro/lerd/internal/runner"
)

func runnerUnitPath(name string) string {
	return filepath.Join(config.RunnerUnitDir(), name+".service")
}

// ErrNoSupervisor is a stop answered by no lerd-supervisor, so nothing of
// its runs: after lerd quit, a unit's process is already stopped.
var ErrNoSupervisor = runner.ErrNoRunner

// RunnerProcessRunning reports whether a runner unit's recorded process still
// runs, as one a restarting supervisor left for the next to adopt does.
func RunnerProcessRunning(name string) bool {
	return runner.Running(config.RunnerStateDir(), name)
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
	var env []string
	for _, e := range parseSection(content, "Service")["Environment"] {
		env = append(env, unquoteSystemdValue(e))
	}
	c := runner.Command{Argv: argv, Env: env, Log: filepath.Join(lerdLogsDir(), name+".log"), Restart: policy, Daemon: daemonUnits[name]}
	if name == podman.WatcherUnit {
		c.StopTimeout = time.Duration(watcherExitTimeout) * time.Second
	}
	return c, nil
}

// runnerAsk and runnerStatus reach the watcher's runner, vars so tests can
// stand in for the socket.
var (
	runnerAsk    = func(verb, name string) error { return runner.Ask(config.RunnerSocketPath(), verb, name) }
	runnerStatus = func() (map[string]int, error) { return runner.Status(config.RunnerSocketPath()) }
)

// startSupervisorFn and runnerWaitTick are seams for tests.
var (
	startSupervisorFn = func() error { return Mgr.Start(SupervisorUnit) }
	runnerWaitTick    = 200 * time.Millisecond
)

var supervisorStartMu sync.Mutex

// bringUpSupervisor starts lerd-supervisor once for callers that found it down
// together (lerd start's parallel units): a second start would replace it.
func bringUpSupervisor() error {
	supervisorStartMu.Lock()
	defer supervisorStartMu.Unlock()
	if _, err := runnerStatus(); err == nil {
		return nil
	}
	if err := startSupervisorFn(); err != nil {
		return err
	}
	// launchd returns before the socket answers; hold the lock until it does,
	// or a caller arriving in between starts the supervisor a second time.
	for waited := time.Duration(0); waited < 10*time.Second; waited += runnerWaitTick {
		if _, err := runnerStatus(); err == nil {
			return nil
		}
		time.Sleep(runnerWaitTick)
	}
	return fmt.Errorf("%s did not answer on its socket", SupervisorUnit)
}

// runnerStart asks the supervisor to start name, bringing lerd-supervisor up
// first when it isn't running: lerd start reaches native PHP before it.
func runnerStart(name string) error {
	podman.MarkManagedWatcherStop(name)
	err := runnerAsk("start", name)
	if !errors.Is(err, runner.ErrNoRunner) {
		return err
	}
	if err := bringUpSupervisor(); err != nil {
		return fmt.Errorf("starting %s for %s: %w", SupervisorUnit, name, err)
	}
	return runnerAsk("start", name)
}

// A disabled marker beside a runner unit keeps it from starting at a
// supervisor boot, as launchd's disable kept a job from loading at login.
func runnerDisabledPath(name string) string {
	return filepath.Join(config.RunnerUnitDir(), name+".disabled")
}

// IsRunnerUnitDisabled reports whether name was disabled, so its unit stays
// down at boot until it is enabled again.
func IsRunnerUnitDisabled(name string) bool {
	_, err := os.Stat(runnerDisabledPath(name))
	return err == nil
}

func setRunnerUnitDisabled(name string, disabled bool) error {
	if !disabled {
		if err := os.Remove(runnerDisabledPath(name)); err != nil && !os.IsNotExist(err) {
			return err
		}
		return nil
	}
	return os.WriteFile(runnerDisabledPath(name), nil, 0o644)
}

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
	return retirePlist(name)
}

// writeSupervisedUnit hands a service unit that is not one of lerd's daemons to
// lerd-supervisor, dropping a container unit of the same name (host nginx
// replaces the nginx container), and reports whether it changed.
func writeSupervisedUnit(name, content string) (bool, error) {
	if err := os.Remove(containerUnitPath(name)); err != nil && !os.IsNotExist(err) {
		return false, err
	}
	if b, err := os.ReadFile(runnerUnitPath(name)); err == nil && string(b) == content {
		return false, nil
	}
	return true, WriteRunnerUnit(name, content)
}

// runnerStop asks the supervisor to stop name, marking the watcher's stop as
// lerd's own so it doesn't run the logout teardown.
func runnerStop(name string) error {
	podman.MarkManagedWatcherStop(name)
	return runnerAsk("stop", name)
}

// runnerUnitContent is the unit that runs argv under restart.
func runnerUnitContent(argv []string, restart string) string {
	quoted := make([]string, len(argv))
	for i, a := range argv {
		quoted[i] = podman.ShellQuote(a)
	}
	return "[Service]\nRestart=" + restart + "\nExecStart=" + strings.Join(quoted, " ") + "\n"
}

// WriteRunnerArgv writes a runner unit that keeps argv running, for a caller
// with no unit text of its own, reporting whether the unit changed.
func WriteRunnerArgv(name string, argv []string) (bool, error) {
	content := runnerUnitContent(argv, "always")
	if b, err := os.ReadFile(runnerUnitPath(name)); err == nil && string(b) == content {
		return false, nil
	}
	return true, WriteRunnerUnit(name, content)
}

// retireRunnerUnit stops and forgets a runner unit when name is going back to
// launchd, so the leftover file can't keep winning the route.
func retireRunnerUnit(name string) error {
	if !IsRunnerUnit(name) {
		return nil
	}
	if err := runnerStop(name); err != nil && !errors.Is(err, runner.ErrNoRunner) {
		return err
	}
	if err := setRunnerUnitDisabled(name, false); err != nil {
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

// launchdUnits are the only units left as launchd jobs on macOS: the supervisor,
// which runs every other unit, lerd's daemons included.
var launchdUnits = map[string]bool{SupervisorUnit: true}

// daemonUnits are lerd's own processes; see runner.Command.Daemon.
var daemonUnits = map[string]bool{
	"lerd-ui": true, podman.WatcherUnit: true, "lerd-tray": true,
	"lerd-autostart": true, "lerd-dns": true, "lerd-dns-forwarder": true,
}

// MigrateLaunchdJobs moves every job an older lerd left in launchd, bar its own
// daemons, off it: a detached podman run to a container unit, anything else to
// a runner unit, each keeping its argv and restart policy.
func MigrateLaunchdJobs() {
	matches, _ := filepath.Glob(filepath.Join(launchAgentsDir(), "lerd-*.plist"))
	for _, p := range matches {
		name := strings.TrimSuffix(filepath.Base(p), ".plist")
		if launchdUnits[name] {
			continue
		}
		args, err := plistArgs(p)
		if err != nil || len(args) == 0 {
			continue
		}
		if isDetachedPodmanRun(args) {
			err = writeContainerArgs(name, args)
			if err == nil {
				err = retirePlist(name)
			}
		} else {
			data, _ := os.ReadFile(p)
			content := runnerUnitContent(args, plistRestart(string(data)))
			for _, e := range plistEnv(string(data)) {
				// unquoteSystemdValue undoes only \", so nothing else is escaped.
				content += "Environment=\"" + strings.ReplaceAll(e, `"`, `\"`) + "\"\n"
			}
			err = WriteRunnerUnit(name, content)
		}
		if err != nil {
			fmt.Printf("[WARN] moving %s off launchd: %v\n", name, err)
		}
	}
}

// plistEnv reads back a plist's EnvironmentVariables as KEY=value pairs.
func plistEnv(plist string) []string {
	i := strings.Index(plist, "<key>EnvironmentVariables</key>")
	if i < 0 {
		return nil
	}
	block := plist[i:]
	if j := strings.Index(block, "</dict>"); j >= 0 {
		block = block[:j]
	}
	var env []string
	for _, m := range plistEnvRe.FindAllStringSubmatch(block, -1) {
		env = append(env, xmlUnescStr(m[1])+"="+xmlUnescStr(m[2]))
	}
	return env
}

var plistEnvRe = regexp.MustCompile(`<key>([^<]+)</key>\s*<string>([^<]*)</string>`)

// plistRestart reads back the Restart= policy buildPlist turned into KeepAlive.
func plistRestart(plist string) string {
	switch {
	case strings.Contains(plist, "<key>SuccessfulExit</key>"):
		return "on-failure"
	case strings.Contains(plist, "<key>KeepAlive</key>\n\t<true/>"):
		return "always"
	}
	return "no"
}

// RestartSupervisor moves lerd-supervisor onto the binary just installed and
// waits for the new process to answer. The reload runs in the background, and a
// unit started before it finishes reloads the job a second time, which unloads it.
func RestartSupervisor() error {
	target := uidDomain() + "/" + plistLabel(SupervisorUnit)
	old := supervisorPID(target)
	if err := Mgr.Restart(SupervisorUnit); err != nil {
		return err
	}
	for waited := time.Duration(0); waited < 15*time.Second; waited += runnerWaitTick {
		_, err := runnerStatus()
		if pid := supervisorPID(target); err == nil && pid != 0 && pid != old {
			return nil
		}
		time.Sleep(runnerWaitTick)
	}
	return fmt.Errorf("%s did not come back after its restart", SupervisorUnit)
}

func supervisorPID(target string) int {
	out, err := launchctl("print", target)
	if err != nil {
		return 0
	}
	return parseLaunchdPID(string(out))
}

// parseLaunchdPID reads the job's process id from `launchctl print`, 0 with none.
func parseLaunchdPID(out string) int {
	for _, line := range strings.Split(out, "\n") {
		if v, ok := strings.CutPrefix(strings.TrimSpace(line), "pid = "); ok {
			n, _ := strconv.Atoi(v)
			return n
		}
	}
	return 0
}
