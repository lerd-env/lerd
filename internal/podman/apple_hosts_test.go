package podman

import (
	"os"
	"strings"
	"testing"

	"github.com/geodro/lerd/internal/config"
)

// Apple has no name service between containers, so each running service's
// IP goes into the shared hosts file, rewritten in place so a running
// container's bind mount keeps seeing it.
func TestWriteContainerHostsMapsAppleServices(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("XDG_CONFIG_HOME", tmp)
	t.Setenv("XDG_DATA_HOME", tmp)
	prev := AppleServiceHostsFn
	AppleServiceHostsFn = func() (string, map[string]string, bool) {
		return "192.168.64.1", map[string]string{"lerd-redis": "192.168.64.9", "lerd-mysql": "192.168.64.7"}, true
	}
	t.Cleanup(func() { AppleServiceHostsFn = prev })

	if err := os.MkdirAll(config.DataDir(), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(config.ContainerHostsFile(), []byte("old\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	before, _ := os.Stat(config.ContainerHostsFile())
	if err := WriteContainerHosts(); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(config.ContainerHostsFile())
	got := string(b)
	for _, want := range []string{
		"192.168.64.1 host.containers.internal",
		"192.168.64.7 lerd-mysql\n192.168.64.9 lerd-redis\n",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("hosts missing %q:\n%s", want, got)
		}
	}
	after, _ := os.Stat(config.ContainerHostsFile())
	if !os.SameFile(before, after) {
		t.Error("the hosts file must be rewritten in place, not replaced")
	}
}

func TestAppleArgsSpellsLogsFlags(t *testing.T) {
	got := strings.Join(appleArgs([]string{"logs", "--timestamps", "--tail", "50", "--since", "2026-01-01", "-f", "lerd-mysql"}), " ")
	if got != "logs -n 50 -f lerd-mysql" {
		t.Errorf("appleArgs = %q", got)
	}
	if got := strings.Join(appleArgs([]string{"exec", "-i", "lerd-mysql", "sh"}), " "); got != "exec -i lerd-mysql sh" {
		t.Errorf("exec must pass through unchanged, got %q", got)
	}
}

func TestContainerChecksAskAppleForAppleUnits(t *testing.T) {
	prevUnit, prevState := AppleUnitFn, AppleStateFn
	AppleUnitFn = func(name string) bool { return name == "lerd-mysql" }
	AppleStateFn = func(string) string { return "active" }
	t.Cleanup(func() { AppleUnitFn, AppleStateFn = prevUnit, prevState })
	if ok, _ := ContainerExists("lerd-mysql"); !ok {
		t.Error("ContainerExists must ask Apple for an Apple unit")
	}
	if ok, _ := ContainerRunning("lerd-mysql"); !ok {
		t.Error("ContainerRunning must ask Apple for an Apple unit")
	}
	if running, known := ContainerRunningKnown("lerd-mysql"); !running || !known {
		t.Error("ContainerRunningKnown must ask Apple for an Apple unit")
	}
}

func TestParseAppleImageDigest(t *testing.T) {
	out := `[{"configuration":{"descriptor":{"digest":"sha256:1f1a"},"name":"docker.io/axllent/mailpit:latest"},"id":"1f1a"}]`
	if got := parseAppleImageDigest([]byte(out)); len(got) != 1 || got[0] != "sha256:1f1a" {
		t.Errorf("parseAppleImageDigest = %v", got)
	}
	if got := parseAppleImageDigest([]byte(`[]`)); got != nil {
		t.Errorf("no image must give no digest, got %v", got)
	}
}

func TestApplePullArgsLimitsThePlatform(t *testing.T) {
	got := strings.Join(applePullArgs("redis:7"), " ")
	if !strings.HasPrefix(got, "image pull --platform linux/") || !strings.HasSuffix(got, "redis:7") {
		t.Errorf("applePullArgs = %q, want one platform named", got)
	}
}
