package cli

import (
	"net"
	"testing"
	"time"

	"github.com/geodro/lerd/internal/config"
)

func closedPort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	ln.Close()
	return port
}

// A wake that has to rebuild hands over to the build page as soon as the build
// starts, rather than holding the waking page until the port answers.
func TestWaitForServeOrBuild_stopsWaitingOnceABuildStarts(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	path := t.TempDir()
	port := closedPort(t)
	go func() {
		time.Sleep(300 * time.Millisecond)
		_ = config.WriteBuildState(path, config.BuildState{State: config.BuildStateBuilding, Built: true, Started: time.Now()})
	}()
	start := time.Now()
	waitForServeOrBuild(path, port, 10*time.Second)
	if took := time.Since(start); took > 3*time.Second {
		t.Fatalf("waited %v for a server that is building", took)
	}
}

func TestWaitForServeOrBuild_aFailedBuildEndsTheWaitToo(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	path := t.TempDir()
	_ = config.WriteBuildState(path, config.BuildState{State: config.BuildStateFailed, Finished: time.Now()})
	start := time.Now()
	waitForServeOrBuild(path, closedPort(t), 10*time.Second)
	if took := time.Since(start); took > 3*time.Second {
		t.Fatalf("waited %v on a failed build", took)
	}
}

// An unchanged wake skips the build: the state stays built, and the wait is
// for the port, as it was.
func TestWaitForServeOrBuild_aBuiltCheckoutWaitsForThePort(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	path := t.TempDir()
	_ = config.WriteBuildState(path, config.BuildState{State: config.BuildStateBuilt, Built: true})
	start := time.Now()
	waitForServeOrBuild(path, closedPort(t), 1500*time.Millisecond)
	if took := time.Since(start); took < time.Second {
		t.Fatalf("stopped waiting after %v with nothing listening", took)
	}
}

func TestStopForIdle_putsTheWakingPageUpBeforeTheServerStops(t *testing.T) {
	prevStop, prevSwap := idleStopWorkers, idleSwapDevServerToWaking
	t.Cleanup(func() { idleStopWorkers, idleSwapDevServerToWaking = prevStop, prevSwap })
	var order []string
	idleStopWorkers = func(*config.Site, []string) { order = append(order, "stop") }
	idleSwapDevServerToWaking = func(*config.Site, []string) { order = append(order, "swap") }

	site := &config.Site{Name: "rs", HostPort: 3000, HostCommand: "cargo run"}
	stopForIdle(site, []string{hostProxyWorkerName})
	if len(order) != 2 || order[0] != "swap" || order[1] != "stop" {
		t.Fatalf("order = %v, want the waking page first", order)
	}

	order = nil
	stopForIdle(site, []string{"queue"})
	if len(order) != 1 || order[0] != "stop" {
		t.Fatalf("a site whose dev server keeps running got %v", order)
	}
}

// A build cut off by a stop or an idle suspend leaves "building" on disk; the
// next wake must not take that for a build of its own and stop waiting.
func TestWaitForServeOrBuild_aStaleBuildingStateDoesNotEndTheWait(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	path := t.TempDir()
	_ = config.WriteBuildState(path, config.BuildState{State: config.BuildStateBuilding, Built: true, Started: time.Now().Add(-time.Hour)})
	start := time.Now()
	waitForServeOrBuild(path, closedPort(t), 1500*time.Millisecond)
	if took := time.Since(start); took < time.Second {
		t.Fatalf("a build interrupted an hour ago ended the wait after %v", took)
	}
}
