package cli

import (
	"slices"
	"strings"
	"testing"

	"github.com/geodro/lerd/internal/config"
	"github.com/geodro/lerd/internal/podman"
)

func TestSplitServiceExecArgs(t *testing.T) {
	name, command, err := splitServiceExecArgs([]string{"mysql", "mysql", "-e", "SELECT 1"}, 1)
	if err != nil || name != "mysql" || !slices.Equal(command, []string{"mysql", "-e", "SELECT 1"}) {
		t.Fatalf("got %q %q %v", name, command, err)
	}
	for _, tc := range []struct {
		args []string
		dash int
		want string
	}{
		{[]string{"ls"}, 0, "name the service"},
		{nil, -1, "name the service"},
		{[]string{"mysql"}, 1, "no command given"},
	} {
		if _, _, err := splitServiceExecArgs(tc.args, tc.dash); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%q at %d: got %v, want %q", tc.args, tc.dash, err, tc.want)
		}
	}
}

func TestServiceExecArgs(t *testing.T) {
	got := serviceExecArgs("redis", "redis", true, []string{"redis-cli", "INFO"})
	want := []string{"exec", "-i", "-t", "--user", "redis", "lerd-redis", "redis-cli", "INFO"}
	if !slices.Equal(got, want) {
		t.Fatalf("got %q, want %q", got, want)
	}
	got = serviceExecArgs("mysql", "", false, []string{"--version"})
	want = []string{"exec", "-i", "lerd-mysql", "--version"}
	if !slices.Equal(got, want) {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestCheckServiceExecTarget(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	prevInstalled, prevRunning := serviceExecInstalled, serviceExecRunning
	prevAsleep, prevHeal, prevParked := podman.MachineAsleep, podman.MachineHeal, podman.MachineParked
	t.Cleanup(func() {
		serviceExecInstalled, serviceExecRunning = prevInstalled, prevRunning
		podman.MachineAsleep, podman.MachineHeal, podman.MachineParked = prevAsleep, prevHeal, prevParked
	})
	// On macOS the heal would probe, or restart, the real Podman Machine.
	podman.MachineHeal, podman.MachineParked = nil, nil
	installed := map[string]bool{"mysql": true, "redis": true, "ext": true}
	running := map[string]bool{"lerd-mysql": true}
	serviceExecInstalled = func(name string) bool { return installed[name] }
	serviceExecRunning = func(c string) (bool, error) { return running[c], nil }
	podman.MachineAsleep = nil
	if err := config.SaveCustomService(&config.CustomService{Name: "ext", Family: "redis",
		External: &config.ExternalDB{Host: "cache.lan", Port: 6379}}); err != nil {
		t.Fatal(err)
	}

	if err := checkServiceExecTarget("mysql"); err != nil {
		t.Fatalf("running service refused: %v", err)
	}
	for name, want := range map[string]string{
		"msyql": `unknown service "msyql"`,
		"redis": "lerd-redis is not running",
		"ext":   "external server",
	} {
		if err := checkServiceExecTarget(name); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: got %v, want %q", name, err, want)
		}
	}

	// A VM auto-stop parked runs no container, so it is refused without booting it.
	podman.MachineAsleep = func() bool { return true }
	if err := checkServiceExecTarget("mysql"); err == nil || !strings.Contains(err.Error(), "not running") {
		t.Fatalf("parked VM: got %v", err)
	}
}
