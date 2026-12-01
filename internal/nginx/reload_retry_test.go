package nginx

import (
	"errors"
	"os"
	"strings"
	"testing"
	"time"
)

func TestReloadWithRetry_SucceedsAfterTransientFailures(t *testing.T) {
	n := 0
	err := reloadWithRetry(func() error {
		n++
		if n < 3 {
			return errors.New("cannot load certificate: No such file")
		}
		return nil
	}, 5*time.Second)
	if err != nil {
		t.Fatalf("expected success once the reload settles, got %v", err)
	}
	if n != 3 {
		t.Fatalf("expected 3 attempts, got %d", n)
	}
}

func TestReloadWithRetry_ReturnsLastErrorOnTimeout(t *testing.T) {
	want := errors.New("persistent config error")
	err := reloadWithRetry(func() error { return want }, 300*time.Millisecond)
	if !errors.Is(err, want) {
		t.Fatalf("expected the last reload error, got %v", err)
	}
}

func TestReloadWithRetry_SucceedsFirstTry(t *testing.T) {
	n := 0
	err := reloadWithRetry(func() error { n++; return nil }, time.Second)
	if err != nil || n != 1 {
		t.Fatalf("expected one successful attempt, got n=%d err=%v", n, err)
	}
}

// A stopped nginx will not come back inside the retry window, so the caller is
// told immediately instead of stalling for the full timeout.
func TestReloadWithRetry_DoesNotRetryStoppedNginx(t *testing.T) {
	n := 0
	start := time.Now()
	err := reloadWithRetry(func() error { n++; return ErrNotRunning }, 5*time.Second)
	if !errors.Is(err, ErrNotRunning) {
		t.Fatalf("expected ErrNotRunning, got %v", err)
	}
	if n != 1 {
		t.Fatalf("expected a single attempt, got %d", n)
	}
	if time.Since(start) > time.Second {
		t.Fatal("a stopped nginx should fail fast, not burn the retry window")
	}
}

func stubReload(t *testing.T, execErr error, running bool) {
	t.Helper()
	origExec, origRunning := reloadExecFn, containerRunningFn
	reloadExecFn = func() error { return execErr }
	containerRunningFn = func(string) (bool, bool) { return running, true }
	t.Cleanup(func() { reloadExecFn, containerRunningFn = origExec, origRunning })
}

// Reload against a stopped container reports ErrNotRunning rather than the raw
// podman exec failure, so callers can tell "nothing to signal" from "reload
// rejected the config".
func TestReload_StoppedContainerReportsNotRunning(t *testing.T) {
	stubReload(t, errors.New("no such container"), false)

	if err := Reload(); !errors.Is(err, ErrNotRunning) {
		t.Fatalf("expected ErrNotRunning, got %v", err)
	}
}

// A running nginx that rejects the config is a real failure and must surface as
// itself, not be laundered into ErrNotRunning.
func TestReload_RunningContainerSurfacesRealError(t *testing.T) {
	want := errors.New("cannot load certificate")
	stubReload(t, want, true)

	err := Reload()
	if !errors.Is(err, want) {
		t.Fatalf("expected the reload error, got %v", err)
	}
	if errors.Is(err, ErrNotRunning) {
		t.Fatal("a running nginx must not report ErrNotRunning")
	}
}

func TestReload_SuccessSkipsTheRunningCheck(t *testing.T) {
	origExec, origRunning := reloadExecFn, containerRunningFn
	checked := false
	reloadExecFn = func() error { return nil }
	containerRunningFn = func(string) (bool, bool) { checked = true; return true, true }
	t.Cleanup(func() { reloadExecFn, containerRunningFn = origExec, origRunning })

	if err := Reload(); err != nil {
		t.Fatalf("Reload: %v", err)
	}
	if checked {
		t.Error("a successful reload should not pay for an extra inspect")
	}
}

// A store-shipped nginx snippet can carry a directive this nginx build does not
// have. The reload then fails with podman's bare exit status, which says nothing
// about which line is wrong; nginx -t does, and it is the only thing that does.
func TestReload_FailureCarriesConfigTestOutput(t *testing.T) {
	origReload, origRunning, origTest := reloadExecFn, containerRunningFn, configTestFn
	defer func() { reloadExecFn, containerRunningFn, configTestFn = origReload, origRunning, origTest }()

	reloadExecFn = func() error { return errors.New("exit status 1") }
	containerRunningFn = func(string) (bool, bool) { return true, true }
	configTestFn = func() (string, error) {
		return `nginx: [emerg] unknown directive "proxy_ssl_conf_command" in /etc/nginx/sites/app.test.conf:42`, errors.New("exit status 1")
	}

	err := Reload()
	if err == nil {
		t.Fatal("expected the reload to fail")
	}
	if !strings.Contains(err.Error(), "unknown directive") {
		t.Errorf("reload error should carry the nginx -t diagnostics, got %q", err)
	}
}

// A reload that fails because nginx is down must stay ErrNotRunning: callers
// treat it as benign, and nginx -t against a stopped container says nothing.
func TestReload_StoppedContainerSkipsConfigTest(t *testing.T) {
	origReload, origRunning, origTest := reloadExecFn, containerRunningFn, configTestFn
	defer func() { reloadExecFn, containerRunningFn, configTestFn = origReload, origRunning, origTest }()

	called := false
	reloadExecFn = func() error { return errors.New("exit status 1") }
	containerRunningFn = func(string) (bool, bool) { return false, true }
	configTestFn = func() (string, error) { called = true; return "", nil }

	if err := Reload(); !errors.Is(err, ErrNotRunning) {
		t.Fatalf("expected ErrNotRunning, got %v", err)
	}
	if called {
		t.Error("nginx -t should not run against a stopped container")
	}
}

// The retry loop exists for the cert-swap race, where several attempts are
// normal. Running nginx -t on each of them would add an exec per attempt and
// stretch the caller's timeout well past the window it asked for.
func TestReloadWithRetry_DiagnosesOnceNotPerAttempt(t *testing.T) {
	origReload, origRunning, origTest, origPIDs := reloadExecFn, containerRunningFn, configTestFn, nginxWorkerPIDs
	defer func() {
		reloadExecFn, containerRunningFn, configTestFn, nginxWorkerPIDs = origReload, origRunning, origTest, origPIDs
	}()
	nginxWorkerPIDs = func() ([]string, error) { return nil, nil }

	tests := 0
	reloadExecFn = func() error { return errors.New("exit status 1") }
	containerRunningFn = func(string) (bool, bool) { return true, true }
	configTestFn = func() (string, error) { tests++; return "nginx: [emerg] unknown directive", nil }

	if err := ReloadWithRetry(1200 * time.Millisecond); err == nil {
		t.Fatal("expected the reload to fail")
	}
	if tests != 1 {
		t.Errorf("nginx -t ran %d times, want 1", tests)
	}
}

// A site linked or unlinked is reported done when this returns, so it has to
// outlast the workers still serving the previous configuration.
func TestReloadWithRetry_WaitsForTheOldWorkers(t *testing.T) {
	origReload, origRunning, origPIDs := reloadExecFn, containerRunningFn, nginxWorkerPIDs
	defer func() { reloadExecFn, containerRunningFn, nginxWorkerPIDs = origReload, origRunning, origPIDs }()

	reloaded := false
	reloadExecFn = func() error { reloaded = true; return nil }
	containerRunningFn = func(string) (bool, bool) { return true, true }
	reads := 0
	nginxWorkerPIDs = func() ([]string, error) {
		reads++
		if !reloaded || reads < 4 {
			return []string{"10"}, nil
		}
		return []string{"20"}, nil
	}

	if err := ReloadWithRetry(time.Second); err != nil {
		t.Fatalf("ReloadWithRetry: %v", err)
	}
	if reads < 4 {
		t.Errorf("returned after %d worker reads, before the old worker retired", reads)
	}
}

func TestReload_marksWhenNginxHasReloaded(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	prev := reloadExecFn
	t.Cleanup(func() { reloadExecFn = prev })
	reloadExecFn = func() error { return errors.New("exit status 1") }
	before := time.Now().Add(-time.Second)
	_ = reloadOnce()
	if ServesVhostWrittenAt(before) {
		t.Fatal("a failed reload marked nginx as reloaded")
	}
	reloadExecFn = func() error { return nil }
	if err := reloadOnce(); err != nil {
		t.Fatal(err)
	}
	if !ServesVhostWrittenAt(before) {
		t.Fatal("a successful reload left no mark")
	}
	if ServesVhostWrittenAt(time.Now().Add(time.Hour)) {
		t.Fatal("reload counted for a vhost written after it")
	}
}

// An unreachable podman cannot say nginx is stopped, so the reload failure must
// come back as itself rather than as the benign ErrNotRunning.
func TestReload_UnknownContainerStateIsNotErrNotRunning(t *testing.T) {
	origReload, origRunning, origTest := reloadExecFn, containerRunningFn, configTestFn
	defer func() { reloadExecFn, containerRunningFn, configTestFn = origReload, origRunning, origTest }()

	reloadExecFn = func() error { return errors.New("cannot connect to podman") }
	containerRunningFn = func(string) (bool, bool) { return false, false }
	configTestFn = func() (string, error) { return "", nil }

	err := Reload()
	if err == nil || errors.Is(err, ErrNotRunning) {
		t.Fatalf("expected the reload error, got %v", err)
	}
}

// On macOS conf.d reaches nginx over the VM's shared folder, which briefly
// reports a file just renamed over as missing, so the reload retries that.
func TestReload_RetriesAMissingFileOnce(t *testing.T) {
	origExec, origRunning := reloadExecFn, containerRunningFn
	t.Cleanup(func() { reloadExecFn, containerRunningFn = origExec, origRunning })
	n := 0
	reloadExecFn = func() error {
		n++
		if n < 2 {
			return errors.New(`open() "/etc/nginx/conf.d/blog.test.conf" failed (2: No such file or directory)`)
		}
		return nil
	}
	containerRunningFn = func(string) (bool, bool) { return true, true }

	if err := Reload(); err != nil {
		t.Fatalf("expected the retry to succeed, got %v", err)
	}
	if n != 2 {
		t.Fatalf("expected 2 attempts, got %d", n)
	}
}

// A lerd-nginx that lost nginx.conf to a rename (#2816) fails every reload
// until it restarts. Linking reloads through ReloadWithRetry, so the restart
// has to happen there, and counts once the restarted nginx answers a reload.
func TestReloadWithRetry_RestartsAnNginxThatLostItsConfig(t *testing.T) {
	setupConfD(t)
	calls := stubReloadSequence(t,
		errors.New(`nginx: [emerg] open() "/etc/nginx/nginx.conf" failed (2: No such file or directory)`),
		errors.New("container is starting"),
		nil,
	)
	restarted := stubRestartNginx(t)

	if err := ReloadWithRetry(time.Second); err != nil {
		t.Fatalf("ReloadWithRetry after the restart: %v", err)
	}
	if *restarted != 1 || *calls != 3 {
		t.Fatalf("restarts = %d, reloads = %d, want one restart and a reload that answered", *restarted, *calls)
	}
	if _, err := os.Stat(reloadedMarker()); err != nil {
		t.Error("a reload that came back after the restart was not marked served")
	}
}

// A restart that brings up an nginx rejecting its config is not a reload.
func TestReload_FailsWhenTheRestartedNginxRejectsItsConfig(t *testing.T) {
	setupConfD(t)
	stubReloadSequence(t,
		errors.New(`nginx: [emerg] open() "/etc/nginx/nginx.conf" failed (2: No such file or directory)`),
		errors.New(`nginx: [emerg] unknown directive "brotli" in /etc/nginx/conf.d/shop.test.conf:4`),
	)
	stubRestartNginx(t)
	origWait := restartReadyTimeout
	restartReadyTimeout = 300 * time.Millisecond
	t.Cleanup(func() { restartReadyTimeout = origWait })

	err := Reload()
	if err == nil || !strings.Contains(err.Error(), "did not come back") {
		t.Fatalf("Reload = %v, want the restarted nginx's failure", err)
	}
	if _, statErr := os.Stat(reloadedMarker()); statErr == nil {
		t.Error("an nginx that rejected its config was marked served")
	}
}

// stubReloadSequence answers each reload with the next error, repeating the
// last, and returns how many reloads were tried.
func stubReloadSequence(t *testing.T, errs ...error) *int {
	t.Helper()
	calls := 0
	origExec, origRunning, origPIDs := reloadExecFn, containerRunningFn, nginxWorkerPIDs
	reloadExecFn = func() error {
		calls++
		return errs[min(calls, len(errs))-1]
	}
	containerRunningFn = func(string) (bool, bool) { return true, true }
	nginxWorkerPIDs = func() ([]string, error) { return nil, nil }
	t.Cleanup(func() { reloadExecFn, containerRunningFn, nginxWorkerPIDs = origExec, origRunning, origPIDs })
	return &calls
}

// Any other missing file is a config problem a restart would not fix.
func TestReload_LeavesNginxRunningForAnotherMissingFile(t *testing.T) {
	setupConfD(t)
	stubReload(t, errors.New(`nginx: [emerg] open() "/etc/nginx/conf.d/shop.test.conf" failed (2: No such file or directory)`), true)
	restarted := stubRestartNginx(t)

	if err := Reload(); err == nil {
		t.Fatal("a reload missing a vhost should still fail")
	}
	if *restarted != 0 {
		t.Fatal("nginx was restarted for a file a restart cannot bring back")
	}
}

func stubRestartNginx(t *testing.T) *int {
	t.Helper()
	restarts := 0
	origRestart, origTest := restartNginxFn, configTestFn
	restartNginxFn = func() error { restarts++; return nil }
	configTestFn = func() (string, error) { return "", nil }
	t.Cleanup(func() { restartNginxFn, configTestFn = origRestart, origTest })
	return &restarts
}

// A config nginx cannot read is not one its mount lost: restarting would take
// every site down on a file it still cannot open, where a failed reload keeps
// the old config serving.
func TestReload_LeavesNginxRunningWhenItCannotReadItsConfig(t *testing.T) {
	setupConfD(t)
	stubReload(t, errors.New(`nginx: [emerg] open() "/etc/nginx/nginx.conf" failed (13: Permission denied)`), true)
	restarted := stubRestartNginx(t)

	if err := Reload(); err == nil {
		t.Fatal("a reload that cannot read nginx.conf should still fail")
	}
	if *restarted != 0 {
		t.Fatal("nginx was restarted for a config it cannot read")
	}
}
