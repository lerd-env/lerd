package cli

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/geodro/lerd/internal/config"
)

// On the native runtime an instance's values go to an owner-only file under
// lerd's run dir, never through the Podman Machine, and env_provider, whose
// output is secret, stays refused.
func TestRefreshProvidedEnv_nativeWritesInstanceValuesLocally(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_DATA_HOME", filepath.Join(home, "data"))
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "config"))
	orig := providedEnvSSH
	providedEnvSSH = func(string, []byte, *bytes.Buffer) error { return errors.New("no VM on the native runtime") }
	t.Cleanup(func() { providedEnvSSH = orig })

	cfg, _ := config.LoadGlobal()
	cfg.PHP.Runtime = config.PHPRuntimeNative
	if err := config.SaveGlobal(cfg); err != nil {
		t.Fatal(err)
	}
	app := filepath.Join(home, "acme")
	if err := os.MkdirAll(app, 0755); err != nil {
		t.Fatal(err)
	}
	writeLerdYAML := func(body string) {
		if err := os.WriteFile(filepath.Join(app, ".lerd.yaml"), []byte(body), 0644); err != nil {
			t.Fatal(err)
		}
	}
	writeLerdYAML("instances:\n  eu: {}\n")
	site := config.Site{Name: "acme", Domains: []string{"acme.test"}, Path: app}
	if err := config.AddSite(site); err != nil {
		t.Fatal(err)
	}

	if err := refreshProvidedEnv(site, false); err != nil {
		t.Fatalf("refreshProvidedEnv: %v", err)
	}
	file := filepath.Join(config.RunDir(), "env", "acme@eu.env")
	info, err := os.Stat(file)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("values file %s: %v, %v; want mode 0600", file, info, err)
	}
	if dir, err := os.Stat(filepath.Dir(file)); err != nil || dir.Mode().Perm() != 0o700 {
		t.Errorf("values dir: %v, %v; want mode 0700", dir, err)
	}

	writeLerdYAML("env_provider: echo SECRET=1\ninstances:\n  eu: {}\n")
	if err := refreshProvidedEnv(site, true); err == nil || err.Error() != "env_provider is not supported on the native PHP runtime yet" {
		t.Errorf("refreshProvidedEnv with env_provider = %v, want the native refusal", err)
	}
	if _, err := os.Stat(filepath.Join(config.RunDir(), "env", "acme.env")); !os.IsNotExist(err) {
		t.Errorf("env_provider output reached disk: %v", err)
	}
}
