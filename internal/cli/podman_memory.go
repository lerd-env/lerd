package cli

import (
	"fmt"
	"os"
	"strconv"
	"strings"

	"github.com/geodro/lerd/internal/config"
)

// recommendedVMMemoryMiB picks Podman Machine memory based on host RAM and
// the active worker runtime mode. 8 GB is the minimum host RAM tier; anything
// below (including detection failures) uses the 8 GB values.
//
// Container mode (workers each get a dedicated container): max 6144 MiB.
// Exec mode (workers share the FPM container): max 4096 MiB — a ⅔ ratio
// applied proportionally across all tiers.
//
//	Host RAM      Container   Exec
//	≤ 8 GB         3072 MiB  2048 MiB
//	9 – 31 GB      4096 MiB  3072 MiB
//	≥ 32 GB        6144 MiB  4096 MiB
//
// int64 matches strconv.ParseInt at the comparison site.
func recommendedVMMemoryMiB(hostMemoryGiB int, execMode bool) int64 {
	switch {
	case hostMemoryGiB >= 32:
		if execMode {
			return 4096
		}
		return 6144
	case hostMemoryGiB >= 9:
		if execMode {
			return 3072
		}
		return 4096
	default: // ≤ 8 GB or detection failed — 8 GB is the floor
		if execMode {
			return 2048
		}
		return 3072
	}
}

const (
	nativeVMMemoryMiB = 2048 // under native PHP the VM only runs services
	minVMMemoryMiB    = 2048
	vmMemoryStepMiB   = 512
)

// pickedMachineMiB is the size picked in the install wizard, for the machine the
// same run starts before anything is saved.
var pickedMachineMiB int64

// machineMemoryTargetMiB is the size lerd start raises a smaller VM to: the one
// picked with `lerd machine memory`, else the recommendation for this host and
// runtime. install.sh sets LERD_PHP_RUNTIME before native is saved.
func machineMemoryTargetMiB(cfg *config.GlobalConfig, hostGiB int) int64 {
	if pickedMachineMiB > 0 {
		return pickedMachineMiB
	}
	if cfg != nil && cfg.MachineMemoryMiB > 0 {
		return cfg.MachineMemoryMiB
	}
	if os.Getenv("LERD_PHP_RUNTIME") == config.PHPRuntimeNative ||
		(cfg != nil && cfg.PHPRuntimeMode() == config.PHPRuntimeNative) {
		return nativeVMMemoryMiB
	}
	execMode := cfg != nil && cfg.WorkerExecMode() != config.WorkerExecModeContainer
	return recommendedVMMemoryMiB(hostGiB, execMode)
}

// raisedVMMemoryMiB is the size to offer a VM that ran out of memory: 2 GB
// more, but never past half the host's RAM so macOS keeps room of its own.
// 0 when there is nothing more to give or the host size is unknown.
func raisedVMMemoryMiB(currentMiB int64, hostMemoryGiB int) int64 {
	ceiling := int64(hostMemoryGiB) * 1024 / 2
	next := min(currentMiB+2048, ceiling)
	if next <= currentMiB {
		return 0
	}
	return next
}

// MachineSize is the VM's memory and the range the dashboard slider offers.
// ContainerMiB is the recommendation for container PHP; below it native is advised.
type MachineSize struct {
	CurrentMiB   int64 `json:"current_mib"`
	MinMiB       int64 `json:"min_mib"`
	MaxMiB       int64 `json:"max_mib"` // 0: host size unknown, nothing to offer
	StepMiB      int64 `json:"step_mib"`
	ContainerMiB int64 `json:"container_mib"`
}

func machineSizeFor(currentMiB int64, hostGiB int, execMode bool) MachineSize {
	ceiling := int64(hostGiB) * 1024 / 2 / vmMemoryStepMiB * vmMemoryStepMiB
	if ceiling < minVMMemoryMiB {
		ceiling = 0
	}
	return MachineSize{
		CurrentMiB:   currentMiB,
		MinMiB:       minVMMemoryMiB,
		MaxMiB:       ceiling,
		StepMiB:      vmMemoryStepMiB,
		ContainerMiB: recommendedVMMemoryMiB(hostGiB, execMode),
	}
}

// parseMachineGB reads a size in GB, whole or in half GB steps, as MiB.
func parseMachineGB(s string) (int64, error) {
	gb, err := strconv.ParseFloat(s, 64)
	mib := int64(gb * 1024)
	if err != nil || gb <= 0 || float64(mib) != gb*1024 || mib%vmMemoryStepMiB != 0 {
		return 0, fmt.Errorf("%q is not a size in GB, use whole or half GB like 4 or 2.5", s)
	}
	return mib, nil
}

func formatGB(mib int64) string {
	return strconv.FormatFloat(float64(mib)/1024, 'f', -1, 64)
}

// MachineMemory is the Podman Machine's out-of-memory record since it booted.
type MachineMemory struct {
	Kills        []string `json:"kills"`
	CurrentMiB   int64    `json:"current_mib,omitempty"`
	SuggestedMiB int64    `json:"suggested_mib,omitempty"` // 0: nothing more to give
}

// Summary says how often the VM ran out of memory and what the kernel killed.
func (st MachineMemory) Summary() string {
	return fmt.Sprintf("ran out of memory %d times since it booted (%s)", len(st.Kills), strings.Join(dedupeStrings(st.Kills), ", "))
}

// Hint is the command that gives the VM more memory, or what to do instead
// when the host has none left to give.
func (st MachineMemory) Hint() string {
	if st.CurrentMiB == 0 {
		return "could not read the VM's memory size; run `lerd machine memory` again"
	}
	if st.SuggestedMiB == 0 {
		return "this Mac has no more memory to give it; stop sites or workers you are not using"
	}
	return "lerd machine memory " + formatGB(st.SuggestedMiB)
}
