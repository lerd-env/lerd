package unitlog

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/geodro/lerd/internal/config"
)

// Host nginx and native pools run under lerd-supervisor with no plist, and
// write to their log file; reading them from podman would show nothing.
func TestRunnerUnitIsNotAContainer(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("XDG_DATA_HOME", filepath.Join(tmp, "data"))
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmp, "config"))
	if err := os.MkdirAll(config.RunnerUnitDir(), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(config.RunnerUnitDir(), "lerd-nginx.service"), []byte("[Service]\nExecStart=/x/nginx\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if IsContainerUnit("lerd-nginx") {
		t.Error("a runner unit's logs are its log file, not podman's")
	}
}
