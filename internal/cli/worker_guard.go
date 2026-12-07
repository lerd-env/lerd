package cli

import (
	"fmt"

	"github.com/geodro/lerd/internal/podman"
)

// buildWorkerGuard wraps runCmd in a shell snippet that prevents duplicate
// workers on macOS under the podman-exec runtime mode.
//
// Two failure modes are addressed:
//
//  1. Brief podman-machine SSH hiccup. The outer `podman exec` exits but
//     the inner artisan process inside the FPM container survives. The
//     pid-file mutex (step 1) catches the case where launchd respawns
//     before the outer process is gone.
//
//  2. Suspend/wake. The laptop sleeps; on wake the host-side `podman exec`
//     dies (its TCP/vsock link to the machine was torn down) but the inner
//     artisan process inside the container resumed normally. The pid-file
//     mutex doesn't help — its EXIT trap removed the file when the outer
//     process died — so step 2 reaches into the container, finds the
//     processes tagged with this worker's unit, and graceful-stops them.
//     Then step 3 launches a fresh one.
//
// The tag is what scopes step 2: sites share the FPM container and run
// identical argv, two workers in one site can share a command, and a
// command wrapped in `sh -c` loses its argv once the shell execs it.
//
// On launch:
//
//  1. If the pid file exists AND its PID is alive, the previous outer
//     process is still driving the worker — exit 0.
//  2. Otherwise SIGTERM every in-container process tagged with this
//     worker's unit, wait for it to exit (SIGKILL after a grace
//     period), then proceed. The wait frees a held listening socket
//     before the replacement binds it. Failures are swallowed.
//  3. Record our own PID, install an EXIT trap to clean up, and replace
//     ourselves with runCmd.
//
// Stale pid files (previous process crashed) resolve on their own: the
// kill -0 check in step 1 fails and the new instance takes over.

// workerTagVar marks every process an exec-mode worker starts with the worker's
// unit, so the reap finds it whatever its command line became inside the container.
const workerTagVar = "LERD_WORKER"

// inContainerReapSnippet returns an sh script that SIGTERMs, then SIGKILLs after
// a ~5s grace, every in-container process tagged with unitName, children included.
// Untagged processes matching workerCmd in sitePath are ones an older lerd started.
func inContainerReapSnippet(unitName, workerCmd, sitePath string) string {
	return fmt.Sprintf(
		`m() { for d in /proc/[0-9]*; do tr '\0' '\n' 2>/dev/null <"$d/environ" | grep -qxF %[1]s && echo "${d#/proc/}"; done; `+
			`for p in $(pgrep -f -- %[2]s 2>/dev/null); do `+
			`[ "$(readlink /proc/$p/cwd 2>/dev/null)" = %[3]s ] || continue; `+
			`tr '\0' '\n' 2>/dev/null </proc/$p/environ | grep -q %[4]s || echo "$p"; done; }; `+
			`for p in $(m); do kill -TERM "$p" 2>/dev/null; done; `+
			`i=0; while [ -n "$(m)" ] && [ "$i" -lt 50 ]; do i=$((i+1)); sleep 0.1; done; `+
			`for p in $(m); do kill -KILL "$p" 2>/dev/null; done`,
		podman.ShellQuote(workerTagVar+"="+unitName), podman.ShellQuote(workerCmd), podman.ShellQuote(sitePath), podman.ShellQuote("^"+workerTagVar+"="))
}

// buildWorkerReapCommand returns a host shell command that runs
// inContainerReapSnippet inside the FPM container. Persisted as the worker's
// .reap sidecar at start and run on stop: stopping the launchd job only kills
// the host-side `podman exec`, so without this the in-container worker (and its
// file-watcher child) survive as orphans — the cause of idle-suspended sites
// still burning CPU.
func buildWorkerReapCommand(podmanBin, container, unitName, sitePath, workerCmd string) string {
	return fmt.Sprintf("%s exec %s sh -c %s",
		podmanBin, container, podman.ShellQuote(inContainerReapSnippet(unitName, workerCmd, sitePath)))
}

func buildWorkerGuard(pidFile, podmanBin, container, unitName, sitePath, workerCmd, runCmd string) string {
	inner := inContainerReapSnippet(unitName, workerCmd, sitePath)

	return fmt.Sprintf(`if [ -f %[1]s ] && kill -0 "$(cat %[1]s 2>/dev/null)" 2>/dev/null; then
  exit 0
fi
%[2]s exec %[3]s sh -c %[4]s >/dev/null 2>&1 || true
echo $$ > %[1]s
trap 'rm -f %[1]s' EXIT
exec %[5]s
`, podman.ShellQuote(pidFile), podmanBin, container, podman.ShellQuote(inner), runCmd)
}

// buildHostWorkerReapCommand tears down what a host worker leaves behind.
// launchd signals the job's leader on stop, and a leader that hands off to a
// launcher (npm -> electron-vite -> Electron) keeps its grandchildren alive,
// reparented to init. The guard records its own pid, which is the group
// leader, so the whole group can be signalled by negated pid.
func buildHostWorkerReapCommand(pidFile string) string {
	return fmt.Sprintf(`pg="$(cat %[1]s 2>/dev/null)"
case "$pg" in ''|*[!0-9]*) exit 0 ;; esac
kill -TERM -"$pg" 2>/dev/null || exit 0
for _ in 1 2 3 4 5 6 7 8 9 10; do
  kill -0 -"$pg" 2>/dev/null || exit 0
  sleep 0.2
done
kill -KILL -"$pg" 2>/dev/null || true
`, podman.ShellQuote(pidFile))
}
