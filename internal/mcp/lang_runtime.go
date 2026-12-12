package mcp

import "strings"

// The lang_* actions run lerd's runtime:* commands, which install through the
// mise lerd ships and refuse a runtime no installed framework declares.

func execLangList(map[string]any) (any, *rpcError) {
	return runLerdRuntime(runLerdLong, "runtime:list")
}

func execLangInstall(args map[string]any) (any, *rpcError) {
	name := strArg(args, "name")
	if name == "" {
		return toolErr("name is required: a runtime from lang_list, e.g. go or go@1.22"), nil
	}
	v := strArg(args, "version")
	if !boolArg(args, "confirm") {
		effect := "adds it to mise's global config, for every project on this machine"
		if v != "" {
			effect = "puts it beside the default, which stays as it is"
		}
		return toolErr("Installing " + name + " downloads its toolchain through mise and " + effect + ". Nothing has been changed. Tell the user, then re-run this call with confirm: true."), nil
	}
	cmd := []string{"runtime:install", name}
	if v != "" {
		cmd = append(cmd, v)
	}
	return runLerdRuntime(runLerdCancellable, cmd...)
}

func execLangUse(args map[string]any) (any, *rpcError) {
	name, version := strArg(args, "name"), strArg(args, "version")
	if name == "" || version == "" {
		return toolErr("name and version are required: an installed version, or default"), nil
	}
	cmd := []string{"runtime:use", name, version}
	site := strArg(args, "site")
	if version == "default" && site == "" {
		return toolErr("default drops one site's pin, so it needs site; to change the machine-wide default, pass an installed version"), nil
	}
	if site != "" {
		cmd = append(cmd, "--site", site)
	} else if !boolArg(args, "confirm") {
		return toolErr("Without site this makes " + name + " " + version + " the default for every project on this machine. Nothing has been changed. Tell the user, or pass site to pin it for one project, then re-run this call with confirm: true."), nil
	}
	return runLerdRuntime(runLerdLong, cmd...)
}

func runLerdRuntime(run func(...string) (string, error), cmd ...string) (any, *rpcError) {
	out, err := run(cmd...)
	if err != nil {
		return toolErr(out), nil
	}
	if out == "" {
		out = "Done: lerd " + strings.Join(cmd, " ")
	}
	return toolOK(out), nil
}
