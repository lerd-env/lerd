package nginx

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/geodro/lerd/internal/config"
)

// lerd-nginx bind-mounts nginx.conf as a single file, which stays tied to the
// file it was started with. Replacing it lost the file inside the container.
func TestEnsureNginxConfig_rewritesTheContainersFileInPlace(t *testing.T) {
	setupConfD(t)
	if err := EnsureNginxConfig(); err != nil {
		t.Fatalf("EnsureNginxConfig: %v", err)
	}
	path := filepath.Join(config.NginxDir(), "nginx.conf")
	if err := os.WriteFile(path, []byte("stale"), 0o644); err != nil {
		t.Fatal(err)
	}
	before, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}

	if err := EnsureNginxConfig(); err != nil {
		t.Fatalf("EnsureNginxConfig: %v", err)
	}
	after, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if !os.SameFile(before, after) {
		t.Error("nginx.conf was replaced rather than rewritten, so a running lerd-nginx loses it")
	}
	if conf := readConf(t, path); !strings.Contains(conf, "http {") {
		t.Errorf("nginx.conf was not rewritten:\n%s", conf)
	}
}
