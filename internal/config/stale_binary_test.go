package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func useExecutable(t *testing.T, path string, started time.Time) {
	t.Helper()
	prevExe, prevStart := executableFn, processStart
	executableFn = func() (string, error) { return path, nil }
	processStart = started
	t.Cleanup(func() { executableFn, processStart = prevExe, prevStart })
}

// A process whose binary was replaced after it started runs code that may not
// know every setting, so it must not rewrite the config.
func TestSaveGlobalRefusesFromAReplacedBinary(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("XDG_DATA_HOME", "")
	exe := filepath.Join(t.TempDir(), "lerd")
	if err := os.WriteFile(exe, []byte("new build"), 0o755); err != nil {
		t.Fatal(err)
	}
	cfg := &GlobalConfig{}

	useExecutable(t, exe, time.Now().Add(-time.Hour))
	if err := SaveGlobal(cfg); err == nil || !strings.Contains(err.Error(), "restart") {
		t.Errorf("err = %v, want a refusal that says to restart", err)
	}
	if _, err := os.Stat(GlobalConfigFile()); err == nil {
		t.Error("a replaced binary wrote the config")
	}

	useExecutable(t, filepath.Join(t.TempDir(), "gone"), time.Now().Add(-time.Hour))
	if err := SaveGlobal(cfg); err == nil {
		t.Error("a binary deleted since start must refuse too")
	}

	useExecutable(t, exe, time.Now().Add(time.Hour))
	if err := SaveGlobal(cfg); err != nil {
		t.Errorf("the current binary must save: %v", err)
	}
}
