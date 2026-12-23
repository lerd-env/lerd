package cli

import (
	"strings"
	"testing"

	"github.com/geodro/lerd/internal/config"
)

// The switch installs Apple's runtime itself rather than leaving the user a command.
func TestAppleRuntimeReadyInstallsTheRuntime(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	cfg := &config.GlobalConfig{}
	cfg.PHP.Runtime = config.PHPRuntimeNative
	prevInstalled, prevInstall, prevStatus := appleInstalledFn, installAppleRuntimeFn, appleRuntimeStatusFn
	t.Cleanup(func() {
		appleInstalledFn, installAppleRuntimeFn, appleRuntimeStatusFn = prevInstalled, prevInstall, prevStatus
	})
	installed := false
	appleInstalledFn = func() bool { return installed }
	installAppleRuntimeFn = func() error { installed = true; return nil }
	appleRuntimeStatusFn = func() error { return nil }
	prevNginx := nginxOnHostFn
	nginxOnHostFn = func() bool { return true }
	t.Cleanup(func() { nginxOnHostFn = prevNginx })
	if err := appleRuntimeReady(cfg); err != nil {
		t.Fatal(err)
	}
	if !installed {
		t.Error("a missing runtime must be installed by the switch")
	}
}

// Container nginx reaches containers over Podman's network, which Apple lacks.
func TestAppleRuntimeReadyNeedsNginxOnTheHost(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	cfg := &config.GlobalConfig{}
	cfg.PHP.Runtime = config.PHPRuntimeNative
	prev := nginxOnHostFn
	t.Cleanup(func() { nginxOnHostFn = prev })
	nginxOnHostFn = func() bool { return false }
	if err := appleRuntimeReady(cfg); err == nil || !strings.Contains(err.Error(), "nginx on the host") {
		t.Errorf("err = %v, want a refusal naming host nginx", err)
	}
}
