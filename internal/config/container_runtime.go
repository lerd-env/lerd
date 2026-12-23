package config

import "runtime"

// Service container runtimes. Podman is the default and the only one off
// macOS. Apple runs each service in its own small VM, so a stopped service
// hands its memory back to macOS instead of leaving it held by a shared VM.
const (
	ContainerRuntimePodman = "podman"
	ContainerRuntimeApple  = "apple"
)

// ContainerRuntimeMode returns the runtime service containers use on this install.
func (c *GlobalConfig) ContainerRuntimeMode() string {
	return c.containerRuntimeModeOn(runtime.GOOS, runtime.GOARCH)
}

// containerRuntimeModeOn honours apple only where Apple's runtime exists, Apple
// silicon macOS, so a config.yaml synced onto another machine keeps Podman.
func (c *GlobalConfig) containerRuntimeModeOn(goos, goarch string) string {
	if c == nil || goos != "darwin" || goarch != "arm64" {
		return ContainerRuntimePodman
	}
	if c.Container.Runtime == ContainerRuntimeApple {
		return ContainerRuntimeApple
	}
	return ContainerRuntimePodman
}

// AppleContainers reports whether service containers run on Apple's runtime.
// An unreadable config counts as Podman, the runtime every install starts on.
func AppleContainers() bool {
	cfg, err := LoadGlobal()
	return err == nil && cfg.ContainerRuntimeMode() == ContainerRuntimeApple
}
