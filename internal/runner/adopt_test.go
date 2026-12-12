//go:build darwin

package runner

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

// orphan stands in for a worker a crashed watcher left behind: its own process
// group, still running. Reaped in the background so a kill doesn't leave a zombie.
func orphan(t *testing.T) int {
	t.Helper()
	cmd := exec.Command("sleep", "60")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	go func() { _ = cmd.Wait() }()
	t.Cleanup(func() { _ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) })
	return cmd.Process.Pid
}

// markerCmd records every fresh start, so a test can tell adoption from a spawn.
func markerCmd(dir string) []string {
	return []string{"sh", "-c", "echo x >> " + filepath.Join(dir, "spawned") + "; exec sleep 60"}
}

func spawned(dir string) bool {
	_, err := os.Stat(filepath.Join(dir, "spawned"))
	return err == nil
}

func TestAdoptTakesOverRecordedLiveProcess(t *testing.T) {
	r := startRunner(t)
	dir := t.TempDir()
	pid := orphan(t)
	if err := r.reg.record("w", pid); err != nil {
		t.Fatal(err)
	}
	if err := r.Adopt("w", Command{Argv: markerCmd(dir), Log: filepath.Join(dir, "w.log")}); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, "adoption", func() bool { return r.PID("w") == pid })
	time.Sleep(300 * time.Millisecond)
	if spawned(dir) {
		t.Fatal("a live recorded worker must be adopted, not started a second time")
	}
}

func TestAdoptStartsFreshWhenRecordedProcessIsGone(t *testing.T) {
	r := startRunner(t)
	dir := t.TempDir()
	pid := orphan(t)
	if err := r.reg.record("w", pid); err != nil {
		t.Fatal(err)
	}
	_ = syscall.Kill(-pid, syscall.SIGKILL)
	waitUntil(t, "orphan to die", func() bool { return !alive(pid) })
	if err := r.Adopt("w", Command{Argv: markerCmd(dir), Log: filepath.Join(dir, "w.log")}); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, "fresh start", func() bool { return spawned(dir) && alive(r.PID("w")) })
}

// A reused pid belongs to some other program now: never adopt or kill it.
func TestAdoptIgnoresReusedPID(t *testing.T) {
	r := startRunner(t)
	dir := t.TempDir()
	pid := orphan(t)
	if err := r.reg.write("w", entry{PID: pid, Start: 1}); err != nil {
		t.Fatal(err)
	}
	if err := r.Adopt("w", Command{Argv: markerCmd(dir), Log: filepath.Join(dir, "w.log")}); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, "fresh start", func() bool { return spawned(dir) && alive(r.PID("w")) })
	if r.PID("w") == pid || !alive(pid) {
		t.Fatal("the unrelated process must be left alone")
	}
}

func TestAdoptedProcessIsRestartedWhenItDies(t *testing.T) {
	r := startRunner(t)
	dir := t.TempDir()
	pid := orphan(t)
	if err := r.reg.record("w", pid); err != nil {
		t.Fatal(err)
	}
	if err := r.Adopt("w", Command{Argv: markerCmd(dir), Log: filepath.Join(dir, "w.log")}); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, "adoption", func() bool { return r.PID("w") == pid })
	_ = syscall.Kill(-pid, syscall.SIGKILL)
	waitUntil(t, "fresh start after the adopted worker died", func() bool {
		return spawned(dir) && alive(r.PID("w")) && r.PID("w") != pid
	})
}

func TestStopEndsAdoptedProcess(t *testing.T) {
	r := startRunner(t)
	dir := t.TempDir()
	pid := orphan(t)
	if err := r.reg.record("w", pid); err != nil {
		t.Fatal(err)
	}
	if err := r.Adopt("w", Command{Argv: markerCmd(dir), Log: filepath.Join(dir, "w.log")}); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, "adoption", func() bool { return r.PID("w") == pid })
	if err := r.Stop("w"); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, "adopted worker to die", func() bool { return !alive(pid) })
	if _, ok := r.reg.live("w"); ok {
		t.Fatal("a stopped worker must leave the registry")
	}
}

// The registry is what survives a crash; a clean shutdown stops every worker,
// so it leaves nothing behind to adopt.
func TestRegistryTracksRunningWorkersAndClearsOnShutdown(t *testing.T) {
	stateDir := t.TempDir()
	r := New(stateDir)
	ctx, cancel := context.WithCancel(context.Background())
	done := r.ServeBackground(ctx)
	if err := r.Start("w", Command{Argv: []string{"sleep", "60"}, Log: filepath.Join(t.TempDir(), "w.log")}); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, "registry entry", func() bool {
		pid, ok := r.reg.live("w")
		return ok && pid == r.PID("w")
	})
	cancel()
	<-done
	if left, _ := filepath.Glob(filepath.Join(stateDir, "*.json")); len(left) != 0 {
		t.Fatalf("registry after clean shutdown = %v, want empty", left)
	}
}

// A planned watcher restart (install, upgrade) must not bounce workers.
func TestDetachedShutdownLeavesWorkersForTheNextRunner(t *testing.T) {
	stateDir, dir := t.TempDir(), t.TempDir()
	r := New(stateDir)
	ctx, cancel := context.WithCancel(context.Background())
	done := r.ServeBackground(ctx)
	if err := r.Start("w", Command{Argv: markerCmd(dir), Log: filepath.Join(dir, "w.log")}); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, "pid and its marker", func() bool { return alive(r.PID("w")) && spawned(dir) })
	pid := r.PID("w")
	t.Cleanup(func() { _ = syscall.Kill(-pid, syscall.SIGKILL) })
	r.Detach()
	cancel()
	<-done
	if !alive(pid) {
		t.Fatal("a detached shutdown must leave the worker running")
	}
	_ = os.Remove(filepath.Join(dir, "spawned"))

	next := New(stateDir)
	ctx2, cancel2 := context.WithCancel(context.Background())
	done2 := next.ServeBackground(ctx2)
	t.Cleanup(func() { cancel2(); <-done2 })
	if err := next.Adopt("w", Command{Argv: markerCmd(dir), Log: filepath.Join(dir, "w.log")}); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, "adoption", func() bool { return next.PID("w") == pid })
	if spawned(dir) {
		t.Fatal("the next runner must adopt the worker, not start another")
	}
}

// A NativePHP window the user closed stays closed across a watcher restart.
func TestWorkerFinishedByPolicyIsNotBroughtBackOnAdopt(t *testing.T) {
	r := startRunner(t)
	dir := t.TempDir()
	c := Command{Argv: markerCmd(dir), Log: filepath.Join(dir, "w.log"), Restart: RestartOnFailure}
	c.Argv = []string{"sh", "-c", "echo x >> " + filepath.Join(dir, "spawned") + "; exit 0"}
	if err := r.Start("w", c); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, "the worker to finish", func() bool { return len(r.Names()) == 0 })
	_ = os.Remove(filepath.Join(dir, "spawned"))
	if err := r.Adopt("w", c); err != nil {
		t.Fatal(err)
	}
	time.Sleep(300 * time.Millisecond)
	if spawned(dir) {
		t.Fatal("a worker that finished under its policy must not be restarted on adopt")
	}
	if err := r.Start("w", c); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, "an explicit start to run it again", func() bool { return spawned(dir) })
}

// An adopted worker's exit status is unknowable, so on-failure takes it as a
// clean exit: a closed app must not reopen.
func TestAdoptedOnFailureExitStaysDown(t *testing.T) {
	r := startRunner(t)
	dir := t.TempDir()
	pid := orphan(t)
	if err := r.reg.record("w", pid); err != nil {
		t.Fatal(err)
	}
	if err := r.Adopt("w", Command{Argv: markerCmd(dir), Log: filepath.Join(dir, "w.log"), Restart: RestartOnFailure}); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, "adoption", func() bool { return r.PID("w") == pid })
	_ = syscall.Kill(-pid, syscall.SIGTERM)
	waitUntil(t, "the worker to finish", func() bool { return len(r.Names()) == 0 })
	time.Sleep(300 * time.Millisecond)
	if spawned(dir) {
		t.Fatal("an adopted on-failure worker that exits must stay down")
	}
}

// While lerd is stopped the supervisor starts nothing, but a process still
// running (a native PHP pool lerd stop leaves up) must not go unsupervised.
func TestAdoptRunningTakesOverOnlyALiveProcess(t *testing.T) {
	r := startRunner(t)
	dir := t.TempDir()
	pid := orphan(t)
	if err := r.reg.record("live", pid); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"live", "gone"} {
		if err := r.AdoptRunning(name, Command{Argv: markerCmd(dir), Log: filepath.Join(dir, name+".log")}); err != nil {
			t.Fatal(err)
		}
	}
	waitUntil(t, "adoption", func() bool { return r.PID("live") == pid })
	time.Sleep(300 * time.Millisecond)
	if spawned(dir) || r.PID("gone") != 0 {
		t.Fatal("AdoptRunning must not start anything fresh")
	}
}

// A supervisor restart moves lerd's daemons onto the new binary, so they stop
// with it, while workers ride the restart.
func TestDetachedShutdownStillStopsDaemons(t *testing.T) {
	r := New(t.TempDir())
	ctx, cancel := context.WithCancel(context.Background())
	done := r.ServeBackground(ctx)
	dir := t.TempDir()
	if err := r.Start("d", Command{Argv: []string{"sleep", "60"}, Log: filepath.Join(dir, "d.log"), Daemon: true}); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, "pid", func() bool { return alive(r.PID("d")) })
	pid := r.PID("d")
	r.Detach()
	cancel()
	<-done
	waitUntil(t, "the daemon to stop", func() bool { return !alive(pid) })
}

// lerd-autostart runs once per login; a daemon finishing must not keep it from
// running at the next supervisor boot, as launchd ran it at every login.
func TestFinishedDaemonRunsAgainOnAdopt(t *testing.T) {
	r := startRunner(t)
	dir := t.TempDir()
	c := Command{Argv: []string{"sh", "-c", "echo x >> " + filepath.Join(dir, "spawned")}, Log: filepath.Join(dir, "a.log"), Restart: RestartNever, Daemon: true}
	if err := r.Start("a", c); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, "the daemon to finish", func() bool { return len(r.Names()) == 0 })
	_ = os.Remove(filepath.Join(dir, "spawned"))
	if err := r.Adopt("a", c); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, "the daemon to run again", func() bool { return spawned(dir) })
}

// Running reports a recorded process only while that same process lives, so a
// caller between two supervisors never takes a reused pid for the worker.
func TestRunningFollowsTheRecordedProcess(t *testing.T) {
	dir := t.TempDir()
	if Running(dir, "w") {
		t.Fatal("nothing recorded reads as running")
	}
	pid := orphan(t)
	if err := (registry{dir: dir}).record("w", pid); err != nil {
		t.Fatal(err)
	}
	if !Running(dir, "w") {
		t.Fatal("a recorded live process reads as not running")
	}
	if err := (registry{dir: dir}).write("w", entry{PID: pid, Start: 1}); err != nil {
		t.Fatal(err)
	}
	if Running(dir, "w") {
		t.Error("a pid whose start time differs is someone else's process")
	}
}
