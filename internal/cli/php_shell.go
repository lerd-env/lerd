package cli

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"strings"
	"syscall"

	"github.com/geodro/lerd/internal/config"
	"github.com/geodro/lerd/internal/envpass"
	phpDet "github.com/geodro/lerd/internal/php"
	"github.com/geodro/lerd/internal/podman"
	"github.com/spf13/cobra"
)

// NewPhpShellCmd returns the shell command — opens an interactive sh session in the PHP-FPM container.
func NewPhpShellCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:          "shell [version]",
		Short:        "Open a shell in the project's PHP-FPM container",
		Long:         "Opens an interactive shell in the PHP-FPM container serving the current project.\nPass a version to open one in that version's shared container instead, from anywhere.",
		Args:         cobra.MaximumNArgs(1),
		SilenceUsage: true,
		RunE:         runPhpShell,
	}
	cmd.Flags().StringP("instance", "i", "", "open it as one instance of an app with instances, instead of the main")
	return cmd
}

// shellInstanceEnv is the env that runs everything typed in the shell as the
// named instance, or as the one LERD_INSTANCE names, and none for the main. It
// names the test command, which the prepend then runs as no instance.
func shellInstanceEnv(dir, instance string) ([]string, error) {
	env, err := phpDet.InstanceEnv(dir, instance, os.Getenv("LERD_INSTANCE"), nil)
	if err != nil || len(env) == 0 {
		return nil, err
	}
	if r, _ := config.TestRunnerForDir(dir); r != nil {
		env = append(env, "LERD_TEST_COMMAND="+strings.Join(strings.Fields(r.Command)[1:], " "))
	}
	return env, nil
}

// shellWorkDir resolves the directory the shell opens in: the worktree checkout
// when cwd is inside one, otherwise the registered site root, otherwise cwd. A
// worktree nested under its parent path-prefix-matches the parent in
// SiteRootFor, so without the worktree check the shell would open the parent
// tree while running the worktree's own PHP version and FPM image, mixing two
// sites in one session. It resolves the site the same way version detection does.
func shellWorkDir(cwd string) string {
	return phpDet.ProjectRoot(cwd)
}

// phpShellExecArgs builds the interactive shell exec. It forwards the
// terminal's colour capability so starship and the tools run in the session
// render as they do on the host. An empty workDir leaves the container on its
// own default, which is what a version shell with no project behind it wants.
func phpShellExecArgs(container, workDir, session string, env []string) []string {
	args := append([]string{"exec", "-it"}, terminalColorEnvArgs()...)
	args = append(args, "--env", shellSessionVar+"="+session)
	if workDir != "" {
		args = append(args, "-w", workDir)
		args = append(args, envpass.Args(workDir, os.Environ())...)
		args = append(args, debugSiteEnvArgs(workDir)...)
		if path := phpDet.WithContainerNode(workDir, podman.ContainerPath); path != podman.ContainerPath {
			args = append(args, "--env", "PATH="+path)
		}
	}
	for _, kv := range env {
		args = append(args, "--env", kv)
	}
	return append(args, container, "sh", "-c", podman.InteractiveShellScript())
}

// runVersionShell opens a shell in a version's shared FPM container with no
// project in play, so an image can be looked inside from anywhere. It starts a
// stopped container but never offers to build a missing one: there is no
// project here whose pin would justify a five-minute build.
func runVersionShell(input string) error {
	version, err := config.NormalizePHPVersion(input)
	if err != nil {
		return err
	}
	container := podman.SharedFPMContainerName(version)
	handled, err := startInstalledFPM(version, container)
	if err != nil {
		return err
	}
	if !handled {
		return notInstalledErr(version)
	}
	return runPhpShellExec(container, "", nil)
}

// shellSessionVar marks the processes of one lerd shell in the container.
const shellSessionVar = "LERD_SHELL_SESSION"

// shellHangUpScript sends SIGHUP to every process in the container carrying
// session's mark, which the shell and all it started inherit.
func shellHangUpScript(session string) string {
	return `for p in /proc/[0-9]*; do tr '\0' '\n' <"$p/environ" 2>/dev/null | grep -qx '` +
		shellSessionVar + "=" + session + `' && kill -HUP "${p#/proc/}" 2>/dev/null; done; exit 0`
}

// runPhpShellExec hands the terminal over to the container shell, exiting with
// its status so a shell that ends on an error is not reported as a clean run.
func runPhpShellExec(container, workDir string, env []string) error {
	if workDir != "" {
		ensureContainerNode(workDir, cliReporter{})
		ensureContainerBindings(workDir)
	}
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	session := hex.EncodeToString(b)
	shellArgs := phpShellExecArgs(container, workDir, session, env)
	if workDir != "" {
		warnDroppedEnv(envpass.EnvDir(workDir, ""), container, shellArgs)
	}
	cmd := podman.Cmd(shellArgs...)
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	// podman exec outlives a hang-up, holding the shell open, so lerd hangs up
	// on the container shell, which ends podman exec in turn. The cleanup gets
	// a process group of its own: whoever hung up may kill this group next.
	hangups := make(chan os.Signal, 1)
	signal.Notify(hangups, syscall.SIGHUP, syscall.SIGTERM)
	defer signal.Stop(hangups)
	go func() {
		if _, ok := <-hangups; ok {
			hangUp := podman.Cmd("exec", container, "sh", "-c", shellHangUpScript(session))
			hangUp.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
			_ = hangUp.Run()
		}
	}()
	err := cmd.Run()
	if err != nil {
		if exit, ok := err.(*exec.ExitError); ok {
			os.Exit(exit.ExitCode())
		}
		return err
	}
	return nil
}

func runPhpShell(cmd *cobra.Command, args []string) error {
	instance, _ := cmd.Flags().GetString("instance")
	if len(args) == 1 {
		if instance != "" {
			return fmt.Errorf("a version's shell belongs to no site, so it takes no -i")
		}
		if err := nativeVersionShellRefusal(); err != nil {
			return err
		}
		return runVersionShell(args[0])
	}

	cwd, err := os.Getwd()
	if err != nil {
		return err
	}

	version, err := phpVersionForDir(cwd)
	if err != nil {
		return err
	}

	if err := nativeShellRefusal(cwd); err != nil {
		return err
	}

	env, err := shellInstanceEnv(cwd, instance)
	if err != nil {
		return err
	}

	container := fpmContainerForDir(cwd, version)

	version, container, err = ensureFPMRunning(cwd, version, container)
	if err != nil {
		return err
	}

	workDir := shellWorkDir(cwd)

	podman.EnsurePathMounted(workDir, version)
	ensureServicesForCwd(workDir)

	return runPhpShellExec(container, workDir, env)
}
