package ui

import (
	"context"
	"net/http"
	"strings"

	"github.com/geodro/lerd/internal/nativephp"
	"github.com/geodro/lerd/internal/podman"
	"github.com/geodro/lerd/internal/tools"
)

// phpImageState is what the status shows for a PHP version's build: the patch
// it runs and whether a newer one is published.
type phpImageState struct {
	Patch  string
	Update bool
}

// Seams so the cached answer can be tested without podman or the registry.
var (
	phpStateFn          = readPHPState
	refreshPHPBaseFn    = func(version string) any { return podman.RefreshBaseImageFreshness(version) }
	refreshNativePinsFn = func() bool { return tools.RefreshNativePHP(context.Background()) }
)

// readPHPState asks the host build under the native runtime, where the patch
// is the build on disk, and the image and its base otherwise.
func readPHPState(version string, native bool) phpImageState {
	if native {
		patch, update := nativephp.BuildStatusFor(nativePins(), version)
		return phpImageState{Patch: patch, Update: update}
	}
	st := phpImageState{Patch: podman.FPMPHPVersion(version)}
	if base := podman.BaseImageFreshness(version); base != nil {
		st.Update = base.Stale
	}
	return st
}

func phpUnitKey(version string) string {
	return "lerd-php" + strings.ReplaceAll(version, ".", "") + "-fpm"
}

// checkAllPHPUpdates reads every version's update past the cache. The native
// pins are one manifest for every version, so they are fetched once; false
// means they could not be, and the answer is the cached one.
func checkAllPHPUpdates(versions []string, native bool) bool {
	ok := true
	if native {
		ok = refreshNativePinsFn()
	}
	for _, v := range versions {
		if !native {
			refreshPHPBaseFn(v)
		}
		updates.dropFor(phpUnitKey(v))
	}
	return ok
}

// handlePHPCheckUpdates is the PHP page's "Check for updates"; the status
// event that follows carries the answers.
func handlePHPCheckUpdates(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.NotFound(w, r)
		return
	}
	native := nativeRuntimeActive()
	if !checkAllPHPUpdates(installedPHPVersionsFor(native), native) {
		http.Error(w, "could not fetch the published PHP builds", http.StatusBadGateway)
		return
	}
	writeJSON(w, map[string]any{"ok": true})
}

// phpState is a PHP version's state from lerd-ui's hourly cache, keyed by its
// FPM unit, so a rebuild restarting that unit drops it.
func phpState(version string, native bool) phpImageState {
	return cachedUpdate(updates, phpUnitKey(version), func() phpImageState { return phpStateFn(version, native) })
}
