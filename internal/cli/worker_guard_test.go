package cli

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// guardArgs is a fixture covering the new buildWorkerGuard signature.
// `true` is used as the podman binary so the orphan-cleanup step always
// succeeds quickly without contacting a real podman machine.
type guardArgs struct {
	pidFile, podmanBin, container, unitName, sitePath, workerCmd, runCmd string
}

func defaultGuardArgs(pidFile, runCmd string) guardArgs {
	return guardArgs{
		pidFile:   pidFile,
		podmanBin: "true",
		container: "lerd-php84-fpm",
		unitName:  "lerd-queue-site",
		sitePath:  "/Users/test/site",
		workerCmd: "php artisan queue:work",
		runCmd:    runCmd,
	}
}

func (a guardArgs) build() string {
	return buildWorkerGuard(a.pidFile, a.podmanBin, a.container, a.unitName, a.sitePath, a.workerCmd, a.runCmd)
}

func TestBuildWorkerGuard_WrapsCommand(t *testing.T) {
	a := defaultGuardArgs("/tmp/lerd-queue-alpha.pid", "podman exec -w /site lerd-php84-fpm php artisan queue:work")
	got := a.build()

	for _, want := range []string{a.pidFile, a.runCmd, "kill -0", "exec ", "'LERD_WORKER=lerd-queue-site'", "'php artisan queue:work'", "'/Users/test/site'"} {
		if !strings.Contains(got, want) {
			t.Errorf("guard missing %q:\n%s", want, got)
		}
	}
}

// TestBuildWorkerGuard_WaitsForOrphanExit locks in the fix for a worker that
// holds a listening socket (e.g. Reverb): the orphan cleanup must SIGTERM, then
// WAIT for the process to exit, then SIGKILL stragglers — otherwise the
// replacement binds the port before the old one frees it (EADDRINUSE).
func TestBuildWorkerGuard_WaitsForOrphanExit(t *testing.T) {
	a := defaultGuardArgs("/tmp/lerd-reverb-alpha.pid", "podman exec -w /site lerd-php84-fpm php artisan reverb:start")
	got := a.build()

	for _, want := range []string{"kill -TERM", "while [ -n", "kill -KILL", "sleep 0.1"} {
		if !strings.Contains(got, want) {
			t.Errorf("guard missing orphan-exit wait construct %q:\n%s", want, got)
		}
	}
}

func TestBuildWorkerGuard_ExitsZeroWhenPIDAlive(t *testing.T) {
	tmp := t.TempDir()
	pidFile := filepath.Join(tmp, "worker.pid")
	if err := os.WriteFile(pidFile, []byte(testPIDString()), 0644); err != nil {
		t.Fatal(err)
	}

	a := defaultGuardArgs(pidFile, "false")
	cmd := exec.Command("sh", "-c", a.build())
	if err := cmd.Run(); err != nil {
		t.Fatalf("guard should exit 0 when pid is alive, got: %v", err)
	}
}

func TestBuildWorkerGuard_ProceedsWhenPIDStale(t *testing.T) {
	tmp := t.TempDir()
	pidFile := filepath.Join(tmp, "worker.pid")
	if err := os.WriteFile(pidFile, []byte("2147483646\n"), 0644); err != nil {
		t.Fatal(err)
	}

	marker := filepath.Join(tmp, "ran")
	a := defaultGuardArgs(pidFile, "touch "+marker)
	cmd := exec.Command("sh", "-c", a.build())
	if err := cmd.Run(); err != nil {
		t.Fatalf("guard with stale pid should run wrapped command: %v", err)
	}
	if _, err := os.Stat(marker); err != nil {
		t.Errorf("marker not created; wrapped command didn't run")
	}
}

func TestBuildWorkerGuard_ProceedsWhenPIDFileMissing(t *testing.T) {
	tmp := t.TempDir()
	pidFile := filepath.Join(tmp, "worker.pid")
	marker := filepath.Join(tmp, "ran")
	a := defaultGuardArgs(pidFile, "touch "+marker)
	cmd := exec.Command("sh", "-c", a.build())
	if err := cmd.Run(); err != nil {
		t.Fatalf("guard without pid file should run wrapped command: %v", err)
	}
	if _, err := os.Stat(marker); err != nil {
		t.Errorf("marker not created")
	}
}

func TestBuildWorkerGuard_WritesPIDFileBeforeExec(t *testing.T) {
	tmp := t.TempDir()
	pidFile := filepath.Join(tmp, "worker.pid")
	a := defaultGuardArgs(pidFile, "test -s "+pidFile)
	cmd := exec.Command("sh", "-c", a.build())
	if err := cmd.Run(); err != nil {
		t.Fatalf("pid file should be written before wrapped command runs: %v", err)
	}
}

// The orphan cleanup runs even when the pid file is missing, which is the
// suspend/wake path: a stub podman records the script it was handed, and that
// script looks for the worker's own tag.
func TestBuildWorkerGuard_RunsOrphanCleanupBeforeExec(t *testing.T) {
	tmp := t.TempDir()
	pidFile := filepath.Join(tmp, "worker.pid")
	pkillMarker := filepath.Join(tmp, "pkill-ran")

	stub := filepath.Join(tmp, "podman-stub")
	stubScript := "#!/bin/sh\nfor a in \"$@\"; do printf '<%s>' \"$a\" >> " + pkillMarker + "; done\nexit 0\n"
	if err := os.WriteFile(stub, []byte(stubScript), 0755); err != nil {
		t.Fatal(err)
	}

	a := guardArgs{
		pidFile:   pidFile,
		podmanBin: stub,
		container: "lerd-php84-fpm",
		unitName:  "lerd-queue-parkapp",
		sitePath:  "/Users/u/parkapp",
		workerCmd: "php artisan queue:work --queue=default",
		runCmd:    "true",
	}
	cmd := exec.Command("sh", "-c", a.build())
	if err := cmd.Run(); err != nil {
		t.Fatalf("guard run failed: %v", err)
	}

	got, err := os.ReadFile(pkillMarker)
	if err != nil {
		t.Fatalf("orphan cleanup did not invoke podman: %v", err)
	}
	// The first three args are the literal `exec`, container name, and
	// `sh -c`. The fourth is the inner script (one shell arg).
	gotStr := string(got)
	for _, want := range []string{
		"<exec>",
		"<lerd-php84-fpm>",
		"<sh>",
		"<-c>",
		"LERD_WORKER=lerd-queue-parkapp",
	} {
		if !strings.Contains(gotStr, want) {
			t.Errorf("orphan cleanup missing %q in args:\n%s", want, gotStr)
		}
	}
}

// TestBuildWorkerGuard_SkipsOrphanCleanupWhenOuterAlive ensures the live
// host-side process short-circuit happens before any podman call —
// otherwise we'd wake the podman machine for every launchd respawn.
func TestBuildWorkerGuard_SkipsOrphanCleanupWhenOuterAlive(t *testing.T) {
	tmp := t.TempDir()
	pidFile := filepath.Join(tmp, "worker.pid")
	pkillMarker := filepath.Join(tmp, "pkill-ran")

	if err := os.WriteFile(pidFile, []byte(testPIDString()), 0644); err != nil {
		t.Fatal(err)
	}

	stub := filepath.Join(tmp, "podman-stub")
	if err := os.WriteFile(stub, []byte("#!/bin/sh\ntouch "+pkillMarker+"\n"), 0755); err != nil {
		t.Fatal(err)
	}

	a := guardArgs{
		pidFile:   pidFile,
		podmanBin: stub,
		container: "lerd-php84-fpm",
		unitName:  "lerd-queue-parkapp",
		sitePath:  "/Users/u/parkapp",
		workerCmd: "php artisan queue:work",
		runCmd:    "false",
	}
	if err := exec.Command("sh", "-c", a.build()).Run(); err != nil {
		t.Fatalf("guard should exit 0: %v", err)
	}
	if _, err := os.Stat(pkillMarker); err == nil {
		t.Error("podman was invoked even though outer process is alive")
	}
}

// The stop-time reap, persisted as a worker's .reap sidecar, runs the guard's
// tagged kill in the container, so a stop takes the in-container worker and its
// children instead of orphaning them.
func TestBuildWorkerReapCommand_TargetsContainerAndTag(t *testing.T) {
	tmp := t.TempDir()
	marker := filepath.Join(tmp, "podman-ran")
	stub := filepath.Join(tmp, "podman-stub")
	stubScript := "#!/bin/sh\nfor a in \"$@\"; do printf '<%s>' \"$a\" >> " + marker + "; done\nexit 0\n"
	if err := os.WriteFile(stub, []byte(stubScript), 0755); err != nil {
		t.Fatal(err)
	}

	reap := buildWorkerReapCommand(stub, "lerd-php85-fpm", "lerd-horizon-lferp", "/Users/u/lferp", "php artisan horizon:listen")
	if err := exec.Command("sh", "-c", reap).Run(); err != nil {
		t.Fatalf("reap run failed: %v", err)
	}

	got, err := os.ReadFile(marker)
	if err != nil {
		t.Fatalf("reap did not invoke podman: %v", err)
	}
	gotStr := string(got)
	for _, want := range []string{
		"<exec>",
		"<lerd-php85-fpm>",
		"<sh>",
		"<-c>",
		"LERD_WORKER=lerd-horizon-lferp",
	} {
		if !strings.Contains(gotStr, want) {
			t.Errorf("reap command missing %q in podman args:\n%s", want, gotStr)
		}
	}
}

func testPIDString() string {
	return itoa(os.Getpid())
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var buf [20]byte
	i := len(buf)
	neg := n < 0
	if neg {
		n = -n
	}
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}
