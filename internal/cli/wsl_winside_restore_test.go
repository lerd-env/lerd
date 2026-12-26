package cli

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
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
	prevOwner := windowsSideOwner
	t.Cleanup(func() { windowsSideOwner = prevOwner })
	windowsSideOwner = func() string { return "" }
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

// A setup that failed after writing the config, a declined admin prompt, is
// tried again on the next install instead of being taken for done.
func TestASetupThatLeftTheConfigBehindIsTriedAgain(t *testing.T) {
	ran := stubWindowsSide(t, false, errors.New("canceled by the user"))
	if err := rememberWindowsSide(); err != nil {
		t.Fatal(err)
	}
	_ = restoreOrRefreshWindowsSide()
	windowsSideConfigured = func() bool { return true }
	setupWindowsSide = func() error { *ran = append(*ran, "setup"); return nil }
	if err := restoreOrRefreshWindowsSide(); err != nil {
		t.Fatal(err)
	}
	if len(*ran) != 2 || (*ran)[1] != "setup" {
		t.Fatalf("ran %v, want setup twice", *ran)
	}
	if _, err := os.Stat(filepath.Join(config.ConfigDir(), windowsSideMarker)); !os.IsNotExist(err) {
		t.Fatal("the marker outlived the completed setup")
	}
}

// A declined administrator prompt reads as what happened and what to run, not
// as PowerShell's error dump.
func TestADeclinedPromptSaysWhatToRun(t *testing.T) {
	stubWindowsSide(t, false, errors.New(`exit status 1: #< CLIXML <S S="Error">Start-Process : The operation was canceled by the user.</S>`))
	if err := rememberWindowsSide(); err != nil {
		t.Fatal(err)
	}
	err := restoreOrRefreshWindowsSide()
	if err == nil || strings.Contains(err.Error(), "CLIXML") || !strings.Contains(err.Error(), "lerd wsl:setup") {
		t.Fatalf("got %v", err)
	}
}

// Installing lerd in a second distro must not put its own lerd.exe and commands
// over the ones Windows runs in the first.
func TestInstallLeavesAnotherDistrosWindowsSideAlone(t *testing.T) {
	ran := stubWindowsSide(t, true, nil)
	prev := windowsSideOwner
	t.Cleanup(func() { windowsSideOwner = prev })
	windowsSideOwner = func() string { return "Ubuntu" }
	if err := rememberWindowsSide(); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := restoreOrRefreshWindowsSide(); err != nil {
			t.Fatal(err)
		}
		if len(*ran) != 0 {
			t.Fatalf("ran %v on another distro's Windows side", *ran)
		}
		_ = os.Remove(windowsSideMarkerPath())
	}
}
