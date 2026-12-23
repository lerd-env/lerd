package cli

import (
	"reflect"
	"strings"
	"testing"

	"github.com/geodro/lerd/internal/config"
	"github.com/geodro/lerd/internal/podman"
)

// The VM is needed by whatever lerd runs as a container, which leaves out the
// units that run on the host: lerd-dns always, nginx once it moved there.
func TestMachineNeedsDropsHostUnits(t *testing.T) {
	units := []string{"lerd-dns", "lerd-nginx", "lerd-mysql", "lerd-mysql", "lerd-frankenphp-shop"}
	got := machineNeeds(units, true)
	want := []string{"lerd-mysql", "lerd-frankenphp-shop"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("machineNeeds = %v, want %v", got, want)
	}
}

func TestMachineNeedsKeepsContainerNginx(t *testing.T) {
	got := machineNeeds([]string{"lerd-dns", "lerd-nginx"}, false)
	if !reflect.DeepEqual(got, []string{"lerd-nginx"}) {
		t.Errorf("machineNeeds = %v, want nginx in its container to need the VM", got)
	}
}

func TestMachineNeedsNothingOnAHostOnlySetup(t *testing.T) {
	if got := machineNeeds([]string{"lerd-dns", "lerd-nginx"}, true); len(got) != 0 {
		t.Errorf("machineNeeds = %v, want nothing with dns and nginx on the host", got)
	}
}

func TestMachineAutoStopRefusalNamesWhy(t *testing.T) {
	if why := machineAutoStopRefusal("linux", true); !strings.Contains(why, "Linux") {
		t.Errorf("linux refusal = %q, want it to say Linux has no VM", why)
	}
	if why := machineAutoStopRefusal("darwin", false); !strings.Contains(why, "php:runtime native") {
		t.Errorf("container runtime refusal = %q, want it to point at the native runtime", why)
	}
	if why := machineAutoStopRefusal("darwin", true); why != "" {
		t.Errorf("macOS native refusal = %q, want none", why)
	}
}

func TestMachineParkedOnlyWhenOnAllowedAndUnneeded(t *testing.T) {
	cases := []struct {
		name    string
		on      bool
		refusal string
		needs   []string
		want    bool
	}{
		{"off", false, "", nil, false},
		{"refused", true, "linux", nil, false},
		{"needed", true, "", []string{"lerd-mysql"}, false},
		{"parked", true, "", nil, true},
	}
	for _, c := range cases {
		if got := machineParked(c.on, c.refusal, c.needs); got != c.want {
			t.Errorf("%s: machineParked = %v, want %v", c.name, got, c.want)
		}
	}
}

func TestMachineAutoStopSummary(t *testing.T) {
	cases := []struct {
		name    string
		on      bool
		refusal string
		needs   []string
		want    string
	}{
		{"off", false, "", nil, "off"},
		{"refused", true, "no VM here", nil, "no VM here"},
		{"needed", true, "", []string{"lerd-mysql", "lerd-redis"}, "installed, unpaused containers: lerd-mysql, lerd-redis"},
		{"parked", true, "", nil, "installed and unpaused"},
	}
	for _, c := range cases {
		if got := machineAutoStopSummary(c.on, c.refusal, c.needs); !strings.Contains(got, c.want) {
			t.Errorf("%s: summary = %q, want it to mention %q", c.name, got, c.want)
		}
	}
}

// A VM stopped by choice answers no podman call, which is the setting working,
// not podman being broken.
func TestPodmanUnreachableFindingWhenParkedIsInfo(t *testing.T) {
	if status, _, _ := podmanUnreachableFinding(true); status != "info" {
		t.Errorf("parked status = %q, want info", status)
	}
	status, _, hint := podmanUnreachableFinding(false)
	if status != "fail" || hint == "" {
		t.Errorf("unparked status = %q hint = %q, want a failure with a hint", status, hint)
	}
}

// Turning the setting on where it cannot apply is refused with the reason;
// turning it off always works, so a stale key can be cleared anywhere.
func TestSetMachineAutoStopRefusedOffMacNative(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	// A fresh config is the container runtime, so on is refused on every OS.
	err := SetMachineAutoStop(true)
	if err == nil {
		t.Fatal("auto-stop turned on outside macOS native")
	}
	if err := SetMachineAutoStop(false); err != nil {
		t.Errorf("turning auto-stop off failed: %v", err)
	}
}

func parkMachineForTest(t *testing.T, parked bool) {
	t.Helper()
	prev := machineParkedFn
	machineParkedFn = func() bool { return parked }
	t.Cleanup(func() { machineParkedFn = prev })
}

// Container PHP runs every site in the VM, so switching to it while auto-stop
// keeps the VM down is refused with the way out, never started half way.
func TestApplyPHPRuntimeRefusesContainerWhileMachineParked(t *testing.T) {
	calls := fakeSwitch(t, true)
	currentPHPRuntimeFn = func() (string, error) { return config.PHPRuntimeNative, nil }
	parkMachineForTest(t, true)

	err := ApplyPHPRuntime(config.PHPRuntimeContainer)
	if err == nil || !strings.Contains(err.Error(), "lerd machine auto-stop off") {
		t.Fatalf("err = %v, want a refusal pointing at lerd machine auto-stop off", err)
	}
	if len(*calls) != 0 {
		t.Errorf("the switch ran %v while refused", *calls)
	}
}

func TestApplyPHPRuntimeSwitchesToContainerWhenTheMachineIsNeeded(t *testing.T) {
	calls := fakeSwitch(t, true)
	currentPHPRuntimeFn = func() (string, error) { return config.PHPRuntimeNative, nil }
	parkMachineForTest(t, false)

	if err := ApplyPHPRuntime(config.PHPRuntimeContainer); err != nil {
		t.Fatalf("ApplyPHPRuntime: %v", err)
	}
	if len(*calls) != 1 {
		t.Errorf("calls = %v, want the one switch", *calls)
	}
}

// A reinstall can leave a container site with no unit, so the start parks the
// VM, then the restore writes the unit back; the start must boot it then.
func TestRestoredUnitsNeedMachine(t *testing.T) {
	prev := machineParkedFn
	t.Cleanup(func() { machineParkedFn = prev })
	cases := []struct {
		name            string
		parked, stillOK bool
		want            bool
	}{
		{"not parked", false, false, false},
		{"still nothing to run", true, true, false},
		{"restore wrote a container unit", true, false, true},
	}
	for _, c := range cases {
		machineParkedFn = func() bool { return c.stillOK }
		if got := restoredUnitsNeedMachine(c.parked); got != c.want {
			t.Errorf("%s: restoredUnitsNeedMachine = %v, want %v", c.name, got, c.want)
		}
	}
}

func TestMachineNeedsSkipsUnitsOnApple(t *testing.T) {
	prev := podman.AppleUnitFn
	podman.AppleUnitFn = func(u string) bool { return u == "lerd-mysql" }
	t.Cleanup(func() { podman.AppleUnitFn = prev })
	if got := machineNeeds([]string{"lerd-mysql", "lerd-redis"}, true); len(got) != 1 || got[0] != "lerd-redis" {
		t.Errorf("machineNeeds = %v, want only the podman unit", got)
	}
}
