package podman

import (
	"errors"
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
	prev, prevApple := AppleServiceHostsFn, appleContainersFn
	appleContainersFn = func() bool { return true }
	AppleServiceHostsFn = func() (string, map[string]string, error) {
		return "192.168.64.1", map[string]string{"lerd-redis": "192.168.64.9", "lerd-mysql": "192.168.64.7"}, nil
	}
	t.Cleanup(func() { AppleServiceHostsFn, appleContainersFn = prev, prevApple })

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

func TestParseAppleImageLabel(t *testing.T) {
	out := `[{"variants":[{"config":{"config":{"Labels":{"dev.lerd.hash":"abc"}}}}]}]`
	if got := parseAppleImageLabel([]byte(out), "dev.lerd.hash"); got != "abc" {
		t.Errorf("label = %q", got)
	}
	if got := parseAppleImageLabel([]byte(out), "missing"); got != "" {
		t.Errorf("missing label = %q", got)
	}
}

func TestAppleBuildArgsSizeTheBuildVM(t *testing.T) {
	got := strings.Join(appleBuildArgs([]string{"build", "-t", "x:local", "-f", "Containerfile", "."}), " ")
	if !strings.HasPrefix(got, "build --cpus ") || !strings.Contains(got, "--memory "+appleBuilderMemory+" -t x:local -f Containerfile .") {
		t.Errorf("appleBuildArgs = %q", got)
	}
}

// An exec or logs aimed at a container on Apple goes to Apple's CLI through
// the same wrapper every caller uses; anything else stays with podman.
func TestEngineForRoutesAppleContainers(t *testing.T) {
	prev := AppleUnitFn
	AppleUnitFn = func(u string) bool { return u == "lerd-fp-shop" }
	t.Cleanup(func() { AppleUnitFn = prev })
	cases := []struct {
		args  []string
		apple bool
	}{
		{[]string{"exec", "-i", "-w", "/srv/shop", "--env", "A=1", "lerd-fp-shop", "php", "artisan"}, true},
		{[]string{"exec", "-it", "lerd-redis", "redis-cli"}, false},
		{[]string{"logs", "--tail", "20", "lerd-fp-shop"}, true},
		{[]string{"ps", "-a"}, false},
	}
	for _, c := range cases {
		bin, _ := engineFor(c.args)
		if (bin == AppleBin()) != c.apple {
			t.Errorf("engineFor(%v) = %s, want apple=%v", c.args, bin, c.apple)
		}
	}
}

// A listing that fails while services run on Apple keeps the file as it was:
// falling back to podman's layout would drop the names those services use.
func TestWriteContainerHostsKeepsTheFileWhenAppleCannotList(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("XDG_CONFIG_HOME", tmp)
	t.Setenv("XDG_DATA_HOME", tmp)
	prev, prevApple := AppleServiceHostsFn, appleContainersFn
	appleContainersFn = func() bool { return true }
	AppleServiceHostsFn = func() (string, map[string]string, error) { return "", nil, errors.New("apiserver not answering") }
	t.Cleanup(func() { AppleServiceHostsFn, appleContainersFn = prev, prevApple })
	if err := os.MkdirAll(config.DataDir(), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(config.ContainerHostsFile(), []byte("192.168.64.7 lerd-mysql\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := WriteContainerHosts(); err == nil {
		t.Error("a failed listing must be reported")
	}
	if b, _ := os.ReadFile(config.ContainerHostsFile()); string(b) != "192.168.64.7 lerd-mysql\n" {
		t.Errorf("hosts file changed to %q", b)
	}
}
