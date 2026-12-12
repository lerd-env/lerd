package cli

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/geodro/lerd/internal/config"
)

// Exec-mode workers (queue, horizon…) run their guard script under the
// watcher's runner, not as a launchd job.
func TestWriteWorkerExecUnit_handsUnitToRunner(t *testing.T) {
	tmp := withTempXDGAndBin(t)
	mgr := &trackingHostMgr{}
	swapMgr(t, mgr)
	runner := swapRunnerWrite(t, nil)
	swapDaemonReload(t)

	if _, err := writeWorkerExecUnit("lerd-queue-acme", "acme", filepath.Join(tmp, "acme"), "", "8.4", "php artisan queue:work", "always", ""); err != nil {
		t.Fatalf("writeWorkerExecUnit: %v", err)
	}
	if mgr.called {
		t.Error("exec worker must not become a launchd plist")
	}
	if runner.unitName != "lerd-queue-acme" {
		t.Errorf("runner unit = %q, want lerd-queue-acme", runner.unitName)
	}
	script := filepath.Join(config.RunDir(), "workers", "lerd-queue-acme.sh")
	if !strings.Contains(runner.unitBody, "ExecStart=/bin/sh '"+script+"'") {
		t.Errorf("unit must run the guard script:\n%s", runner.unitBody)
	}
}
