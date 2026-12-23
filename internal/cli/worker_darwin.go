//go:build darwin

package cli

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/geodro/lerd/internal/config"
	"github.com/geodro/lerd/internal/feedback"
	"github.com/geodro/lerd/internal/nativephp"
	nodeDet "github.com/geodro/lerd/internal/node"
	phpDet "github.com/geodro/lerd/internal/php"
	"github.com/geodro/lerd/internal/podman"
	"github.com/geodro/lerd/internal/services"
)

// defaultMacOSNodeVersion is the version `fnm exec --using=…` falls
// back to when the site has no detectable .nvmrc / package.json engines
// and config.Node.DefaultVersion is unset. Picked to match the Linux
// path's defaultNodeVersion so host workers behave the same across
// platforms by default.
const defaultMacOSNodeVersion = "22"

// writeWorkerUnitFile writes the macOS launch artifacts for a framework
// worker. Three shapes:
//
//   - host: true → a launchd plist whose ExecStart runs a guard script
//     that `cd`s into the site/worktree and `fnm exec --using=<node>`s
//     the command on the host. No podman involvement. Used for Vite +
//     other Node tooling that needs direct host access (HMR, file
//     watchers, etc.).
//   - cfg.WorkerExecMode() == "exec" (default for containerised
//     workers): a service unit whose ExecStart runs a guard script that
//     `podman exec`s into the shared FPM container.
//   - cfg.WorkerExecMode() == "container": one detached container per
//     worker, spawned from the FPM image.
//
// Scheduled workers (Schedule != "") still aren't supported on macOS —
// launchd's StartCalendarInterval would work but the unit translation
// isn't wired through services.Mgr yet.
// requiresUnit is accepted for parity with the Linux writer and ignored:
// launchd has no ordering directive, so the preflight is the only gate here.
func writeWorkerUnitFile(unitName, label, siteName, sitePath, instance, phpVersion, command, restart, schedule, fpmUnit, requiresUnit string, host bool) (bool, error) {
	_ = requiresUnit
	// Generation-boundary guard so every caller is covered (incl. the boot
	// restore path): every value below is a line of the unit, and a cloned
	// repo's .lerd.yaml can set the worker ones.
	if err := refusePluginProcessUnit(unitName); err != nil {
		return false, err
	}
	if err := validateWorkerUnitFields(unitName, map[string]string{
		"command":     command,
		"label":       label,
		"restart":     restart,
		"schedule":    schedule,
		"site name":   siteName,
		"site path":   sitePath,
		"instance":    instance,
		"PHP version": phpVersion,
		"FPM unit":    fpmUnit,
	}); err != nil {
		return false, err
	}
	if schedule != "" {
		feedback.Warn("worker %s has schedule=%q which is not yet supported on macOS — skipping", unitName, schedule)
		return false, nil
	}
	if host {
		return writeWorkerHostUnit(unitName, sitePath, command, restart, "")
	}
	// A native site runs every PHP process on the host, workers included, so its
	// workers take the host path with the native php ahead of BinDir's shim.
	// A worktree worker arrives as "site/worktree"; the runtime is the parent site's.
	parent, _, _ := strings.Cut(siteName, "/")
	if site, err := config.FindSite(parent); err == nil && site != nil && site.IsNative() {
		// The pairs a console run as the instance in this checkout gets, so a
		// worktree's worker names the parent site and the worktree's branch.
		var env []string
		if instance != "" {
			if env, err = phpDet.InstanceEnv(sitePath, instance, "", nil); err != nil {
				return false, fmt.Errorf("worker %s: %w", unitName, err)
			}
		}
		return writeWorkerHostUnit(unitName, sitePath, command, restart, phpVersion, env...)
	}

	cfg, _ := config.LoadGlobal()
	mode := config.WorkerExecModeExec
	if cfg != nil {
		mode = cfg.WorkerExecMode()
	}

	switch mode {
	case config.WorkerExecModeContainer:
		if instance != "" {
			return false, fmt.Errorf("worker %s: the container worker mode cannot hand an instance its values, set worker_exec_mode to exec", unitName)
		}
		return writeWorkerContainerUnit(unitName, siteName, sitePath, phpVersion, command, restart)
	default:
		return writeWorkerExecUnit(unitName, siteName, sitePath, instance, phpVersion, command, restart, fpmUnit)
	}
}

// writeRunnerUnit hands a host or exec-mode worker to the watcher's runner
// instead of launchd, a var so tests can capture the unit.
var writeRunnerUnit = services.WriteRunnerUnit

// writeWorkerHostUnit runs a worker on the host via a guard script in run/workers,
// beside the exec-mode ones so stop cleans both. nativePHPVersion puts a native
// site's php on PATH with lerd's ini files, and env is exported to the command.
func writeWorkerHostUnit(unitName, sitePath, command, restart, nativePHPVersion string, env ...string) (bool, error) {
	workersDir := filepath.Join(config.RunDir(), "workers")
	if err := os.MkdirAll(workersDir, 0755); err != nil {
		return false, fmt.Errorf("creating worker run dir: %w", err)
	}
	scriptPath := filepath.Join(workersDir, unitName+".sh")
	pidFile := filepath.Join(workersDir, unitName+".pid")

	// bun projects rewrite npm/npx/node to bun and run it directly (no manager),
	// with ~/.bun/bin added to PATH; Node projects resolve a version and run
	// under the active manager; host-proxy sites in any other language run the
	// command directly.
	execPrefix := ""
	extraBinDirs := ""
	if bun := bunRunnerFor(sitePath, false); bun != "" {
		command = nodeDet.Bunify(command)
		extraBinDirs = filepath.Dir(bun)
	} else if nodeDet.IsProject(sitePath) {
		nodeVersion := resolveNodeVersionForHostWorker(sitePath)
		if lerdManagesNode() {
			// Pin via the manager only when lerd manages Node (after
			// node:unmanage there is no managed Node to exec into).
			execPrefix = nodeDet.Active().ExecPrefix(nodeVersion)
		} else if dirs := nodeDet.SystemNodeBinDirsFor(nodeDet.ProjectVersion(sitePath)); len(dirs) > 0 {
			// Unmanaged Node runs directly, but launchd never sees the login
			// PATH, so bake in where node/npm actually live — issue #1143.
			// No pin means the user's own default, as `lerd npm` uses (#3144).
			extraBinDirs = strings.Join(dirs, ":")
		} else if nodeDet.CommandUsesNode(command) {
			// Nothing resolvable: refuse the unit rather than crash-looping
			// on `npm: command not found`.
			return false, errNoUsableNode()
		}
	}

	home, _ := os.UserHomeDir()
	toolDirs, fallbackDirs := hostToolDirs(sitePath, home, "/")
	phpBinDir, phpIniScanDir := "", ""
	if nativePHPVersion != "" {
		phpBinDir, phpIniScanDir = nativephp.ShimDir(nativePHPVersion), nativephp.IniScanDir(nativePHPVersion)
	}
	command = wrapDevServerBuild(unitName, sitePath, command)
	// Runs inside the command's own shell, so the version manager wraps both.
	if pre := devServerFilesStep(sitePath); pre != "" {
		command = pre + "; " + command
	}
	script := buildDarwinHostWorkerGuardScript(unitName, execPrefix, config.BinDir(), sitePath, command, workerBinDirs(phpBinDir, extraBinDirs), strings.Join(toolDirs, ":"), strings.Join(fallbackDirs, ":"), pidFile, phpIniScanDir, env)
	if err := os.WriteFile(scriptPath, []byte(script), 0755); err != nil {
		return false, fmt.Errorf("writing host worker guard script: %w", err)
	}

	// Persist the reap command so stop can take down the rest of the process
	// group: launchd signals the job leader alone, and a worker that launches a
	// desktop app leaves it running, reparented to init.
	reapPath := filepath.Join(workersDir, unitName+".reap")
	if err := os.WriteFile(reapPath, []byte(buildHostWorkerReapCommand(pidFile)), 0644); err != nil {
		feedback.Warn("worker %s: writing reap sidecar: %v (stop may leave an orphan)", unitName, err)
	}

	unit := buildDarwinHostWorkerService(scriptPath, restart)
	if err := writeRunnerUnit(unitName, unit); err != nil {
		return false, err
	}
	if err := podman.DaemonReloadFn(); err != nil {
		return false, err
	}
	return true, nil
}

// resolveNodeVersionForHostWorker picks the node version a host worker
// should run with at sitePath. Order: detector (reads .nvmrc /
// package.json engines), then cfg.Node.DefaultVersion, then the
// hard-coded default. fnm accepts both major-only ("22") and pinned
// ("22.15.0") strings, so we don't normalise.
func resolveNodeVersionForHostWorker(sitePath string) string {
	if v, err := nodeDet.DetectVersion(sitePath); err == nil && v != "" {
		return v
	}
	if cfg, _ := config.LoadGlobal(); cfg != nil && cfg.Node.DefaultVersion != "" {
		return cfg.Node.DefaultVersion
	}
	return defaultMacOSNodeVersion
}

// writeWorkerExecUnit is the `exec` macOS path: write a guard script and a
// service unit whose ExecStart invokes it. services.Mgr translates the
// service unit into a launchd plist.
func writeWorkerExecUnit(unitName, siteName, sitePath, instance, phpVersion, command, restart, fpmUnit string) (bool, error) {
	workersDir := filepath.Join(config.RunDir(), "workers")
	if err := os.MkdirAll(workersDir, 0755); err != nil {
		return false, fmt.Errorf("creating worker run dir: %w", err)
	}
	scriptPath := filepath.Join(workersDir, unitName+".sh")
	pidFile := filepath.Join(workersDir, unitName+".pid")

	// Resolve the container to exec into via the shared helper, which
	// handles custom container + FrankenPHP + default shared FPM. fpmUnit
	// is the same value the Linux backend sets via BindsTo=, kept on the
	// signature for API parity.
	_ = fpmUnit
	container := resolveWorkerFPMUnit(siteName, phpVersion)

	// A container on Apple's runtime is exec'd into through Apple's CLI.
	execBin := podman.ExecBin(container)
	podmanExec := buildWorkerExecCommand(execBin, podman.ShellQuote(sitePath), siteName, unitName, container, command, append(instanceEnvArgs(sitePath, instance), workerExecEnvArgs(sitePath)...))
	script := buildDarwinExecWorkerGuardScript(pidFile, execBin, container, unitName, sitePath, command, podmanExec)
	if err := os.WriteFile(scriptPath, []byte(script), 0755); err != nil {
		return false, fmt.Errorf("writing worker guard script: %w", err)
	}

	// Persist the reap command so stop can terminate the in-container worker.
	// Stopping the launchd job only kills the host-side `podman exec`; without
	// this the in-container process (and its file-watcher child) is orphaned,
	// which is why idle-suspended sites kept burning CPU. Best-effort: a failure
	// here only degrades stop cleanup, it must not block starting the worker.
	reapPath := filepath.Join(workersDir, unitName+".reap")
	reapCmd := buildWorkerReapCommand(execBin, container, unitName, sitePath, command)
	if err := os.WriteFile(reapPath, []byte(reapCmd+"\n"), 0644); err != nil {
		feedback.Warn("worker %s: writing reap sidecar: %v (stop may leave an orphan)", unitName, err)
	}

	unit := buildDarwinExecWorkerService(scriptPath, restart)
	if err := writeRunnerUnit(unitName, unit); err != nil {
		return false, err
	}
	if err := podman.DaemonReloadFn(); err != nil {
		return false, err
	}
	return true, nil
}

// writeWorkerContainerUnit is the original `container` macOS path: one
// detached container per worker, spawned from the FPM image.
func writeWorkerContainerUnit(unitName, siteName, sitePath, phpVersion, command, restart string) (bool, error) {
	home, _ := os.UserHomeDir()

	var unit string
	if site, _ := config.FindSite(siteName); site != nil && site.IsCustomContainer() {
		// Build the custom-container unit and substitute the placeholder
		// image name the builder emits.
		unit = buildDarwinContainerWorkerUnit(unitName, "", sitePath, home, "", "", "", command, restart, true)
		unit = strings.Replace(unit, "<custom-image>", podman.CustomImageName(siteName), 1)
	} else {
		unit = buildDarwinContainerWorkerUnit(
			unitName, phpVersion, sitePath, home,
			config.PHPConfFile(phpVersion), config.PHPUserIniFile(phpVersion), config.SharedIniFile(),
			command, restart, false,
		)
	}

	if err := services.Mgr.WriteContainerUnit(unitName, unit); err != nil {
		return false, err
	}
	if err := podman.DaemonReloadFn(); err != nil {
		return false, err
	}
	return true, nil
}

// workerLogHint returns the hint for viewing worker logs on macOS.
// Host-mode and exec-mode workers always log to ~/Library/Logs/lerd —
// launchd writes the unit's stdout/stderr there via the plist's
// StandardOutPath / StandardErrorPath. Container-mode (FPM-bound)
// workers log to their own podman container. host=true overrides the
// container-mode check because host workers never have a container.
func workerLogHint(unitName string, host bool) string {
	if !host {
		if cfg, _ := config.LoadGlobal(); cfg != nil && cfg.WorkerExecMode() == config.WorkerExecModeContainer {
			return "podman logs -f " + unitName
		}
	}
	home, _ := os.UserHomeDir()
	return "tail -f " + filepath.Join(home, "Library", "Logs", "lerd", unitName+".log")
}

// removeWorkerExecArtifacts deletes the on-disk files writeWorkerExecUnit
// produces alongside the launchd plist: the guard shell script and its
// pid file. Both live in config.RunDir()/workers and are macOS-only —
// the Linux build provides a stub.
//
// Called on every worker stop so the artifacts don't outlive the unit
// (an orphan script with no plist isn't actively harmful but accumulates
// noise in ~/.local/share/lerd/run/workers and can confuse later
// migration / discovery code).
func removeWorkerExecArtifacts(unitName string) {
	workersDir := filepath.Join(config.RunDir(), "workers")
	// Reap the in-container worker before dropping its artifacts: the launchd
	// stop already killed the host-side `podman exec`, but the process it
	// started inside the FPM container (and its file-watcher child) survives.
	reapInContainerWorker(filepath.Join(workersDir, unitName+".reap"))
	_ = os.Remove(filepath.Join(workersDir, unitName+".sh"))
	_ = os.Remove(filepath.Join(workersDir, unitName+".pid"))
	_ = os.Remove(filepath.Join(workersDir, unitName+".reap"))
}

// reapInContainerWorker runs the worker's persisted .reap command so the
// in-container process — and its children, e.g. the octane/horizon
// file-watcher — are terminated when the launchd job stops. Best-effort and
// time-boxed so a hung podman never blocks a stop; absent on workers started by
// an older build (no sidecar) or the host/container modes.
func reapInContainerWorker(reapPath string) {
	cmd, err := os.ReadFile(reapPath)
	if err != nil || strings.TrimSpace(string(cmd)) == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_ = exec.CommandContext(ctx, "sh", "-c", string(cmd)).Run()
}

// restoreWorkerAs writes one unit of a worker for `lerd start`, and leaves the
// start to phase 2 of runStart, so the Podman Machine's SSH connection is not
// saturated before the containers are ready.
func restoreWorkerAs(siteName, sitePath, instance, phpVersion, workerName string, w config.FrameworkWorker) {
	// Resolve the same way WorkerStartForSite does so a project opted into
	// auto-reload keeps its reload command across lerd start and reboots.
	command := resolveWorkerCommand(sitePath, workerName, w)
	// A project-supplied host worker only restores on boot if the user already
	// approved the resolved command it will actually run; otherwise skip silently
	// so a cloned repo's host worker (or an unapproved reload command) can't run
	// unattended on reboot.
	if w.Host && w.ProjectOrigin {
		if allowed, _ := config.HostCommandAllowed(siteName, command); !allowed {
			return
		}
	}
	if noContainerForWorkerMsg(siteName, workerName, w) != "" {
		return
	}
	// The unit is rewritten here on every `lerd start`, so the proxy port and
	// the dev server flags have to be rebuilt with it or the worker comes back
	// on its own port and the site's page is refused the assets it asks for.
	if instance == "" {
		command = withWorkerProxyPort(siteName, sitePath, workerName, w, command)
	} else {
		var err error
		if command, err = withInstanceProxyPort(siteName, instance, workerName, w, command); err != nil {
			feedback.Warn("%v", err)
			return
		}
	}
	command = devServerCommand(siteName, sitePath, workerName, command, w)

	fpmUnit := resolveWorkerFPMUnit(siteName, phpVersion)
	unitName, displaySite := instanceWorkerNames(siteName, sitePath, instance, workerName)
	restart := w.Restart
	if restart == "" {
		restart = "always"
	}
	label := w.Label
	if label == "" {
		label = workerName
	}
	writeWorkerUnitFile(unitName, label, displaySite, sitePath, instance, phpVersion, command, restart, w.Schedule, fpmUnit, requiredServiceUnit(sitePath, instanceEnv(siteName, sitePath, instance), w), w.Host) //nolint:errcheck
}

// workerBinDirs puts a native site's php ahead of any language-manager dirs on
// a host worker's PATH. BinDir's own php is the shim into the container, so
// without the native dir first a native site's workers would run containerised.
func workerBinDirs(phpBinDir, extraBinDirs string) string {
	switch {
	case phpBinDir == "":
		return extraBinDirs
	case extraBinDirs == "":
		return phpBinDir
	default:
		return phpBinDir + ":" + extraBinDirs
	}
}
