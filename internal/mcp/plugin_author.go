package mcp

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

	"github.com/geodro/lerd/internal/plugins"
)

// pluginAuthorTool lets an assistant build a plugin for the user. Installing
// from a git URL or the catalog stays with the user: only a local folder.
func pluginAuthorTool() mcpTool {
	return mcpTool{
		Name:        "plugin",
		Description: `Build a lerd plugin for the user; read guide first. new scaffolds one, list shows load errors, install copies a local folder, failures shows why its commands, hooks or processes failed.`,
		InputSchema: mcpSchema{
			Type: "object",
			Properties: map[string]mcpProp{
				"action": {Type: "string", Enum: []string{"guide", "new", "list", "install", "failures"}},
				"name":   {Type: "string", Description: "new, failures: plugin name."},
				"path":   {Type: "string", Description: "install: absolute folder path."},
			},
			Required: []string{"action"},
		},
	}
}

// pluginFailuresShown is how many failures a reply carries; each keeps up to
// 8000 bytes of output, and the newest are the ones that explain a breakage.
const pluginFailuresShown = 5

// execPluginFailures returns a plugin's latest failures, newest first, the
// ones the dashboard's Logs tab shows.
func execPluginFailures(args map[string]any) (any, *rpcError) {
	name := strArg(args, "name")
	if !plugins.ValidName(name) {
		return toolErr(fmt.Sprintf("name %q is not a plugin name; plugin list shows them", name)), nil
	}
	all := plugins.Failures(name)
	if len(all) == 0 {
		return toolOK("Plugin " + name + " has no failures recorded."), nil
	}
	out := struct {
		Failures []plugins.Failure `json:"failures"`
		Older    int               `json:"older,omitempty"`
	}{Failures: all[:min(len(all), pluginFailuresShown)], Older: max(len(all)-pluginFailuresShown, 0)}
	data, _ := json.MarshalIndent(out, "", "  ")
	return toolOK(string(data)), nil
}

func execPluginGuide(map[string]any) (any, *rpcError) {
	return toolOK(plugins.Guide), nil
}

func execPluginNew(args map[string]any) (any, *rpcError) {
	name := strArg(args, "name")
	dest := filepath.Join(plugins.Dir(), name)
	if err := plugins.Scaffold(name, dest); err != nil {
		return toolErr(err.Error()), nil
	}
	return toolOK("Created plugin " + name + " in " + dest + ". Edit it there; changes apply at once. Read the plugin guide before editing."), nil
}

func execPluginInstall(args map[string]any) (any, *rpcError) {
	path := strArg(args, "path")
	if info, err := os.Stat(path); err != nil || !info.IsDir() || !filepath.IsAbs(path) {
		return toolErr("path must be the absolute path of a plugin folder: " + path), nil
	}
	p, err := plugins.Install(path)
	if err != nil {
		return toolErr(err.Error()), nil
	}
	return toolOK("Installed plugin " + p.Name + " in " + p.Dir), nil
}

func execPluginList(map[string]any) (any, *rpcError) {
	type entry struct {
		Name     string   `json:"name"`
		Dir      string   `json:"dir"`
		Surfaces []string `json:"surfaces"`
	}
	type broken struct {
		Dir   string `json:"dir"`
		Error string `json:"error"`
	}
	list, errs := plugins.Load()
	out := struct {
		Installed []entry  `json:"installed"`
		Broken    []broken `json:"broken"`
	}{Installed: []entry{}, Broken: []broken{}}
	for _, p := range list {
		out.Installed = append(out.Installed, entry{Name: p.Name, Dir: p.Dir, Surfaces: p.Surfaces()})
	}
	for _, e := range errs {
		out.Broken = append(out.Broken, broken{Dir: e.Dir, Error: e.Err.Error()})
	}
	data, _ := json.MarshalIndent(out, "", "  ")
	return toolOK(string(data)), nil
}
