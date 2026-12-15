package tui

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/geodro/lerd/internal/logcolor"
	"github.com/geodro/lerd/internal/podman"
	"github.com/geodro/lerd/internal/siteinfo"
)

// ActionResult is emitted when an async action (start/stop/restart) finishes.
// The status bar renders Err/Detail so the user sees failures without
// dropping out of the TUI.
type ActionResult struct {
	Summary string
	Err     error
	Detail  string
}

// shellExecArgs builds the exec that opens the session, forwarding the colour
// capability of the terminal the TUI is running in so prompt and tool output
// inside the container match what the same tools render on the host.
func shellExecArgs(container, workDir string) []string {
	args := append([]string{"exec", "-it"}, logcolor.PodmanExecTerminalArgs(os.Environ())...)
	if workDir != "" {
		args = append(args, "-w", workDir)
	}
	return append(args, container, "sh", "-c", podman.InteractiveShellScript())
}

// runShellIn suspends bubbletea, opens an interactive shell inside the
// chosen container (FPM for PHP sites, the custom container for Node/Go/etc.
// sites, and the service's own container for services), then resumes. The
// shell fallback chain prefers the host user's shell (fish or zsh) when the
// image has it, falling back through bash to sh for minimal images.
func runShellIn(container, workDir string) tea.Cmd {
	cmd := podman.Cmd(shellExecArgs(container, workDir)...)
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	return tea.ExecProcess(cmd, func(err error) tea.Msg {
		if err != nil {
			return ActionResult{Summary: "shell " + container, Err: err, Detail: err.Error()}
		}
		return ActionResult{Summary: "shell " + container + " exited"}
	})
}

// instanceShellArgs is the lerd shell that runs everything typed in it as the
// instance, its PHP version and worktree included.
func instanceShellArgs(instance string) []string { return []string{"shell", "-i", instance} }

// runInstanceShell suspends bubbletea and opens that shell in the checkout at dir.
func runInstanceShell(dir, instance string) tea.Cmd {
	self, err := os.Executable()
	if err != nil {
		self = "lerd"
	}
	cmd := exec.Command(self, instanceShellArgs(instance)...)
	cmd.Dir = dir
	return tea.ExecProcess(cmd, func(err error) tea.Msg {
		if err != nil {
			return ActionResult{Summary: "shell as " + instance, Err: err, Detail: err.Error()}
		}
		return ActionResult{Summary: "shell as " + instance + " exited"}
	})
}

// containerForSite picks the right container to exec into for a site: the
// custom container if the site is a non-PHP project, otherwise the shared
// FPM image for that site's PHP version. Returns "" if neither exists yet
// (e.g. PHP version hasn't been detected).
func containerForSite(s *siteinfo.EnrichedSite) string {
	if s.ContainerPort > 0 {
		return podman.CustomContainerName(s.Name)
	}
	if s.PHPVersion == "" {
		return ""
	}
	return "lerd-php" + strings.ReplaceAll(s.PHPVersion, ".", "") + "-fpm"
}

// runLerd executes `lerd` as a subprocess with the given args, in the given
// working directory. We go through the public CLI rather than poking internal
// helpers so the TUI goes down the same code paths users would run manually.
// This avoids drifting when ensureQuadlet / dependency logic moves around.
func runLerd(dir string, args ...string) tea.Cmd {
	return func() tea.Msg {
		if !subprocessesAllowed {
			return ActionResult{Summary: "lerd " + strings.Join(args, " "), Err: errNoSubprocess}
		}
		self, err := os.Executable()
		if err != nil {
			self = "lerd"
		}
		cmd := exec.Command(self, args...)
		if dir != "" {
			cmd.Dir = dir
		}
		var buf bytes.Buffer
		cmd.Stdout = &buf
		cmd.Stderr = &buf
		runErr := cmd.Run()
		return ActionResult{
			Summary: "lerd " + strings.Join(args, " "),
			Err:     runErr,
			Detail:  strings.TrimSpace(buf.String()),
		}
	}
}

// subprocessesAllowed gates the TUI's two self-exec paths. The test harness turns
// it off: under test os.Executable() is the test binary, so shelling out to it
// re-runs the package's own tests against the developer's real environment.
var subprocessesAllowed = true

// errNoSubprocess is what an action reports when self-exec is off.
var errNoSubprocess = errors.New("lerd subprocess not run under test")
