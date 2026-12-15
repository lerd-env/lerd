package cli

import (
	"path/filepath"
	"slices"
	"testing"

	"github.com/geodro/lerd/internal/config"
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

// The exported LERD_INSTANCE only says what the shell runs as: PHP outside a
// site, or in one without instances, runs as it would without it.
func TestShimInstanceEnv_exportedWhereItMeansNothing(t *testing.T) {
	dir := instanceSite(t)
	plain := t.TempDir()
	if err := config.AddSite(config.Site{Name: "plain", Path: plain, Domains: []string{"plain.test"}}); err != nil {
		t.Fatal(err)
	}
	t.Setenv("LERD_INSTANCE", "eu")
	for where, cwd := range map[string]string{"outside a site": filepath.Dir(dir), "a site without instances": plain} {
		if env, err := shimInstanceEnv(cwd, []string{"-v"}); err != nil || env != nil {
			t.Errorf("%s: env = %v, err = %v, want neither", where, env, err)
		}
	}
}
