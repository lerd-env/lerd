package cli

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"slices"
	"sort"
	"strings"

	"github.com/geodro/lerd/internal/config"
	nodeDet "github.com/geodro/lerd/internal/node"
	"github.com/spf13/cobra"
)

// Seams so a test installs through a fake mise.
var (
	ensureRuntimeMise = ensureMiseBinary
	runtimeMiseBin    = nodeDet.MiseBin
)

// declaredRuntime is a runtime some installed definition needs, with the
// frameworks that need it.
type declaredRuntime struct {
	spec       *config.DevServerRuntime
	frameworks []string
}

// declaredRuntimes collects the runtimes the installed definitions declare, by
// name. A definition whose runtime does not validate contributes none.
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
		d, ok := out[rt.Name]
		if !ok {
			d = &declaredRuntime{spec: rt}
			out[rt.Name] = d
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
	d, ok := declaredRuntimes()[name]
	if !ok {
		return fmt.Errorf("no framework lerd knows declares a runtime named %q", name)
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
	return nil
}

// NewRuntimeInstallCmd returns the runtime:install command.
func NewRuntimeInstallCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "runtime:install <name>",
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
				fmt.Fprintf(cmd.OutOrStdout(), "%-10s %-14s %s\n", n, state, strings.Join(d.frameworks, ", "))
			}
			return nil
		},
	}
}

// RuntimeDeclared reports whether an installed definition declares the runtime.
func RuntimeDeclared(name string) bool {
	_, ok := declaredRuntimes()[name]
	return ok
}
