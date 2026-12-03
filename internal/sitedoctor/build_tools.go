package sitedoctor

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/geodro/lerd/internal/config"
	"github.com/geodro/lerd/internal/hostbin"
)

// ToolDirs adds the toolchain directories a project's dev server runs with
// (~/.cargo/bin, ~/go/bin), set by the cli, which owns that list.
var ToolDirs = func(projectPath string) []string { return nil }

// buildToolLook reports whether binary is installed where the dev server would
// find it, a var for tests.
var buildToolLook = func(projectPath, binary string) bool {
	if _, ok := hostbin.Look(binary); ok {
		return true
	}
	for _, dir := range ToolDirs(projectPath) {
		if info, err := os.Stat(filepath.Join(dir, binary)); err == nil && !info.IsDir() {
			return true
		}
	}
	return false
}

// toolSlug turns a tool's name into a check name: rows are keyed by it.
var toolSlug = regexp.MustCompile(`[^a-z0-9]+`)

// checkBuildTools reports each tool the definition suggests: missing, installed
// but not put to use, or in use. A suggestion is only ever a warning.
func checkBuildTools(path string, fw *config.Framework) []Check {
	if fw == nil || fw.DevServer == nil {
		return nil
	}
	var out []Check
	for _, tool := range fw.DevServer.Tools {
		out = append(out, checkBuildTool(path, tool))
	}
	return out
}

func buildToolSlug(tool config.BuildTool) string {
	return toolSlug.ReplaceAllString(strings.ToLower(tool.Name), "_")
}

func checkBuildTool(path string, tool config.BuildTool) Check {
	c := Check{Name: "build_tool_" + buildToolSlug(tool), Label: tool.Name, Status: StatusOK}
	found := ""
	for _, b := range tool.Binary {
		if buildToolLook(path, b) {
			found = b
			break
		}
	}
	if found == "" {
		c.Status = StatusWarn
		c.Detail = fmt.Sprintf("%s is not installed. Optional: it %s.", strings.Join(tool.Binary, " or "), tool.Why)
		if tool.Install != "" {
			c.Detail += " Install: " + tool.Install
		}
		if installable(path, tool) {
			c.Fix = FixBuildToolInstall + buildToolSlug(tool)
		}
		return c
	}
	s := tool.Snippet
	if s == nil || len(s.Files) == 0 || snippetInUse(path, s) {
		c.Detail = found + " is installed"
		return c
	}
	c.Status = StatusWarn
	c.Detail = fmt.Sprintf("%s is installed but the project does not use it. Optional: it %s. Add to %s:\n%s", found, tool.Why, s.Files[0], strings.TrimRight(s.Content, "\n"))
	return c
}

// snippetInUse reports whether any of the snippet's files already holds it.
func snippetInUse(path string, s *config.BuildToolSnippet) bool {
	home, _ := os.UserHomeDir()
	for _, f := range s.Files {
		p := filepath.Join(path, f)
		if rest, ok := strings.CutPrefix(f, "~/"); ok {
			p = filepath.Join(home, rest)
		}
		if data, err := os.ReadFile(p); err == nil && strings.Contains(string(data), s.Contains) {
			return true
		}
	}
	return false
}

// FixBuildToolInstall prefixes the fix key that installs a missing build tool,
// followed by the tool's slug.
const FixBuildToolInstall = "build_tool_install_"

// installable reports whether lerd can run the tool's install command itself:
// its installer is on the machine and it does not ask for root, which a button
// in the dashboard has no terminal to type a password into.
func installable(path string, tool config.BuildTool) bool {
	fields := strings.Fields(tool.Install)
	if len(fields) == 0 {
		return false
	}
	switch fields[0] {
	case "sudo", "doas", "pkexec", "su":
		return false
	}
	return buildToolLook(path, fields[0])
}

// BuildToolInstall returns the install command behind a build tool fix key,
// only for a tool the definition declares and the check would offer it for.
func BuildToolInstall(path string, fw *config.Framework, key string) (string, bool) {
	slug, ok := strings.CutPrefix(key, FixBuildToolInstall)
	if !ok || fw == nil || fw.DevServer == nil {
		return "", false
	}
	for _, tool := range fw.DevServer.Tools {
		if buildToolSlug(tool) == slug && installable(path, tool) {
			return tool.Install, true
		}
	}
	return "", false
}

// FixRuntimeInstall prefixes the fix key that installs a site's missing
// runtime, followed by its mise tool, name@version.
const FixRuntimeInstall = "runtime_install_"

// checkRuntime fails a dev-server site whose framework's runtime is not on the
// host, since its server cannot start, and offers the install.
func checkRuntime(path string, fw *config.Framework) (Check, bool) {
	if fw == nil || fw.DevServer == nil {
		return Check{}, false
	}
	rt, err := fw.DevServer.RuntimeSpec()
	if err != nil || rt == nil {
		return Check{}, false
	}
	name := rt.DisplayName()
	for _, b := range rt.Binary {
		if buildToolLook(path, b) {
			return Check{Name: "runtime", Label: name, Status: StatusOK, Detail: name + " is installed"}, true
		}
	}
	return Check{
		Name: "runtime", Label: name, Status: StatusFail, Fix: FixRuntimeInstall + rt.Tool(),
		Detail: fmt.Sprintf("%s is not installed, so the dev server cannot start. Install it with `lerd runtime:install %s`, which uses mise.", name, rt.Tool()),
	}, true
}
