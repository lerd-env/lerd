package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/geodro/lerd/internal/config"
	"github.com/geodro/lerd/internal/plugins"
	"github.com/geodro/lerd/internal/podman"
	"github.com/geodro/lerd/internal/services"
)

func writeProcessPlugin(t *testing.T) string {
	t.Helper()
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	dir := filepath.Join(plugins.Dir(), "relay")
	if err := os.MkdirAll(filepath.Join(dir, "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "bin", "serve"), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	manifest := "api_version: 1\nname: relay\nprocesses:\n  - {name: server, run: bin/serve}\n"
	if err := os.WriteFile(filepath.Join(dir, plugins.ManifestFile), []byte(manifest), 0o644); err != nil {
		t.Fatal(err)
	}
	allowProcesses(t, "relay")
	return dir
}

func swapExecPluginProcess(t *testing.T) *[]*exec.Cmd {
	t.Helper()
	var got []*exec.Cmd
	prev := execPluginProcess
	execPluginProcess = func(cmd *exec.Cmd) error { got = append(got, cmd); return nil }
	t.Cleanup(func() { execPluginProcess = prev })
	return &got
}

// The unit runs `lerd plugin process run`, which becomes the plugin's own
// executable in its folder, with its context in the environment.
func TestPluginProcessRun_ExecsTheDeclaredProcess(t *testing.T) {
	dir := writeProcessPlugin(t)
	got := swapExecPluginProcess(t)

	if err := runPluginProcess("relay", "server", ""); err != nil {
		t.Fatalf("runPluginProcess: %v", err)
	}
	if len(*got) != 1 {
		t.Fatalf("exec called %d times", len(*got))
	}
	cmd := (*got)[0]
	if cmd.Path != filepath.Join(dir, "bin", "serve") || cmd.Dir != dir {
		t.Errorf("execs %q in %q", cmd.Path, cmd.Dir)
	}
	if !slices.Contains(cmd.Env, "LERD_PROCESS=server") || !slices.Contains(cmd.Env, "LERD_SURFACE=process") {
		t.Errorf("env lacks the process context: %v", cmd.Env)
	}
}

// A plugin removed, revoked or no longer declaring the process ends the unit
// cleanly, so a supervisor restarting on failure does not loop on it.
func TestPluginProcessRun_GoneEndsWithoutExec(t *testing.T) {
	writeProcessPlugin(t)
	got := swapExecPluginProcess(t)

	for _, c := range [][2]string{{"relay", "nope"}, {"ghost", "server"}} {
		if err := runPluginProcess(c[0], c[1], ""); err != nil {
			t.Errorf("%v should end without an error, got %v", c, err)
		}
	}
	if len(*got) != 0 {
		t.Errorf("nothing should run, got %d", len(*got))
	}
}

type processUnits struct {
	services.ServiceManager
	units []string
}

func (p processUnits) ListServiceUnits(glob string) []string {
	var out []string
	for _, u := range p.units {
		if ok, _ := filepath.Match(glob, u); ok {
			out = append(out, u)
		}
	}
	return out
}

type processStates map[string]string

func (s processStates) Start(string) error                  { return nil }
func (s processStates) Stop(string) error                   { return nil }
func (s processStates) Restart(string) error                { return nil }
func (s processStates) UnitStatus(n string) (string, error) { return s[n], nil }
func (s processStates) AllUnitStates() map[string]string    { return s }

// `lerd status` lists the plugin processes started through lerd with their
// state, and prints no section when there are none.
func TestPrintPluginProcessStatus(t *testing.T) {
	prevMgr, prevLC := services.Mgr, podman.UnitLifecycle
	t.Cleanup(func() { services.Mgr, podman.UnitLifecycle = prevMgr, prevLC })
	podman.UnitLifecycle = processStates{"lerd-plugin-relay-server": "active", "lerd-plugin-relay-worker": "failed"}

	services.Mgr = processUnits{}
	if out := captureStdout(t, printPluginProcessStatus); out != "" {
		t.Errorf("no processes should print nothing, got %q", out)
	}
	services.Mgr = processUnits{units: []string{"lerd-plugin-relay-server", "lerd-plugin-relay-worker", "lerd-queue-shop"}}
	out := captureStdout(t, printPluginProcessStatus)
	for _, want := range []string{"[Plugin processes]", "relay/server", "relay/worker", "failed"} {
		if !strings.Contains(out, want) {
			t.Errorf("status lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "shop") {
		t.Errorf("a worker unit is not a plugin process:\n%s", out)
	}
}

// unitFake stands in for the service manager and the unit lifecycle, so no
// test reaches systemd, launchd or lerd-supervisor. Unused methods panic.
type unitFake struct {
	services.ServiceManager
	units    map[string]string
	states   map[string]string
	calls    []string
	reloads  int
	stopErrs map[string]error
}

func (f *unitFake) Enable(name string) error {
	f.calls = append(f.calls, "enable:"+name)
	return nil
}

func (f *unitFake) Disable(name string) error {
	f.calls = append(f.calls, "disable:"+name)
	return nil
}

func (f *unitFake) WriteServiceUnitIfChanged(name, content string) (bool, error) {
	f.calls = append(f.calls, "write:"+name)
	changed := f.units[name] != content
	f.units[name] = content
	return changed, nil
}

func (f *unitFake) RemoveServiceUnit(name string) error {
	f.calls = append(f.calls, "remove:"+name)
	delete(f.units, name)
	return nil
}

func (f *unitFake) ListServiceUnits(glob string) []string {
	var out []string
	for name := range f.units {
		if ok, _ := filepath.Match(glob, name); ok {
			out = append(out, name)
		}
	}
	slices.Sort(out)
	return out
}

func (f *unitFake) Start(name string) error {
	f.calls = append(f.calls, "start:"+name)
	f.states[name] = "active"
	return nil
}

func (f *unitFake) Stop(name string) error {
	f.calls = append(f.calls, "stop:"+name)
	if err := f.stopErrs[name]; err != nil {
		return err
	}
	f.states[name] = "inactive"
	return nil
}

func (f *unitFake) Restart(name string) error { return f.Start(name) }

func (f *unitFake) UnitStatus(name string) (string, error) {
	if s, ok := f.states[name]; ok {
		return s, nil
	}
	return "inactive", nil
}

func (f *unitFake) AllUnitStates() map[string]string { return f.states }

func fakeUnits(t *testing.T) *unitFake {
	t.Helper()
	f := &unitFake{units: map[string]string{}, states: map[string]string{}}
	prevMgr, prevLC, prevReload := services.Mgr, podman.UnitLifecycle, podman.DaemonReloadFn
	services.Mgr, podman.UnitLifecycle = f, f
	podman.DaemonReloadFn = func() error { f.reloads++; return nil }
	t.Cleanup(func() { services.Mgr, podman.UnitLifecycle, podman.DaemonReloadFn = prevMgr, prevLC, prevReload })
	return f
}

func installNamedProcessPlugin(t *testing.T, name, manifest string) {
	t.Helper()
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	dir := filepath.Join(plugins.Dir(), name)
	if err := os.MkdirAll(filepath.Join(dir, "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "bin", "serve"), []byte("#!/bin/sh\nexec sleep 300\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, plugins.ManifestFile), []byte(manifest), 0o644); err != nil {
		t.Fatal(err)
	}
	allowProcesses(t, name)
}

// allowProcesses answers yes to the plugin running in the background.
func allowProcesses(t *testing.T, name string) {
	t.Helper()
	if err := plugins.SetPermission(name, plugins.PermissionProcess, true); err != nil {
		t.Fatal(err)
	}
}

const relayManifest = "api_version: 1\nname: relay\nprocesses:\n  - {name: server, run: bin/serve}\n  - {name: worker, run: bin/serve}\n"

// Starting writes a unit that runs the process back through lerd, so the
// plugin never writes one itself, then starts it; a second start rewrites nothing.
func TestStartPluginProcess_WritesAndStartsItsUnit(t *testing.T) {
	installNamedProcessPlugin(t, "relay", relayManifest)
	f := fakeUnits(t)

	if err := StartPluginProcess("relay", "server", ""); err != nil {
		t.Fatalf("StartPluginProcess: %v", err)
	}
	content := f.units["lerd-plugin-relay-server"]
	if !strings.Contains(content, " plugin process run relay server\n") || !strings.Contains(content, "Restart=on-failure") {
		t.Errorf("unit content:\n%s", content)
	}
	if f.reloads != 1 || f.states["lerd-plugin-relay-server"] != "active" {
		t.Errorf("reloads %d, state %q", f.reloads, f.states["lerd-plugin-relay-server"])
	}
	if err := StartPluginProcess("relay", "server", ""); err != nil {
		t.Fatal(err)
	}
	if f.reloads != 1 {
		t.Errorf("an unchanged unit reloaded again: %d", f.reloads)
	}
}

func TestStartPluginProcess_RefusesWhatTheManifestDoesNotDeclare(t *testing.T) {
	installNamedProcessPlugin(t, "relay", relayManifest)
	f := fakeUnits(t)
	if err := StartPluginProcess("relay", "nope", ""); err == nil || !strings.Contains(err.Error(), `"nope"`) {
		t.Errorf("an undeclared process should be refused by name, got %v", err)
	}
	if err := StartPluginProcess("ghost", "server", ""); err == nil {
		t.Error("a plugin that is not installed should be refused")
	}
	if len(f.units) != 0 {
		t.Errorf("nothing should be written, got %v", f.units)
	}
}

func TestStopPluginProcess_StopsAndRemovesItsUnit(t *testing.T) {
	installNamedProcessPlugin(t, "relay", relayManifest)
	f := fakeUnits(t)
	if err := StartPluginProcess("relay", "server", ""); err != nil {
		t.Fatal(err)
	}
	if err := StopPluginProcess("relay", "server", ""); err != nil {
		t.Fatalf("StopPluginProcess: %v", err)
	}
	if _, ok := f.units["lerd-plugin-relay-server"]; ok || f.states["lerd-plugin-relay-server"] != "inactive" {
		t.Errorf("unit still there or running: %v %v", f.units, f.states)
	}
	if err := StopPluginProcess("relay", "bad-name", ""); err == nil {
		t.Error("a name that is not a process name should be refused")
	}
}

// A process stopping itself would take this CLI down with its group, so the stop
// goes to lerd-ui with the plugin's token and the unit is left to it.
func TestStopFromCLI_InsideTheProcessGoesThroughLerdUI(t *testing.T) {
	installNamedProcessPlugin(t, "relay", relayManifest)
	f := fakeUnits(t)
	if err := StartPluginProcess("relay", "server", ""); err != nil {
		t.Fatal(err)
	}
	var got []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = append(got, r.Method+" "+r.URL.Path+" "+r.Header.Get(plugins.TokenHeader))
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()
	t.Setenv("LERD_PROCESS", "server")
	t.Setenv("LERD_PLUGIN_NAME", "relay")
	t.Setenv("LERD_API_URL", srv.URL)
	t.Setenv("LERD_API_TOKEN", "tok")

	if err := stopPluginProcessFromCLI("relay", "server", ""); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(got, []string{"POST /api/plugin-processes/server/stop tok"}) {
		t.Errorf("requests = %v", got)
	}
	if _, ok := f.units["lerd-plugin-relay-server"]; !ok {
		t.Error("the CLI removed the unit itself instead of leaving it to lerd-ui")
	}

	// Another plugin's process, or lerd-ui down, stops in place.
	t.Setenv("LERD_PLUGIN_NAME", "other")
	if err := stopPluginProcessFromCLI("relay", "server", ""); err != nil {
		t.Fatal(err)
	}
	if _, ok := f.units["lerd-plugin-relay-server"]; ok || len(got) != 1 {
		t.Errorf("a stop of another plugin's process should run in place: %v %v", f.units, got)
	}
}

func TestStopFromCLI_ReportsWhatLerdUIRefused(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "plugin relay declares no process nope", http.StatusNotFound)
	}))
	defer srv.Close()
	t.Setenv("LERD_PROCESS", "server")
	t.Setenv("LERD_PLUGIN_NAME", "relay")
	t.Setenv("LERD_API_URL", srv.URL)
	t.Setenv("LERD_API_TOKEN", "tok")
	if err := stopPluginProcessFromCLI("relay", "nope", ""); err == nil || !strings.Contains(err.Error(), "declares no process nope") {
		t.Errorf("err = %v", err)
	}
}

func TestPluginProcessStates(t *testing.T) {
	installNamedProcessPlugin(t, "relay", relayManifest)
	f := fakeUnits(t)
	if err := StartPluginProcess("relay", "server", ""); err != nil {
		t.Fatal(err)
	}
	p, err := plugins.Find("relay")
	if err != nil {
		t.Fatal(err)
	}
	got := PluginProcessStates(p)
	want := []PluginProcessState{{Name: "server", State: "active"}, {Name: "worker", State: "inactive"}}
	if !slices.Equal(got, want) {
		t.Errorf("states = %+v, want %+v", got, want)
	}
	_ = f
}

// Removing a plugin takes its processes with it, and only its own: another
// plugin whose name starts the same way keeps running.
func TestRemovePlugin_StopsItsProcesses(t *testing.T) {
	installNamedProcessPlugin(t, "relay", relayManifest)
	f := fakeUnits(t)
	f.units["lerd-plugin-relay-server"] = "x"
	f.units["lerd-plugin-relay-old"] = "x" // dropped by an update, still running
	f.units["lerd-plugin-relay-two-server"] = "x"
	f.states["lerd-plugin-relay-two-server"] = "active"
	podman.UnitLifecycle = f

	if err := RemovePlugin("relay"); err != nil {
		t.Fatalf("RemovePlugin: %v", err)
	}
	if _, ok := f.units["lerd-plugin-relay-server"]; ok {
		t.Error("the plugin's process unit is still there")
	}
	if _, ok := f.units["lerd-plugin-relay-old"]; ok {
		t.Error("a process an update dropped is still there")
	}
	if _, ok := f.units["lerd-plugin-relay-two-server"]; !ok || f.states["lerd-plugin-relay-two-server"] != "active" {
		t.Error("another plugin's process was taken down")
	}
}

// A started process is armed for login like a site worker, so it comes back
// after a reboot; with autostart off it is disarmed instead.
func TestStartPluginProcess_ArmsItForLogin(t *testing.T) {
	installNamedProcessPlugin(t, "relay", relayManifest)
	setEnableArmsBootOnly(t, true)
	for _, on := range []bool{true, false} {
		setAutostart(t, on)
		allowProcesses(t, "relay")
		f := fakeUnits(t)
		if err := StartPluginProcess("relay", "server", ""); err != nil {
			t.Fatal(err)
		}
		want := map[bool]string{true: "enable:", false: "disable:"}[on] + "lerd-plugin-relay-server"
		if !slices.Contains(f.calls, want) {
			t.Errorf("autostart %v: calls %v, want %s", on, f.calls, want)
		}
	}
}

// A stop that fails leaves the unit in place, so the process is not orphaned
// outside discovery and a later stop or remove can try again.
func TestStopPluginProcess_KeepsTheUnitWhenTheStopFails(t *testing.T) {
	installNamedProcessPlugin(t, "relay", relayManifest)
	f := fakeUnits(t)
	f.units["lerd-plugin-relay-server"] = "x"
	f.stopErrs = map[string]error{"lerd-plugin-relay-server": errors.New("job canceled")}
	if err := StopPluginProcess("relay", "server", ""); err == nil {
		t.Error("a failed stop must be reported")
	}
	if err := RemovePlugin("relay"); err == nil {
		t.Error("remove must fail while its process cannot be stopped")
	}
	if _, ok := f.units["lerd-plugin-relay-server"]; !ok {
		t.Error("the unit was deleted although its process may still run")
	}
}

// Every refreshed catalog stops the processes of the plugins it revokes.
func TestStopRevokedPluginProcesses_RunsAfterACatalogRefresh(t *testing.T) {
	installNamedProcessPlugin(t, "relay", relayManifest)
	f := fakeUnits(t)
	f.units["lerd-plugin-relay-server"] = "x"
	f.states["lerd-plugin-relay-server"] = "active"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(plugins.Catalog{Revoked: []plugins.Revocation{{Name: "relay", Reason: "x", At: "2026-12-01"}}})
	}))
	t.Cleanup(srv.Close)
	orig := plugins.CatalogURL
	plugins.CatalogURL = srv.URL
	t.Cleanup(func() { plugins.CatalogURL = orig })

	if err := plugins.RefreshCatalogOlderThan(0); err != nil {
		t.Fatal(err)
	}
	if _, ok := f.units["lerd-plugin-relay-server"]; ok || f.states["lerd-plugin-relay-server"] != "inactive" {
		t.Errorf("units %v, states %v", f.units, f.states)
	}
}

// Nothing runs in the background until the user allows it, and the refusal
// says how to allow it.
func TestStartPluginProcess_NeedsTheUsersAllowance(t *testing.T) {
	installNamedProcessPlugin(t, "relay", relayManifest)
	f := fakeUnits(t)
	for _, allowed := range []*bool{nil, new(bool)} {
		if allowed == nil {
			t.Setenv("XDG_CONFIG_HOME", t.TempDir()) // never answered
		} else if err := plugins.SetPermission("relay", plugins.PermissionProcess, false); err != nil {
			t.Fatal(err)
		}
		err := StartPluginProcess("relay", "server", "")
		if !errors.Is(err, ErrProcessesNotAllowed) || !strings.Contains(err.Error(), "lerd plugin process on relay") {
			t.Errorf("err = %v", err)
		}
	}
	if len(f.units) != 0 {
		t.Errorf("nothing should be written, got %v", f.units)
	}
}

// A unit lerd start or login brings back runs nothing once the answer is no.
func TestPluginProcessRun_NotAllowedEndsWithoutExec(t *testing.T) {
	installNamedProcessPlugin(t, "relay", relayManifest)
	execs := swapExecPluginProcess(t)
	if err := plugins.SetPermission("relay", plugins.PermissionProcess, false); err != nil {
		t.Fatal(err)
	}
	if err := runPluginProcess("relay", "server", ""); err != nil {
		t.Fatalf("a refused process must end cleanly so its unit does not restart: %v", err)
	}
	if len(*execs) != 0 {
		t.Errorf("exec'd %d times without the user's allowance", len(*execs))
	}
}

// Taking the allowance back stops and removes every process of the plugin.
func TestDenyingProcesses_StopsThem(t *testing.T) {
	installNamedProcessPlugin(t, "relay", relayManifest)
	f := fakeUnits(t)
	if err := StartPluginProcess("relay", "server", ""); err != nil {
		t.Fatal(err)
	}
	if err := plugins.SetPermission("relay", plugins.PermissionProcess, false); err != nil {
		t.Fatal(err)
	}
	if _, ok := f.units["lerd-plugin-relay-server"]; ok || f.states["lerd-plugin-relay-server"] != "inactive" {
		t.Errorf("units %v, states %v", f.units, f.states)
	}
}

// After lerd quit no supervisor runs, so nothing does: removing still works.
func TestRemovePlugin_WithNoSupervisorRunning(t *testing.T) {
	installNamedProcessPlugin(t, "relay", relayManifest)
	f := fakeUnits(t)
	f.units["lerd-plugin-relay-server"] = "x"
	f.stopErrs = map[string]error{"lerd-plugin-relay-server": fmt.Errorf("stop: %w", services.ErrNoSupervisor)}
	prev := supervisedProcessRunning
	supervisedProcessRunning = func(string) bool { return false }
	t.Cleanup(func() { supervisedProcessRunning = prev })
	if err := StopPluginProcess("relay", "server", ""); err != nil {
		t.Fatalf("StopPluginProcess: %v", err)
	}
	f.units["lerd-plugin-relay-server"] = "x"
	if err := RemovePlugin("relay"); err != nil {
		t.Fatalf("RemovePlugin: %v", err)
	}
	if _, ok := f.units["lerd-plugin-relay-server"]; ok {
		t.Error("the unit is still there")
	}
}

// One process that will not stop does not keep the others running, and turning
// the allowance off reports it instead of claiming success.
func TestDenyingProcesses_ReportsAStopThatFailed(t *testing.T) {
	installNamedProcessPlugin(t, "relay", relayManifest)
	f := fakeUnits(t)
	f.units["lerd-plugin-relay-server"] = "x"
	f.units["lerd-plugin-relay-worker"] = "x"
	f.stopErrs = map[string]error{"lerd-plugin-relay-server": errors.New("job canceled")}
	err := plugins.SetPermission("relay", plugins.PermissionProcess, false)
	if err == nil || !strings.Contains(err.Error(), "job canceled") {
		t.Fatalf("err = %v", err)
	}
	if _, ok := f.units["lerd-plugin-relay-worker"]; ok {
		t.Error("the process after the failing one was left running")
	}
	if _, ok := f.units["lerd-plugin-relay-server"]; !ok {
		t.Error("the unit that failed to stop was removed")
	}
}

// A supervisor restarting leaves the process running with no one to answer the
// stop: the unit stays, so the next supervisor adopts it and a retry stops it.
func TestRemovePlugin_KeepsAProcessTheRestartingSupervisorLeftRunning(t *testing.T) {
	installNamedProcessPlugin(t, "relay", relayManifest)
	f := fakeUnits(t)
	f.units["lerd-plugin-relay-server"] = "x"
	f.stopErrs = map[string]error{"lerd-plugin-relay-server": fmt.Errorf("stop: %w", services.ErrNoSupervisor)}
	prev := supervisedProcessRunning
	supervisedProcessRunning = func(unit string) bool { return unit == "lerd-plugin-relay-server" }
	t.Cleanup(func() { supervisedProcessRunning = prev })

	if err := RemovePlugin("relay"); err == nil || !strings.Contains(err.Error(), "restarting") {
		t.Fatalf("err = %v", err)
	}
	if _, ok := f.units["lerd-plugin-relay-server"]; !ok {
		t.Error("the unit of a process still running was deleted")
	}
}

// A process that keeps crashing must reach failed on systemd instead of
// restarting every few seconds forever.
func TestPluginProcessUnit_HasAStartLimit(t *testing.T) {
	content := pluginProcessUnitContent("relay", "server", "")
	unit, _, _ := strings.Cut(content, "[Service]")
	if !strings.Contains(unit, "StartLimitIntervalSec=60\n") || !strings.Contains(unit, "StartLimitBurst=5\n") {
		t.Errorf("no start limit in [Unit]:\n%s", content)
	}
}

// The unit is disabled before its file goes, so systemd leaves no link to it
// in default.target.wants.
func TestStopPluginProcess_DisablesBeforeRemoving(t *testing.T) {
	installNamedProcessPlugin(t, "relay", relayManifest)
	f := fakeUnits(t)
	f.units["lerd-plugin-relay-server"] = "x"
	if err := StopPluginProcess("relay", "server", ""); err != nil {
		t.Fatal(err)
	}
	disable := slices.Index(f.calls, "disable:lerd-plugin-relay-server")
	remove := slices.Index(f.calls, "remove:lerd-plugin-relay-server")
	if disable < 0 || remove < 0 || disable > remove {
		t.Errorf("calls %v, want disable before remove", f.calls)
	}
}

// An update that drops a process stops it right away and leaves the ones it
// still declares running.
func TestStopUndeclaredPluginProcesses(t *testing.T) {
	installNamedProcessPlugin(t, "relay", relayManifest)
	f := fakeUnits(t)
	for _, u := range []string{"lerd-plugin-relay-server", "lerd-plugin-relay-old"} {
		f.units[u] = "x"
		f.states[u] = "active"
	}
	p, err := plugins.Find("relay")
	if err != nil {
		t.Fatal(err)
	}
	if err := StopUndeclaredPluginProcesses(p); err != nil {
		t.Fatal(err)
	}
	if _, ok := f.units["lerd-plugin-relay-old"]; ok || f.states["lerd-plugin-relay-old"] != "inactive" {
		t.Error("the process the update dropped still runs")
	}
	if _, ok := f.units["lerd-plugin-relay-server"]; !ok || f.states["lerd-plugin-relay-server"] != "active" {
		t.Error("a process the update kept was stopped")
	}
}

// An update that changes a process's run sends the permission back to pending,
// so nothing keeps running from the old executable the answer no longer covers.
func TestStopUndeclaredPluginProcesses_StopsWhenTheRunChanged(t *testing.T) {
	installNamedProcessPlugin(t, "relay", relayManifest)
	f := fakeUnits(t)
	f.units["lerd-plugin-relay-server"] = "x"
	f.states["lerd-plugin-relay-server"] = "active"
	changed := strings.Replace(relayManifest, "{name: server, run: bin/serve}", "{name: server, run: bin/serve2}", 1)
	if err := os.WriteFile(filepath.Join(plugins.Dir(), "relay", "bin", "serve2"), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(plugins.Dir(), "relay", plugins.ManifestFile), []byte(changed), 0o644); err != nil {
		t.Fatal(err)
	}
	p, err := plugins.Find("relay")
	if err != nil {
		t.Fatal(err)
	}
	if err := StopUndeclaredPluginProcesses(p); err != nil {
		t.Fatal(err)
	}
	if _, ok := f.units["lerd-plugin-relay-server"]; ok {
		t.Error("a process whose run changed kept running without an answer")
	}
}

// A dropped process that will not stop is an error, so the update reports it.
func TestStopUndeclaredPluginProcesses_ReportsAFailedStop(t *testing.T) {
	installNamedProcessPlugin(t, "relay", relayManifest)
	f := fakeUnits(t)
	f.units["lerd-plugin-relay-old"] = "x"
	f.stopErrs = map[string]error{"lerd-plugin-relay-old": errors.New("job canceled")}
	p, err := plugins.Find("relay")
	if err != nil {
		t.Fatal(err)
	}
	if err := StopUndeclaredPluginProcesses(p); err == nil {
		t.Error("a dropped process that kept running was not reported")
	}
	if _, ok := f.units["lerd-plugin-relay-old"]; !ok {
		t.Error("the unit was deleted although its process may still run")
	}
}

// A worker whose unit would be lerd-plugin-<plugin>-<process> is refused, by
// either spelling: worker plugin-relay on site server, or plugin on relay-server.
func TestWorkerUnit_CannotTakeAPluginProcessName(t *testing.T) {
	for _, unit := range []string{"lerd-plugin-relay-server", WorkerUnitName("relay-server", "", "plugin")} {
		if err := refusePluginProcessUnit(unit); err == nil || !strings.Contains(err.Error(), "plugin process") {
			t.Errorf("%s = %v, want refused", unit, err)
		}
	}
	for _, unit := range []string{"lerd-queue-shop", WorkerUnitName("shop", "", "plugins"), WorkerUnitName("shop", "", "lerd-plugin-watch")} {
		if err := refusePluginProcessUnit(unit); err != nil {
			t.Errorf("%s refused: %v", unit, err)
		}
	}
}

// The lerd binary may live under a path with a space; the unit must still run it.
func TestPluginProcessUnit_QuotesTheBinary(t *testing.T) {
	t.Setenv("HOME", "/Users/My Name") // a test binary falls back to ~/.local/bin/lerd
	bin := config.LerdBinary()
	if !strings.Contains(bin, " ") {
		t.Skipf("binary path %q has no space to quote", bin)
	}
	content := pluginProcessUnitContent("relay", "server", "")
	if got := services.UnitExecBinary(content); got != bin {
		t.Errorf("unit runs %q, want %q:\n%s", got, bin, content)
	}
}

// A refused worker is refused before anything changes, so the workers it would
// replace keep running.
func TestPrepareWorkerStart_RefusesAPluginProcessNameBeforeStoppingConflicts(t *testing.T) {
	installNamedProcessPlugin(t, "relay", relayManifest)
	f := fakeUnits(t)
	f.units["lerd-queue-server"] = "x"
	f.states["lerd-queue-server"] = "active"
	w := config.FrameworkWorker{Command: "true", ConflictsWith: []string{"queue"}}
	if _, err := prepareWorkerStart("server", t.TempDir(), "", "", "plugin-relay", w); err == nil || !strings.Contains(err.Error(), "plugin process") {
		t.Fatalf("err = %v, want the plugin process name refused", err)
	}
	if len(f.calls) != 0 || f.states["lerd-queue-server"] != "active" {
		t.Errorf("a refused start touched units: %v", f.calls)
	}
}

// The process replaces lerd through syscall.Exec, which keeps duplicate keys, so
// the plugin's PATH has to be the only one or env reads lerd's first.
func TestLastEnvWins(t *testing.T) {
	got := lastEnvWins([]string{"PATH=/usr/bin", "HOME=/h", "PATH=/opt/lerd/bin:/usr/bin", "LERD_PROCESS=server"})
	want := []string{"PATH=/opt/lerd/bin:/usr/bin", "HOME=/h", "LERD_PROCESS=server"}
	if !slices.Equal(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

const siteRelayManifest = "api_version: 1\nname: relay\nprocesses:\n  - {name: server, run: bin/serve}\n  - {name: tunnel, run: bin/serve, site: true}\n"

func addProcessSite(t *testing.T, name string, paused bool) {
	t.Helper()
	if err := config.AddSite(config.Site{Name: name, Path: t.TempDir(), Domains: []string{name + ".test"}, Paused: paused}); err != nil {
		t.Fatal(err)
	}
}

// A site process runs as one unit per site the plugin starts it for, its unit
// running the process back through lerd with the site named.
func TestStartPluginProcess_RunsASiteProcessPerSite(t *testing.T) {
	installNamedProcessPlugin(t, "relay", siteRelayManifest)
	addProcessSite(t, "shop", false)
	addProcessSite(t, "blog-two", false)
	f := fakeUnits(t)

	for _, site := range []string{"shop", "blog-two"} {
		if err := StartPluginProcess("relay", "tunnel", site); err != nil {
			t.Fatalf("start for %s: %v", site, err)
		}
	}
	content := f.units["lerd-plugin-relay-tunnel_shop"]
	if !strings.Contains(content, " plugin process run relay tunnel 'shop'\n") {
		t.Errorf("unit content:\n%s", content)
	}
	if f.states["lerd-plugin-relay-tunnel_shop"] != "active" || f.states["lerd-plugin-relay-tunnel_blog-two"] != "active" {
		t.Errorf("states = %v", f.states)
	}
	if err := StopPluginProcess("relay", "tunnel", "shop"); err != nil {
		t.Fatal(err)
	}
	if _, ok := f.units["lerd-plugin-relay-tunnel_shop"]; ok {
		t.Error("the stopped site's unit is still there")
	}
	if _, ok := f.units["lerd-plugin-relay-tunnel_blog-two"]; !ok {
		t.Error("stopping one site's unit took another site's down")
	}
}

// A site process needs a linked site that is not paused, and a process that
// belongs to no site refuses one, so no unit is written for either mistake.
func TestStartPluginProcess_RefusesAWrongSite(t *testing.T) {
	installNamedProcessPlugin(t, "relay", siteRelayManifest)
	addProcessSite(t, "shop", false)
	addProcessSite(t, "asleep", true)
	// Registered by hand, as a domain may not carry what these names do.
	for i, odd := range []string{"odd%name", "a$HOME", "-flag", "shop*"} {
		if err := config.AddSite(config.Site{Name: odd, Path: t.TempDir(), Domains: []string{fmt.Sprintf("odd%d.test", i)}}); err != nil {
			t.Fatal(err)
		}
	}
	f := fakeUnits(t)
	cases := []struct{ process, site, want string }{
		{"tunnel", "", "runs for a site"},
		{"server", "shop", "belongs to no site"},
		{"tunnel", "ghost", `"ghost"`},
		{"tunnel", "asleep", "paused"},
		{"tunnel", "odd%name", `"odd%name"`},
		{"tunnel", "a$HOME", `"a$HOME"`},
		{"tunnel", "-flag", `"-flag"`},
		{"tunnel", "shop*", `"shop*"`},
	}
	for _, c := range cases {
		if err := StartPluginProcess("relay", c.process, c.site); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("start %s for %q: want %q, got %v", c.process, c.site, c.want, err)
		}
	}
	if len(f.units) != 0 {
		t.Errorf("nothing should be written, got %v", f.units)
	}
}

// The unit's run hands the process its site the way a site command gets it,
// and a site that went away since ends the unit cleanly.
func TestPluginProcessRun_HandsASiteProcessItsSite(t *testing.T) {
	installNamedProcessPlugin(t, "relay", siteRelayManifest)
	addProcessSite(t, "shop", false)
	got := swapExecPluginProcess(t)

	if err := runPluginProcess("relay", "tunnel", "shop"); err != nil {
		t.Fatal(err)
	}
	if len(*got) != 1 || !slices.Contains((*got)[0].Env, "LERD_SITE=shop") || !slices.Contains((*got)[0].Env, "LERD_DOMAIN=shop.test") {
		t.Fatalf("exec = %v", *got)
	}
	if err := runPluginProcess("relay", "tunnel", "ghost"); err != nil {
		t.Errorf("a site that is gone should end without an error, got %v", err)
	}
	if len(*got) != 1 {
		t.Errorf("nothing should run for a site that is gone, got %d", len(*got))
	}
}

// Taking the allowance back, removing or revoking the plugin all go through
// the same sweep, which takes the site units along with the rest.
func TestStopPluginProcesses_TakesTheSiteUnits(t *testing.T) {
	installNamedProcessPlugin(t, "relay", siteRelayManifest)
	f := fakeUnits(t)
	for _, u := range []string{"lerd-plugin-relay-server", "lerd-plugin-relay-tunnel_shop", "lerd-plugin-relay-tunnel_blog-two", "lerd-plugin-relay-two-tunnel_shop"} {
		f.units[u] = "x"
		f.states[u] = "active"
	}
	if err := StopPluginProcesses("relay"); err != nil {
		t.Fatal(err)
	}
	for _, u := range []string{"lerd-plugin-relay-server", "lerd-plugin-relay-tunnel_shop", "lerd-plugin-relay-tunnel_blog-two"} {
		if _, ok := f.units[u]; ok {
			t.Errorf("%s is still there", u)
		}
	}
	if _, ok := f.units["lerd-plugin-relay-two-tunnel_shop"]; !ok {
		t.Error("another plugin's site unit was taken down")
	}
}

// An update that turns a process into a site process, or back, stops the
// units started the other way, which the new manifest no longer runs.
func TestStopUndeclaredPluginProcesses_StopsUnitsOfTheOtherKind(t *testing.T) {
	installNamedProcessPlugin(t, "relay", siteRelayManifest)
	f := fakeUnits(t)
	for _, u := range []string{"lerd-plugin-relay-server", "lerd-plugin-relay-server_shop", "lerd-plugin-relay-tunnel", "lerd-plugin-relay-tunnel_shop"} {
		f.units[u] = "x"
		f.states[u] = "active"
	}
	p, err := plugins.Find("relay")
	if err != nil {
		t.Fatal(err)
	}
	if err := StopUndeclaredPluginProcesses(p); err != nil {
		t.Fatal(err)
	}
	for u, want := range map[string]bool{"lerd-plugin-relay-server": true, "lerd-plugin-relay-server_shop": false, "lerd-plugin-relay-tunnel": false, "lerd-plugin-relay-tunnel_shop": true} {
		if _, ok := f.units[u]; ok != want {
			t.Errorf("%s kept = %v, want %v", u, ok, want)
		}
	}
}

// A site process reports one state per site it runs for, and inactive with no
// site when it runs for none.
func TestPluginProcessStates_ListsEachSite(t *testing.T) {
	installNamedProcessPlugin(t, "relay", siteRelayManifest)
	f := fakeUnits(t)
	f.units["lerd-plugin-relay-tunnel_shop"] = "x"
	f.states["lerd-plugin-relay-tunnel_shop"] = "active"
	f.units["lerd-plugin-relay-tunnel_blog"] = "x"
	f.states["lerd-plugin-relay-tunnel_blog"] = "failed"
	p, err := plugins.Find("relay")
	if err != nil {
		t.Fatal(err)
	}
	got := PluginProcessStates(p)
	want := []PluginProcessState{{Name: "server", State: "inactive"}, {Name: "tunnel", Site: "blog", State: "failed"}, {Name: "tunnel", Site: "shop", State: "active"}}
	if !slices.Equal(got, want) {
		t.Errorf("states = %+v, want %+v", got, want)
	}
	delete(f.units, "lerd-plugin-relay-tunnel_shop")
	delete(f.units, "lerd-plugin-relay-tunnel_blog")
	got = PluginProcessStates(p)
	want = []PluginProcessState{{Name: "server", State: "inactive"}, {Name: "tunnel", State: "inactive"}}
	if !slices.Equal(got, want) {
		t.Errorf("with no site: states = %+v, want %+v", got, want)
	}
}

// The question names a site process as one, since it runs once per site.
func TestProcessSummary_NamesSiteProcesses(t *testing.T) {
	p := &plugins.Plugin{Manifest: plugins.Manifest{Processes: []plugins.Process{{Name: "hub", Run: "bin/serve"}, {Name: "tunnel", Run: "bin/serve", Site: true}}}}
	if got, want := processSummary(p), "hub (bin/serve), tunnel (bin/serve, per site)"; got != want {
		t.Errorf("processSummary = %q, want %q", got, want)
	}
}
