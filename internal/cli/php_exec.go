package cli

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/geodro/lerd/internal/config"
	"github.com/geodro/lerd/internal/envpass"
	"github.com/geodro/lerd/internal/execguard"
	"github.com/geodro/lerd/internal/logcolor"
	phpDet "github.com/geodro/lerd/internal/php"
	"github.com/geodro/lerd/internal/podman"
	"github.com/spf13/cobra"
)

// NewPhpCmd returns the php command — runs PHP in the appropriate FPM container.
func NewPhpCmd() *cobra.Command {
	return &cobra.Command{
		Use:                "php [args...]",
		Short:              "Run PHP in the project's container (e.g. lerd php artisan migrate)",
		DisableFlagParsing: true,
		SilenceUsage:       true,
		RunE:               runPhp,
	}
}

func runPhp(_ *cobra.Command, args []string) error {
	cwd, err := os.Getwd()
	if err != nil {
		return err
	}
	return RunPHP(cwd, args)
}

// RunPHP execs `php <args...>` inside the project's PHP-FPM container, with
// stdio wired to the current terminal. Used by `lerd php`, the vendor/bin
// fallback, and other passthrough commands that need a PHP runtime. The
// child's exit code is propagated via os.Exit; callers that need to do work
// after the child exits (e.g. sync wrappers after a failed composer remove)
// should use RunPHPCapture instead.
func RunPHP(cwd string, args []string) error {
	code, err := RunPHPCapture(cwd, args)
	if err != nil {
		return err
	}
	if code != 0 {
		os.Exit(code)
	}
	return nil
}

// RunPHPCapture is the non-exiting variant of RunPHP. It returns the child
// process's exit code separately from any setup error (container not running,
// version detection failure, etc.), so callers can run their own work after
// the child exits before propagating the code to the parent shell.
func RunPHPCapture(cwd string, args []string) (int, error) {
	return RunPHPCaptureEnv(cwd, args, nil)
}

// phpVersionForDir resolves the PHP version a directory's commands must run on.
// The rules live in internal/php so the CLI and the MCP server cannot drift.
func phpVersionForDir(dir string) (string, error) {
	return phpDet.VersionForDir(dir)
}

// fpmContainerForDir resolves the FPM container an exec in dir should target.
// The rules live in internal/php so the CLI and the MCP server cannot drift.
func fpmContainerForDir(dir, version string) string {
	return phpDet.FPMContainerForDir(dir, version)
}

// debugSiteEnvArgs returns the LERD_SITE exec flag for a CLI run in dir, so the
// debug bridge and the devtools extension tag every event with the registered
// site name. Without it the bridge falls back to the directory basename and the
// extension emits no site at all, which strands the notification (#1005). A
// worktree checkout reports its parent site, like tinker and the worktree vhost.
func debugSiteEnvArgs(dir string) []string {
	return phpDet.SiteEnvArgs(dir)
}

// terminalColorEnvArgs carries the attached terminal's colour capability into
// the container. Every exec path the user watches needs it: podman forwards no
// host environment, so without COLORTERM the tools inside see a sixteen-colour
// terminal and style themselves down to match.
func terminalColorEnvArgs() []string {
	return logcolor.PodmanExecTerminalArgs(os.Environ())
}

// RunPHPCaptureEnv is RunPHPCapture with extra KEY=VALUE environment entries
// injected into the container exec — used by `lerd profile run` to set
// SPX_ENABLED so a CLI command is profiled.
func RunPHPCaptureEnv(cwd string, args []string, extraEnv []string) (int, error) {
	version, err := phpVersionForDir(cwd)
	if err != nil {
		return 0, err
	}
	return RunPHPVersionCaptureEnv(cwd, version, args, extraEnv)
}

// RunPHPVersionCaptureEnv runs php in a specific version's container rather than
// the one cwd resolves to. `lerd new` uses it to scaffold under a version the
// framework supports, since the empty parent directory would otherwise resolve
// to the machine default and break composer's platform check.
func RunPHPVersionCaptureEnv(cwd, version string, args []string, extraEnv []string) (int, error) {
	// Before any branch: the host and native paths reach the same services.
	// php -v or -m runs no project code, so it wakes neither services nor workers.
	infoOnly := phpInfoOnly(args)
	if !infoOnly {
		ensureServicesForCwd(cwd)
	}

	// Some console commands cannot work in the container at all, and the
	// framework says which. Checked before anything starts a container for them.
	if code, took, err := runDeclaredHostCommand(cwd, args, extraEnv); took {
		return code, err
	}
	// The same for a CLI composer installed globally, which has no project and
	// so no framework to declare it.
	if code, took, err := runGlobalHostCLI(cwd, args, extraEnv); took {
		return code, err
	}
	if !infoOnly {
		recordCwdActivity(cwd) // keep the site awake under idle-suspend while you work in the terminal
	}
	// The CLI SAPI ignores a project's .user.ini, so a framework declaring
	// php.cli_ini gets it as -d on every PHP process lerd starts for it.
	args = prependPHPIniArgs(config.CLIIniArgsForDir(cwd), args)

	// Under the native runtime PHP lives on the host next to the project, so
	// there is no container to exec into and nothing to stage across a mount
	// boundary. This covers directories that are not registered sites too: the
	// shim runs everywhere, and starting an FPM container for it would undo the
	// runtime it is meant to be serving.
	if v, ok := nativeRuntimeVersion(cwd); ok {
		return runNativePHP(cwd, v, args, extraEnv)
	}

	container := fpmContainerForDir(cwd, version)

	version, container, err := ensureFPMRunning(cwd, version, container)
	if err != nil {
		return 0, err
	}

	home := os.Getenv("HOME")

	// A cwd the container can't reach (an ephemeral /tmp path, not parked and not
	// listed under mounts:) makes `podman exec -w <cwd>` fail with an opaque crun
	// chdir error. Refuse with a clear message instead (issue #949).
	if !podman.PathVisible(cwd, version) && !podman.PathAutoMountable(cwd) {
		return 0, fmt.Errorf("cannot run php from %s: lerd does not mount temporary system directories (/tmp, /var/tmp, /run) into the PHP container. Run from a path under your home directory or a parked directory, or add the path to mounts: in %s", cwd, config.GlobalConfigFile())
	}

	podman.EnsurePathMounted(cwd, version)
	if !infoOnly {
		ensureContainerBindings(cwd)
		warnImageNode(cwd)
	}

	// PHP runs the first non-option operand as its script. When that script is an
	// absolute path the container can't read (e.g. /tmp/ide-phpinfo.php written by
	// an IDE), stream it through stdin as /dev/stdin. Only the script is eligible:
	// a later path is the script's own argument (a data file), and rewriting that
	// to /dev/stdin silently breaks is_file() checks and any script taking more
	// than one file (issue #949).
	var stdinReader io.Reader = os.Stdin
	useTTY := containerTTY()
	if i := phpScriptArgIndex(args); i >= 0 && i < len(args) {
		arg := args[i]
		if filepath.IsAbs(arg) && !strings.HasPrefix(arg, home+"/") && arg != home && !podman.PathVisible(arg, version) {
			if data, err := os.ReadFile(arg); err == nil {
				args[i] = "/dev/stdin"
				stdinReader = bytes.NewReader(data)
				useTTY = false
			}
		}
	}

	// An IDE hands its quality tools the file to work on as an *argument* — a
	// copy of the buffer, written to the IDE's own temp directory — so the
	// script rescue above never sees it. Stage those paths into a directory the
	// container does reach and rewrite the arguments to match; php_path_args.go
	// maps the output back and writes an edited copy home again.
	var stage *argStage
	var mapOut, mapErr *pathMapWriter
	if root, ok := stageRoot(version); ok {
		idxs := stagePathArgIndexes(args, phpScriptArgIndex(args), func(p string) bool {
			return unreachableInContainer(p, version)
		})
		if len(idxs) > 0 {
			staged, rewritten, err := stageArgs(args, idxs, root)
			if err != nil {
				return 0, err
			}
			defer staged.remove()
			stage, args = staged, rewritten
			useTTY = false // the output streams are filtered, so they are pipes
		}
	}

	execFlags := []string{"exec", "-i"}
	if useTTY {
		execFlags = append(execFlags, "-t")
	}

	instEnv, err := shimInstanceEnv(cwd, args)
	if err != nil {
		return 0, err
	}
	cmdArgs := append(execFlags, "-w", cwd)
	cmdArgs = append(cmdArgs, containerExecEnvArgs(cwd)...)
	script := ""
	if i := phpScriptArgIndex(args); i >= 0 && i < len(args) {
		script = args[i]
	}
	// The script can belong to another project than cwd, whose own
	// env_passthrough then counts as well.
	envDir := envpass.EnvDir(cwd, script)
	if envDir != cwd {
		cmdArgs = append(cmdArgs, envpass.Args(envDir, os.Environ())...)
	}
	// extraEnv is applied last so an explicit caller like `lerd profile run`
	// wins over the shared environment.
	for _, e := range append(instEnv, extraEnv...) {
		cmdArgs = append(cmdArgs, "--env", e)
	}
	if !infoOnly {
		warnDroppedEnv(envDir, container, cmdArgs)
	}
	cmdArgs = append(cmdArgs, container, "php")
	cmdArgs = append(cmdArgs, args...)

	cmd := podman.Cmd(cmdArgs...)
	cmd.Stdin = stdinReader
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if stage != nil {
		mapOut = newPathMapWriter(os.Stdout, stage.items)
		mapErr = newPathMapWriter(os.Stderr, stage.items)
		cmd.Stdout, cmd.Stderr = mapOut, mapErr
	}
	runErr := execguard.Run(context.Background(), cmd, container)
	if stage != nil {
		// A failed write-back leaves the caller's file holding the version the
		// tool meant to replace, which matters more than the tool's own status.
		if err := stage.finish(mapOut, mapErr); err != nil {
			return 0, err
		}
	}
	if runErr != nil {
		if exit, ok := runErr.(*exec.ExitError); ok {
			return exit.ExitCode(), nil
		}
		return 0, runErr
	}
	return 0, nil
}

// phpScriptArgIndex returns the index of the script operand in a `php` argument
// list — the first token that is not an option (nor an option's separate value),
// which is the file PHP executes. Returns -1 when the invocation runs no file
// (php -r '...', php -v). Flag parsing is disabled on the php command, so this
// mirrors just enough of PHP's CLI getopt to tell a script path from a flag.
func phpScriptArgIndex(args []string) int {
	// Single-letter options that consume the following token as their value; the
	// glued forms (-dfoo=bar) carry their own value and pass through as one token.
	valueFlags := map[string]bool{
		"-c": true, "-d": true, "-r": true, "-B": true, "-R": true,
		"-F": true, "-E": true, "-S": true, "-t": true, "-z": true,
	}
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "-f" {
			return i + 1 // php -f <file>: the value is the script
		}
		if strings.HasPrefix(a, "-") {
			if valueFlags[a] {
				i++ // skip its separate value token
			}
			continue
		}
		return i
	}
	return -1
}

// phpInfoOnly reports whether args only ask PHP about itself (-v, -m, --ri x,
// lint) and so run no project code. Ini flags may surround them; anything else,
// a script, -r or stdin, could reach a database.
func phpInfoOnly(args []string) bool {
	infoFlags := map[string]bool{
		"-v": true, "--version": true, "-m": true, "--modules": true,
		"-i": true, "--info": true, "--ini": true, "-h": true, "--help": true,
	}
	reflectFlags := map[string]bool{"--ri": true, "--rf": true, "--rc": true, "--re": true, "--rz": true}
	info := false
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case infoFlags[a]:
			info = true
		case reflectFlags[a]:
			info = true
			i++ // the extension, function or class it reports on
		case len(a) > 5 && a[4] == '=' && reflectFlags[a[:4]]:
			info = true // --ri=json carries its operand
		case a == "-l" || a == "--syntax-check":
			return true // what follows are files to lint, never run
		case a == "-n":
		case a == "-d" || a == "-c":
			i++
		case strings.HasPrefix(a, "-d") || strings.HasPrefix(a, "-c"):
		default:
			return false
		}
	}
	return info
}

// spxPassthroughEnv picks the SPX_* profiler vars out of environ. When SPX is
// enabled but no report type is set, it defaults SPX_REPORT to full so the run
// lands in the Profiler view instead of a terminal flat profile.
func spxPassthroughEnv(environ []string) []string {
	var out []string
	enabled, hasReport := false, false
	for _, e := range environ {
		if !strings.HasPrefix(e, "SPX_") {
			continue
		}
		out = append(out, e)
		k, v, _ := strings.Cut(e, "=")
		switch k {
		case "SPX_ENABLED":
			enabled = v != "" && v != "0"
		case "SPX_REPORT":
			hasReport = true
		}
	}
	if enabled && !hasReport {
		out = append(out, "SPX_REPORT=full")
	}
	return out
}

// shimInstanceEnv carries the caller's LERD_INSTANCE into the container, as the
// native runtime's host exec already does, so `LERD_INSTANCE=eu php artisan …`
// runs as eu. Unset is the main, and where there are no instances it means nothing.
func shimInstanceEnv(cwd string, args []string) ([]string, error) {
	if i := phpScriptArgIndex(args); i >= 0 {
		args = args[i:]
	}
	return phpDet.InstanceEnv(cwd, "", os.Getenv("LERD_INSTANCE"), args)
}
