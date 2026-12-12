package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/geodro/lerd/internal/imagepull"
	"github.com/geodro/lerd/internal/nativephp"
	lerdNode "github.com/geodro/lerd/internal/node"
	"github.com/geodro/lerd/internal/php"
	"github.com/geodro/lerd/internal/podman"
	"github.com/geodro/lerd/internal/tools"
)

// Seams so the checks can be tested without a network.
var (
	nodeStatusesFn = lerdNode.Statuses
	toolStatusesFn = tools.StatusAll
	nginxCheckFn   = podman.CheckNginxUpdate
	phpBaseStaleFn = func(v string) bool {
		st := podman.CheckBaseImageFreshness(v)
		return st != nil && st.Stale
	}
	// The nginx tag is always local, so its new image is sized by name.
	nginxDownloadFn = func() podman.PendingDownload {
		image := podman.ServiceImage(podman.WebServerUnit)
		bytes, _ := imagepull.Size(image)
		return podman.PendingDownload{Image: image, Bytes: bytes}
	}
)

// execRuntimeUpdates reports the PHP, Node, host tool and nginx updates the
// dashboard offers.
func execRuntimeUpdates(map[string]any) (any, *rpcError) {
	ctx := context.Background()
	nginx := map[string]any{}
	behind, err := nginxCheckFn()
	nginx["update_available"] = behind
	if err != nil {
		nginx["error"] = "could not check: " + err.Error()
	}
	out := map[string]any{
		"php":   phpStatuses(),
		"node":  nodeStatusesFn(ctx),
		"tools": toolStatusesFn(ctx),
		"nginx": nginx,
	}
	data, _ := json.MarshalIndent(out, "", "  ")
	return toolOK(string(data)), nil
}

// updateCommands maps an update target to the lerd command that applies it,
// and whether it takes a version.
var updateCommands = map[string]struct {
	cmd          []string
	takesVersion bool
}{
	"php":   {[]string{"php:update"}, true},
	"node":  {[]string{"node:update"}, true},
	"nginx": {[]string{"nginx", "update"}, false},
	"tools": {[]string{"tools:update"}, false},
}

func execRuntimeUpdate(args map[string]any) (any, *rpcError) {
	target, version := strArg(args, "target"), strArg(args, "version")
	u, ok := updateCommands[target]
	if !ok {
		return toolErr(fmt.Sprintf("target %q: want php, node, nginx or tools", target)), nil
	}
	cmd := append([]string{}, u.cmd...)
	if version != "" {
		if !u.takesVersion {
			return toolErr(target + " takes no version"), nil
		}
		cmd = append(cmd, version)
	}
	if gate, err := updateGate(args, target, version); err != nil || gate != nil {
		if err != nil {
			return toolErr(err.Error()), nil
		}
		return gate, nil
	}
	out, err := runLerdLong(cmd...)
	if err != nil {
		return toolErr(stripANSI(out)), nil
	}
	if out == "" {
		out = "Done: lerd " + strings.Join(cmd, " ")
	}
	return toolOK(stripANSI(out)), nil
}

// updateGate discloses the images a php or nginx update would pull and holds
// it for confirm: true; node and tools fetch no image.
func updateGate(args map[string]any, target, version string) (map[string]any, error) {
	switch target {
	case "php":
		var versions []string
		if version != "" {
			versions = []string{version}
		}
		if gate, err := phpRebuildGate(args, versions, "Updating PHP"); err != nil || gate != nil {
			return gate, err
		}
		return phpStaleBaseGate(args, versions)
	case "nginx":
		if boolArg(args, "confirm") {
			return nil, nil
		}
		if behind, err := nginxCheckFn(); !behind && err == nil {
			return nil, nil
		}
		return downloadGate(args, nginxDownloadFn(), "Updating nginx"), nil
	}
	return nil, nil
}

// phpUpdateStatus is one installed PHP version's build and whether a newer
// one is published.
type phpUpdateStatus struct {
	Version string `json:"version"`
	Patch   string `json:"patch,omitempty"`
	Update  bool   `json:"update_available"`
}

// runtimePHPFn lists the versions the current runtime serves: host builds on
// the native runtime, container units otherwise.
var runtimePHPFn = php.InstalledForRuntime

// phpStatusFn asks the host build under the native runtime and the base
// image's registry digest otherwise, the same answers the dashboard shows.
var phpStatusFn = func(version string) phpUpdateStatus {
	st := phpUpdateStatus{Version: version}
	if nativeRuntime() {
		st.Patch, st.Update = nativephp.BuildStatusFor(tools.Load(context.Background()), version)
		return st
	}
	// The patch cache fills in the background, which a one-shot call never sees.
	podman.RefreshFPMPHPVersion(version)
	st.Patch = podman.FPMPHPVersion(version)
	if base := podman.CheckBaseImageFreshness(version); base != nil {
		st.Update = base.Stale
	}
	return st
}

// phpStatuses reports every installed version, or why they could not be listed.
func phpStatuses() any {
	versions, err := runtimePHPFn()
	if err != nil {
		return map[string]string{"error": "could not list PHP versions: " + err.Error()}
	}
	out := make([]phpUpdateStatus, 0, len(versions))
	for _, v := range versions {
		out = append(out, phpStatusFn(v))
	}
	return out
}

// phpStaleBaseGate discloses the versions whose base tag is local but has a
// newer digest published, which the update pulls just as it would a new image.
func phpStaleBaseGate(args map[string]any, versions []string) (map[string]any, error) {
	if boolArg(args, "confirm") || nativeRuntime() {
		return nil, nil
	}
	if len(versions) == 0 {
		var err error
		if versions, err = installedPHPFn(); err != nil {
			return nil, err
		}
	}
	var stale []string
	for _, v := range versions {
		if phpBaseStaleFn(v) {
			d := phpDownloadFn(v)
			stale = append(stale, d.Image+imagepull.Note(d.Bytes))
		}
	}
	if len(stale) == 0 {
		return nil, nil
	}
	return toolErr(fmt.Sprintf("Updating PHP downloads a newer %s. Nothing has been downloaded. Tell the user what it costs, then re-run this call with confirm: true.", strings.Join(stale, ", "))), nil
}
