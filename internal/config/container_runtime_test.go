package config

import "testing"

func TestContainerRuntimeMode(t *testing.T) {
	cases := []struct {
		value, goos, goarch, want string
	}{
		{"", "darwin", "arm64", ContainerRuntimePodman},
		{"apple", "darwin", "arm64", ContainerRuntimeApple},
		{"podman", "darwin", "arm64", ContainerRuntimePodman},
		{"bogus", "darwin", "arm64", ContainerRuntimePodman},
		{"apple", "darwin", "amd64", ContainerRuntimePodman},
		{"apple", "linux", "arm64", ContainerRuntimePodman},
	}
	for _, c := range cases {
		cfg := &GlobalConfig{}
		cfg.Container.Runtime = c.value
		if got := cfg.containerRuntimeModeOn(c.goos, c.goarch); got != c.want {
			t.Errorf("runtime %q on %s/%s = %q, want %q", c.value, c.goos, c.goarch, got, c.want)
		}
	}
	var nilCfg *GlobalConfig
	if got := nilCfg.containerRuntimeModeOn("darwin", "arm64"); got != ContainerRuntimePodman {
		t.Errorf("nil config = %q, want podman", got)
	}
}
