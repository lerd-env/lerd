package cli

import (
	"flag"
	"os"
	"path/filepath"
	"testing"

	"github.com/geodro/lerd/internal/config"
	"github.com/geodro/lerd/internal/nativephp"
	phpDet "github.com/geodro/lerd/internal/php"
)

// The test command runs as no instance. On the native runtime PHP inherits the
// caller's environment, so a shell already running as an instance must not
// hand its LERD_* pairs to the suite, or its database reset hits that instance.
func TestRunNativePHP_testCommandDropsAnInheritedInstance(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_DATA_HOME", filepath.Join(home, "data"))
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "config"))
	t.Setenv("LERD_SITE", "acme")
	t.Setenv("LERD_INSTANCE", "eu")
	t.Setenv("LERD_BRANCH", "feat")
	cfg, _ := config.LoadGlobal()
	cfg.PHP.Runtime = config.PHPRuntimeNative
	if err := config.SaveGlobal(cfg); err != nil {
		t.Fatal(err)
	}
	if err := config.SaveStoreFramework(&config.Framework{Name: "acme", Detect: []config.FrameworkRule{{File: "acme.lock"}}, Test: &config.TestRunner{Command: "php artisan test"}}); err != nil {
		t.Fatal(err)
	}
	app := filepath.Join(home, "acme")
	if err := os.MkdirAll(app, 0o755); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{".lerd.yaml": "instances:\n  eu: {}\n", "acme.lock": ""} {
		if err := os.WriteFile(filepath.Join(app, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := config.AddSite(config.Site{Name: "acme", Domains: []string{"acme.test"}, Path: app, PHPVersion: "8.4"}); err != nil {
		t.Fatal(err)
	}
	// A php that records the instance pairs it was started with.
	if err := os.MkdirAll(filepath.Dir(nativephp.BinaryPath("8.4")), 0o755); err != nil {
		t.Fatal(err)
	}
	script := "#!/bin/sh\necho \"${LERD_SITE-unset} ${LERD_INSTANCE-unset} ${LERD_BRANCH-unset}\" > got\n"
	if err := os.WriteFile(nativephp.BinaryPath("8.4"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	argv := []string{"artisan", "test"}
	env, err := phpDet.InstanceEnv(app, "", os.Getenv("LERD_INSTANCE"), argv)
	if err != nil {
		t.Fatal(err)
	}
	if code, err := runNativePHP(app, "8.4", argv, env); err != nil || code != 0 {
		t.Fatalf("runNativePHP = %d, %v", code, err)
	}
	got, err := os.ReadFile(filepath.Join(app, "got"))
	if err != nil || string(got) != "unset unset unset\n" {
		t.Errorf("the test command saw %q, %v; want no instance pairs", got, err)
	}
}

// Any other run keeps the instance it inherits. On native a host command runs
// php through lerd's shim, which calls `lerd php` with no env of its own, so the
// instance a migration was started as has to reach php through that handoff.
func TestHostCommand_phpShimKeepsTheInstance(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_DATA_HOME", filepath.Join(home, "data"))
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "config"))
	t.Setenv(shimHelperEnv, os.Args[0])
	app := filepath.Join(home, "acme")
	if err := os.MkdirAll(filepath.Join(app, "vendor", "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	// The shim: this test binary, as `lerd php` would run.
	shim := "#!/bin/sh\nexec \"$" + shimHelperEnv + "\" -test.run='^TestNativeShimHelper$' -- \"$@\"\n"
	if err := os.WriteFile(filepath.Join(app, "vendor", "bin", "php"), []byte(shim), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(nativephp.BinaryPath("8.4")), 0o755); err != nil {
		t.Fatal(err)
	}
	php := "#!/bin/sh\necho \"${LERD_SITE-unset} ${LERD_INSTANCE-unset}\" > got\n"
	if err := os.WriteFile(nativephp.BinaryPath("8.4"), []byte(php), 0o755); err != nil {
		t.Fatal(err)
	}

	c, err := nativephp.HostCommand(app, []string{"php", "artisan", "migrate"}, "LERD_SITE=acme", "LERD_INSTANCE=eu")
	if err != nil {
		t.Fatal(err)
	}
	if out, err := c.CombinedOutput(); err != nil {
		t.Fatalf("the host command: %v\n%s", err, out)
	}
	got, err := os.ReadFile(filepath.Join(app, "got"))
	if err != nil || string(got) != "acme eu\n" {
		t.Errorf("php saw %q, %v; want acme eu", got, err)
	}
}

const shimHelperEnv = "LERD_TEST_PHP_SHIM"

// TestNativeShimHelper stands in for `lerd php` when the shim above runs it.
func TestNativeShimHelper(t *testing.T) {
	if os.Getenv(shimHelperEnv) == "" || len(flag.Args()) == 0 {
		t.Skip("run by TestHostCommand_phpShimKeepsTheInstance")
	}
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	code, err := runNativePHP(cwd, "8.4", flag.Args(), nil)
	if err != nil {
		t.Fatal(err)
	}
	os.Exit(code)
}
