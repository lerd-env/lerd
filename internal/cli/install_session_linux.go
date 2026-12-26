package cli

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"time"
)

// Seams for tests.
var (
	runUserDir     = func() string { return fmt.Sprintf("/run/user/%d", os.Getuid()) }
	userSessionUp  = func() bool { return exec.Command("systemctl", "--user", "show-environment").Run() == nil }
	sessionStartup = 5 * time.Second
)

// joinUserSession makes sure systemctl --user works. A shell opened with su has no
// address for the session, which linger has started by now.
func joinUserSession() error {
	if userSessionUp() {
		return nil
	}
	dir := runUserDir()
	for end := time.Now().Add(sessionStartup); ; time.Sleep(200 * time.Millisecond) {
		if _, err := os.Stat(filepath.Join(dir, "bus")); err == nil {
			_ = os.Setenv("XDG_RUNTIME_DIR", dir)
			_ = os.Setenv("DBUS_SESSION_BUS_ADDRESS", "unix:path="+filepath.Join(dir, "bus"))
			if userSessionUp() {
				return nil
			}
		}
		if time.Now().After(end) {
			return errors.New("no systemd user session, which lerd's services run in: log out, log in as this user directly and run lerd install again")
		}
	}
}
