package cli

import "testing"

// Ondemand PHP-FPM children follow the idle timeout, so changing it reloads the
// pools (ReloadFPMPools itself does nothing while ondemand is off).
func TestSetIdleTimeoutReloadsThePHPFPMPools(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", tmp)
	t.Setenv("XDG_DATA_HOME", tmp)
	calls := 0
	old := reloadFPMPools
	reloadFPMPools = func() error { calls++; return nil }
	t.Cleanup(func() { reloadFPMPools = old })

	if err := setIdleTimeout("10m"); err != nil {
		t.Fatalf("setIdleTimeout: %v", err)
	}
	if calls != 1 {
		t.Errorf("reloadFPMPools called %d times, want 1", calls)
	}
}
