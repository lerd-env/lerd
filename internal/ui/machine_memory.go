package ui

import (
	"encoding/json"
	"net/http"

	"github.com/geodro/lerd/internal/cli"
)

// Seams so the handler can be exercised without a Podman Machine.
var (
	machineMemoryStatusFn = cli.MachineMemoryStatus
	resizeMachineMemoryFn = cli.ResizeMachineMemory
	machineSizeFn         = cli.MachineSizeStatus
)

// handleMachineSize reports the VM's memory and the range the slider offers.
func handleMachineSize(w http.ResponseWriter, r *http.Request) {
	st, err := machineSizeFn()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, st)
}

// handleMachineMemory reports the VM's out-of-memory kills since boot (GET), or
// restarts it with more memory and streams the start that follows (POST).
func handleMachineMemory(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		st, err := machineMemoryStatusFn()
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		writeJSON(w, st)
	case http.MethodPost:
		if !hasHostActionAuthority(r) {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		var body struct {
			MiB int64 `json:"mib"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			http.Error(w, "invalid body", http.StatusBadRequest)
			return
		}
		writeLine, _ := startNDJSONStream(w, r)
		if err := resizeMachineMemoryFn(body.MiB, func(evt cli.StartEvent) { writeLine(evt) }, uiUnit); err != nil {
			writeLine(cli.StartEvent{Phase: "failed", Error: err.Error()})
		}
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}
