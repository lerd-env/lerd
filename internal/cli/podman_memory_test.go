package cli

import (
	"strings"
	"testing"

	"github.com/geodro/lerd/internal/config"
)

func TestRecommendedVMMemoryMiB(t *testing.T) {
	cases := []struct {
		name     string
		host     int
		execMode bool
		want     int64
	}{
		// container mode
		// container mode
		{"detection failed", 0, false, 3072},
		{"negative invalid", -1, false, 3072},
		{"low-end 4GB", 4, false, 3072},
		{"8GB MacBook", 8, false, 3072},
		{"9GB edge", 9, false, 4096},
		{"16GB laptop", 16, false, 4096},
		{"31GB upper mid", 31, false, 4096},
		{"32GB workstation", 32, false, 6144},
		{"64GB power user", 64, false, 6144},
		// exec mode: ⅔ of container tier (workers share FPM, no per-worker containers)
		{"detection failed exec", 0, true, 2048},
		{"negative invalid exec", -1, true, 2048},
		{"low-end 4GB exec", 4, true, 2048},
		{"8GB MacBook exec", 8, true, 2048},
		{"9GB edge exec", 9, true, 3072},
		{"16GB laptop exec", 16, true, 3072},
		{"31GB upper mid exec", 31, true, 3072},
		{"32GB workstation exec", 32, true, 4096},
		{"64GB power user exec", 64, true, 4096},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := recommendedVMMemoryMiB(c.host, c.execMode); got != c.want {
				t.Errorf("recommendedVMMemoryMiB(%d, execMode=%v) = %d, want %d", c.host, c.execMode, got, c.want)
			}
		})
	}
}

func TestRaisedVMMemoryMiB(t *testing.T) {
	cases := []struct {
		current int64
		hostGiB int
		want    int64
	}{
		{4096, 48, 6144}, // room to spare: 2 GB more
		{4096, 10, 5120}, // capped at half the host
		{8192, 16, 0},    // already at half the host
		{3072, 0, 0},     // host size unknown: offer nothing
	}
	for _, c := range cases {
		if got := raisedVMMemoryMiB(c.current, c.hostGiB); got != c.want {
			t.Errorf("raisedVMMemoryMiB(%d, %d) = %d, want %d", c.current, c.hostGiB, got, c.want)
		}
	}
}

// A failed size lookup must not read as "this Mac has no memory to give".
func TestMachineMemoryHintWhenTheSizeIsUnknown(t *testing.T) {
	st := MachineMemory{Kills: []string{"mysqld"}}
	if got := st.Hint(); !strings.Contains(got, "could not read") {
		t.Errorf("Hint() = %q, want the unknown-size advice", got)
	}
}

func TestMachineMemoryTargetMiB(t *testing.T) {
	if got := machineMemoryTargetMiB(nil, 48); got != 6144 {
		t.Errorf("no config: got %d, want the recommendation 6144", got)
	}
	// A size picked with `lerd machine memory` wins over the recommendation,
	// below it too, or the next start would grow the VM straight back.
	cfg := &config.GlobalConfig{MachineMemoryMiB: 2048}
	if got := machineMemoryTargetMiB(cfg, 48); got != 2048 {
		t.Errorf("picked 2048: got %d", got)
	}
}

// A fresh install that picked native PHP only runs services in the VM, so it
// starts smaller than the container recommendation.
func TestMachineMemoryTargetForANativeInstall(t *testing.T) {
	t.Setenv("LERD_PHP_RUNTIME", "native")
	if got := machineMemoryTargetMiB(nil, 48); got != nativeVMMemoryMiB {
		t.Errorf("native install: got %d, want %d", got, nativeVMMemoryMiB)
	}
	cfg := &config.GlobalConfig{MachineMemoryMiB: 3072}
	if got := machineMemoryTargetMiB(cfg, 48); got != 3072 {
		t.Errorf("a picked size still wins: got %d", got)
	}
}

func TestMachineSizeFor(t *testing.T) {
	got := machineSizeFor(2048, 17, true)
	want := MachineSize{CurrentMiB: 2048, MinMiB: 2048, MaxMiB: 8704, StepMiB: 512, ContainerMiB: 3072}
	if got != want {
		t.Errorf("machineSizeFor = %+v, want %+v", got, want)
	}
	// Host size unknown: no ceiling, so the dashboard offers no slider.
	if got := machineSizeFor(4096, 0, true); got.MaxMiB != 0 {
		t.Errorf("unknown host: MaxMiB = %d, want 0", got.MaxMiB)
	}
}

func TestParseMachineGB(t *testing.T) {
	for in, want := range map[string]int64{"4": 4096, "2.5": 2560} {
		if got, err := parseMachineGB(in); err != nil || got != want {
			t.Errorf("parseMachineGB(%q) = %d, %v, want %d", in, got, err, want)
		}
	}
	for _, in := range []string{"2.3", "abc", "-2"} {
		if _, err := parseMachineGB(in); err == nil {
			t.Errorf("parseMachineGB(%q) accepted, want an error", in)
		}
	}
}

func TestMachineMemoryHintKeepsHalfGB(t *testing.T) {
	st := MachineMemory{Kills: []string{"mysqld"}, CurrentMiB: 2560, SuggestedMiB: 4608}
	if got := st.Hint(); got != "lerd machine memory 4.5" {
		t.Errorf("Hint() = %q", got)
	}
}
