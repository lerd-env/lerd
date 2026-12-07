package cli

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/geodro/lerd/internal/config"
)

// stubWindowsSide records which of setup and refresh an install ran, with the
// Windows config present or not.
func stubWindowsSide(t *testing.T, configured bool, setupErr error) *[]string {
	t.Helper()
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	ran := &[]string{}
	prevConf, prevSetup, prevRefresh := windowsSideConfigured, setupWindowsSide, refreshWindowsSideFn
	t.Cleanup(func() {
		windowsSideConfigured, setupWindowsSide, refreshWindowsSideFn = prevConf, prevSetup, prevRefresh
	})
	windowsSideConfigured = func() bool { return configured }
	setupWindowsSide = func() error { *ran = append(*ran, "setup"); return setupErr }
	refreshWindowsSideFn = func() error { *ran = append(*ran, "refresh"); return nil }
	return ran
}

// An uninstall that kept data took the Windows side with it; the reinstall on
// top sets it up again rather than leaving lerd.exe gone.
func TestInstallSetsUpTheWindowsSideAnUninstallKeptDataFor(t *testing.T) {
	ran := stubWindowsSide(t, false, nil)
	if err := rememberWindowsSide(); err != nil {
		t.Fatal(err)
	}
	if err := restoreOrRefreshWindowsSide(); err != nil {
		t.Fatal(err)
	}
	if len(*ran) != 1 || (*ran)[0] != "setup" {
		t.Fatalf("ran %v, want setup", *ran)
	}
	if _, err := os.Stat(filepath.Join(config.ConfigDir(), windowsSideMarker)); !os.IsNotExist(err) {
		t.Fatal("the marker outlived the setup, so every install would run it again")
	}
}

// Without the marker an install only refreshes what is there: a WSL user who
// never set up the Windows side is not given one.
func TestInstallOnlyRefreshesWithoutTheMarker(t *testing.T) {
	ran := stubWindowsSide(t, false, nil)
	if err := restoreOrRefreshWindowsSide(); err != nil {
		t.Fatal(err)
	}
	if len(*ran) != 1 || (*ran)[0] != "refresh" {
		t.Fatalf("ran %v, want refresh", *ran)
	}
}

// A failed setup keeps the marker, so the next install tries again.
func TestAFailedSetupKeepsTheMarker(t *testing.T) {
	stubWindowsSide(t, false, errors.New("no interop"))
	if err := rememberWindowsSide(); err != nil {
		t.Fatal(err)
	}
	if err := restoreOrRefreshWindowsSide(); err == nil {
		t.Fatal("want the setup's error")
	}
	if _, err := os.Stat(filepath.Join(config.ConfigDir(), windowsSideMarker)); err != nil {
		t.Fatal("the marker went with a failed setup")
	}
}

// A Windows side still in place, from a Windows installer that ran wsl:setup
// itself, is refreshed, not set up a second time.
func TestASetUpWindowsSideIsRefreshedEvenWithTheMarker(t *testing.T) {
	ran := stubWindowsSide(t, true, nil)
	if err := rememberWindowsSide(); err != nil {
		t.Fatal(err)
	}
	if err := restoreOrRefreshWindowsSide(); err != nil {
		t.Fatal(err)
	}
	if len(*ran) != 1 || (*ran)[0] != "refresh" {
		t.Fatalf("ran %v, want refresh", *ran)
	}
	if _, err := os.Stat(filepath.Join(config.ConfigDir(), windowsSideMarker)); !os.IsNotExist(err) {
		t.Fatal("the marker stayed for a Windows side that is already back")
	}
}
