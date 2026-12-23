package siteinfo

import (
	"testing"

	"github.com/geodro/lerd/internal/podman"
)

// A FrankenPHP site serving from Apple's runtime reads as running, not stopped.
func TestSiteContainerRunningAsksAppleForAppleUnits(t *testing.T) {
	prevUnit, prevState := podman.AppleUnitFn, podman.AppleStateFn
	podman.AppleUnitFn = func(name string) bool { return name == "lerd-fp-shop" }
	podman.AppleStateFn = func(string) string { return "active" }
	t.Cleanup(func() { podman.AppleUnitFn, podman.AppleStateFn = prevUnit, prevState })
	if running, _ := siteContainerRunning("lerd-fp-shop"); !running {
		t.Error("a FrankenPHP container running on Apple must read as running")
	}
}
