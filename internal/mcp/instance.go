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

// execProjectAdd runs lerd project add in the site, which starts a project
// with the site as its entry when it is in none.
func execProjectAdd(args map[string]any) (any, *rpcError) {
	if strArg(args, "app_path") == "" {
		return toolErr("app_path is required: the app's directory from the project's root"), nil
	}
	argv := []string{"project", "add"}
	if p := strArg(args, "domain"); p != "" {
		argv = append(argv, "--project", p)
	}
	return runSiteCmd(args, "the app's", append(argv, "--", strArg(args, "name"), strArg(args, "app_path")))
}

// execProjectRemove runs lerd project remove in the site.
// execProjectMain makes the named app the project's main, as lerd project entry does.
func execProjectMain(args map[string]any) (any, *rpcError) {
	return runSiteCmd(args, "the app's", []string{"project", "entry", "--", strArg(args, "name")})
}

// execProjectValues lists the app's project values, or sets each KEY=VALUE in env; KEY= drops one.
func execProjectValues(args map[string]any) (any, *rpcError) {
	argv := append([]string{"project", "values", "--", strArg(args, "name")}, strSliceArg(args, "env")...)
	return runSiteCmd(args, "the app's", argv)
}

func execProjectRemove(args map[string]any) (any, *rpcError) {
	return runSiteCmd(args, "the app's", []string{"project", "remove", strArg(args, "name")})
}

func runInstanceCmd(args map[string]any, argv []string) (any, *rpcError) {
	return runSiteCmd(args, "the instance's", argv)
}

// runSiteCmd runs argv in the site's directory; whose names what name is.
func runSiteCmd(args map[string]any, whose string, argv []string) (any, *rpcError) {
	if strArg(args, "name") == "" {
		return toolErr("name is required: " + whose + " name"), nil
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
