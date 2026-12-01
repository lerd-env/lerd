package services

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/geodro/lerd/internal/config"
)

const redisUnit = "[Container]\nContainerName=lerd-redis\nImage=redis:7\nPublishPort=127.0.0.1:6379:6379\n"

// useFakePodman records every podman run and stands in for the container state.
func useFakePodman(t *testing.T, state map[string]bool) *[][]string {
	t.Helper()
	var runs [][]string
	prevRun, prevSnap, prevExists, prevRunning, prevRemove := runPodmanFn, containerSnapshotFn, containerExistsFn, containerRunningFn, removeContainerFn
	runPodmanFn = func(args []string) error { runs = append(runs, args); return nil }
	containerSnapshotFn = func() map[string]bool { return state }
	containerExistsFn = func(name string) (bool, error) { _, ok := state[name]; return ok, nil }
	containerRunningFn = func(name string) bool { return state[name] }
	removeContainerFn = func(name string) { delete(state, name) }
	t.Cleanup(func() {
		runPodmanFn, containerSnapshotFn, containerExistsFn, containerRunningFn, removeContainerFn = prevRun, prevSnap, prevExists, prevRunning, prevRemove
	})
	return &runs
}

func TestWriteContainerUnitRecordsArgsAndNoPlist(t *testing.T) {
	useTempHome(t)
	useFakeLaunchctl(t)
	if err := Mgr.WriteContainerUnit("lerd-redis", redisUnit); err != nil {
		t.Fatal(err)
	}
	args, err := containerArgs("lerd-redis")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(args[0], "podman") || args[1] != "run" || !strings.Contains(strings.Join(args, " "), "redis:7") {
		t.Errorf("args = %v, want a podman run of redis:7", args)
	}
	if _, err := os.Stat(plistPath("lerd-redis")); err == nil {
		t.Error("a container unit must not write a launchd plist")
	}
	if !Mgr.ContainerUnitInstalled("lerd-redis") || !Mgr.IsEnabled("lerd-redis") {
		t.Error("a written container unit is installed and enabled")
	}
	if got := Mgr.ListContainerUnits("lerd-*"); !reflect.DeepEqual(got, []string{"lerd-redis"}) {
		t.Errorf("ListContainerUnits = %v", got)
	}
}

// An upgrade rewrites each service: its old plist leaves launchd, while the
// container it started keeps running.
func TestWriteContainerUnitRetiresTheOldPlist(t *testing.T) {
	useTempHome(t)
	calls := useFakeLaunchctl(t)
	state := map[string]bool{"lerd-redis": true}
	useFakePodman(t, state)
	if err := os.MkdirAll(launchAgentsDir(), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(plistPath("lerd-redis"), []byte("<plist/>"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := Mgr.WriteContainerUnit("lerd-redis", redisUnit); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(plistPath("lerd-redis")); err == nil {
		t.Error("the old plist must be removed")
	}
	if !strings.Contains(strings.Join(*calls, "\n"), "bootout") {
		t.Errorf("the old job must leave launchd, calls = %v", *calls)
	}
	if !state["lerd-redis"] {
		t.Error("retiring the plist must not stop the running container")
	}
}

func TestContainerUnitLifecycleSkipsLaunchd(t *testing.T) {
	useTempHome(t)
	calls := useFakeLaunchctl(t)
	state := map[string]bool{}
	runs := useFakePodman(t, state)
	if err := Mgr.WriteContainerUnit("lerd-redis", redisUnit); err != nil {
		t.Fatal(err)
	}
	*calls = nil

	if err := Mgr.Start("lerd-redis"); err != nil {
		t.Fatal(err)
	}
	want, _ := containerArgs("lerd-redis")
	if len(*runs) != 1 || !reflect.DeepEqual((*runs)[0], want) {
		t.Fatalf("Start ran %v, want the recorded args once", *runs)
	}
	state["lerd-redis"] = false
	if err := Mgr.Stop("lerd-redis"); err != nil {
		t.Fatal(err)
	}
	if _, ok := state["lerd-redis"]; ok {
		t.Error("Stop must remove the container")
	}
	for _, c := range *calls {
		if launchctlMutates[strings.Fields(c)[0]] {
			t.Errorf("a container unit must not touch launchd, got %q", c)
		}
	}
}

// running is active; a container that exists but isn't running died after
// starting; none at all is stopped, since Stop removes it.
func TestContainerUnitStatus(t *testing.T) {
	useTempHome(t)
	useFakeLaunchctl(t)
	state := map[string]bool{}
	useFakePodman(t, state)
	if err := Mgr.WriteContainerUnit("lerd-redis", redisUnit); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		exists, running bool
		want            string
	}{{true, true, "active"}, {true, false, "failed"}, {false, false, "inactive"}} {
		delete(state, "lerd-redis")
		if c.exists {
			state["lerd-redis"] = c.running
		}
		if got, _ := Mgr.UnitStatus("lerd-redis"); got != c.want {
			t.Errorf("exists=%v running=%v: UnitStatus = %q, want %q", c.exists, c.running, got, c.want)
		}
		if got := Mgr.(*darwinServiceManager).AllUnitStates()["lerd-redis"]; got != c.want {
			t.Errorf("exists=%v running=%v: AllUnitStates = %q, want %q", c.exists, c.running, got, c.want)
		}
		if Mgr.IsActive("lerd-redis") != (c.want == "active") {
			t.Errorf("exists=%v running=%v: IsActive wrong", c.exists, c.running)
		}
	}
}

func TestRemoveContainerUnitDropsTheFile(t *testing.T) {
	useTempHome(t)
	useFakeLaunchctl(t)
	useFakePodman(t, map[string]bool{})
	if err := Mgr.WriteContainerUnit("lerd-redis", redisUnit); err != nil {
		t.Fatal(err)
	}
	if err := Mgr.RemoveContainerUnit("lerd-redis"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(config.ContainerUnitDir(), "lerd-redis.json")); err == nil || Mgr.ContainerUnitInstalled("lerd-redis") {
		t.Error("RemoveContainerUnit must drop the unit")
	}
}

// An upgrade moves every podman run plist an older lerd left (services and
// container-mode workers alike) to a container unit with the same argv, and
// leaves lerd's own daemons on launchd.
func TestMigrateContainerPlists(t *testing.T) {
	useTempHome(t)
	useFakeLaunchctl(t)
	if err := os.MkdirAll(launchAgentsDir(), 0o755); err != nil {
		t.Fatal(err)
	}
	redis := []string{"/opt/podman/bin/podman", "run", "-d", "--name", "lerd-redis", "redis:7"}
	plists := map[string]string{
		"lerd-redis":       buildPlist(plistLabel("lerd-redis"), redis, false, keepAliveNever, "/dev/null", "/l"),
		"lerd-ui":          buildPlist(plistLabel("lerd-ui"), []string{"/Users/x/.local/bin/lerd", "serve-ui"}, true, keepAliveAlways, "/l", "/l"),
		"lerd-stripe-acme": buildPlist(plistLabel("lerd-stripe-acme"), []string{"/opt/podman/bin/podman", "run", "--rm", "stripe/stripe-cli", "listen"}, true, keepAliveAlways, "/l", "/l"),
	}
	for name, body := range plists {
		if err := os.WriteFile(plistPath(name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	MigrateContainerPlists()

	if got, err := containerArgs("lerd-redis"); err != nil || !reflect.DeepEqual(got, redis) {
		t.Errorf("lerd-redis args = %v, %v; want %v", got, err, redis)
	}
	if _, err := os.Stat(plistPath("lerd-redis")); !os.IsNotExist(err) {
		t.Error("lerd-redis plist must be gone")
	}
	for _, name := range []string{"lerd-ui", "lerd-stripe-acme"} {
		if IsContainerUnitFile(name) {
			t.Errorf("%s is not a detached container and stays on launchd", name)
		}
		if _, err := os.Stat(plistPath(name)); err != nil {
			t.Errorf("%s plist must be left alone", name)
		}
	}
}

// A worker stop removes its unit through RemoveServiceUnit whatever its mode.
// A container-mode worker's unit is a container file now, not the shared
// plist, so it must go there too or the stopped worker still reads installed.
func TestRemoveServiceUnitDropsAContainerWorker(t *testing.T) {
	useTempHome(t)
	useFakeLaunchctl(t)
	useFakePodman(t, map[string]bool{})
	unit := "[Container]\nContainerName=lerd-horizon-acme\nImage=lerd-php84-fpm\n"
	if err := Mgr.WriteContainerUnit("lerd-horizon-acme", unit); err != nil {
		t.Fatal(err)
	}
	if err := Mgr.RemoveServiceUnit("lerd-horizon-acme"); err != nil {
		t.Fatal(err)
	}
	if Mgr.ContainerUnitInstalled("lerd-horizon-acme") || len(Mgr.ListServiceUnits("lerd-horizon-*")) != 0 {
		t.Error("a stopped container-mode worker must leave no unit behind")
	}
}
