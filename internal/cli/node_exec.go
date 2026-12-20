package cli

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/geodro/lerd/internal/config"
	nodeDet "github.com/geodro/lerd/internal/node"
	"github.com/spf13/cobra"
)

// NewNodeCmd returns the node command.
func NewNodeCmd() *cobra.Command {
	return &cobra.Command{
		Use:                "node [args...]",
		Short:              "Run node using the project's version",
		DisableFlagParsing: true,
		SilenceUsage:       true,
		RunE: func(_ *cobra.Command, args []string) error {
			return runNode("node", args, true)
		},
	}
}

// NewNpmCmd returns the npm command.
func NewNpmCmd() *cobra.Command {
	return &cobra.Command{
		Use:                "npm [args...]",
		Short:              "Run npm using the project's node version",
		DisableFlagParsing: true,
		SilenceUsage:       true,
		RunE: func(_ *cobra.Command, args []string) error {
			return runNode("npm", args, true)
		},
	}
}

// NewNpxCmd returns the npx command.
func NewNpxCmd() *cobra.Command {
	return &cobra.Command{
		Use:                "npx [args...]",
		Short:              "Run npx using the project's node version",
		DisableFlagParsing: true,
		SilenceUsage:       true,
		RunE: func(_ *cobra.Command, args []string) error {
			return runNode("npx", args, true)
		},
	}
}

// runNpmCaptured runs `npm <args>` in dir using the project's Node version via
// the active version manager, capturing combined output. Unlike runNode (which
// streams to the terminal and os.Exit's on failure for CLI use), this is for
// non-interactive callers like the UI: it returns the output and never exits the
// process, and it surfaces a failed install instead of swallowing it. Shares the
// same manager lookup, version detection, and npm_config_prefix handling as
// runNode.
func runNpmCaptured(dir string, args ...string) (string, error) {
	mgr := nodeDet.Active()
	if !mgr.Available() {
		return "", fmt.Errorf("%s not found, run 'lerd install' first", mgr.Name())
	}

	version, err := hostNodeVersion(mgr, dir, lerdManagesNode())
	if err != nil {
		return "", err
	}

	cmd := mgr.Command(version, "npm", args)
	cmd.Dir = dir
	cmd.Env = shimLeadingEnv(os.Environ())
	prefixEnv, _ := npmGlobalPrefixEnv()
	mgr.ApplyEnv(cmd, prefixEnv)
	out, err := cmd.CombinedOutput()
	return string(out), err
}

// bunRunnerFor returns the host bun binary to use for dir, or "" to fall back
// to npm/fnm. When the project is configured for bun but no bun is installed and
// warn is set it prints a one-line install hint and returns "" so the caller uses
// npm instead of failing. warn is true only for interactive CLI runs; the worker
// unit-generation path (which also runs on the daemon-side idle resume) passes
// false so the hint doesn't spam the daemon's stderr on every reconcile. lerd
// never installs or version-manages the host bun itself.
func bunRunnerFor(dir string, warn bool) string {
	// An explicit `js_runtime: node` pins the project to Node and opts out of
	// both bun detection and the no-Node fallback — for apps bun can't run, e.g.
	// NestJS with native addons. (JSRuntime normalizes node/nodejs/npm.)
	if nodeDet.JSRuntime(dir) == "node" {
		return ""
	}
	bun := nodeDet.BunPath()
	if nodeDet.UsesBun(dir) {
		if bun == "" && warn {
			fmt.Fprintln(os.Stderr, "lerd: this project uses bun but bun isn't installed — falling back to npm.")
			fmt.Fprintln(os.Stderr, "      install it with: curl -fsSL https://bun.sh/install | bash")
		}
		return bun
	}
	// Fallback: when lerd isn't managing Node and no system Node is resolvable
	// but bun is installed, use bun as the JS runtime — it's a drop-in for
	// npm and is the only thing left that can run JS (e.g. after node:unmanage).
	if bun != "" && !lerdManagesNode() && !systemNodeAvailable() {
		return bun
	}
	return ""
}

// systemNodeAvailable reports whether a system Node (outside lerd's own fnm
// shims) is resolvable on PATH or in a known version-manager install dir.
// Used to decide the bun fallback.
func systemNodeAvailable() bool {
	return nodeDet.SystemNodeAvailable()
}

// runBun execs the host bun binary in dir, streaming to the terminal. bun is
// self-contained, so unlike node it needs no fnm wrapper or version pin. When
// exitOnFail is set it os.Exit's with the child's code to mirror runNode's
// CLI behaviour; callers that fold the run behind a feedback step (setup) pass
// false so the non-zero exit is returned and the step loop can report it.
func runBun(dir, bun string, args []string, exitOnFail bool) error {
	cmd := exec.Command(bun, args...)
	cmd.Dir = dir
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	cmd.Env = shimLeadingEnv(os.Environ())
	if err := cmd.Run(); err != nil {
		if exit, ok := err.(*exec.ExitError); ok && exitOnFail {
			os.Exit(exit.ExitCode())
		}
		return err
	}
	return nil
}

// runJSInstall installs JS dependencies in dir with the project's package
// manager: bun when the project uses bun, else pnpm/yarn (via corepack, which
// ships with Node so neither needs a separate global install) or npm, picked
// from the lockfile / packageManager field. frozen uses each manager's
// lockfile-respecting install.
func runJSInstall(dir string, frozen bool) error {
	if bun := bunRunnerFor(dir, true); bun != "" {
		args := []string{"install"}
		// --frozen-lockfile only makes sense when a bun lockfile exists; npm's
		// package-lock (the `frozen` arg) doesn't apply to bun.
		for _, lf := range []string{"bun.lockb", "bun.lock"} {
			if _, err := os.Stat(filepath.Join(dir, lf)); err == nil {
				args = append(args, "--frozen-lockfile")
				break
			}
		}
		return runBun(dir, bun, args, false)
	}
	switch nodeDet.PackageManager(dir) {
	case "pnpm":
		args := []string{"pnpm", "install"}
		if frozen {
			args = append(args, "--frozen-lockfile")
		}
		return runNode("corepack", args, false)
	case "yarn":
		// --immutable covers yarn berry; classic (v1) ignores it and does a
		// normal install, which is what we want with a lockfile present.
		args := []string{"yarn", "install"}
		if frozen {
			args = append(args, "--immutable")
		}
		return runNode("corepack", args, false)
	default:
		if frozen {
			return runNode("npm", []string{"ci"}, false)
		}
		return runNode("npm", []string{"install"}, false)
	}
}

// runJSScript runs a package.json script in dir with the project's package
// manager (`bun run` / `pnpm run` / `yarn run` / `npm run`).
func runJSScript(dir, script string) error {
	if bun := bunRunnerFor(dir, true); bun != "" {
		return runBun(dir, bun, []string{"run", script}, false)
	}
	switch nodeDet.PackageManager(dir) {
	case "pnpm":
		return runNode("corepack", []string{"pnpm", "run", script}, false)
	case "yarn":
		return runNode("corepack", []string{"yarn", "run", script}, false)
	default:
		return runNode("npm", []string{"run", script}, false)
	}
}

// shimLeadingEnv prepends lerd's bin dir (home of the `php` shim) to PATH so
// child processes (e.g. Vite's wayfinder step) resolve `php` to lerd's managed
// version instead of a global host php ahead of the shim on PATH — issue #381.
func shimLeadingEnv(env []string) []string {
	binDir := config.BinDir()
	out := make([]string, 0, len(env)+1)
	found := false
	for _, kv := range env {
		if name, val, ok := strings.Cut(kv, "="); ok && strings.EqualFold(name, "PATH") {
			out = append(out, name+"="+binDir+string(os.PathListSeparator)+val)
			found = true
			continue
		}
		// Drop npm_config_prefix from the inherited environment so managers that
		// activate inside the child (nvm) never see it before `nvm use`. ApplyEnv
		// re-adds it after activation when needed.
		if name, _, ok := strings.Cut(kv, "="); ok && isNPMPrefixVar(name) {
			continue
		}
		out = append(out, kv)
	}
	if !found {
		out = append(out, "PATH="+binDir)
	}
	return out
}

// hostNodeVersion resolves the Node version a host node/npm/npx run uses in dir,
// installing it first when lerd manages Node. A user who declined keeps their
// manager as it is: no installs, and their own default when nothing is pinned.
func hostNodeVersion(mgr nodeDet.Manager, dir string, managed bool) (string, error) {
	if !managed {
		if v := nodeDet.ProjectVersion(dir); v != "" {
			return v, nil
		}
		return "default", nil
	}
	version, _ := nodeDet.DetectVersion(dir)
	// Empty means no pin and no global default; the manager's own `default`
	// alias gives a friendly error instead of "Can't find version in dotfiles".
	if version == "" || version == "default" {
		if !mgr.HasDefault() {
			return "", fmt.Errorf("no Node.js version available via lerd, run: lerd node:install 22")
		}
		return "default", nil
	}
	if err := mgr.Install(version); err != nil {
		return version, fmt.Errorf("installing Node %s: %w", version, err)
	}
	return version, nil
}

func runNode(bin string, args []string, exitOnFail bool) error {
	cwd, err := os.Getwd()
	if err != nil {
		return err
	}
	recordCwdActivity(cwd) // keep the site awake under idle-suspend while you work in the terminal

	mgr := nodeDet.Active()
	if !mgr.Available() {
		return fmt.Errorf("%s not found — run 'lerd install' first", mgr.Name())
	}

	// A failed install still runs, so the manager reports the missing version.
	version, err := hostNodeVersion(mgr, cwd, lerdManagesNode())
	if version == "" {
		return err
	}

	cmd := mgr.Command(version, bin, args)
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr

	cmd.Env = shimLeadingEnv(os.Environ())
	var extraEnv []string
	if bin == "corepack" {
		// First use of a manager downloads it; don't block on the interactive
		// "Corepack is about to download…" prompt in a non-interactive setup.
		extraEnv = append(extraEnv, "COREPACK_ENABLE_DOWNLOAD_PROMPT=0")
	}
	// A user-configured npm prefix (env or ~/.npmrc) wins over lerd's own, so
	// `npm install -g` lands where the user expects and survives a lerd
	// uninstall; the wrapper sync only runs for lerd's prefix.
	syncGlobals := false
	if bin == "npm" || bin == "npx" {
		prefixEnv, lerdOwned := npmGlobalPrefixEnv()
		extraEnv = append(extraEnv, prefixEnv...)
		syncGlobals = lerdOwned
	}
	mgr.ApplyEnv(cmd, extraEnv)
	runErr := cmd.Run()
	if syncGlobals {
		prefix := config.NodeGlobalDir()
		if syncErr := syncNodeGlobalBins(filepath.Join(prefix, "bin"), config.BinDir(), mgr.ExecPrefixWithEnv("default", []string{"npm_config_prefix=" + prefix})); syncErr != nil {
			fmt.Fprintf(os.Stderr, "lerd: warning: failed to sync npm global wrappers: %v\n", syncErr)
		}
	}
	if runErr != nil {
		if exit, ok := runErr.(*exec.ExitError); ok && exitOnFail {
			os.Exit(exit.ExitCode())
		}
		return runErr
	}
	return nil
}
