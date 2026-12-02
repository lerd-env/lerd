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
	if err := r.Start("w", Command{Argv: []string{"sh", "-c", "echo hello; exec sleep 60"}, Log: log}); err != nil {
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
	if err := r.Start("w", Command{Argv: []string{"sh", "-c", script}, Log: filepath.Join(dir, "w.log")}); err != nil {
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
	if err := r.Start("w", Command{Argv: []string{"sh", "-c", "trap '' TERM; while :; do sleep 1; done"}, Log: filepath.Join(t.TempDir(), "w.log")}); err != nil {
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
	if err := r.Start("w", Command{Argv: []string{"sh", "-c", "echo x >> " + runs + "; exit 1"}, Log: filepath.Join(dir, "w.log")}); err != nil {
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
	if err := r.Start("w", Command{Argv: []string{"sh", "-c", script}, Log: filepath.Join(dir, "w.log")}); err != nil {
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
	if err := r.Start("w", Command{Argv: []string{"sleep", "60"}, Log: log}); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, "first pid", func() bool { return alive(r.PID("w")) })
	first := r.PID("w")
	if err := r.Start("w", Command{Argv: []string{"sleep", "61"}, Log: log}); err != nil {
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
	if err := r.Start("w", Command{Argv: []string{"sleep", "60"}, Log: filepath.Join(t.TempDir(), "w.log")}); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, "pid", func() bool { return alive(r.PID("w")) })
	pid := r.PID("w")
	cancel()
	<-done
	waitUntil(t, "process to die on shutdown", func() bool { return !alive(pid) })
}

// on-failure is launchd's KeepAlive SuccessfulExit=false: a clean exit (the user
// closed a NativePHP app) is respected, a crash is not.
func TestOnFailureRespectsCleanExit(t *testing.T) {
	r := startRunner(t)
	dir := t.TempDir()
	runs := filepath.Join(dir, "runs")
	if err := r.Start("w", Command{Argv: []string{"sh", "-c", "echo x >> " + runs + "; exit 0"}, Log: filepath.Join(dir, "w.log"), Restart: RestartOnFailure}); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, "the worker to finish", func() bool { return len(r.Names()) == 0 })
	time.Sleep(300 * time.Millisecond)
	if b, _ := os.ReadFile(runs); strings.Count(string(b), "x") != 1 {
		t.Fatalf("ran %d times, want once", strings.Count(string(b), "x"))
	}
}

func TestOnFailureRestartsACrash(t *testing.T) {
	r := startRunner(t)
	dir := t.TempDir()
	runs := filepath.Join(dir, "runs")
	if err := r.Start("w", Command{Argv: []string{"sh", "-c", "echo x >> " + runs + "; exit 3"}, Log: filepath.Join(dir, "w.log"), Restart: RestartOnFailure}); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, "a restart", func() bool {
		b, _ := os.ReadFile(runs)
		return strings.Count(string(b), "x") >= 2
	})
}

func TestNeverRunsOnce(t *testing.T) {
	r := startRunner(t)
	dir := t.TempDir()
	runs := filepath.Join(dir, "runs")
	if err := r.Start("w", Command{Argv: []string{"sh", "-c", "echo x >> " + runs + "; exit 3"}, Log: filepath.Join(dir, "w.log"), Restart: RestartNever}); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, "the worker to finish", func() bool { return len(r.Names()) == 0 })
	time.Sleep(300 * time.Millisecond)
	if b, _ := os.ReadFile(runs); strings.Count(string(b), "x") != 1 {
		t.Fatalf("ran %d times, want once", strings.Count(string(b), "x"))
	}
}

func TestParseRestart(t *testing.T) {
	for in, want := range map[string]Restart{"always": RestartAlways, "on-failure": RestartOnFailure, "no": RestartNever, "": RestartNever} {
		if got, err := ParseRestart(in); err != nil || got != want {
			t.Errorf("ParseRestart(%q) = %v, %v; want %v", in, got, err, want)
		}
	}
	if _, err := ParseRestart("on-abort"); err == nil || !strings.Contains(err.Error(), "on-abort") {
		t.Errorf("an unknown policy must be refused by name, got %v", err)
	}
}

// launchd throttled per job: one worker crash-looping must not hold back the
// restart of another.
func TestCrashLoopDoesNotDelayOtherWorkers(t *testing.T) {
	r := startRunner(t)
	dir := t.TempDir()
	if err := r.Start("loop", Command{Argv: []string{"sh", "-c", "exit 1"}, Log: filepath.Join(dir, "loop.log")}); err != nil {
		t.Fatal(err)
	}
	if err := r.Start("ok", Command{Argv: []string{"sleep", "60"}, Log: filepath.Join(dir, "ok.log")}); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, "ok to run", func() bool { return alive(r.PID("ok")) })
	time.Sleep(time.Second) // let "loop" burn through its failure threshold
	first := r.PID("ok")
	_ = syscall.Kill(-first, syscall.SIGKILL)
	waitUntil(t, "ok to come back without waiting out loop's backoff", func() bool {
		p := r.PID("ok")
		return alive(p) && p != first
	})
}

// The socket serves each request on its own goroutine, so starts can overlap.
func TestConcurrentStartsLeaveOneWorker(t *testing.T) {
	r := startRunner(t)
	dir := t.TempDir()
	runs := filepath.Join(dir, "runs")
	c := Command{Argv: []string{"sh", "-c", "echo $$ >> " + runs + "; exec sleep 60"}, Log: filepath.Join(dir, "w.log")}
	done := make(chan struct{})
	for range 4 {
		go func() { _ = r.Start("w", c); done <- struct{}{} }()
	}
	for range 4 {
		<-done
	}
	time.Sleep(300 * time.Millisecond)
	b, _ := os.ReadFile(runs)
	var live int
	for _, f := range strings.Fields(string(b)) {
		if pid, _ := strconv.Atoi(f); alive(pid) {
			live++
		}
	}
	if live != 1 {
		t.Fatalf("%d workers running after overlapping starts, want 1", live)
	}
}

func TestStopKillsChildThatIgnoresTerm(t *testing.T) {
	r := startRunner(t)
	r.stopTimeout = 300 * time.Millisecond
	dir := t.TempDir()
	childPid := filepath.Join(dir, "child.pid")
	script := "sh -c \"trap '' TERM; while :; do sleep 1; done\" & echo $! > " + childPid + "; wait"
	if err := r.Start("w", Command{Argv: []string{"sh", "-c", script}, Log: filepath.Join(dir, "w.log")}); err != nil {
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
	waitUntil(t, "the child ignoring TERM to be killed", func() bool { return !alive(child) })
}

func TestCommandEnvReachesTheProcess(t *testing.T) {
	r := startRunner(t)
	dir := t.TempDir()
	out := filepath.Join(dir, "out")
	if err := r.Start("w", Command{Argv: []string{"sh", "-c", "echo $LERD_X > " + out + "; exec sleep 60"}, Env: []string{"LERD_X=yes"}, Log: filepath.Join(dir, "w.log")}); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, "env", func() bool { b, _ := os.ReadFile(out); return strings.TrimSpace(string(b)) == "yes" })
}

// A daemon (lerd-ui) can start the Podman Machine, whose processes stay in its
// process group; stopping the daemon must not take the VM with it.
func TestDaemonStopLeavesItsGroupAlone(t *testing.T) {
	r := startRunner(t)
	dir := t.TempDir()
	childPid := filepath.Join(dir, "child.pid")
	script := "sleep 60 & echo $! > " + childPid + "; wait"
	if err := r.Start("w", Command{Argv: []string{"sh", "-c", script}, Log: filepath.Join(dir, "w.log"), Daemon: true}); err != nil {
		t.Fatal(err)
	}
	var child int
	waitUntil(t, "child pid file", func() bool {
		b, err := os.ReadFile(childPid)
		child, _ = strconv.Atoi(strings.TrimSpace(string(b)))
		return err == nil && child > 0
	})
	t.Cleanup(func() { _ = syscall.Kill(child, syscall.SIGKILL) })
	if err := r.Stop("w"); err != nil {
		t.Fatal(err)
	}
	time.Sleep(200 * time.Millisecond)
	if !alive(child) {
		t.Fatal("stopping a daemon must leave the rest of its group running")
	}
}

// The watcher's logout teardown runs for minutes; its own stop timeout must
// hold off the KILL that would cut it short.
func TestCommandStopTimeoutOverridesTheDefault(t *testing.T) {
	r := startRunner(t)
	r.stopTimeout = 100 * time.Millisecond
	dir := t.TempDir()
	done := filepath.Join(dir, "done")
	script := "trap 'sleep 0.5; touch " + done + "; exit 0' TERM; while :; do sleep 0.1; done"
	if err := r.Start("w", Command{Argv: []string{"sh", "-c", script}, Log: filepath.Join(dir, "w.log"), StopTimeout: 3 * time.Second}); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, "pid", func() bool { return alive(r.PID("w")) })
	time.Sleep(200 * time.Millisecond)
	if err := r.Stop("w"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(done); err != nil {
		t.Fatal("the worker was killed before its own stop timeout ran out")
	}
}
