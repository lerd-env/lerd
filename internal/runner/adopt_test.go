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
	if left, _ := filepath.Glob(filepath.Join(stateDir, "*")); len(left) != 0 {
		t.Fatalf("registry after clean shutdown = %v, want empty", left)
	}
}
