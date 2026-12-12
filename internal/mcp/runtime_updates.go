package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/geodro/lerd/internal/imagepull"
	lerdNode "github.com/geodro/lerd/internal/node"
	"github.com/geodro/lerd/internal/podman"
	"github.com/geodro/lerd/internal/tools"
)

// Seams so the checks can be tested without a network.
var (
	nodeStatusesFn = lerdNode.Statuses
	toolStatusesFn = tools.StatusAll
	nginxCheckFn   = podman.CheckNginxUpdate
	// The nginx tag is always local, so its new image is sized by name.
	nginxDownloadFn = func() podman.PendingDownload {
		image := podman.ServiceImage(podman.WebServerUnit)
		bytes, _ := imagepull.Size(image)
		return podman.PendingDownload{Image: image, Bytes: bytes}
	}
)

// execRuntimeUpdates reports the Node, host tool and nginx updates the
// dashboard offers. PHP's are php_list's base_update.
func execRuntimeUpdates(map[string]any) (any, *rpcError) {
	ctx := context.Background()
	nginx := map[string]any{}
	behind, err := nginxCheckFn()
	nginx["update_available"] = behind
	if err != nil {
		nginx["error"] = "could not check: " + err.Error()
	}
	out := map[string]any{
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
	out, err := runIn("", lerdSelf(), cmd...)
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
		return phpRebuildGate(args, versions, "Updating PHP")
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
