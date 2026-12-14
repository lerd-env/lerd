package php

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/geodro/lerd/internal/config"
)

// On the native runtime a console command in an app with instances refuses to
// run as no instance, as it does on the container runtime, rather than booting
// on the checkout's own database.
func TestInstanceEnv_nativeRefusesNoInstance(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	cfg, _ := config.LoadGlobal()
	cfg.PHP.Runtime = config.PHPRuntimeNative
	if err := config.SaveGlobal(cfg); err != nil {
		t.Fatal(err)
	}
	app := filepath.Join(tempRoot(t), "app")
	if err := os.MkdirAll(app, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(app, ".lerd.yaml"), []byte("instances:\n  eu: {}\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := config.AddSite(config.Site{Name: "app", Domains: []string{"app.test"}, Path: app}); err != nil {
		t.Fatal(err)
	}
	if env, err := InstanceEnv(app, "", "", []string{"artisan", "migrate"}); err == nil {
		t.Errorf("InstanceEnv without -i = %v, want a refusal naming the instances", env)
	}
	if env, err := InstanceEnv(app, "eu", "", []string{"artisan", "migrate"}); err != nil || len(env) != 2 || env[0] != "LERD_SITE=app" || env[1] != "LERD_INSTANCE=eu" {
		t.Errorf("InstanceEnv -i eu = %v, %v; want LERD_SITE=app LERD_INSTANCE=eu", env, err)
	}
}
