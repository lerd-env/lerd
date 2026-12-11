package ui

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	lerdcli "github.com/geodro/lerd/internal/cli"
	"github.com/geodro/lerd/internal/plugins"
	"github.com/geodro/lerd/internal/podman"
	"github.com/geodro/lerd/internal/services"
)

// processUnitsFake stands in for the service manager and unit lifecycle, so no
// test reaches systemd, launchd or lerd-supervisor. Unused methods panic.
type processUnitsFake struct {
	services.ServiceManager
	units   map[string]string
	states  map[string]string
	stopErr error
}

func (f *processUnitsFake) WriteServiceUnitIfChanged(name, content string) (bool, error) {
	changed := f.units[name] != content
	f.units[name] = content
	return changed, nil
}
func (f *processUnitsFake) RemoveServiceUnit(name string) error { delete(f.units, name); return nil }
func (f *processUnitsFake) ListServiceUnits(glob string) []string {
	var out []string
	for u := range f.units {
		if ok, _ := filepath.Match(glob, u); ok {
			out = append(out, u)
		}
	}
	return out
}
func (f *processUnitsFake) Start(n string) error { f.states[n] = "active"; return nil }
func (f *processUnitsFake) Stop(n string) error {
	if f.stopErr != nil {
		return f.stopErr
	}
	f.states[n] = "inactive"
	return nil
}
func (f *processUnitsFake) Restart(n string) error              { return f.Start(n) }
func (f *processUnitsFake) UnitStatus(n string) (string, error) { return f.states[n], nil }
func (f *processUnitsFake) AllUnitStates() map[string]string    { return f.states }
func (f *processUnitsFake) Enable(string) error                 { return nil }
func (f *processUnitsFake) Disable(string) error                { return nil }

// installProcessPlugin installs echo declaring a server process, with every
// unit operation going to a fake.
func installProcessPlugin(t *testing.T) *processUnitsFake {
	t.Helper()
	notifyGateConfigDir(t)
	installAPIPlugin(t)
	path := filepath.Join(plugins.Dir(), "echo", plugins.ManifestFile)
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, append(data, "processes:\n  - {name: server, run: bin/say}\n"...), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := plugins.SetPermission("echo", plugins.PermissionProcess, true); err != nil {
		t.Fatal(err)
	}
	f := &processUnitsFake{units: map[string]string{}, states: map[string]string{}}
	prevMgr, prevLC, prevReload := services.Mgr, podman.UnitLifecycle, podman.DaemonReloadFn
	services.Mgr, podman.UnitLifecycle = f, f
	podman.DaemonReloadFn = func() error { return nil }
	t.Cleanup(func() { services.Mgr, podman.UnitLifecycle, podman.DaemonReloadFn = prevMgr, prevLC, prevReload })
	return f
}

func processRequest(t *testing.T, method, path, plugin string) *http.Request {
	t.Helper()
	req := localRequest(method, path, "")
	if plugin != "" {
		token, err := plugins.Token(plugin)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set(plugins.TokenHeader, token)
	}
	return req
}

// A plugin starts, lists and stops its own processes with its token; the
// plugin is the token's, never one named in the path.
func TestPluginProcesses_StartListStopWithItsToken(t *testing.T) {
	f := installProcessPlugin(t)

	rec := httptest.NewRecorder()
	handlePluginProcesses(rec, processRequest(t, http.MethodPost, "/api/plugin-processes/server/start", "echo"))
	if rec.Code != http.StatusNoContent || f.states["lerd-plugin-echo-server"] != "active" {
		t.Fatalf("start = %d %s, states %v", rec.Code, rec.Body, f.states)
	}

	rec = httptest.NewRecorder()
	handlePluginProcesses(rec, processRequest(t, http.MethodGet, "/api/plugin-processes", "echo"))
	var got []struct{ Name, State string }
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || len(got) != 1 || got[0].Name != "server" || got[0].State != "active" {
		t.Fatalf("list = %d %s", rec.Code, rec.Body)
	}

	rec = httptest.NewRecorder()
	handlePluginProcesses(rec, processRequest(t, http.MethodPost, "/api/plugin-processes/server/stop", "echo"))
	if _, ok := f.units["lerd-plugin-echo-server"]; rec.Code != http.StatusNoContent || ok {
		t.Errorf("stop = %d %s, units %v", rec.Code, rec.Body, f.units)
	}
}

func TestPluginProcesses_Refusals(t *testing.T) {
	installProcessPlugin(t)
	cases := []struct {
		name, method, path, plugin string
		want                       int
	}{
		{"no token", http.MethodPost, "/api/plugin-processes/server/start", "", http.StatusUnauthorized},
		{"a token of no installed plugin", http.MethodPost, "/api/plugin-processes/server/start", "ghost", http.StatusUnauthorized},
		{"undeclared process", http.MethodPost, "/api/plugin-processes/nope/start", "echo", http.StatusNotFound},
		{"unknown action", http.MethodPost, "/api/plugin-processes/server/restart", "echo", http.StatusNotFound},
		{"wrong method", http.MethodDelete, "/api/plugin-processes/server/start", "echo", http.StatusMethodNotAllowed},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			handlePluginProcesses(rec, processRequest(t, c.method, c.path, c.plugin))
			if rec.Code != c.want {
				t.Errorf("status = %d, want %d (%s)", rec.Code, c.want, rec.Body)
			}
		})
	}
	rec := httptest.NewRecorder()
	req := processRequest(t, http.MethodGet, "/api/plugin-processes", "echo")
	req.RemoteAddr = "192.168.1.20:50000"
	handlePluginProcesses(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Errorf("a LAN caller = %d, want 403", rec.Code)
	}
	// A local reverse proxy connects from loopback for a remote caller.
	rec = httptest.NewRecorder()
	req = processRequest(t, http.MethodGet, "/api/plugin-processes", "echo")
	req.Header.Set("X-Forwarded-For", "203.0.113.9")
	handlePluginProcesses(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Errorf("a proxied caller = %d, want 403", rec.Code)
	}
	if !isLoopbackOnlyPath("/api/plugin-processes/server/start") {
		t.Error("the remote dashboard gate must keep the processes API host-only")
	}
}

// The plugin's card lists each process with whether it runs.
func TestPluginManager_ListsProcessesWithTheirState(t *testing.T) {
	f := installProcessPlugin(t)
	f.units["lerd-plugin-echo-server"] = "x"
	f.states["lerd-plugin-echo-server"] = "failed"
	for _, feat := range managedPlugins()[0].Features {
		if feat.Kind == "process" {
			if feat.Name != "server" || feat.State != "failed" {
				t.Errorf("feature = %+v", feat)
			}
			return
		}
	}
	t.Error("the card does not list the process")
}

// A revoked plugin's processes stop with the rest of it.
func TestStopRevokedPluginProcesses(t *testing.T) {
	f := installProcessPlugin(t)
	f.units["lerd-plugin-echo-server"] = "x"
	f.states["lerd-plugin-echo-server"] = "active"
	serveRevocation(t, plugins.Revocation{Name: "echo", Reason: "x", At: "2026-12-01"})

	lerdcli.StopRevokedPluginProcesses()
	if _, ok := f.units["lerd-plugin-echo-server"]; ok || f.states["lerd-plugin-echo-server"] != "inactive" {
		t.Errorf("units %v, states %v", f.units, f.states)
	}
}

func serveRevocation(t *testing.T, r plugins.Revocation) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(plugins.Catalog{Revoked: []plugins.Revocation{r}})
	}))
	t.Cleanup(srv.Close)
	orig := plugins.CatalogURL
	plugins.CatalogURL = srv.URL
	t.Cleanup(func() { plugins.CatalogURL = orig })
	if err := plugins.RefreshCatalogOlderThan(0); err != nil && !strings.Contains(err.Error(), "revoked") {
		t.Fatal(err)
	}
}

// Without the user's allowance the plugin's own start is refused, and the card
// carries the question with what an answer covers.
func TestPluginProcesses_StartNeedsTheUsersAllowance(t *testing.T) {
	f := installProcessPlugin(t)
	if err := plugins.SetPermission("echo", plugins.PermissionProcess, false); err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	handlePluginProcesses(rec, processRequest(t, http.MethodPost, "/api/plugin-processes/server/start", "echo"))
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "lerd plugin process on echo") || len(f.units) != 0 {
		t.Errorf("start = %d %s, units %v", rec.Code, rec.Body, f.units)
	}
	row := managedPlugins()[0]
	p, _ := plugins.Find("echo")
	if row.Process != plugins.PermissionDenied || row.ProcessScope != plugins.Scope(p, plugins.PermissionProcess) {
		t.Errorf("row process %q scope %q", row.Process, row.ProcessScope)
	}
}

// Turning it off from the card is the user's answer, and stops what runs.
func TestPluginManager_DenyingProcessesStopsThem(t *testing.T) {
	f := installProcessPlugin(t)
	rec := httptest.NewRecorder()
	handlePluginProcesses(rec, processRequest(t, http.MethodPost, "/api/plugin-processes/server/start", "echo"))
	if rec.Code != http.StatusNoContent {
		t.Fatalf("start = %d %s", rec.Code, rec.Body)
	}
	p, _ := plugins.Find("echo")
	body, _ := json.Marshal(map[string]any{"allowed": false, "scope": plugins.Scope(p, plugins.PermissionProcess)})
	rec = httptest.NewRecorder()
	handlePluginManager(rec, localRequest(http.MethodPost, "/api/plugin-manager/echo/process", string(body)))
	if rec.Code != http.StatusOK {
		t.Fatalf("answer = %d %s", rec.Code, rec.Body)
	}
	if _, ok := f.units["lerd-plugin-echo-server"]; ok || f.states["lerd-plugin-echo-server"] != "inactive" {
		t.Errorf("units %v, states %v", f.units, f.states)
	}
}

// A deny whose stop failed is reported, not shown as done.
func TestPluginManager_DenyReportsAStopThatFailed(t *testing.T) {
	f := installProcessPlugin(t)
	f.units["lerd-plugin-echo-server"] = "x"
	f.stopErr = errors.New("job canceled")
	p, _ := plugins.Find("echo")
	body, _ := json.Marshal(map[string]any{"allowed": false, "scope": plugins.Scope(p, plugins.PermissionProcess)})
	rec := httptest.NewRecorder()
	handlePluginManager(rec, localRequest(http.MethodPost, "/api/plugin-manager/echo/process", string(body)))
	if rec.Code == http.StatusOK || !strings.Contains(rec.Body.String(), "job canceled") {
		t.Errorf("answer = %d %s", rec.Code, rec.Body)
	}
}

// A started plugin process reaches the services list as a worker-like row,
// with its state, so the dashboard's Workers card can show it.
func TestPluginProcessServices_ListsEachStartedProcess(t *testing.T) {
	prevUnits, prevStatus := pluginProcessUnits, pluginProcessStatus
	t.Cleanup(func() { pluginProcessUnits, pluginProcessStatus = prevUnits, prevStatus })
	pluginProcessUnits = func() []string { return []string{"lerd-plugin-relay-server", "lerd-plugin-keg-mysql"} }
	pluginProcessStatus = func(u string) (string, error) {
		if u == "lerd-plugin-keg-mysql" {
			return "failed", nil
		}
		return "active", nil
	}
	got := pluginProcessServices()
	if len(got) != 2 {
		t.Fatalf("got %+v", got)
	}
	if got[0].Name != "plugin-relay-server" || got[0].PluginProcess != "relay/server" || got[0].Status != "active" {
		t.Errorf("first = %+v", got[0])
	}
	if got[1].PluginProcess != "keg/mysql" || got[1].Status != "failed" {
		t.Errorf("second = %+v", got[1])
	}
}

// A process that crashes on its own changes the key, which is what makes the
// watcher publish the services to an open dashboard.
func TestPluginProcessStateKey_ChangesWhenAProcessFails(t *testing.T) {
	prevUnits, prevStatus := pluginProcessUnits, pluginProcessStatus
	t.Cleanup(func() { pluginProcessUnits, pluginProcessStatus = prevUnits, prevStatus })
	state := "active"
	pluginProcessUnits = func() []string { return []string{"lerd-plugin-relay-server"} }
	pluginProcessStatus = func(string) (string, error) { return state, nil }
	before := pluginProcessStateKey()
	if pluginProcessStateKey() != before {
		t.Fatal("the key changed with nothing changing")
	}
	state = "failed"
	if pluginProcessStateKey() == before {
		t.Error("a failed process left the key as it was")
	}
}
