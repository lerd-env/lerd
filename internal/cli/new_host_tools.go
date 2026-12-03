package cli

import (
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/geodro/lerd/internal/config"
	"github.com/geodro/lerd/internal/hostbin"
)

// missingHostTool names the binary a host dev-server framework's scaffold or dev
// command needs and this machine lacks. Empty when none is, and always for PHP,
// whose scaffold and server run on what lerd ships.
func missingHostTool(fw *config.Framework) string {
	if fw == nil || fw.DevServer == nil {
		return ""
	}
	for _, command := range []string{fw.ScaffoldCommand(), fw.DevServer.Command} {
		if bin := commandBinary(command); bin != "" {
			if !hostToolInstalled(bin) {
				return bin
			}
		}
	}
	return ""
}

// commandBinary is the program a command line runs, past `env` and leading
// VAR=value assignments. A path such as bin/rails lives in the project, which
// does not exist yet, so it is not a tool the host can be checked for.
func commandBinary(command string) string {
	for _, f := range strings.Fields(command) {
		if f == "env" || strings.Contains(f, "=") {
			continue
		}
		if strings.Contains(f, "/") {
			return ""
		}
		return f
	}
	return ""
}

// hostScaffoldSupport is config.FrameworkScaffoldSupport with each major also
// needing the host tools its scaffold and dev server run, or a runtime lerd can install.
func hostScaffoldSupport(name string) map[string]bool {
	out := config.FrameworkScaffoldSupport(name)
	for _, fw := range config.FrameworkMajors(name) {
		if out[fw.Version] && missingHostTool(fw) != "" && neededRuntime(fw) == nil {
			out[fw.Version] = false
		}
	}
	return out
}

// hostToolPath finds bin on the PATH or in a toolchain directory, such as
// ~/.cargo/bin, that a daemon's PATH leaves out but the dev server runs with.
func hostToolPath(bin string) (string, bool) {
	if p, ok := hostbin.Look(bin); ok {
		return p, true
	}
	for _, d := range toolchainDirs() {
		p := filepath.Join(d, bin)
		if info, err := os.Stat(p); err == nil && !info.IsDir() {
			return p, true
		}
	}
	return "", false
}

func hostToolInstalled(bin string) bool {
	_, ok := hostToolPath(bin)
	return ok
}

// toolchainDirs lists every known runtime's tool directories present here.
func toolchainDirs() []string {
	home, _ := os.UserHomeDir()
	var out []string
	for _, rt := range knownRuntimes {
		for _, d := range append(append([]string{}, rt.toolDirs...), rt.fallbackDirs...) {
			if !filepath.IsAbs(d) {
				d = filepath.Join(home, d)
			}
			if info, err := os.Stat(d); err == nil && info.IsDir() && !slices.Contains(out, d) {
				out = append(out, d)
			}
		}
	}
	return out
}

// toolchainPathEnv is PATH with the toolchain directories appended, so what a
// host scaffold starts resolves where the check found its program.
func toolchainPathEnv() string {
	return "PATH=" + strings.Join(append([]string{os.Getenv("PATH")}, toolchainDirs()...), string(os.PathListSeparator))
}
