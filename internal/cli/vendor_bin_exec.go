package cli

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/geodro/lerd/internal/agentenv"
	"github.com/geodro/lerd/internal/envpass"
	"github.com/geodro/lerd/internal/execguard"
	"github.com/geodro/lerd/internal/nativephp"
	phpDet "github.com/geodro/lerd/internal/php"
	"github.com/geodro/lerd/internal/podman"
)

// vendorBinIsPHP reports whether a composer binary should be handed to `php`.
// wp-cli and drush ship a POSIX shell wrapper as their vendor/bin entry, and
// running one through php prints its source instead of executing it. Anything
// without a shebang, or that names php in one, keeps the php route, so an
// unreadable or absent file fails the way it always did.
func vendorBinIsPHP(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return true
	}
	defer f.Close()
	buf := make([]byte, 128)
	n, _ := f.Read(buf)
	head := string(buf[:n])
	if !strings.HasPrefix(head, "#!") {
		return true
	}
	line, _, _ := strings.Cut(head, "\n")
	return strings.Contains(line, "php")
}

// containerExecEnvArgs builds the `--env` flags every exec into a project's FPM
// container needs: the composer identity, a PATH that reaches both the
// project's and the global composer binaries, the site tag for the debug
// bridge, terminal colour, and the host variables lerd forwards. Shared with
// RunPHPVersionCaptureEnv so the two exec routes cannot drift.
func containerExecEnvArgs(cwd string) []string {
	home := os.Getenv("HOME")
	composerHome := composerHomeDir()
	composerBin := filepath.Join(composerHome, "vendor", "bin")
	projectVendorBin := filepath.Join(cwd, "vendor", "bin")

	args := []string{
		"--env", "HOME=" + home,
		"--env", "COMPOSER_HOME=" + composerHome,
		"--env", "PATH=" + phpDet.WithContainerNode(cwd, projectVendorBin+":"+podman.ContainerPath+":"+composerBin),
	}
	// Early, so a GIT_SSH_COMMAND the user forwards below still wins.
	args = append(args, podman.GitSSHCommandEnv(home)...)
	args = append(args, debugSiteEnvArgs(cwd)...)
	args = append(args, terminalColorEnvArgs()...)
	// Forward SPX_* profiler vars from the host so `SPX_ENABLED=1 php ...` (or
	// any shim'd tool like composer) reaches SPX inside the container.
	for _, e := range spxPassthroughEnv(os.Environ()) {
		args = append(args, "--env", e)
	}
	// Forward AI agent detection vars so agent-detector (e.g. laravel/pao)
	// still emits JSON when run inside the container.
	for _, e := range agentenv.Passthrough(os.Environ()) {
		args = append(args, "--env", e)
	}
	// Forward the host variables an external environment provider (a secrets
	// manager, direnv) injected into lerd's own process. Names only: podman
	// reads each value out of lerd's environment, so no secret is in argv.
	args = append(args, envpass.Args(cwd, os.Environ())...)
	// A host worker's unit tags the shims it runs, so what they start in the
	// container is found by that tag when the worker stops.
	if _, ok := os.LookupEnv(workerTagEnv); ok {
		args = append(args, "--env", workerTagEnv)
	}
	// Point composer/git at the shared ssh-agent when it's running, so private
	// packages with passphrase-protected keys authenticate over SSH. No-op when
	// the agent isn't up (falls back to the bind-mounted on-disk keys).
	return append(args, podman.SSHAuthSockEnv()...)
}

// vendorBinExecArgs builds the podman exec that runs a non-PHP composer binary
// directly in the project's container. rel is the binary's path relative to
// cwd, which is also the exec's working directory.
func vendorBinExecArgs(cwd, container, rel string, args []string, tty bool) []string {
	execFlags := []string{"exec", "-i"}
	if tty {
		execFlags = append(execFlags, "-t")
	}
	cmdArgs := append(execFlags, "-w", cwd)
	cmdArgs = append(cmdArgs, containerExecEnvArgs(cwd)...)
	cmdArgs = append(cmdArgs, container, rel)
	return append(cmdArgs, args...)
}

// RunVendorBin runs a composer binary at rel (relative to cwd), choosing
// between php and a direct exec by what the file's shebang says it is.
func RunVendorBin(cwd, rel string, args []string) error {
	if !vendorBinIsPHP(filepath.Join(cwd, rel)) {
		return runVendorBinDirect(cwd, rel, args)
	}
	return RunPHP(cwd, append([]string{rel}, args...))
}

// runVendorBinDirect execs a composer binary in the project's container without
// putting php in front of it, for the wrappers php cannot run.
func runVendorBinDirect(cwd, rel string, args []string) error {
	version, err := phpVersionForDir(cwd)
	if err != nil {
		return err
	}
	recordCwdActivity(cwd)

	// Before any branch: the host and native paths reach the same services.
	ensureServicesForCwd(cwd)
	// Under the native runtime there is no container, and the wrapper resolves
	// php off the host PATH lerd's shim dir already provides.
	if _, native := nativeRuntimeVersion(cwd); native {
		return RunHostVendorBin(cwd, rel, args)
	}

	container := fpmContainerForDir(cwd, version)
	version, container, err = ensureFPMRunning(cwd, version, container)
	if err != nil {
		return err
	}
	podman.EnsurePathMounted(cwd, version)
	ensureContainerBindings(cwd)
	warnImageNode(cwd)

	cmdArgs := vendorBinExecArgs(cwd, container, rel, args, containerTTY())
	warnDroppedEnv(envpass.EnvDir(cwd, ""), container, cmdArgs)
	cmd := podman.Cmd(cmdArgs...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	return runAndPropagate(cmd, container)
}

// hostVendorBinPath is the PATH a wrapper gets on the host: the project's own
// composer binaries first, so a wrapper calling a sibling finds it the way it
// would in the container, then lerd's shim dir, which is where php comes from.
func hostVendorBinPath(cwd string) string {
	return nativephp.HostPath(cwd)
}

// RunHostVendorBin runs a composer binary on the host rather than in the
// container. Used by the native runtime, where there is no container, and by
// a binary that drives the host's own tooling and would find none of it inside
// one. Missing is reported here, since exec would otherwise blame the shell.
func RunHostVendorBin(cwd, rel string, args []string) error {
	path := filepath.Join(cwd, rel)
	if _, err := os.Stat(path); err != nil {
		return fmt.Errorf("%s is not installed in this project: %w", rel, err)
	}
	c := exec.Command(path, args...)
	c.Dir = cwd
	c.Env = append(os.Environ(), "PATH="+hostVendorBinPath(cwd))
	c.Stdin, c.Stdout, c.Stderr = os.Stdin, os.Stdout, os.Stderr
	if err := runHostAndReap(c); err != nil {
		return err
	}
	return nil
}

// runHostAndReap runs a host binary and ends what it leaves behind before
// returning: the exit path's os.Exit skips defers, and a leftover Playwright
// server holds the inherited stdout so a pipeline hangs.
func runHostAndReap(cmd *exec.Cmd) error {
	if err := execguard.Run(context.Background(), cmd, ""); err != nil {
		if exit, ok := err.(*exec.ExitError); ok {
			os.Exit(exit.ExitCode())
		}
		return err
	}
	return nil
}

// runAndPropagate runs cmd, an exec into container, and exits with the child's
// status, so a failing composer binary fails the shell that called lerd.
func runAndPropagate(cmd *exec.Cmd, container string) error {
	if err := execguard.Run(context.Background(), cmd, container); err != nil {
		if exit, ok := err.(*exec.ExitError); ok {
			os.Exit(exit.ExitCode())
		}
		return err
	}
	return nil
}
