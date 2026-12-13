package cli

import (
	"testing"

	"github.com/geodro/lerd/internal/config"
)

// The native runtime's host pools are already ondemand and have no container
// to mount into, so turning it on there is refused rather than saved as a
// setting that does nothing.
func TestSetFPMOnDemandRefusesTheNativeRuntime(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", tmp)
	t.Setenv("XDG_DATA_HOME", tmp)
	if err := config.UpdateGlobal(func(c *config.GlobalConfig) { c.PHP.Runtime = config.PHPRuntimeNative }); err != nil {
		t.Fatalf("UpdateGlobal: %v", err)
	}

	if err := SetFPMOnDemand(true); err == nil {
		t.Fatal("SetFPMOnDemand(true) under the native runtime returned no error")
	}
	cfg, err := config.LoadGlobal()
	if err != nil {
		t.Fatalf("LoadGlobal: %v", err)
	}
	if cfg.PHP.FPMOnDemand {
		t.Error("setting saved even though it was refused")
	}
}
