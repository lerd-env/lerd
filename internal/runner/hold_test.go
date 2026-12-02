//go:build darwin

package runner

import (
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

// Waking from sleep, workers die before the VM and databases are back; held,
// they wait instead of burning through their restarts.
func TestHoldDelaysRestartUntilRelease(t *testing.T) {
	r := startRunner(t)
	if err := r.Start("w", Command{Argv: []string{"sleep", "60"}, Log: filepath.Join(t.TempDir(), "w.log")}); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, "pid", func() bool { return alive(r.PID("w")) })
	first := r.PID("w")

	r.Hold()
	_ = syscall.Kill(-first, syscall.SIGKILL)
	waitUntil(t, "worker to die", func() bool { return !alive(first) })
	time.Sleep(500 * time.Millisecond)
	if r.PID("w") != 0 {
		t.Fatalf("restarted while held, pid %d", r.PID("w"))
	}

	r.Release()
	waitUntil(t, "restart after release", func() bool { p := r.PID("w"); return alive(p) && p != first })
}

func TestHoldLeavesRunningWorkersAlone(t *testing.T) {
	r := startRunner(t)
	if err := r.Start("w", Command{Argv: []string{"sleep", "60"}, Log: filepath.Join(t.TempDir(), "w.log")}); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, "pid", func() bool { return alive(r.PID("w")) })
	pid := r.PID("w")
	r.Hold()
	r.Hold() // holding twice needs one release
	time.Sleep(300 * time.Millisecond)
	if r.PID("w") != pid {
		t.Fatal("a running worker must not be touched by a hold")
	}
	r.Release()
	r.Release() // releasing an open runner is harmless
}

// A held runner still stops: lerd stop or logout mid-wake must not hang.
func TestStopWhileHeld(t *testing.T) {
	r := startRunner(t)
	if err := r.Start("w", Command{Argv: []string{"sh", "-c", "exit 1"}, Log: filepath.Join(t.TempDir(), "w.log")}); err != nil {
		t.Fatal(err)
	}
	r.Hold()
	time.Sleep(200 * time.Millisecond)
	done := make(chan error, 1)
	go func() { done <- r.Stop("w") }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Stop hung on a held worker")
	}
}
