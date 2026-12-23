package ui

import (
	"encoding/json"
	"net/http"

	"github.com/geodro/lerd/internal/cli"
	"github.com/geodro/lerd/internal/config"
	"github.com/geodro/lerd/internal/feedback"
)

var applyContainerRuntimeFn = cli.ApplyContainerRuntime

// containerRuntimeApplies reports whether Apple's runtime can run here: it
// ships for Apple silicon macOS only.
func containerRuntimeApplies(goos, goarch string) bool {
	return goos == "darwin" && goarch == "arm64"
}

// handleSettingsContainerRuntime moves every service container between podman
// and Apple's runtime, streaming the switch's progress as it starts each one.
func handleSettingsContainerRuntime(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	// It installs software and stops every service, so only full host control may.
	if !hasHostActionAuthority(r) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	var body struct {
		Mode string `json:"mode"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		http.Error(w, "invalid body", http.StatusBadRequest)
		return
	}
	if body.Mode != config.ContainerRuntimePodman && body.Mode != config.ContainerRuntimeApple {
		writeJSON(w, map[string]any{"ok": false, "error": "unknown container runtime"})
		return
	}
	sw, done, ok := startPHPBuildStream(w)
	if !ok {
		http.Error(w, "streaming not supported", http.StatusInternalServerError)
		return
	}
	if !feedbackStreaming.CompareAndSwap(false, true) {
		done(map[string]any{"ok": false, "error": errFeedbackBusy})
		return
	}
	defer feedbackStreaming.Store(false)
	restore := feedback.Redirect(sw)
	err := applyContainerRuntimeFn(body.Mode)
	restore()
	sw.flushTail()
	out := map[string]any{"ok": err == nil}
	if err != nil {
		out["error"] = err.Error()
	}
	done(out)
}
