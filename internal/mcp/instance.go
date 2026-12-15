package mcp

import (
	"strings"

	"github.com/geodro/lerd/internal/config"
)

// execInstanceAdd runs lerd instance add for the site, setup and migration
// included, and answers with what it printed.
func execInstanceAdd(args map[string]any) (any, *rpcError) {
	argv := []string{"instance", "add", strArg(args, "name")}
	if db := strArg(args, "instance_db"); db != "" {
		argv = append(argv, "--db", db)
	}
	if d := strArg(args, "domain"); d != "" {
		argv = append(argv, "--domain", d)
	}
	for _, kv := range strSliceArg(args, "env") {
		argv = append(argv, "--env", kv)
	}
	return runInstanceCmd(args, argv)
}

// execInstanceRemove runs lerd instance remove, which without a terminal keeps
// the instance's databases.
func execInstanceRemove(args map[string]any) (any, *rpcError) {
	return runInstanceCmd(args, []string{"instance", "remove", strArg(args, "name")})
}

func runInstanceCmd(args map[string]any, argv []string) (any, *rpcError) {
	if strArg(args, "name") == "" {
		return toolErr("name is required: the instance's name"), nil
	}
	dir := ""
	if ref := strArg(args, "site"); ref != "" {
		site, err := config.FindSiteByRef(ref)
		if err != nil {
			return toolErr("site not found: " + ref), nil
		}
		dir = site.Path
	} else if dir = resolvedPath(args); dir == "" {
		return toolErr("site or path is required"), nil
	}
	out, err := runIn(dir, lerdSelf(), argv...)
	if err != nil {
		if msg := strings.TrimSpace(out); msg != "" {
			return toolErr(msg), nil
		}
		return toolErr(err.Error()), nil
	}
	return toolOK(out), nil
}
