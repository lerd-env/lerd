package config

import "testing"

// The native PHP runtime has no tmpfs for the values file an instance's
// requests read, so instances are refused there as env_provider is, with the
// same message, and served again once the install is back on the container.
func TestSiteInstances_refusedOnTheNativeRuntime(t *testing.T) {
	setConfigDir(t)
	dir := t.TempDir()
	writeProjectFile(t, dir, ".lerd.yaml", "instances:\n  eu: {}\n")
	site := Site{Name: "acme", Domains: []string{"acme.test"}, Path: dir}

	cfg, _ := LoadGlobal()
	cfg.PHP.Runtime = PHPRuntimeNative
	if err := SaveGlobal(cfg); err != nil {
		t.Fatal(err)
	}
	all, err := site.Instances()
	if want := "instances: is not supported on the native PHP runtime yet"; err == nil || err.Error() != want || all != nil {
		t.Fatalf("Instances() = %v, %v, want the refusal %q", all, err, want)
	}

	cfg.PHP.Runtime = PHPRuntimeContainer
	if err := SaveGlobal(cfg); err != nil {
		t.Fatal(err)
	}
	if all, err := site.Instances(); err != nil || len(all) != 1 {
		t.Fatalf("on the container runtime Instances() = %v, %v, want eu", all, err)
	}
}

// env_provider's refusal and the instances' come from one helper, so the two
// can never word the same limit differently.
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
