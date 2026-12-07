package cli

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// fakeMacTools answers codesign as signedBy (empty = unsigned) and records calls.
func fakeMacTools(t *testing.T, signedBy string) *[]string {
	t.Helper()
	var calls []string
	prevRun, prevFetch, prevDir := runMacTool, fetchDesktopDMG, macAppsDir
	t.Cleanup(func() { runMacTool, fetchDesktopDMG, macAppsDir = prevRun, prevFetch, prevDir })
	runMacTool = func(name string, args ...string) ([]byte, error) {
		calls = append(calls, filepath.Base(name)+" "+strings.Join(args, " "))
		switch {
		case name == "codesign":
			if !slices.Contains(args, "-R="+desktopSignedBy) || signedBy != desktopTeamID {
				return nil, errors.New("code failed to satisfy specified code requirement(s)")
			}
		case name == "ditto":
			return nil, os.MkdirAll(args[1], 0o755)
		}
		return nil, nil
	}
	fetchDesktopDMG = func(string, string) error { return nil }
	return &calls
}

func TestCopySignedApp_RefusesAnAppSignedByAnyoneElse(t *testing.T) {
	for _, signer := range []string{"", "SOMEONEELSE"} {
		dest := t.TempDir()
		fakeMacTools(t, signer)
		app := filepath.Join(dest, "Lerd.app")
		if err := copySignedApp("/mnt/Lerd.app", dest, app); err == nil {
			t.Errorf("signer %q: want the app refused", signer)
		}
		if _, err := os.Stat(app); err == nil {
			t.Errorf("signer %q: the app was copied anyway", signer)
		}
	}
}

// The check is a code requirement: an Apple-issued certificate for Lerd's team.
func TestDesktopSignedByNeedsAnAppleCertificateForLerdsTeam(t *testing.T) {
	for _, want := range []string{"anchor apple generic", "certificate leaf[subject.OU]", desktopTeamID} {
		if !strings.Contains(desktopSignedBy, want) {
			t.Errorf("requirement %q lacks %q", desktopSignedBy, want)
		}
	}
}

func TestCopySignedApp_CopiesAndRegistersLerdsApp(t *testing.T) {
	dest := t.TempDir()
	calls := fakeMacTools(t, desktopTeamID)
	app := filepath.Join(dest, "Lerd.app")
	if err := copySignedApp("/mnt/Lerd.app", dest, app); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(app); err != nil {
		t.Fatal("the app was not copied")
	}
	if last := (*calls)[len(*calls)-1]; !strings.HasPrefix(last, "lsregister -f") {
		t.Errorf("last call = %q, want the app registered", last)
	}
}

// Lerd.app may be lerd's own launcher, which the app replaces, but never
// another application that happens to share the name.
func TestInstallDesktopApp_LeavesAnotherLerdAppAlone(t *testing.T) {
	dest := t.TempDir()
	fakeMacTools(t, desktopTeamID)
	macAppsDir = dest
	if err := os.MkdirAll(filepath.Join(dest, "Lerd.app"), 0o755); err != nil {
		t.Fatal(err)
	}
	prev := bundleIDOf
	bundleIDOf = func(string) string { return "com.example.other" }
	t.Cleanup(func() { bundleIDOf = prev })

	if err := installDesktopApp(); err == nil || !strings.Contains(err.Error(), "another application") {
		t.Fatalf("err = %v, want it to refuse another application", err)
	}
}

func TestInstallDesktopApp_DetachesTheDMG(t *testing.T) {
	dest := t.TempDir()
	calls := fakeMacTools(t, desktopTeamID)
	macAppsDir = dest
	if err := installDesktopApp(); err != nil {
		t.Fatal(err)
	}
	if last := (*calls)[len(*calls)-1]; !strings.HasPrefix(last, "hdiutil detach") {
		t.Errorf("last call = %q, want the DMG detached", last)
	}
}

// A copy that fails partway must not leave a half app that later installs read
// as installed, nor take the launcher it was about to replace with it.
func TestCopySignedApp_FailedCopyLeavesTheLauncherAlone(t *testing.T) {
	dest := t.TempDir()
	fakeMacTools(t, desktopTeamID)
	inner := runMacTool
	runMacTool = func(name string, args ...string) ([]byte, error) {
		if name == "ditto" {
			_ = os.MkdirAll(filepath.Join(args[1], "Contents"), 0o755)
			return []byte("No space left on device"), errors.New("exit status 1")
		}
		return inner(name, args...)
	}
	app := filepath.Join(dest, "Lerd.app")
	if err := os.MkdirAll(filepath.Join(app, "launcher-marker"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := copySignedApp("/mnt/Lerd.app", dest, app); err == nil {
		t.Fatal("want the failed copy reported")
	}
	if _, err := os.Stat(filepath.Join(app, "launcher-marker")); err != nil {
		t.Error("the launcher was removed by a copy that failed")
	}
	if entries, _ := os.ReadDir(dest); len(entries) != 1 {
		t.Errorf("left behind %d entries, want only the launcher", len(entries))
	}
}
