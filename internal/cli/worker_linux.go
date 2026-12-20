//go:build linux

package cli

import (
	"fmt"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strings"

	"github.com/geodro/lerd/internal/config"
	"github.com/geodro/lerd/internal/feedback"
	"github.com/geodro/lerd/internal/logcolor"
	nodeDet "github.com/geodro/lerd/internal/node"
	"github.com/geodro/lerd/internal/podman"
	"github.com/geodro/lerd/internal/services"
)

// removeWorkerExecArtifacts is a no-op on Linux: workers run as systemd
// service units that exec directly into podman, no guard script or pid
// file is written. The macOS build cleans up the script + pid file it
// generates alongside the plist.
func removeWorkerExecArtifacts(_ string) {}

// writeWorkerUnitFile writes a systemd service unit for the worker on Linux.
// Workers exec into the running FPM container.
//
// When schedule is non-empty the worker is modelled as a Type=oneshot
// service triggered by a sibling .timer with the given OnCalendar
// expression — the right shape for one-shot commands like Laravel 10's
// `php artisan schedule:run`, which exit immediately and would otherwise
// restart-loop every 5s under Restart=always.
func writeWorkerUnitFile(unitName, label, siteName, sitePath, instance, phpVersion, command, restart, schedule, fpmUnit, requiresUnit string, host bool) (bool, error) {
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
	if host {
		return writeHostWorkerUnitFile(unitName, label, siteName, sitePath, command, restart, fpmUnit, requiresUnit)
	}
	// A worker that declares a service it needs is ordered after it, so a boot
	// brings the service up first rather than restart-looping the worker until
	// it does. Wants, not BindsTo: a service restart must not kill the worker.
	requires := ""
	if requiresUnit != "" {
		requires = fmt.Sprintf("After=%s.service\nWants=%s.service\n", requiresUnit, requiresUnit)
	}
	container := fpmUnit

	if schedule != "" {
		if !calendarValidFn(schedule) {
			return false, fmt.Errorf("worker unit %q: schedule %q is not a calendar expression this host's systemd can parse; update lerd or systemd to use this framework definition", unitName, schedule)
		}
		serviceUnit := fmt.Sprintf(`[Unit]
Description=Lerd %s (%s)
After=network.target %s.service
BindsTo=%s.service
%s
[Service]
Type=oneshot
ExecStart=%s exec -w %s --env=LERD_SITE=%s --env=%s=%s%s %s%s %s
`, label, siteName, fpmUnit, fpmUnit, requires, podman.PodmanBin(), podman.ShellQuote(sitePath), siteName, workerTagEnv, unitName, instanceEnvFlag(sitePath, instance), workerColorArgs(), container, command)

		timerUnit := fmt.Sprintf(`[Unit]
Description=Lerd %s timer (%s)

[Timer]
OnCalendar=%s
Persistent=true
AccuracySec=1s

[Install]
WantedBy=timers.target
`, label, siteName, schedule)

		serviceChanged, err := services.Mgr.WriteServiceUnitIfChanged(unitName, serviceUnit)
		if err != nil {
			return false, err
		}
		timerChanged, err := services.Mgr.WriteTimerUnitIfChanged(unitName, timerUnit)
		if err != nil {
			return serviceChanged, err
		}
		return serviceChanged || timerChanged, nil
	}

	unit := fmt.Sprintf(`[Unit]
Description=Lerd %s (%s)
After=network.target %s.service
BindsTo=%s.service
%s
[Service]
Type=simple
Restart=%s
RestartSec=5
SuccessExitStatus=1 130 143
ExecStart=%s exec -w %s --env=LERD_SITE=%s --env=%s=%s%s%s %s%s %s

[Install]
WantedBy=default.target
`, label, siteName, fpmUnit, fpmUnit, requires, restart, podman.PodmanBin(), podman.ShellQuote(sitePath), siteName, workerTagEnv, unitName, instanceEnvFlag(sitePath, instance), workerExecEnvFlags(sitePath), workerColorArgs(), container, command)

	// A previous run may have written a sibling .timer for this unit
	// (e.g. before the framework yaml dropped its `schedule:` field).
	// Clean it up so the daemon model takes over cleanly.
	_ = services.Mgr.RemoveTimerUnit(unitName)

	return services.Mgr.WriteServiceUnitIfChanged(unitName, unit)
}

const defaultNodeVersion = "22"

// hostRoot is where nixosBinDirs looks for the NixOS profiles. A var for tests.
var hostRoot = "/"

// nixosBinDirs returns the NixOS profile bin dirs present under root, the user's
// first. NixOS keeps bash and the rest of the system's tools there rather than in
// /usr/bin, so a fixed PATH without them cannot run npm. Empty on other distros.
func nixosBinDirs(root string) []string {
	candidates := []string{filepath.Join(root, "run/current-system/sw/bin")}
	if u, err := user.Current(); err == nil {
		candidates = append([]string{filepath.Join(root, "etc/profiles/per-user", u.Username, "bin")}, candidates...)
	}
	var dirs []string
	for _, d := range candidates {
		if fileExists(d) {
			dirs = append(dirs, d)
		}
	}
	return dirs
}

// writeHostWorkerUnitFile writes a systemd service unit for a worker that runs
// on the host rather than inside a container. Node projects run through fnm so
// the right Node version is used (Vite, Nest, etc.); a host-proxy site in any
// other language (Python, Ruby, Go, …) runs its command directly. When the
// worker backs a PHP site (fpmUnit set) the unit is ordered after and pulls up
// that FPM container; host-proxy sites have no FPM and omit the dependency.
func writeHostWorkerUnitFile(unitName, label, siteName, sitePath, command, restart, fpmUnit, requiresUnit string) (bool, error) {
	// Wrap the command in /bin/sh -c so shell features (&&, |, env-var
	// expansion, redirects) work. systemd's ExecStart performs argv-style
	// splitting on whitespace and execve's the result directly, so without the
	// wrapper `npm run build && npm run preview` would pass "&&" as a literal
	// argument. Single quotes are escaped via the standard '"'"' idiom so the
	// wrapper survives any user-provided string verbatim.
	home, _ := os.UserHomeDir()
	// lerd's shim must lead PATH so wayfinder + friends find `php`; we
	// rebuild the path systemd's user default would have supplied so
	// `~/.local/bin` stays reachable — issue #375.
	pathDirs := []string{config.BinDir()}
	toolDirs, fallbackDirs := hostToolDirs(sitePath, home, "/")
	pathDirs = append(pathDirs, toolDirs...)
	pathDirs = append(pathDirs, filepath.Join(home, ".local", "bin"), "/usr/local/bin", "/usr/bin", "/bin")
	pathDirs = append(pathDirs, nixosBinDirs(hostRoot)...)
	envPath := strings.Join(append(pathDirs, fallbackDirs...), ":")

	shellCommand := command
	nodePrefix := ""
	if bun := bunRunnerFor(sitePath, false); bun != "" {
		// bun is self-contained: rewrite npm/npx/node to bun/bunx and run it
		// directly, no fnm wrap. Put ~/.bun/bin on PATH so a bare `bun` resolves.
		shellCommand = nodeDet.Bunify(command)
		envPath = filepath.Dir(bun) + ":" + envPath
	} else if nodeDet.IsProject(sitePath) {
		nodeVersion, err := nodeDet.DetectVersion(sitePath)
		if err != nil {
			if cfg, _ := config.LoadGlobal(); cfg != nil {
				nodeVersion = cfg.Node.DefaultVersion
			}
			if nodeVersion == "" {
				nodeVersion = defaultNodeVersion
			}
		}
		if lerdManagesNode() {
			// Route through the version manager only when lerd is actually
			// managing Node (after node:unmanage there is no managed Node).
			nodePrefix = nodeDet.Active().ExecPrefix(nodeVersion)
		} else if dirs := nodeDet.SystemNodeBinDirsFor(nodeDet.ProjectVersion(sitePath)); len(dirs) > 0 {
			// Unmanaged Node runs directly, but the unit never inherits the login
			// PATH, so bake in where node/npm live (#1143). No pin means the
			// user's own default, the one `lerd npm` uses (#3144).
			envPath = strings.Join(dirs, ":") + ":" + envPath
		} else if nodeDet.CommandUsesNode(command) {
			// Nothing resolvable: refuse the unit rather than crash-looping
			// on `npm: command not found` every 5 seconds.
			return false, errNoUsableNode()
		}
	}
	shellCommand = withRuntimePrefix(nodePrefix, wrapDevServerBuild(unitName, sitePath, shellCommand), shellCommand)
	// systemd expands $VAR and %-specifiers in ExecStart before sh runs, so both
	// are doubled to reach the shell literally.
	systemdEscape := strings.NewReplacer("'", `'"'"'`, "$", "$$", "%", "%%")
	escaped := systemdEscape.Replace(shellCommand)
	// The leading '-' lets the dev server start even if this step fails.
	preStart := ""
	if pre := devServerFilesStep(sitePath); pre != "" {
		preStart = fmt.Sprintf("ExecStartPre=-/bin/sh -c '%s'\n", systemdEscape.Replace(pre))
	}
	// Order after and pull up the site's FPM container: host tools like Vite
	// run wayfinder (php artisan) at startup, which fails if FPM isn't up yet
	// at boot. Wants, not BindsTo, so a transient FPM restart can't kill Vite.
	// Host-proxy sites in non-PHP languages have no FPM unit, so skip it.
	fpmOrder := ""
	if fpmUnit != "" {
		fpmOrder = fmt.Sprintf("After=network.target %s.service\nWants=%s.service\n", fpmUnit, fpmUnit)
	}
	if requiresUnit != "" {
		fpmOrder += fmt.Sprintf("After=%s.service\nWants=%s.service\n", requiresUnit, requiresUnit)
	}
	// A dev server stopped while npm is still starting it can miss the SIGTERM,
	// and systemd's 90s default would then hold every stop, sleep and restart.
	unit := fmt.Sprintf(`[Unit]
Description=Lerd %s (%s)
%s
[Service]
Type=simple
Restart=%s
RestartSec=5
WorkingDirectory=%s
Environment=PATH=%s
Environment=%s=%s
%sSuccessExitStatus=1 130 143
TimeoutStopSec=10
%sExecStart=/bin/sh -c '%s'

[Install]
WantedBy=default.target
`, label, siteName, fpmOrder, restart, sitePath, envPath, workerTagEnv, unitName, logcolor.QuadletEnvLines(), preStart, escaped)

	_ = services.Mgr.RemoveTimerUnit(unitName)
	return services.Mgr.WriteServiceUnitIfChanged(unitName, unit)
}

// workerLogHint returns the hint for viewing worker logs on Linux.
// host is accepted for cross-platform API parity but Linux journalctl
// works for both host and containerised workers so it's ignored.
func workerLogHint(unitName string, host bool) string {
	_ = host
	return "journalctl --user -u " + unitName + " -f"
}

// restoreWorkerAs writes and enables one unit of a worker for `lerd start`, and
// leaves the start to phase 2 of runStart, since starting before the containers
// are up fails with errors such as "lerd-redis: name does not resolve".
func restoreWorkerAs(siteName, sitePath, instance, phpVersion, workerName string, w config.FrameworkWorker) {
	// Resolve the same way WorkerStartForSite does so a project opted into
	// auto-reload keeps its reload command across lerd start and reboots,
	// instead of silently coming back in standard mode.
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
	if instance == "" {
		command = withWorkerProxyPort(siteName, sitePath, workerName, w, command)
	} else {
		var err error
		if command, err = withInstanceProxyPort(siteName, instance, workerName, w, command); err != nil {
			feedback.Warn("%v", err)
			return
		}
	}
	// The unit is rewritten here on every `lerd start`, so the dev server flags
	// have to be rebuilt with it or the worker comes back on its own port and
	// the site's page is refused the assets it asks for.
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

	changed, err := writeWorkerUnitFile(unitName, label, displaySite, sitePath, instance, phpVersion, command, restart, w.Schedule, fpmUnit, requiredServiceUnit(sitePath, instanceEnv(siteName, sitePath, instance), w), w.Host)
	if err != nil {
		feedback.Warn("writing worker unit %s: %v", unitName, err)
		return
	}
	if changed {
		enableTarget := unitName
		if w.Schedule != "" {
			enableTarget = unitName + ".timer"
		}
		if err := syncWorkerBootArming(enableTarget); err != nil {
			feedback.Warn("enable %s: %v", enableTarget, err)
		}
	}
}

// calendarValidFn answers whether this host's systemd can parse an OnCalendar
// expression; a seam so tests need no systemd. A timer whose calendar fails to
// parse is refused by systemd outright rather than ignored ("Timer unit lacks
// value setting"), so the scheduled worker silently stops existing. The store
// reaches binaries older than the definition that shipped, which makes this
// host's systemd the only version worth asking.
var calendarValidFn = calendarValid

func calendarValid(expr string) bool {
	if !systemdAnalyzeAvailable() {
		return true
	}
	return exec.Command("systemd-analyze", "calendar", expr).Run() == nil
}

func systemdAnalyzeAvailable() bool {
	_, err := exec.LookPath("systemd-analyze")
	return err == nil
}
