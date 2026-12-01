package services

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/geodro/lerd/internal/config"
)

func useTempHome(t *testing.T) string {
	t.Helper()
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmp, "config"))
	t.Setenv("XDG_DATA_HOME", filepath.Join(tmp, "data"))
	return tmp
}

func TestRunnerCommandReadsUnitFile(t *testing.T) {
	home := useTempHome(t)
	if err := os.MkdirAll(config.RunnerUnitDir(), 0o755); err != nil {
		t.Fatal(err)
	}
	unit := "[Service]\nExecStart=/bin/sh /path/to/guard.sh\nRestart=always\n"
	if err := os.WriteFile(filepath.Join(config.RunnerUnitDir(), "lerd-vite-acme.service"), []byte(unit), 0o644); err != nil {
		t.Fatal(err)
	}

	argv, logPath, err := RunnerCommand("lerd-vite-acme")
	if err != nil {
		t.Fatal(err)
	}
	if len(argv) != 2 || argv[0] != "/bin/sh" || argv[1] != "/path/to/guard.sh" {
		t.Errorf("argv = %v", argv)
	}
	// Same file the plist wrote to, so the log readers keep working.
	if want := filepath.Join(home, "Library", "Logs", "lerd", "lerd-vite-acme.log"); logPath != want {
		t.Errorf("logPath = %q, want %q", logPath, want)
	}
}

func TestRunnerCommandWithoutUnitFails(t *testing.T) {
	useTempHome(t)
	if _, _, err := RunnerCommand("lerd-vite-missing"); err == nil {
		t.Fatal("want an error for a unit with no file")
	}
}
