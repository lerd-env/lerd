package plugins

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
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
