package cli

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func fakeSession(t *testing.T, withBus bool) string {
	dir := t.TempDir()
	if withBus {
		_ = os.WriteFile(filepath.Join(dir, "bus"), nil, 0o600)
	}
	t.Setenv("XDG_RUNTIME_DIR", "")
	t.Setenv("DBUS_SESSION_BUS_ADDRESS", "")
	wasDir, wasUp, wasWait := runUserDir, userSessionUp, sessionStartup
	t.Cleanup(func() { runUserDir, userSessionUp, sessionStartup = wasDir, wasUp, wasWait })
	runUserDir, sessionStartup = func() string { return dir }, time.Millisecond
	userSessionUp = func() bool { return os.Getenv("XDG_RUNTIME_DIR") == dir }
	return dir
}

func TestJoinsTheSessionOfAUserReachedWithSu(t *testing.T) {
	dir := fakeSession(t, true)
	if err := joinUserSession(); err != nil || os.Getenv("DBUS_SESSION_BUS_ADDRESS") != "unix:path="+dir+"/bus" {
		t.Errorf("%v, %q", err, os.Getenv("DBUS_SESSION_BUS_ADDRESS"))
	}
}

func TestNoSessionStopsWithTheWayOut(t *testing.T) {
	fakeSession(t, false)
	if joinUserSession() == nil {
		t.Error("went on without a session")
	}
}
