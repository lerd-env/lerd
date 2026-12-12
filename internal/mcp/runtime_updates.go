package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	lerdNode "github.com/geodro/lerd/internal/node"
	"github.com/geodro/lerd/internal/podman"
	"github.com/geodro/lerd/internal/tools"
)

// Seams so the checks can be tested without a network.
var (
	nodeStatusesFn = lerdNode.Statuses
	toolStatusesFn = tools.StatusAll
	nginxCheckFn   = podman.CheckNginxUpdate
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
	out, err := runIn("", lerdSelf(), cmd...)
	if err != nil {
		return toolErr(stripANSI(out)), nil
	}
	if out == "" {
		out = "Done: lerd " + strings.Join(cmd, " ")
	}
	return toolOK(stripANSI(out)), nil
}
