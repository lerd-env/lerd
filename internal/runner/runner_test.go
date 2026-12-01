//go:build darwin

package runner

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func startRunner(t *testing.T) *Runner {
	t.Helper()
	r := New(t.TempDir())
	r.stopTimeout = 2 * time.Second
	ctx, cancel := context.WithCancel(context.Background())
	done := r.ServeBackground(ctx)
	t.Cleanup(func() {
		cancel()
		<-done
	})
	return r
}

func waitUntil(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

func alive(pid int) bool { return pid > 0 && syscall.Kill(pid, 0) == nil }

func TestStartRunsProcessAndLogsOutput(t *testing.T) {
	r := startRunner(t)
	log := filepath.Join(t.TempDir(), "w.log")
	if err := r.Start("w", []string{"sh", "-c", "echo hello; exec sleep 60"}, log); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, "pid", func() bool { return alive(r.PID("w")) })
	waitUntil(t, "log line", func() bool {
		b, _ := os.ReadFile(log)
		return strings.Contains(string(b), "hello")
	})
}

func TestStopKillsWholeProcessGroup(t *testing.T) {
	r := startRunner(t)
	dir := t.TempDir()
	childPid := filepath.Join(dir, "child.pid")
	script := "sleep 60 & echo $! > " + childPid + "; wait"
	if err := r.Start("w", []string{"sh", "-c", script}, filepath.Join(dir, "w.log")); err != nil {
		t.Fatal(err)
	}
	var child int
	waitUntil(t, "child pid file", func() bool {
		b, err := os.ReadFile(childPid)
		child, _ = strconv.Atoi(strings.TrimSpace(string(b)))
		return err == nil && child > 0
	})
	if err := r.Stop("w"); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, "child to die", func() bool { return !alive(child) })
	if r.PID("w") != 0 {
		t.Fatalf("PID after Stop = %d, want 0", r.PID("w"))
	}
}

func TestStopEscalatesToKillWhenTermIgnored(t *testing.T) {
	r := startRunner(t)
	r.stopTimeout = 200 * time.Millisecond
	if err := r.Start("w", []string{"sh", "-c", "trap '' TERM; while :; do sleep 1; done"}, filepath.Join(t.TempDir(), "w.log")); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, "pid", func() bool { return alive(r.PID("w")) })
	pid := r.PID("w")
	if err := r.Stop("w"); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, "process to die", func() bool { return !alive(pid) })
}

func TestCrashedProcessIsRestarted(t *testing.T) {
	r := startRunner(t)
	dir := t.TempDir()
	runs := filepath.Join(dir, "runs")
	if err := r.Start("w", []string{"sh", "-c", "echo x >> " + runs + "; exit 1"}, filepath.Join(dir, "w.log")); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, "a restart", func() bool {
		b, _ := os.ReadFile(runs)
		return strings.Count(string(b), "x") >= 2
	})
}

// A leader that dies on its own (crash, kill -9) must not leave its children
// holding the port the restart needs.
func TestLeaderExitTakesItsGroupDown(t *testing.T) {
	r := startRunner(t)
	dir := t.TempDir()
	childPid := filepath.Join(dir, "child.pid")
	script := "if [ ! -f " + childPid + " ]; then sleep 60 & echo $! > " + childPid + "; exit 1; fi; exec sleep 60"
	if err := r.Start("w", []string{"sh", "-c", script}, filepath.Join(dir, "w.log")); err != nil {
		t.Fatal(err)
	}
	var child int
	waitUntil(t, "child pid file", func() bool {
		b, err := os.ReadFile(childPid)
		child, _ = strconv.Atoi(strings.TrimSpace(string(b)))
		return err == nil && child > 0
	})
	waitUntil(t, "orphaned child to die", func() bool { return !alive(child) })
}

func TestStartReplacesRunningProcess(t *testing.T) {
	r := startRunner(t)
	log := filepath.Join(t.TempDir(), "w.log")
	if err := r.Start("w", []string{"sleep", "60"}, log); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, "first pid", func() bool { return alive(r.PID("w")) })
	first := r.PID("w")
	if err := r.Start("w", []string{"sleep", "61"}, log); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, "first to die", func() bool { return !alive(first) })
	waitUntil(t, "second pid", func() bool { p := r.PID("w"); return alive(p) && p != first })
	if got := r.Names(); len(got) != 1 || got[0] != "w" {
		t.Fatalf("Names() = %v, want [w]", got)
	}
}

func TestStopUnknownNameFails(t *testing.T) {
	r := startRunner(t)
	if err := r.Stop("nope"); err == nil {
		t.Fatal("Stop of unknown name returned nil")
	}
}

func TestShutdownStopsEverything(t *testing.T) {
	r := New(t.TempDir())
	r.stopTimeout = 2 * time.Second
	ctx, cancel := context.WithCancel(context.Background())
	done := r.ServeBackground(ctx)
	if err := r.Start("w", []string{"sleep", "60"}, filepath.Join(t.TempDir(), "w.log")); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, "pid", func() bool { return alive(r.PID("w")) })
	pid := r.PID("w")
	cancel()
	<-done
	waitUntil(t, "process to die on shutdown", func() bool { return !alive(pid) })
}
