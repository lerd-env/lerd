package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDroppedEnvWarning(t *testing.T) {
	const container = "lerd-php85-fpm"
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, ".env"), []byte("DB_CONNECTION=mysql\nDB_PASSWORD=a\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("DB_CONNECTION", "sqlite")
	t.Setenv("DB_PASSWORD", "hunter2")
	warn := func() map[string]string {
		return map[string]string{
			"console": droppedEnvWarning(dir, container, consoleCmdArgs(dir, container, "artisan", false, []string{"migrate", "--env", "DB_CONNECTION"}, nil), os.Environ()),
			"vendor":  droppedEnvWarning(dir, container, vendorBinExecArgs(dir, container, "vendor/bin/x", nil, false), os.Environ()),
			"shell":   droppedEnvWarning(dir, container, phpShellExecArgs(container, dir, "s", nil), os.Environ()),
		}
	}
	for route, w := range warn() {
		if !strings.Contains(w, "LERD_PASSTHROUGH_ENV=DB_CONNECTION,DB_PASSWORD ") {
			t.Errorf("%s: warning does not say how to pass the variables: %q", route, w)
		}
		if strings.Contains(w, "hunter2") || strings.Contains(w, "sqlite") {
			t.Errorf("%s: warning leaks a value: %q", route, w)
		}
	}

	t.Setenv("LERD_PASSTHROUGH_ENV", "DB_*")
	for route, w := range warn() {
		if w != "" {
			t.Errorf("%s: forwarded variables still reported: %q", route, w)
		}
	}
}
