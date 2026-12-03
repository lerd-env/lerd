package cli

import (
	"testing"

	"github.com/geodro/lerd/internal/config"
)

// A saved native runtime sizes a VM lerd recreates or resets the same way.
func TestMachineMemoryTargetForSavedNative(t *testing.T) {
	cfg := &config.GlobalConfig{}
	cfg.PHP.Runtime = config.PHPRuntimeNative
	if got := machineMemoryTargetMiB(cfg, 48); got != nativeVMMemoryMiB {
		t.Errorf("saved native: got %d, want %d", got, nativeVMMemoryMiB)
	}
}
