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
	streamRuntimeCommand(w, r, "runtime:install")
}

// handleRuntimeRemove serves POST /api/runtimes/remove?name=: it streams lerd
// runtime:remove, which refuses while a site runs on the runtime.
func handleRuntimeRemove(w http.ResponseWriter, r *http.Request) {
	streamRuntimeCommand(w, r, "runtime:remove")
}

// streamRuntimeCommand runs one runtime command at a time, so an install and
// a removal never race on mise's global config.
func streamRuntimeCommand(w http.ResponseWriter, r *http.Request, command string) {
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
		writeJSON(w, map[string]any{"error": "a runtime is already being installed or removed: " + busyWith})
		return
	}
	defer release()
	streamRun(w, r.Context(), exec.Command(self, command, name), false)
}

// handleRuntimes serves GET /api/runtimes: the runtimes the installed
// definitions declare and whether each is on the machine.
func handleRuntimes(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, lerdcli.ListRuntimes())
}

// handleRuntimesCheck serves POST /api/runtimes/check: asks mise for the newest
// releases past the day-long saved answer, as Node's check does.
func handleRuntimesCheck(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	runtimes, err := lerdcli.CheckRuntimes()
	if err != nil {
		writeJSON(w, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeJSON(w, map[string]any{"ok": true, "runtimes": runtimes})
}

// handleRuntimeDefault serves POST /api/runtimes/default?name=&version=: it
// makes a version mise holds the global default, answering {ok, error}.
func handleRuntimeDefault(w http.ResponseWriter, r *http.Request) {
	if !hasHostActionAuthority(r) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if err := lerdcli.SetRuntimeDefault(r.URL.Query().Get("name"), r.URL.Query().Get("version")); err != nil {
		writeJSON(w, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeJSON(w, map[string]any{"ok": true})
}
