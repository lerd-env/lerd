package cli

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"time"

	"github.com/geodro/lerd/internal/config"
	"github.com/geodro/lerd/internal/feedback"
	"github.com/geodro/lerd/internal/lifecycle"
	"github.com/geodro/lerd/internal/plugins"
	"github.com/geodro/lerd/internal/podman"
	"github.com/geodro/lerd/internal/serviceops"
	"github.com/geodro/lerd/internal/services"
	"github.com/spf13/cobra"
)

// newPluginProcessCmd is `lerd plugin process`, how a plugin starts, stops and
// checks the long-lived processes its manifest declares.
func newPluginProcessCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "process",
		Short: "Start, stop or show the long-lived processes a plugin declares",
	}
	cmd.AddCommand(&cobra.Command{
		Use:   "start <plugin> <process>",
		Short: "Start one of a plugin's processes under lerd's supervisor",
		Args:  cobra.ExactArgs(2),
		RunE: func(_ *cobra.Command, args []string) error {
			if err := StartPluginProcess(args[0], args[1]); err != nil {
				return err
			}
			feedback.Done("Started " + args[0] + "/" + args[1])
			return nil
		},
	})
	cmd.AddCommand(&cobra.Command{
		Use:   "stop <plugin> <process>",
		Short: "Stop one of a plugin's processes",
		Args:  cobra.ExactArgs(2),
		RunE: func(_ *cobra.Command, args []string) error {
			if err := stopPluginProcessFromCLI(args[0], args[1]); err != nil {
				return err
			}
			feedback.Done("Stopped " + args[0] + "/" + args[1])
			return nil
		},
	})
	cmd.AddCommand(&cobra.Command{
		Use:   "status <plugin>",
		Short: "Show whether each of a plugin's processes runs",
		Args:  cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			p, err := plugins.Find(args[0])
			if err != nil {
				return err
			}
			if len(p.Processes) == 0 {
				feedback.Note(p.Name + " declares no processes.")
				return nil
			}
			var rows [][]string
			for _, s := range PluginProcessStates(p) {
				rows = append(rows, []string{s.Name, s.State, plugins.ProcessUnit(p.Name, s.Name)})
			}
			feedback.Table([]string{"Process", "State", "Unit"}, rows)
			if plugins.PermissionState(p, plugins.PermissionProcess) != plugins.PermissionAllowed {
				feedback.Note("Not allowed to run in the background. Allow it with `lerd plugin process on " + p.Name + "`.")
			}
			return nil
		},
	})
	for _, on := range []bool{true, false} {
		word, short := "on", "Allow a plugin's processes to run in the background"
		if !on {
			word, short = "off", "Take that back, stopping and removing the plugin's processes"
		}
		cmd.AddCommand(&cobra.Command{
			Use:   word + " <plugin>",
			Short: short,
			Args:  cobra.ExactArgs(1),
			RunE: func(_ *cobra.Command, args []string) error {
				if err := plugins.SetPermission(args[0], plugins.PermissionProcess, on); err != nil {
					return err
				}
				feedback.Done("Background processes of " + args[0] + " " + word)
				return nil
			},
		})
	}
	cmd.AddCommand(&cobra.Command{
		Use:    "run <plugin> <process>",
		Short:  "Run a plugin's process in the foreground; its unit calls this",
		Hidden: true,
		Args:   cobra.ExactArgs(2),
		RunE:   func(_ *cobra.Command, args []string) error { return runPluginProcess(args[0], args[1]) },
	})
	return cmd
}

// execPluginProcess replaces lerd with the process, so the supervisor signals
// and watches the plugin's own pid. A seam for tests.
var execPluginProcess = func(cmd *exec.Cmd) error {
	if err := os.Chdir(cmd.Dir); err != nil {
		return err
	}
	return syscall.Exec(cmd.Path, cmd.Args, lastEnvWins(cmd.Env))
}

// lastEnvWins keeps each key's last value, as exec.Cmd does: syscall.Exec
// passes duplicates through and getenv would read lerd's PATH, not the plugin's.
func lastEnvWins(env []string) []string {
	at := map[string]int{}
	out := make([]string, 0, len(env))
	for _, kv := range env {
		k, _, _ := strings.Cut(kv, "=")
		if i, ok := at[k]; ok {
			out[i] = kv
			continue
		}
		at[k] = len(out)
		out = append(out, kv)
	}
	return out
}

// runPluginProcess becomes the declared process. A plugin that is gone, revoked,
// not allowed or no longer declares it ends cleanly, so its unit stays down.
func runPluginProcess(plugin, process string) error {
	p, err := plugins.Find(plugin)
	if err == nil {
		err = processesAllowed(p)
	}
	if err == nil {
		var cmd *exec.Cmd
		if cmd, err = p.ProcessCommand(process); err == nil {
			return execPluginProcess(cmd)
		}
	}
	fmt.Fprintf(os.Stderr, "not running %s/%s: %v\n", plugin, process, err)
	return nil
}

// printPluginProcessStatus is `lerd status`'s section for the plugin processes
// started through lerd, left out when there are none.
func printPluginProcessStatus() {
	units := lifecycle.RegisteredPluginProcessUnits()
	if len(units) == 0 {
		return
	}
	fmt.Println("\n[Plugin processes]")
	for _, u := range units {
		plugin, process, _ := plugins.ProcessOfUnit(u)
		label := plugin + "/" + process
		switch state, _ := podman.UnitStatus(u); state {
		case "active":
			ok2(label)
		case "failed":
			fail2(label, "failed", unitLogHint(u))
		default:
			warn2(label, state)
		}
	}
}

// pluginProcessUnitContent runs the process back through lerd rather than
// directly, so the unit carries no token and every start re-reads the manifest.
// The start limit lets a process that keeps crashing reach failed on systemd.
func pluginProcessUnitContent(plugin, process string) string {
	return "[Unit]\nDescription=Lerd plugin " + plugin + " process " + process + "\nAfter=network.target\n" +
		"StartLimitIntervalSec=60\nStartLimitBurst=5\n\n" +
		"[Service]\nExecStart=" + podman.ShellQuote(config.LerdBinary()) + " plugin process run " + plugin + " " + process +
		"\nRestart=on-failure\nRestartSec=5\n\n[Install]\nWantedBy=default.target\n"
}

// ErrProcessesNotAllowed is a start refused because the user has not allowed
// the plugin to run in the background.
var ErrProcessesNotAllowed = errors.New("not allowed to run in the background")

func processesAllowed(p *plugins.Plugin) error {
	if plugins.PermissionState(p, plugins.PermissionProcess) == plugins.PermissionAllowed {
		return nil
	}
	return fmt.Errorf("plugin %s is %w: allow it with `lerd plugin process on %s` or on its card in the dashboard", p.Name, ErrProcessesNotAllowed, p.Name)
}

// StartPluginProcess writes the unit for a process the plugin declares and
// starts it under lerd's service manager: lerd-supervisor on macOS, systemd
// on Linux.
func StartPluginProcess(plugin, process string) error {
	p, err := plugins.Find(plugin)
	if err != nil {
		return err
	}
	if _, ok := p.Process(process); !ok {
		return fmt.Errorf("plugin %s declares no process %q", plugin, process)
	}
	if err := processesAllowed(p); err != nil {
		return err
	}
	unlock, err := config.LockPluginProcesses()
	if err != nil {
		return err
	}
	defer unlock()
	unit := plugins.ProcessUnit(plugin, process)
	changed, err := services.Mgr.WriteServiceUnitIfChanged(unit, pluginProcessUnitContent(plugin, process))
	if err != nil {
		return fmt.Errorf("writing %s: %w", unit, err)
	}
	if changed {
		if err := podman.DaemonReloadFn(); err != nil {
			return fmt.Errorf("daemon-reload: %w", err)
		}
	}
	// Armed like a site worker, so it comes back at login while autostart is on.
	if err := syncWorkerBootArming(unit); err != nil {
		return fmt.Errorf("arming %s for login: %w", unit, err)
	}
	return podman.StartUnit(unit)
}

// StopPluginProcess stops a plugin's process and removes its unit, so it stays
// down until the plugin starts it again. It needs no loadable plugin, so a
// broken or revoked one can still be stopped.
func StopPluginProcess(plugin, process string) error {
	unit := plugins.ProcessUnit(plugin, process)
	if p, proc, ok := plugins.ProcessOfUnit(unit); !ok || p != plugin || proc != process {
		return fmt.Errorf("invalid plugin process %q of %q", process, plugin)
	}
	unlock, err := config.LockPluginProcesses()
	if err != nil {
		return err
	}
	defer unlock()
	if err := removePluginProcessUnit(unit); err != nil {
		return err
	}
	return podman.DaemonReloadFn()
}

// stopPluginProcessFromCLI sends a stop asked from inside one of the plugin's own
// processes through lerd-ui, as stopping that process takes its process group or
// cgroup down, this CLI with it, before the unit is removed.
func stopPluginProcessFromCLI(plugin, process string) error {
	url, token := os.Getenv("LERD_API_URL"), os.Getenv("LERD_API_TOKEN")
	if os.Getenv("LERD_PROCESS") == "" || os.Getenv("LERD_PLUGIN_NAME") != plugin || url == "" || token == "" {
		return StopPluginProcess(plugin, process)
	}
	req, err := http.NewRequest(http.MethodPost, url+"/api/plugin-processes/"+process+"/stop", nil)
	if err != nil {
		return err
	}
	req.Header.Set(plugins.TokenHeader, token)
	resp, err := (&http.Client{Timeout: 2 * time.Minute}).Do(req)
	if err != nil {
		return StopPluginProcess(plugin, process) // lerd-ui is not running
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNoContent {
		return nil
	}
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	return fmt.Errorf("stopping %s/%s: %s", plugin, process, strings.TrimSpace(string(body)))
}

// RemovePlugin removes a plugin together with its processes and, through
// serviceops, the services installed from its presets.
func RemovePlugin(name string) error {
	if err := StopPluginProcesses(name); err != nil {
		return fmt.Errorf("stopping the processes of plugin %s: %w", name, err)
	}
	return serviceops.RemovePlugin(name)
}

// StopRevokedPluginProcesses stops what each revoked plugin left running, since a
// supervised process outlives the plugin being stopped from loading.
func StopRevokedPluginProcesses() {
	for _, r := range plugins.Revoked() {
		_ = StopPluginProcesses(r.Name)
	}
}

// StopPluginProcesses stops and removes every process unit of the plugin,
// including one an update no longer declares, and reports each that failed.
func StopPluginProcesses(plugin string) error {
	if !plugins.ValidName(plugin) {
		return fmt.Errorf("invalid plugin name %q", plugin)
	}
	return stopPluginProcessUnits(plugin, func(string) bool { return false })
}

// StopUndeclaredPluginProcesses stops right away what an update dropped, and
// every process when a changed run sent the permission back to pending.
func StopUndeclaredPluginProcesses(p *plugins.Plugin) error {
	allowed := plugins.PermissionState(p, plugins.PermissionProcess) == plugins.PermissionAllowed
	return stopPluginProcessUnits(p.Name, func(process string) bool {
		_, declared := p.Process(process)
		return declared && allowed
	})
}

func stopPluginProcessUnits(plugin string, keep func(process string) bool) error {
	unlock, err := config.LockPluginProcesses()
	if err != nil {
		return err
	}
	defer unlock()
	removed := false
	var errs []error
	for _, unit := range services.Mgr.ListServiceUnits(plugins.ProcessUnit(plugin, "*")) {
		// The glob also matches a plugin named <plugin>-<more>.
		owner, process, ok := plugins.ProcessOfUnit(unit)
		if !ok || owner != plugin || keep(process) {
			continue
		}
		if err := removePluginProcessUnit(unit); err != nil {
			errs = append(errs, err)
			continue
		}
		removed = true
	}
	if removed {
		errs = append(errs, podman.DaemonReloadFn())
	}
	return errors.Join(errs...)
}

// supervisedProcessRunning is a seam for tests over the runner's own record.
var supervisedProcessRunning = services.RunnerProcessRunning

// removePluginProcessUnit keeps the unit when its stop fails, so the process is
// never left running outside discovery; an unknown unit already stops cleanly.
func removePluginProcessUnit(unit string) error {
	if err := podman.StopUnit(unit); err != nil {
		// No supervisor means stopped, unless a restarting one left it for the next to adopt.
		if !errors.Is(err, services.ErrNoSupervisor) {
			return fmt.Errorf("stopping %s: %w", unit, err)
		}
		if supervisedProcessRunning(unit) {
			return fmt.Errorf("%s is still running while lerd-supervisor is restarting; try again in a moment", unit)
		}
	}
	// Disabled before the file goes, or systemd keeps its default.target.wants link.
	_ = services.Mgr.Disable(unit)
	if err := services.Mgr.RemoveServiceUnit(unit); err != nil {
		return fmt.Errorf("removing %s: %w", unit, err)
	}
	return nil
}

// PluginProcessState is one declared process and whether it runs, in the
// service manager's words: active, inactive or failed.
type PluginProcessState struct {
	Name  string `json:"name"`
	State string `json:"state"`
}

// PluginProcessStates reports each process the plugin declares; one without a
// unit is inactive.
func PluginProcessStates(p *plugins.Plugin) []PluginProcessState {
	out := make([]PluginProcessState, 0, len(p.Processes))
	for _, proc := range p.Processes {
		unit := plugins.ProcessUnit(p.Name, proc.Name)
		state := "inactive"
		if len(services.Mgr.ListServiceUnits(unit)) > 0 {
			if s, err := podman.UnitStatus(unit); err == nil && s != "" {
				state = s
			}
		}
		out = append(out, PluginProcessState{Name: proc.Name, State: state})
	}
	return out
}
