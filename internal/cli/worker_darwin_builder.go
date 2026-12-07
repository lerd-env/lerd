package cli

import (
	"fmt"
	"strings"

	"github.com/geodro/lerd/internal/logcolor"
	"github.com/geodro/lerd/internal/podman"
)

// These builders are kept in a non-build-tagged file so they can be unit-
// tested on any platform. worker_darwin.go calls into them.

// buildDarwinExecWorkerService renders the systemd-style service unit that
// `services.Mgr.WriteServiceUnit` (macOS launchd backend) will translate
// into a launchd plist. ExecStart points at a pre-written guard script
// because the launchd translator splits ExecStart into argv, so an inline
// multi-line script would not survive the split. The path is quoted, since a
// data dir with a space in it would otherwise arrive as two arguments.
func buildDarwinExecWorkerService(scriptPath, restart string) string {
	return fmt.Sprintf(`[Unit]
Description=Lerd Worker (exec mode)

[Service]
Type=simple
Restart=%s
ExecStart=/bin/sh '%s'

[Install]
WantedBy=default.target
`, restart, scriptPath)
}

// buildDarwinExecWorkerGuardScript returns the shell script body written
// to disk for each worker in exec mode. It wraps buildWorkerGuard with a
// shebang so launchd's /bin/sh invocation has a self-contained executable.
//
// podmanBin / container / sitePath / workerCmd are threaded through so the
// guard can reach into the container and clean up an orphan worker that
// survived a host-side podman-exec death (suspend/wake), scoped to the
// site's working directory so multi-site shared FPM containers stay
// isolated. runCmd is the full `podman exec ...` invocation that is
// finally `exec`'d.
func buildDarwinExecWorkerGuardScript(pidFile, podmanBin, container, unitName, sitePath, workerCmd, runCmd string) string {
	return "#!/bin/sh\n" + buildWorkerGuard(pidFile, podmanBin, container, unitName, sitePath, workerCmd, runCmd)
}

// buildWorkerExecCommand renders the `podman exec` invocation an exec-mode
// worker runs. The colour vars are passed through so the worker's output keeps
// its ANSI escapes on the way to the launchd log file, and envArgs carries any
// `--env=` the worker itself needs (the reload watcher's poll interval).
//
// LERD_SITE is what attributes the worker's debug rows to a site, so the jobs
// it runs reach that site's debug view rather than being reported site-less.
// The worker tag is what the reap finds the worker and its children by.
func buildWorkerExecCommand(podmanBin, sitePath, siteName, unitName, container, command string, envArgs []string) string {
	parts := []string{podmanBin, "exec", "-w", sitePath}
	if siteName != "" {
		parts = append(parts, "--env=LERD_SITE="+podman.ShellQuote(siteName))
	}
	parts = append(parts, "--env="+workerTagVar+"="+podman.ShellQuote(unitName))
	parts = append(parts, envArgs...)
	parts = append(parts, logcolor.PodmanExecArgs()...)
	parts = append(parts, container, command)
	return strings.Join(parts, " ")
}

// buildDarwinHostWorkerService renders the systemd-style service unit
// for a host-mode worker (vite + future Node tooling). Mirrors
// buildDarwinExecWorkerService but the ExecStart points at the host
// guard script — there is no podman exec in this path. The launchd
// translator (parseServiceUnit) reads ExecStart and Restart.
func buildDarwinHostWorkerService(scriptPath, restart string) string {
	return fmt.Sprintf(`[Unit]
Description=Lerd Worker (host mode)

[Service]
Type=simple
Restart=%s
ExecStart=/bin/sh '%s'

[Install]
WantedBy=default.target
`, restart, scriptPath)
}

// lerdBinDir leads PATH so npm-spawned `php artisan` finds lerd's shims (#375),
// behind only bun or an unmanaged node (#1143); toolDirs follow it and fallbackDirs
// the system dirs. Any empty optional argument leaves its part out.
func buildDarwinHostWorkerGuardScript(execPrefix, lerdBinDir, sitePath, command, extraBinDirs, toolDirs, fallbackDirs, pidFile, phpIniScanDir string) string {
	escapedPath := strings.ReplaceAll(sitePath, "'", `'"'"'`)
	escapedCmd := strings.ReplaceAll(command, "'", `'"'"'`)
	escapedBin := strings.ReplaceAll(lerdBinDir, `"`, `\"`)
	// Non-Node host-proxy commands (Python, Ruby, Go, …) run directly; only
	// Node projects are routed through the version manager to pin the Node
	// version. bun is self-contained, so it also runs directly with its bin dir
	// on PATH.
	execLine := fmt.Sprintf("exec /bin/sh -c '%s'", escapedCmd)
	if execPrefix != "" {
		execLine = fmt.Sprintf("exec %s /bin/sh -c '%s'", execPrefix, escapedCmd)
	}
	extraPrefix := ""
	if extraBinDirs != "" {
		extraPrefix = strings.ReplaceAll(extraBinDirs, `"`, `\"`) + ":"
	}
	toolInfix, fallbackInfix := "", ""
	if toolDirs != "" {
		toolInfix = ":" + strings.ReplaceAll(toolDirs, `"`, `\"`)
	}
	if fallbackDirs != "" {
		fallbackInfix = strings.ReplaceAll(fallbackDirs, `"`, `\"`) + ":"
	}
	// The recorded pid is the process group leader, which is what the stop
	// path's reap sidecar signals to reach children the leader handed off to.
	pidLine := ""
	if pidFile != "" {
		pidLine = "echo $$ > " + podman.ShellQuote(pidFile) + "\n"
	}
	iniLine := ""
	if phpIniScanDir != "" {
		iniLine = "export PHP_INI_SCAN_DIR=" + podman.ShellQuote(phpIniScanDir) + "\n"
	}
	return fmt.Sprintf(`#!/bin/sh
# Generated by lerd. Host-mode worker guard.
export PATH="%s%s%s:/opt/homebrew/bin:/usr/local/bin:/usr/bin:/bin:%s$PATH"
%s%scd '%s' || exit 1
%s%s
`, extraPrefix, escapedBin, toolInfix, fallbackInfix, iniLine, logcolor.ShellExports(), escapedPath, pidLine, execLine)
}

// buildDarwinContainerWorkerUnit renders the quadlet `[Container]` body
// used by macOS's current (container) worker runtime mode. One container
// per worker, spawned from the FPM image or the site's custom image.
// Kept as an explicit builder to match buildDarwinExecWorkerService so
// tests cover both branches uniformly.
func buildDarwinContainerWorkerUnit(
	unitName, phpVersion, sitePath, homeDir, phpConfFile, phpUserIniFile, phpSharedIniFile, command, restart string,
	customContainer bool,
) string {
	if customContainer {
		// Custom container sites reuse their own image; the caller has
		// already determined it via podman.CustomImageName(siteName), so
		// here we only build the quadlet template and leave the image
		// name to be filled in by the caller. To keep this builder pure
		// we emit a placeholder that the caller substitutes.
		return fmt.Sprintf(`[Container]
Image=<custom-image>
ContainerName=%s
Network=lerd
Volume=%s/.local/share/lerd/hosts:/etc/hosts:ro
Volume=%s:%s:rw
PodmanArgs=--security-opt=label=disable
WorkingDir=%s
%sExec=%s

[Service]
Restart=%s
`,
			unitName,
			homeDir,
			sitePath, sitePath,
			sitePath,
			logcolor.QuadletEnvLines(),
			command,
			restart,
		)
	}
	versionShort := strings.ReplaceAll(phpVersion, ".", "")
	image := "lerd-php" + versionShort + "-fpm:local"
	return fmt.Sprintf(`[Container]
Image=%s
ContainerName=%s
Network=lerd
Volume=%s/.local/share/lerd/hosts:/etc/hosts:ro
Volume=%s:%s:rw
Volume=%s:/usr/local/etc/php/conf.d/99-xdebug.ini:ro
Volume=%s:/usr/local/etc/php/conf.d/98-lerd-user.ini:ro
Volume=%s:/usr/local/etc/php/conf.d/95-lerd-shared.ini:ro
PodmanArgs=--security-opt=label=disable
WorkingDir=%s
%sExec=%s

[Service]
Restart=%s
`,
		image,
		unitName,
		homeDir,
		sitePath, sitePath,
		phpConfFile,
		phpUserIniFile,
		phpSharedIniFile,
		sitePath,
		logcolor.QuadletEnvLines(),
		command,
		restart,
	)
}
