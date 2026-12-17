package cli

import (
	"fmt"
	"strings"

	"github.com/geodro/lerd/internal/podman"
)

// workerTagEnv carries a worker's unit on every process it runs in the
// container, children included, as execguard's LERD_EXEC does for one run, so a
// reap can tell apart workers whose command lines say nothing of who started them.
const workerTagEnv = "LERD_WORKER"

// inContainerReapSnippet stops what unitName runs in the container, with a 5s
// grace so a worker holding a port frees it before its replacement binds it. A
// process an older lerd started has no tag; its command and cwd find it, its group too.
func inContainerReapSnippet(unitName, workerCmd, sitePath string) string {
	tag := podman.ShellQuote(workerTagEnv + "=" + unitName)
	cmd := unquoted(workerCmd)
	// One grep over every process narrows each match to a handful checked one by
	// one; a fork per process made a pass cost seconds in a busy container.
	return `m() { for f in $(grep -lsF ` + tag + ` /proc/[0-9]*/environ); do p=${f#/proc/}; p=${p%/environ}; ` +
		`tr "\0" "\n" 2>/dev/null < "$f" | grep -qxF ` + tag + ` && echo "$p"; done; ` +
		`for f in $(grep -lsF -- ` + podman.ShellQuote(longestWord(workerCmd)) + ` /proc/[0-9]*/cmdline); do p=${f#/proc/}; p=${p%/cmdline}; ` +
		`grep -qsF "` + workerTagEnv + `=" /proc/$p/environ && continue; ` +
		`[ "$(readlink /proc/$p/cwd 2>/dev/null)" = ` + podman.ShellQuote(sitePath) + ` ] || continue; ` +
		`case "$(tr "\0" " " 2>/dev/null < "$f" | tr -d "\047\042")" in ` + podman.ShellQuote(cmd) + `*) ` +
		`g=$(awk "{print \$5}" /proc/$p/stat 2>/dev/null); [ -n "$g" ] && echo "-$g";; esac; done; }; ` +
		// A group found on the first pass is waited on and killed even after the
		// process that matched has left it, since its children carry no tag.
		`s=$(m); for p in $s; do kill -TERM "$p" 2>/dev/null; done; ` +
		`left() { m; for p in $s; do case "$p" in -*) kill -0 "$p" 2>/dev/null && echo "$p";; esac; done; }; ` +
		`read u _ < /proc/uptime; end=$((${u%.*}${u#*.}+500)); ` +
		`while [ -n "$(left)" ]; do read u _ < /proc/uptime; [ $((${u%.*}${u#*.})) -lt "$end" ] || break; sleep 0.1; done; ` +
		`for p in $(left); do kill -KILL "$p" 2>/dev/null; done`
}

// gracefulStopSnippet asks unitName's worker in the container to finish its job and
// exit, and prints its pid. A worker that does not handle SIGTERM would die mid-job,
// so it is left alone, and so is all a job started, whatever that handles.
func gracefulStopSnippet(unitName string) string {
	tag := podman.ShellQuote(workerTagEnv + "=" + unitName)
	// PHP shows SIGTERM as handled with or without pcntl, but only pcntl lets a
	// worker act on it.
	return `php -m 2>/dev/null | grep -qx pcntl || exit 0; ` +
		`t=" "; for f in $(grep -lsF ` + tag + ` /proc/[0-9]*/environ); do p=${f#/proc/}; p=${p%/environ}; ` +
		`tr "\0" "\n" 2>/dev/null < "$f" | grep -qxF ` + tag + ` && t="$t$p "; done; ` +
		// SIGTERM is bit 0x4000 of SigCgt, held by the mask's fourth hex digit from the end.
		`handles() { grep -qsE "^SigCgt:.*[4-7c-f][0-9a-f]{3}$" /proc/$1/status; }; ` +
		// The worker is the topmost tagged process below any shell its command is
		// wrapped in. One whose parent is pid 1 outlived the job that started it.
		`for p in $t; do handles "$p" || continue; q=$p; while :; do ` +
		`q=$(awk "/^PPid:/{print \$2}" /proc/$q/status 2>/dev/null); [ -n "$q" ] && [ "$q" != 1 ] || continue 2; ` +
		`case "$t" in *" $q "*) ;; *) break;; esac; handles "$q" && continue 2; ` +
		`case "$(cat /proc/$q/comm 2>/dev/null)" in sh|ash|dash|bash) ;; *) continue 2;; esac; done; ` +
		`kill -TERM "$p" 2>/dev/null && echo "$p"; done; :`
}

// longestWord is the most telling word of a command that a process running it
// holds verbatim. A word with a quote in it is skipped, since the shell removed
// that quote; with none left the empty word matches every process.
func longestWord(cmd string) string {
	longest := ""
	for _, w := range strings.Fields(cmd) {
		if len(w) > len(longest) && !strings.ContainsAny(w, `'"`) {
			longest = w
		}
	}
	return longest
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

// buildWorkerGuard keeps one copy of a macOS exec-mode worker running: it exits
// while the previous `podman exec` lives, and otherwise reaps what a dead one left
// in the container, which outlives a sleep, before it execs runCmd.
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
