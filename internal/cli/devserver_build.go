package cli

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"time"

	"github.com/geodro/lerd/internal/config"
	"github.com/spf13/cobra"
)

// NewDevServerRunCmd returns the hidden `lerd dev-server-run` command the unit
// of a compiled dev server runs instead of the dev command itself.
func NewDevServerRunCmd() *cobra.Command {
	return &cobra.Command{
		Use:    "dev-server-run <path> <command>",
		Short:  "Build a checkout's dev server when its sources changed, then run it (internal)",
		Hidden: true,
		Args:   cobra.ExactArgs(2),
		RunE: func(_ *cobra.Command, args []string) error {
			return runDevServer(args[0], args[1])
		},
	}
}

// runDevServer builds the checkout when its framework asks, holds the socket for
// a server that inherits it, then execs the dev command, or runs it as a child to
// follow its own rebuilds. Only a failed build stops the server; no lookup does.
func runDevServer(path, command string) error {
	site, ds := devServerFor(path)
	spec, err := ds.BuildSpec()
	if err != nil {
		fmt.Fprintf(os.Stderr, "lerd: %v\n", err)
	}
	if spec != nil {
		if err := ensureBuilt(path, spec, func(cmd string) error { return runBuildCommand(path, cmd) }); err != nil {
			return err
		}
	}
	ln := holdSocket(site, ds, path, command)
	if spec != nil && spec.Output != nil {
		if code := devServerWatch(path, command, spec, ln); code != 0 {
			devServerExit(code)
		}
		return nil
	}
	return devServerExec(command, ln)
}

// devServerWatch runs a dev command that rebuilds by itself, devServerExit
// ends with its exit code; vars so tests see what would run.
var (
	devServerWatch = func(path, command string, spec *config.DevServerBuild, ln *os.File) int {
		return runDevServerWatched(path, command, spec, ln, os.Stdout)
	}
	devServerExit = os.Exit
)

// devServerExec becomes the dev command, handing on ln when it is set. A var
// so tests see what would run.
var devServerExec = func(command string, ln *os.File) error {
	if ln != nil {
		return execWithListener(command, ln)
	}
	return syscall.Exec("/bin/sh", []string{"/bin/sh", "-c", command}, os.Environ())
}

// holdSocket binds the server's port for a project that can inherit it, nil
// otherwise. Anything in the way is reported and the server binds for itself.
func holdSocket(site *config.Site, ds *config.FrameworkDevServer, path, command string) *os.File {
	inherit, err := ds.InheritsSocket(path)
	if err != nil {
		fmt.Fprintf(os.Stderr, "lerd: %v\n", err)
	}
	if !inherit || site == nil {
		return nil
	}
	proxy := parentProxyConfig(*site)
	if proxy == nil {
		return nil
	}
	addr := listenAddrFromCommand(command, hostProxyPortEnvKey(proxy), hostProxyHostEnvKey(proxy))
	if addr == "" {
		fmt.Fprintf(os.Stderr, "lerd: lerd sets no %s and %s here, so the server binds its own socket\n", hostProxyPortEnvKey(proxy), hostProxyHostEnvKey(proxy))
		return nil
	}
	f, err := listenFile(addr)
	if err != nil {
		fmt.Fprintf(os.Stderr, "lerd: holding %s: %v; the server binds its own socket\n", addr, err)
		return nil
	}
	return f
}

// failedBuildRetry is how long a failed build stands on unchanged sources. It
// spares the restarts every few seconds the same compile, yet heals a failure
// that came from the environment (a database the build reaches) on its own.
const failedBuildRetry = time.Minute

// ensureBuilt runs the build when the watched sources differ from the last
// attempt, or the last attempt failed over failedBuildRetry ago.
func ensureBuilt(path string, spec *config.DevServerBuild, run func(string) error) error {
	fp := config.BuildFingerprint(path, spec)
	st := config.ReadBuildState(path)
	if st.Fingerprint == fp {
		switch st.State {
		case config.BuildStateBuilt:
			return nil
		case config.BuildStateFailed:
			if time.Since(st.Finished) > failedBuildRetry {
				break
			}
			return fmt.Errorf("the last build failed and no watched source changed since, see %s", config.BuildLogPath(path))
		}
	}
	st = config.BuildState{State: config.BuildStateBuilding, Built: st.Built, Fingerprint: fp, Started: time.Now()}
	_ = config.WriteBuildState(path, st)
	err := run(spec.Command)
	st.Finished = time.Now()
	st.State = config.BuildStateBuilt
	if err != nil {
		st.State = config.BuildStateFailed
	} else {
		st.Built = true
		// Taken again: the build may have written a watched file itself.
		st.Fingerprint = config.BuildFingerprint(path, spec)
	}
	_ = config.WriteBuildState(path, st)
	return err
}

// runBuildCommand runs the build in the checkout, writing its output both to
// the unit's log and to the file the build page and dashboard tail.
func runBuildCommand(path, command string) error {
	logFile, err := os.Create(config.BuildLogPath(path))
	if err != nil {
		return err
	}
	defer logFile.Close()
	out := io.MultiWriter(os.Stdout, logFile)
	fmt.Fprintf(out, "lerd: building with %s\n", command)
	cmd := exec.Command("/bin/sh", "-c", command)
	cmd.Dir = path
	cmd.Stdout, cmd.Stderr = out, out
	if err := cmd.Run(); err != nil {
		fmt.Fprintf(out, "lerd: build failed: %v\n", err)
		return fmt.Errorf("build failed: %w", err)
	}
	return nil
}

// devServerFor returns the site owning the checkout and its framework's dev
// server, read from disk only so a start never waits on the store. Either is
// nil when lerd cannot tell. A var so tests skip the registry.
var devServerFor = func(path string) (*config.Site, *config.FrameworkDevServer) {
	site := siteOwning(path)
	if site == nil {
		return nil, nil
	}
	fw, ok := config.GetFrameworkForDirLocal(site.Framework, path)
	if !ok || fw == nil {
		return site, nil
	}
	return site, fw.DevServer
}

// wrapDevServerBuild routes every host-proxy dev server through dev-server-run,
// which reads the definition at each start: a store update adding a build step
// then reaches a site without rewriting its unit. Other host workers never build.
func wrapDevServerBuild(unitName, sitePath, command string) string {
	site := devServerSiteFor(sitePath)
	if site == "" || !strings.HasPrefix(unitName, config.HostProxyWorkerUnit(site)) {
		return command
	}
	self, err := os.Executable()
	if err != nil {
		return command
	}
	return devServerRunCommand(self, sitePath, command)
}

// devServerSiteFor names the site owning the checkout, a var for tests.
var devServerSiteFor = func(path string) string {
	if site := siteOwning(path); site != nil {
		return site.Name
	}
	return ""
}

// devServerRunCommand bakes lerd's path into the unit, so a binary that moved
// since must not take the site down: the server then starts unwrapped.
func devServerRunCommand(self, path, command string) string {
	q := unitQuote(self)
	return "[ -x " + q + " ] && exec " + q + " dev-server-run " + unitQuote(path) + " " + unitQuote(command) + "; " + command
}

// unitQuote single-quotes s for sh with the '"'"' idiom, since systemd reads
// the backslash of the usual '\” as an escape and rejects the unit.
func unitQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'"'"'`) + "'"
}

// withRuntimePrefix runs the command under a runtime prefix such as a managed
// Node's exec. A wrapped dev server goes in whole, so its build step gets that
// runtime too.
func withRuntimePrefix(prefix, wrapped, command string) string {
	if prefix == "" {
		return wrapped
	}
	if wrapped == command {
		return prefix + " " + command
	}
	return prefix + " sh -c " + unitQuote(wrapped)
}
