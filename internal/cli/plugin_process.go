package cli

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	neturl "net/url"
	"os"
	"os/exec"
	"regexp"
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
	var site string
	start := &cobra.Command{
		Use:   "start <plugin> <process>",
		Short: "Start one of a plugin's processes under lerd's supervisor",
		Args:  cobra.ExactArgs(2),
		RunE: func(_ *cobra.Command, args []string) error {
			if err := StartPluginProcess(args[0], args[1], site); err != nil {
				return err
			}
			feedback.Done("Started " + processLabel(args[0], args[1], site))
			return nil
		},
	}
	stop := &cobra.Command{
		Use:   "stop <plugin> <process>",
		Short: "Stop one of a plugin's processes",
		Args:  cobra.ExactArgs(2),
		RunE: func(_ *cobra.Command, args []string) error {
			if err := stopPluginProcessFromCLI(args[0], args[1], site); err != nil {
				return err
			}
			feedback.Done("Stopped " + processLabel(args[0], args[1], site))
			return nil
		},
	}
	for _, c := range []*cobra.Command{start, stop} {
		c.Flags().StringVar(&site, "site", "", "the site, for a process the plugin runs per site")
		cmd.AddCommand(c)
	}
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
				rows = append(rows, []string{s.Name, s.Site, s.State, processUnit(p.Name, s.Name, s.Site)})
			}
			feedback.Table([]string{"Process", "Site", "State", "Unit"}, rows)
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
		Use:    "run <plugin> <process> [site]",
		Short:  "Run a plugin's process in the foreground; its unit calls this",
		Hidden: true,
		Args:   cobra.RangeArgs(2, 3),
		RunE: func(_ *cobra.Command, args []string) error {
			return runPluginProcess(args[0], args[1], strings.Join(args[2:], ""))
		},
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
// not allowed or no longer declares it, or a site that is gone, ends cleanly,
// so its unit stays down.
func runPluginProcess(plugin, process, site string) error {
	cmd, err := pluginProcessCommand(plugin, process, site)
	if err == nil {
		return execPluginProcess(cmd)
	}
	fmt.Fprintf(os.Stderr, "not running %s: %v\n", processLabel(plugin, process, site), err)
	return nil
}

func pluginProcessCommand(plugin, process, siteName string) (*exec.Cmd, error) {
	p, err := plugins.Find(plugin)
	if err != nil {
		return nil, err
	}
	if err := processesAllowed(p); err != nil {
		return nil, err
	}
	if siteName == "" {
		return p.ProcessCommand(process)
	}
	site, err := config.FindSite(siteName)
	if err != nil {
		return nil, err
	}
	return p.SiteProcessCommand(process, site)
}

// processUnit is the unit of a process, for its site when it has one.
func processUnit(plugin, process, site string) string {
	if site == "" {
		return plugins.ProcessUnit(plugin, process)
	}
	return plugins.SiteProcessUnit(plugin, process, site)
}

// processLabel names a process to the user as plugin/process, @site for a site's.
func processLabel(plugin, process, site string) string {
	if site == "" {
		return plugin + "/" + process
	}
	return plugin + "/" + process + "@" + site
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
		plugin, process, site, _ := plugins.ParseProcessUnit(u)
		label := processLabel(plugin, process, site)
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
func pluginProcessUnitContent(plugin, process, site string) string {
	run := " plugin process run " + plugin + " " + process
	if site != "" {
		run += " " + podman.ShellQuote(site)
	}
	return "[Unit]\nDescription=Lerd plugin " + plugin + " process " + process + "\nAfter=network.target\n" +
		"StartLimitIntervalSec=60\nStartLimitBurst=5\n\n" +
		"[Service]\nExecStart=" + podman.ShellQuote(config.LerdBinary()) + run +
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
// on Linux. site names the site for a process the plugin runs per site.
func StartPluginProcess(plugin, process, site string) error {
	p, err := plugins.Find(plugin)
	if err != nil {
		return err
	}
	proc, ok := p.Process(process)
	if !ok {
		return fmt.Errorf("plugin %s declares no process %q", plugin, process)
	}
	if err := checkProcessSite(plugin, proc, site); err != nil {
		return ProcessSiteError{err}
	}
	if err := processesAllowed(p); err != nil {
		return err
	}
	return startProcessUnit(plugin, process, site)
}

// startProcessUnit writes, arms and starts a process's unit, its checks done.
func startProcessUnit(plugin, process, site string) error {
	unlock, err := config.LockPluginProcesses()
	if err != nil {
		return err
	}
	defer unlock()
	return startProcessUnitLocked(plugin, process, site)
}

// startProcessUnitLocked is startProcessUnit for a caller holding the lock.
func startProcessUnitLocked(plugin, process, site string) error {
	unit := processUnit(plugin, process, site)
	changed, err := services.Mgr.WriteServiceUnitIfChanged(unit, pluginProcessUnitContent(plugin, process, site))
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

// ProcessSiteError is a start refused for its site: missing, unknown, paused,
// or given to a process that belongs to no site.
type ProcessSiteError struct{ error }

func (e ProcessSiteError) Unwrap() error { return e.error }

var processSiteRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]*$`)

// checkProcessSite refuses a site the process cannot run for: a site process
// needs a linked site that is not paused, any other process takes none.
func checkProcessSite(plugin string, proc plugins.Process, siteName string) error {
	if !proc.Site {
		if siteName != "" {
			return fmt.Errorf("process %s of plugin %s belongs to no site", proc.Name, plugin)
		}
		return nil
	}
	if siteName == "" {
		return fmt.Errorf("process %s of plugin %s runs for a site: name it with --site, or site= on the API", proc.Name, plugin)
	}
	// The site lands in the unit's name and ExecStart, where systemd reads % $ \
	// itself, a glob reads * ? [ and a leading dash would pass for a flag.
	if !processSiteRe.MatchString(siteName) {
		return fmt.Errorf("site %q cannot run a plugin process: its name must be letters, digits, - and _, starting with a letter or digit", siteName)
	}
	site, err := config.FindSite(siteName)
	if err != nil {
		return err
	}
	if site.Paused {
		return fmt.Errorf("site %s is paused: unpause it first", siteName)
	}
	return nil
}

// StopPluginProcess stops a plugin's process, for site when it runs per site,
// and removes its unit, so it stays down until the plugin starts it again. It
// needs no loadable plugin, so a broken or revoked one can still be stopped.
func StopPluginProcess(plugin, process, site string) error {
	unit := processUnit(plugin, process, site)
	if p, proc, s, ok := plugins.ParseProcessUnit(unit); !ok || p != plugin || proc != process || s != site {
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
	if site != "" {
		forgetSiteProcess(site, plugins.ProcessWorker(plugin, process))
	} else {
		_ = config.SetPluginProcessIdleSuspended(unit, false) // so a wake leaves it stopped
	}
	return podman.DaemonReloadFn()
}

// stopPluginProcessFromCLI sends a stop asked from inside one of the plugin's own
// processes through lerd-ui, as stopping that process takes its process group or
// cgroup down, this CLI with it, before the unit is removed.
func stopPluginProcessFromCLI(plugin, process, site string) error {
	url, token := os.Getenv("LERD_API_URL"), os.Getenv("LERD_API_TOKEN")
	if os.Getenv("LERD_PROCESS") == "" || os.Getenv("LERD_PLUGIN_NAME") != plugin || url == "" || token == "" {
		return StopPluginProcess(plugin, process, site)
	}
	endpoint := url + "/api/plugin-processes/" + process + "/stop"
	if site != "" {
		endpoint += "?site=" + neturl.QueryEscape(site)
	}
	req, err := http.NewRequest(http.MethodPost, endpoint, nil)
	if err != nil {
		return err
	}
	req.Header.Set(plugins.TokenHeader, token)
	resp, err := (&http.Client{Timeout: 2 * time.Minute}).Do(req)
	if err != nil {
		return StopPluginProcess(plugin, process, site) // lerd-ui is not running
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNoContent {
		return nil
	}
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	return fmt.Errorf("stopping %s: %s", processLabel(plugin, process, site), strings.TrimSpace(string(body)))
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
	return stopPluginProcessUnits(plugin, func(string, string) bool { return false })
}

// StopUndeclaredPluginProcesses stops right away what an update dropped, and
// every process when a changed run sent the permission back to pending.
func StopUndeclaredPluginProcesses(p *plugins.Plugin) error {
	allowed := plugins.PermissionState(p, plugins.PermissionProcess) == plugins.PermissionAllowed
	return stopPluginProcessUnits(p.Name, func(process, site string) bool {
		proc, declared := p.Process(process)
		// A unit started the other way, before the update flipped site, no longer runs.
		return declared && allowed && proc.Site == (site != "")
	})
}

func stopPluginProcessUnits(plugin string, keep func(process, site string) bool) error {
	unlock, err := config.LockPluginProcesses()
	if err != nil {
		return err
	}
	defer unlock()
	removed := false
	var errs []error
	for _, unit := range services.Mgr.ListServiceUnits(plugins.ProcessUnit(plugin, "*")) {
		// The glob also matches a plugin named <plugin>-<more>.
		owner, process, site, ok := plugins.ParseProcessUnit(unit)
		if !ok || owner != plugin || keep(process, site) {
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
// service manager's words: active, inactive or failed. Site names the site of
// a process the plugin runs per site.
type PluginProcessState struct {
	Name  string `json:"name"`
	Site  string `json:"site,omitempty"`
	State string `json:"state"`
}

// PluginProcessStates reports each process the plugin declares, a site process
// once per site it runs for; one without a unit is inactive.
func PluginProcessStates(p *plugins.Plugin) []PluginProcessState {
	out := make([]PluginProcessState, 0, len(p.Processes))
	for _, proc := range p.Processes {
		if !proc.Site {
			out = append(out, PluginProcessState{Name: proc.Name, State: processUnitState(plugins.ProcessUnit(p.Name, proc.Name))})
			continue
		}
		before := len(out)
		for _, unit := range services.Mgr.ListServiceUnits(plugins.SiteProcessUnit(p.Name, proc.Name, "*")) {
			owner, process, site, ok := plugins.ParseProcessUnit(unit)
			if ok && owner == p.Name && process == proc.Name && site != "" {
				out = append(out, PluginProcessState{Name: proc.Name, Site: site, State: processUnitState(unit)})
			}
		}
		if len(out) == before {
			out = append(out, PluginProcessState{Name: proc.Name, State: "inactive"})
		}
	}
	return out
}

func processUnitState(unit string) string {
	if len(services.Mgr.ListServiceUnits(unit)) == 0 {
		return "inactive"
	}
	if s, err := podman.UnitStatus(unit); err == nil && s != "" {
		return s
	}
	return "inactive"
}
