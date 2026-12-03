package ui

import (
	"net/http"
	"os"
	"os/exec"

	lerdcli "github.com/geodro/lerd/internal/cli"
)

// handleRuntimeInstall serves POST /api/runtimes/install?name=: it streams lerd
// runtime:install for a runtime an installed definition declares, a host action
// like the doctor's fixes since it installs on the machine.
func handleRuntimeInstall(w http.ResponseWriter, r *http.Request) {
	if !hasHostActionAuthority(r) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	name := r.URL.Query().Get("name")
	if !lerdcli.RuntimeDeclared(name) {
		writeJSON(w, map[string]any{"error": "no framework lerd knows declares a runtime named " + name})
		return
	}
	self, err := os.Executable()
	if err != nil {
		writeJSON(w, map[string]any{"error": err.Error()})
		return
	}
	release, busyWith, ok := tryAcquireRun("runtime-install", name)
	if !ok {
		w.WriteHeader(http.StatusConflict)
		writeJSON(w, map[string]any{"error": "a runtime is already being installed: " + busyWith})
		return
	}
	defer release()
	streamRun(w, r.Context(), exec.Command(self, "runtime:install", name), false)
}
