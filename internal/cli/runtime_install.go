package cli

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"os/exec"
	"slices"
	"sort"
	"strings"

	"github.com/geodro/lerd/internal/config"
	"github.com/geodro/lerd/internal/linker"
	nodeDet "github.com/geodro/lerd/internal/node"
	"github.com/geodro/lerd/internal/podman"
	"github.com/spf13/cobra"
)

// Seams so a test installs through a fake mise.
var (
	ensureRuntimeMise = ensureMiseBinary
	runtimeMiseBin    = nodeDet.MiseBinary
)

// declaredRuntime is a runtime some installed definition needs, with the
// frameworks that need it.
type declaredRuntime struct {
	spec       *config.DevServerRuntime
	frameworks []string
}

// declaredRuntimes collects the runtimes the installed definitions declare, by
// mise tool (name@version), so two versions of one runtime stay apart. A
// definition whose runtime does not validate contributes none.
func declaredRuntimes() map[string]*declaredRuntime {
	out := map[string]*declaredRuntime{}
	for _, info := range config.ListFrameworksDetailed() {
		if info.DevServer == nil {
			continue
		}
		rt, err := info.DevServer.RuntimeSpec()
		if err != nil || rt == nil {
			continue
		}
		d, ok := out[rt.Tool()]
		if !ok {
			d = &declaredRuntime{spec: rt}
			out[rt.Tool()] = d
		}
		if !slices.Contains(d.frameworks, info.Label) {
			d.frameworks = append(d.frameworks, info.Label)
		}
	}
	return out
}

// runtimeInstalled reports whether any of the runtime's binaries is on the host.
func runtimeInstalled(rt *config.DevServerRuntime) bool {
	for _, b := range rt.Binary {
		if hostToolInstalled(b) {
			return true
		}
	}
	return false
}

// neededRuntime is the runtime to install when what a framework lacks on this
// host is one of its runtime's binaries; nil when nothing is missing or the
// missing program is something the runtime would not bring.
func neededRuntime(fw *config.Framework) *config.DevServerRuntime {
	if fw == nil || fw.DevServer == nil {
		return nil
	}
	rt, err := fw.DevServer.RuntimeSpec()
	if err != nil || rt == nil || runtimeInstalled(rt) {
		return nil
	}
	if missing := missingHostTool(fw); missing == "" || !slices.Contains(rt.Binary, missing) {
		return nil
	}
	return rt
}

// installRuntime installs a runtime an installed definition declares, globally
// through lerd's mise, then checks its binary resolves.
func installRuntime(name string, w io.Writer) error {
	d, err := resolveDeclaredRuntime(name)
	if err != nil {
		return err
	}
	if err := ensureRuntimeMise(w); err != nil {
		return err
	}
	mise := runtimeMiseBin()
	if mise == "" {
		return fmt.Errorf("mise is not installed, so %s cannot be installed", d.spec.DisplayName())
	}
	cmd := exec.Command(mise, "use", "-g", d.spec.Tool())
	cmd.Env = append(os.Environ(), "MISE_YES=1")
	cmd.Stdout, cmd.Stderr = w, w
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("mise use -g %s: %w", d.spec.Tool(), err)
	}
	if !runtimeInstalled(d.spec) {
		return fmt.Errorf("mise installed %s but %s is still not found", d.spec.Tool(), strings.Join(d.spec.Binary, " or "))
	}
	restartRuntimeSites(d.spec.Name)
	return nil
}

// resolveDeclaredRuntime finds the declared runtime a tool (rust@1.80) or a
// bare name (rust) means; a bare name declared at several versions must say which.
func resolveDeclaredRuntime(arg string) (*declaredRuntime, error) {
	all := declaredRuntimes()
	if d, ok := all[arg]; ok {
		return d, nil
	}
	var tools []string
	for tool, d := range all {
		if d.spec.Name == arg {
			tools = append(tools, tool)
		}
	}
	switch len(tools) {
	case 0:
		return nil, fmt.Errorf("no framework lerd knows declares a runtime named %q", arg)
	case 1:
		return all[tools[0]], nil
	}
	sort.Strings(tools)
	return nil, fmt.Errorf("%s is declared at more than one version, name one: %s", arg, strings.Join(tools, ", "))
}

// restartRuntimeSites starts again the dev servers that were failing for want
// of the runtime just installed, rewriting each unit first: its PATH only names
// toolchain dirs that existed when it was written, such as mise's shims.
var restartRuntimeSites = func(name string) {
	reg, err := config.LoadSites()
	if err != nil {
		return
	}
	for _, s := range reg.Sites {
		if !s.IsHostProxy() || s.Paused {
			continue
		}
		fw, ok := config.GetFrameworkForDirLocal(s.Framework, s.Path)
		if !ok || fw.DevServer == nil {
			continue
		}
		if rt, _ := fw.DevServer.RuntimeSpec(); rt == nil || rt.Name != name {
			continue
		}
		unit := config.HostProxyWorkerUnit(s.Name)
		if st, _ := podman.UnitStatus(unit); st != "activating" && st != "failed" {
			continue
		}
		proj, _ := config.LoadProjectConfig(s.Path)
		if proxy := config.ProjectProxy(s.Path, proj); proxy != nil {
			startHostProxyWorker(s, proxy)
		}
	}
}

// NewRuntimeInstallCmd returns the runtime:install command.
func NewRuntimeInstallCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "runtime:install <name|name@version>",
		Short: "Install a language runtime a framework needs, through mise",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return installRuntime(args[0], cmd.OutOrStdout())
		},
	}
}

// NewRuntimeListCmd returns the runtime:list command.
func NewRuntimeListCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "runtime:list",
		Short: "List the language runtimes the frameworks need, and which are installed",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			all := declaredRuntimes()
			names := make([]string, 0, len(all))
			for n := range all {
				names = append(names, n)
			}
			sort.Strings(names)
			for _, n := range names {
				d := all[n]
				state := "not installed"
				if runtimeInstalled(d.spec) {
					state = "installed"
				}
				fmt.Fprintf(cmd.OutOrStdout(), "%-16s %-14s %s\n", n, state, strings.Join(d.frameworks, ", "))
			}
			return nil
		},
	}
}

// RuntimeDeclared reports whether an installed definition declares the runtime.
func RuntimeDeclared(name string) bool {
	_, err := resolveDeclaredRuntime(name)
	return err == nil
}

// missingRuntime is the runtime a framework declares when none of its binaries
// is on the host, nil otherwise.
func missingRuntime(fw *config.Framework) *config.DevServerRuntime {
	if fw == nil || fw.DevServer == nil {
		return nil
	}
	rt, err := fw.DevServer.RuntimeSpec()
	if err != nil || rt == nil || runtimeInstalled(rt) {
		return nil
	}
	return rt
}

// MissingRuntime is missingRuntime for the framework a checkout runs.
func MissingRuntime(framework, path string) *config.DevServerRuntime {
	fw, ok := config.GetFrameworkForDirLocal(framework, path)
	if !ok {
		return nil
	}
	return missingRuntime(fw)
}

// ensureSiteRuntime is the link's EnsureRuntime: it asks to install a missing
// runtime where there is a terminal, and otherwise says what to run.
func ensureSiteRuntime(site config.Site, prompt linker.Prompter, r linker.Reporter) {
	fw, ok := config.GetFrameworkForDirLocal(site.Framework, site.Path)
	rt := missingRuntime(fw)
	if !ok || rt == nil {
		return
	}
	name := rt.DisplayName()
	if prompt == nil || !prompt.Confirm(fmt.Sprintf("%s needs %s, which is not installed. Install it with mise now?", fw.Label, name), true) {
		r.Warn("%s is not installed, so the dev server cannot start: run `lerd runtime:install %s`", name, rt.Tool())
		return
	}
	step := r.Step("installing " + name)
	var out bytes.Buffer
	if err := installRuntime(rt.Tool(), &out); err != nil {
		step.Fail(fmt.Errorf("%w\n%s", err, lastLines(out.String(), 10)))
		return
	}
	step.OK("")
}

// lastLines keeps the tail of a command's output for an error message.
func lastLines(s string, n int) string {
	lines := strings.Split(strings.TrimRight(s, "\n"), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, "\n")
}
