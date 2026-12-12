package mcp

import (
	"strings"

	"github.com/geodro/lerd/internal/config"
)

// The lang_* actions run lerd's runtime:* commands, which install through the
// mise lerd ships and refuse a runtime no installed framework declares.

func execLangList(map[string]any) (any, *rpcError) {
	return runLerdRuntime("runtime:list")
}

func execLangInstall(args map[string]any) (any, *rpcError) {
	name := strArg(args, "name")
	if name == "" {
		return toolErr("name is required: a runtime from lang_list, e.g. go or go@1.22"), nil
	}
	cmd := []string{"runtime:install", name}
	if v := strArg(args, "version"); v != "" {
		cmd = append(cmd, v)
	}
	return runLerdRuntime(cmd...)
}

func execLangUse(args map[string]any) (any, *rpcError) {
	name, version := strArg(args, "name"), strArg(args, "version")
	if name == "" || version == "" {
		return toolErr("name and version are required: an installed version, or default"), nil
	}
	cmd := []string{"runtime:use", name, version}
	// The dispatcher resolves site to a name; runtime:use --site takes a domain.
	if name := strArg(args, "site"); name != "" {
		site, err := config.FindSite(name)
		if err != nil {
			return toolErr("site " + name + " is not linked"), nil
		}
		cmd = append(cmd, "--site", site.PrimaryDomain())
	}
	return runLerdRuntime(cmd...)
}

func runLerdRuntime(cmd ...string) (any, *rpcError) {
	out, err := runIn("", lerdSelf(), cmd...)
	if err != nil {
		return toolErr(stripANSI(out)), nil
	}
	if out == "" {
		out = "Done: lerd " + strings.Join(cmd, " ")
	}
	return toolOK(stripANSI(out)), nil
}
