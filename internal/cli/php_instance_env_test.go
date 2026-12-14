package cli

import (
	"slices"
	"testing"
)

// The php shim runs as the instance its caller's LERD_INSTANCE names, as the
// native runtime already does, so a doctor check can run as one; unset, the main.
func TestShimInstanceEnv(t *testing.T) {
	dir := instanceSite(t)
	t.Setenv("LERD_INSTANCE", "eu")
	env, err := shimInstanceEnv(dir, []string{"artisan", "migrate:status"})
	if err != nil || !slices.Contains(env, "LERD_INSTANCE=eu") {
		t.Errorf("env = %v, err = %v, want LERD_INSTANCE=eu", env, err)
	}

	t.Setenv("LERD_INSTANCE", "zz")
	if _, err := shimInstanceEnv(dir, []string{"artisan", "migrate:status"}); err == nil {
		t.Error("an undeclared instance should be refused, not run as the main")
	}

	t.Setenv("LERD_INSTANCE", "")
	if env, err := shimInstanceEnv(dir, []string{"artisan", "migrate:status"}); err != nil || env != nil {
		t.Errorf("unset: env = %v, err = %v, want the main", env, err)
	}
}
