package cli

import (
	"strings"
	"testing"

	"github.com/geodro/lerd/internal/podman"
)

// The exec routes hand podman their own PATH, which replaces the container's,
// so the opt-in bun has to be in the one they build or a bare `bun` resolves
// for a request and not for `lerd php` or a console command.
func TestContainerExecEnvArgs_KeepsBunOnPath(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir()) // no cached Node build from this machine
	args := strings.Join(containerExecEnvArgs("/home/u/site"), " ")
	want := "PATH=/home/u/site/vendor/bin:" + podman.ContainerPath + ":"
	if !strings.Contains(args, want) {
		t.Errorf("env args = %q, want a PATH built from %q", args, want)
	}
}

// ssh in the container ignores HOME and would only read root's known_hosts,
// so every exec route has to hand it the user's own file.
func TestContainerExecEnvArgs_PointsSSHAtTheUserKnownHosts(t *testing.T) {
	t.Setenv("HOME", "/home/u")
	args := strings.Join(containerExecEnvArgs("/home/u/site"), " ")
	want := "GIT_SSH_COMMAND=ssh -o UserKnownHostsFile='/home/u/.ssh/known_hosts'"
	if !strings.Contains(args, want) {
		t.Errorf("env args = %q, want %q", args, want)
	}
}

// A host worker's shims carry its tag into the container, by name only so
// podman reads the value from lerd's own environment.
func TestContainerExecEnvArgs_ForwardsTheWorkerTag(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	if args := strings.Join(containerExecEnvArgs("/home/u/site"), " "); strings.Contains(args, "LERD_WORKER") {
		t.Errorf("env args = %q, want no tag outside a worker", args)
	}
	t.Setenv("LERD_WORKER", "lerd-vite-demo")
	if args := strings.Join(containerExecEnvArgs("/home/u/site"), " "); !strings.Contains(args, "--env LERD_WORKER ") && !strings.HasSuffix(args, "--env LERD_WORKER") {
		t.Errorf("env args = %q, want the worker tag forwarded by name", args)
	}
}
