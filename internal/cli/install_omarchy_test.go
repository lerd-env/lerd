package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func fakeOmarchy(t *testing.T) (calls *[]string, trayOff *bool, home string) {
	t.Helper()
	home, bin := t.TempDir(), t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("PATH", bin)
	if err := os.WriteFile(filepath.Join(bin, "omarchy-plugin-add"), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	calls, trayOff = &[]string{}, new(bool)
	wasRun, wasTray := runOmarchy, omarchyTrayOff
	t.Cleanup(func() { runOmarchy, omarchyTrayOff = wasRun, wasTray })
	runOmarchy = func(args ...string) error { *calls = append(*calls, strings.Join(args, " ")); return nil }
	omarchyTrayOff = func() error { *trayOff = true; return nil }
	return
}

func TestOmarchyGetsGlanceInPlaceOfTheTray(t *testing.T) {
	calls, trayOff, _ := fakeOmarchy(t)
	setupOmarchy()
	if !*trayOff || len(*calls) != 1 || (*calls)[0] != "omarchy-plugin-add "+glancePluginRepo+" --enable --yes" {
		t.Errorf("tray off %v, %v", *trayOff, *calls)
	}
}

func TestOmarchyKeepsAGlanceAlreadyThere(t *testing.T) {
	calls, trayOff, home := fakeOmarchy(t)
	_ = os.MkdirAll(filepath.Join(home, ".config/omarchy/plugins", glancePluginID), 0o755)
	setupOmarchy()
	if !*trayOff || len(*calls) != 0 {
		t.Errorf("tray off %v, %v", *trayOff, *calls)
	}
}

func TestOffOmarchyNothingHappens(t *testing.T) {
	calls, trayOff, _ := fakeOmarchy(t)
	t.Setenv("PATH", t.TempDir())
	setupOmarchy()
	if *trayOff || len(*calls) != 0 {
		t.Errorf("tray off %v, %v", *trayOff, *calls)
	}
}
