package config

import (
	"path/filepath"
	"testing"
)

// The native PHP runtime serves instances, with their values under lerd's run
// directory, while the container runtime keeps them in the VM.
func TestSiteInstances_servedOnTheNativeRuntime(t *testing.T) {
	setConfigDir(t)
	dir := t.TempDir()
	writeProjectFile(t, dir, ".lerd.yaml", "instances:\n  eu: {}\n")
	site := Site{Name: "acme", Domains: []string{"acme.test"}, Path: dir}

	cfg, _ := LoadGlobal()
	cfg.PHP.Runtime = PHPRuntimeNative
	if err := SaveGlobal(cfg); err != nil {
		t.Fatal(err)
	}
	if all, err := site.Instances(); err != nil || len(all) != 1 {
		t.Fatalf("on the native runtime Instances() = %v, %v, want eu", all, err)
	}
	if got, want := ProvidedEnvFile("acme@eu"), filepath.Join(RunDir(), "env", "acme@eu.env"); got != want {
		t.Errorf("ProvidedEnvFile = %q, want %q", got, want)
	}

	cfg.PHP.Runtime = PHPRuntimeContainer
	if err := SaveGlobal(cfg); err != nil {
		t.Fatal(err)
	}
	if got := ProvidedEnvFile("acme@eu"); got != "" {
		t.Errorf("on the container runtime ProvidedEnvFile = %q, want none on the Mac", got)
	}
}

// env_provider stays refused on the native runtime.
func TestNativePHPUnsupported_wordsEnvProvidersRefusal(t *testing.T) {
	setConfigDir(t)
	cfg, _ := LoadGlobal()
	cfg.PHP.Runtime = PHPRuntimeNative
	if err := SaveGlobal(cfg); err != nil {
		t.Fatal(err)
	}
	if err := NativePHPUnsupported("env_provider"); err == nil || err.Error() != "env_provider is not supported on the native PHP runtime yet" {
		t.Errorf("NativePHPUnsupported = %v", err)
	}
}
