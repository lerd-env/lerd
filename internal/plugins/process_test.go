package plugins

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/geodro/lerd/internal/config"
)

func TestReadManifest_Processes(t *testing.T) {
	dir := writePlugin(t, t.TempDir(), "relay", "api_version: 1\nname: relay\nprocesses:\n  - {name: server, run: bin/run}\n  - {name: web2, run: bin/run}\n")
	p, err := ReadPlugin(dir)
	if err != nil {
		t.Fatalf("a plugin with processes should load: %v", err)
	}
	if got, ok := p.Process("server"); !ok || got.Run != "bin/run" {
		t.Errorf("Process(server) = %+v, %v", got, ok)
	}
	if _, ok := p.Process("nope"); ok {
		t.Error("an undeclared process must not be found")
	}
	if !slices.Contains(p.Surfaces(), "processes") {
		t.Errorf("Surfaces() = %v, want processes", p.Surfaces())
	}
	if !slices.Contains(p.Features(), Feature{Kind: "process", Name: "server", Detail: "bin/run"}) {
		t.Errorf("Features() = %+v, want the server process", p.Features())
	}
}

// A dash would make lerd-plugin-<plugin>-<process> ambiguous between plugins,
// so a process name is letters and digits only, and refused by name otherwise.
func TestReadManifest_ProcessRefusals(t *testing.T) {
	cases := []struct{ name, manifest, want string }{
		{"dash in name", "processes:\n  - {name: queue-worker, run: bin/run}\n", `"queue-worker"`},
		{"upper case", "processes:\n  - {name: Server, run: bin/run}\n", `"Server"`},
		{"duplicate", "processes:\n  - {name: server, run: bin/run}\n  - {name: server, run: bin/run}\n", `"server" is declared twice`},
		{"missing run", "processes:\n  - {name: server, run: bin/nope}\n", "bin/nope"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			dir := writePlugin(t, t.TempDir(), "p", "api_version: 1\nname: p\n"+c.manifest)
			_, err := ReadPlugin(dir)
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("error should name %q, got %v", c.want, err)
			}
		})
	}
}

func TestProcessUnit_RoundTrips(t *testing.T) {
	unit := ProcessUnit("my-relay", "server")
	if unit != "lerd-plugin-my-relay-server" {
		t.Fatalf("ProcessUnit = %q", unit)
	}
	if !IsProcessUnit(unit) || IsProcessUnit("lerd-queue-shop") {
		t.Error("IsProcessUnit should tell a plugin's unit from a worker's")
	}
	plugin, process, ok := ProcessOfUnit(unit)
	if !ok || plugin != "my-relay" || process != "server" {
		t.Errorf("ProcessOfUnit = %q, %q, %v", plugin, process, ok)
	}
	if _, _, ok := ProcessOfUnit("lerd-queue-shop"); ok {
		t.Error("a worker unit is not a plugin process")
	}
}

// The process runs in the plugin's folder with the context every surface gets,
// plus its own name, and never with anything the manifest could declare.
func TestProcessCommand(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	dir := writePlugin(t, t.TempDir(), "relay", "api_version: 1\nname: relay\nprocesses:\n  - {name: server, run: bin/run}\n")
	p, err := ReadPlugin(dir)
	if err != nil {
		t.Fatal(err)
	}
	cmd, err := p.ProcessCommand("server")
	if err != nil {
		t.Fatal(err)
	}
	if cmd.Dir != dir || cmd.Path != filepath.Join(dir, "bin", "run") {
		t.Errorf("cmd runs %q in %q", cmd.Path, cmd.Dir)
	}
	for _, want := range []string{"LERD_SURFACE=process", "LERD_PROCESS=server", "LERD_PLUGIN_NAME=relay"} {
		if !slices.Contains(cmd.Env, want) {
			t.Errorf("env lacks %s", want)
		}
	}
	if _, err := p.ProcessCommand("nope"); err == nil {
		t.Error("an undeclared process must be refused")
	}
	if _, err := os.Stat(DataDirFor("relay")); err != nil {
		t.Errorf("the data dir should exist before the process starts: %v", err)
	}
}

// Running in the background is a permission like a schedule: pending until
// answered, asked again when an update changes a process, forgotten on removal.
func TestProcessState_FollowsTheUsersAnswer(t *testing.T) {
	isolate(t)
	state := func() string {
		p, err := Find("relay")
		if err != nil {
			t.Fatal(err)
		}
		return PermissionState(p, PermissionProcess)
	}
	writePlugin(t, Dir(), "relay", "api_version: 1\nname: relay\n")
	if got := state(); got != PermissionNone {
		t.Fatalf("without processes: %q, want none", got)
	}
	writePlugin(t, Dir(), "relay", "api_version: 1\nname: relay\nprocesses:\n  - {name: server, run: bin/run}\n")
	if got := state(); got != PermissionPending {
		t.Fatalf("after an update adds a process: %q, want pending", got)
	}
	if err := SetPermission("relay", PermissionProcess, true); err != nil {
		t.Fatal(err)
	}
	if got := state(); got != PermissionAllowed {
		t.Fatalf("after allowing: %q", got)
	}
	writePlugin(t, Dir(), "relay", "api_version: 1\nname: relay\nversion: 0.2.0\nprocesses:\n  - {name: server, run: bin/run}\n")
	if got := state(); got != PermissionAllowed {
		t.Fatalf("an update that keeps the processes: %q, want the answer kept", got)
	}
	writePlugin(t, Dir(), "relay", "api_version: 1\nname: relay\nprocesses:\n  - {name: server, run: bin/run}\n  - {name: worker, run: bin/run}\n")
	if got := state(); got != PermissionPending {
		t.Fatalf("an update that adds a process: %q, want asked again", got)
	}
	if err := Remove("relay"); err != nil {
		t.Fatal(err)
	}
	writePlugin(t, Dir(), "relay", "api_version: 1\nname: relay\nprocesses:\n  - {name: server, run: bin/run}\n")
	if got := state(); got != PermissionPending {
		t.Fatalf("after a reinstall: %q, want pending again", got)
	}
}

// Taking the answer back is how lerd hears to stop what already runs.
func TestSetPermission_TellsOnProcessesDenied(t *testing.T) {
	isolate(t)
	writePlugin(t, Dir(), "relay", "api_version: 1\nname: relay\nprocesses:\n  - {name: server, run: bin/run}\n")
	var denied []string
	orig := OnProcessesDenied
	OnProcessesDenied = func(name string) error { denied = append(denied, name); return nil }
	t.Cleanup(func() { OnProcessesDenied = orig })

	if err := SetPermission("relay", PermissionProcess, true); err != nil || len(denied) != 0 {
		t.Fatalf("allowing: err %v, denied %v", err, denied)
	}
	if err := SetPermission("relay", PermissionProcess, false); err != nil || len(denied) != 1 || denied[0] != "relay" {
		t.Fatalf("denying: err %v, denied %v", err, denied)
	}
}

// A stop that failed comes back to whoever turned it off, while the answer
// still holds, so nothing starts again.
func TestSetPermission_ReturnsAFailedStop(t *testing.T) {
	isolate(t)
	writePlugin(t, Dir(), "relay", "api_version: 1\nname: relay\nprocesses:\n  - {name: server, run: bin/run}\n")
	orig := OnProcessesDenied
	OnProcessesDenied = func(string) error { return errors.New("job canceled") }
	t.Cleanup(func() { OnProcessesDenied = orig })
	if err := SetPermission("relay", PermissionProcess, false); err == nil || !strings.Contains(err.Error(), "job canceled") {
		t.Fatalf("err = %v", err)
	}
	p, _ := Find("relay")
	if got := PermissionState(p, PermissionProcess); got != PermissionDenied {
		t.Errorf("state = %q, want denied", got)
	}
}

// An update tells lerd what the new version declares, so it can stop a
// process that was dropped; a first install is not an update.
func TestPlace_ReportsAnUpdate(t *testing.T) {
	isolate(t)
	var updated []string
	orig := OnUpdated
	OnUpdated = func(p *Plugin) error { updated = append(updated, p.Name); return nil }
	t.Cleanup(func() { OnUpdated = orig })

	src := writePlugin(t, t.TempDir(), "relay", "api_version: 1\nname: relay\n")
	if _, err := Install(src); err != nil {
		t.Fatal(err)
	}
	if len(updated) != 0 {
		t.Fatalf("a first install was reported as an update: %v", updated)
	}
	stage := t.TempDir()
	staged := filepath.Join(stage, "plugin")
	if err := os.Rename(writePlugin(t, stage, "relay", "api_version: 1\nname: relay\n"), staged); err != nil {
		t.Fatal(err)
	}
	if _, err := place(stage, staged, "", true, nil); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(updated, []string{"relay"}) {
		t.Errorf("updated = %v, want [relay]", updated)
	}
}

// A process the update could not stop is reported, while the update itself
// stays in place.
func TestPlace_ReportsAProcessTheUpdateLeftRunning(t *testing.T) {
	isolate(t)
	orig := OnUpdated
	OnUpdated = func(*Plugin) error { return errors.New("job canceled") }
	t.Cleanup(func() { OnUpdated = orig })
	writePlugin(t, Dir(), "relay", "api_version: 1\nname: relay\n")
	stage := t.TempDir()
	staged := filepath.Join(stage, "plugin")
	if err := os.Rename(writePlugin(t, stage, "relay", "api_version: 1\nname: relay\n"), staged); err != nil {
		t.Fatal(err)
	}
	p, err := place(stage, staged, "", true, nil)
	if !errors.Is(err, ErrUpdatedWithLeftovers) || !strings.Contains(err.Error(), "job canceled") {
		t.Fatalf("err = %v, want the leftover reported", err)
	}
	if p == nil || p.Name != "relay" {
		t.Errorf("the update should still be in place, got %v", p)
	}
}

// A site process's unit carries the site after an underscore, which neither a
// plugin nor a process name can hold, so each unit maps back to exactly one
// plugin, process and site, whatever dashes the plugin and site names carry.
func TestSiteProcessUnit_RoundTrips(t *testing.T) {
	cases := []struct{ plugin, process, site string }{
		{"relay", "server", "shop"},
		{"my-relay", "server", "admin-shop"},
		{"a-b", "c", "d_e-f"},
	}
	for _, c := range cases {
		unit := SiteProcessUnit(c.plugin, c.process, c.site)
		if !IsProcessUnit(unit) {
			t.Errorf("%s: IsProcessUnit should hold", unit)
		}
		plugin, process, site, ok := ParseProcessUnit(unit)
		if !ok || plugin != c.plugin || process != c.process || site != c.site {
			t.Errorf("ParseProcessUnit(%s) = %q, %q, %q, %v", unit, plugin, process, site, ok)
		}
		if _, _, ok := ProcessOfUnit(unit); ok {
			t.Errorf("%s: a site unit must not pass for a process that belongs to no site", unit)
		}
	}
	plugin, process, site, ok := ParseProcessUnit(ProcessUnit("my-relay", "server"))
	if !ok || plugin != "my-relay" || process != "server" || site != "" {
		t.Errorf("a process that belongs to no site parses with no site, got %q, %q, %q, %v", plugin, process, site, ok)
	}
	for _, bad := range []string{"lerd-plugin-relay-server_", "lerd-queue-shop", "lerd-plugin-relay_shop"} {
		if _, _, _, ok := ParseProcessUnit(bad); ok {
			t.Errorf("ParseProcessUnit(%s) should fail", bad)
		}
	}
}

// A site process gets its site the way a site command does, beside its name.
func TestSiteProcessCommand(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	dir := writePlugin(t, t.TempDir(), "relay", "api_version: 1\nname: relay\nprocesses:\n  - {name: server, run: bin/run, site: true}\n  - {name: hub, run: bin/run}\n")
	p, err := ReadPlugin(dir)
	if err != nil {
		t.Fatal(err)
	}
	if proc, _ := p.Process("server"); !proc.Site {
		t.Fatal("site: true should mark the process as running for a site")
	}
	site := &config.Site{Name: "shop", Path: "/srv/shop", Domains: []string{"shop.test"}}
	cmd, err := p.SiteProcessCommand("server", site)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"LERD_PROCESS=server", "LERD_SITE=shop", "LERD_SITE_PATH=/srv/shop", "LERD_DOMAIN=shop.test"} {
		if !slices.Contains(cmd.Env, want) {
			t.Errorf("env lacks %s", want)
		}
	}
	if _, err := p.SiteProcessCommand("hub", site); err == nil {
		t.Error("a process that belongs to no site must refuse a site")
	}
	if _, err := p.ProcessCommand("server"); err == nil {
		t.Error("a site process must refuse to run without its site")
	}
}

// Turning a process into a site process turns one unit into one per site, so
// an update doing it is asked again, while an answer for processes that never
// ran per site survives the release that added the key.
func TestProcessState_SiteFlipAsksAgain(t *testing.T) {
	isolate(t)
	writePlugin(t, Dir(), "relay", "api_version: 1\nname: relay\nprocesses:\n  - {name: server, run: bin/run}\n")
	if err := SetPermission("relay", PermissionProcess, true); err != nil {
		t.Fatal(err)
	}
	p, _ := Find("relay")
	if got := Scope(p, PermissionProcess); got != scopeOf("server bin/run") {
		t.Fatalf("a process that belongs to no site changed its scope: %s", got)
	}
	writePlugin(t, Dir(), "relay", "api_version: 1\nname: relay\nprocesses:\n  - {name: server, run: bin/run, site: true}\n")
	p, _ = Find("relay")
	if got := PermissionState(p, PermissionProcess); got != PermissionPending {
		t.Fatalf("after turning the process into a site process: %q, want pending", got)
	}
}

func scopeOf(lines ...string) string {
	sum := sha256.Sum256([]byte(strings.Join(lines, "\n")))
	return hex.EncodeToString(sum[:])
}
