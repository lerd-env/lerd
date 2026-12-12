package ui

import (
	"net/http"

	"github.com/geodro/lerd/internal/cli"
)

// Seams: turning auto-stop on can stop the VM, and the state reads the host.
var (
	setMachineAutoStopFn     = cli.SetMachineAutoStop
	machineStoppedByChoiceFn = cli.MachineStoppedByChoice
)

// handleSettingsMachineAutoStop turns auto-stop on or off. On stops a VM that
// runs nothing, so it takes the same authority as the VM memory restart.
func handleSettingsMachineAutoStop(w http.ResponseWriter, r *http.Request) {
	if !hasHostActionAuthority(r) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	enabled, ok := readEnabledBody(w, r)
	if !ok {
		return
	}
	if err := setMachineAutoStopFn(enabled); err != nil {
		writeJSON(w, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeJSON(w, map[string]any{"ok": true, "machine_auto_stop": enabled})
}
