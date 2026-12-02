package tui

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/geodro/lerd/internal/config"
)

// A vite worker under the runner has no plist and no framework-worker prefix;
// without this it was tailed as a container that does not exist.
func TestRunnerUnitTailsItsLogFile(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("XDG_DATA_HOME", filepath.Join(tmp, "data"))
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmp, "config"))
	if err := os.MkdirAll(config.RunnerUnitDir(), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(config.RunnerUnitDir(), "lerd-vite-acme.service"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if !isExecModeUnit("lerd-vite-acme") {
		t.Fatal("a runner unit must tail its log file")
	}
}
