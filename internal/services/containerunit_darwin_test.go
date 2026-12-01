package services

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/geodro/lerd/internal/config"
	"github.com/geodro/lerd/internal/runner"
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

// An upgrade moves every job an older lerd left in launchd, bar its daemons:
// a detached podman run to a container unit, anything else (a worker, the
// attached Stripe listener, host nginx) to a runner unit, argv kept.
func TestMigrateLaunchdJobs(t *testing.T) {
	useTempHome(t)
	calls := useFakeLaunchctl(t)
	if err := os.MkdirAll(launchAgentsDir(), 0o755); err != nil {
		t.Fatal(err)
	}
	guard := filepath.Join(config.RunDir(), "workers", "lerd-queue-acme.sh")
	redis := []string{"/opt/podman/bin/podman", "run", "-d", "--name", "lerd-redis", "redis:7"}
	stripe := []string{"/opt/podman/bin/podman", "run", "--rm", "--name", "lerd-stripe-acme", "stripe/stripe-cli", "listen"}
	plists := map[string]string{
		"lerd-queue-acme":   buildPlist(plistLabel("lerd-queue-acme"), []string{"/bin/sh", guard}, true, keepAliveAlways, "/l", "/l"),
		"lerd-native-acme":  buildPlist(plistLabel("lerd-native-acme"), []string{"/bin/sh", "/w/native.sh"}, true, keepAliveOnFailure, "/l", "/l"),
		"lerd-redis":        buildPlist(plistLabel("lerd-redis"), redis, false, keepAliveNever, "/dev/null", "/l"),
		"lerd-stripe-acme":  buildPlist(plistLabel("lerd-stripe-acme"), stripe, true, keepAliveOnFailure, "/l", "/l"),
		"lerd-ui":           buildPlist(plistLabel("lerd-ui"), []string{"/x/lerd", "serve-ui"}, true, keepAliveAlways, "/l", "/l"),
		"lerd-native-php84": buildPlist("lerd-native-php84", []string{"/x/php-fpm"}, true, keepAliveAlways, "/l", "/l"),
	}
	for name, body := range plists {
		if err := os.WriteFile(plistPath(name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	MigrateLaunchdJobs()

	if got, err := containerArgs("lerd-redis"); err != nil || !reflect.DeepEqual(got, redis) {
		t.Errorf("lerd-redis args = %v, %v; want %v", got, err, redis)
	}
	for name, want := range map[string]struct {
		argv    []string
		restart runner.Restart
	}{
		"lerd-queue-acme":  {[]string{"/bin/sh", guard}, runner.RestartAlways},
		"lerd-native-acme": {[]string{"/bin/sh", "/w/native.sh"}, runner.RestartOnFailure},
		"lerd-stripe-acme": {stripe, runner.RestartOnFailure},
	} {
		cmd, err := RunnerCommand(name)
		if err != nil {
			t.Fatalf("%s not migrated: %v", name, err)
		}
		// The unit parser points a podman argv[0] at the podman lerd resolves.
		if !reflect.DeepEqual(cmd.Argv[1:], want.argv[1:]) || cmd.Restart != want.restart {
			t.Errorf("%s = %+v, want %+v", name, cmd, want)
		}
	}
	for _, name := range []string{"lerd-queue-acme", "lerd-native-acme", "lerd-redis", "lerd-stripe-acme"} {
		if _, err := os.Stat(plistPath(name)); !os.IsNotExist(err) {
			t.Errorf("%s plist must be gone", name)
		}
	}
	// lerd's own daemons stay, and a native pool's plist carries env its argv
	// lacks, so nativephp moves those itself.
	for _, name := range []string{"lerd-ui", "lerd-native-php84"} {
		if IsRunnerUnit(name) || IsContainerUnitFile(name) {
			t.Errorf("%s must stay on launchd here", name)
		}
		if _, err := os.Stat(plistPath(name)); err != nil {
			t.Errorf("%s plist must be left alone", name)
		}
	}
	if n := strings.Count(strings.Join(*calls, "\n"), "bootout"); n != 4 {
		t.Errorf("bootouts = %d, want one per migrated job: %v", n, *calls)
	}
}

// On macOS only lerd's own daemons are launchd jobs; any other service unit
// written through the manager (the Stripe listener, host nginx) goes to the
// supervisor, replacing a container unit of the same name.
func TestWriteServiceUnitRoutesNonDaemonsToTheSupervisor(t *testing.T) {
	useTempHome(t)
	useFakeLaunchctl(t)
	useFakePodman(t, map[string]bool{})
	unit := "[Service]\nRestart=always\nExecStart=/opt/homebrew/bin/nginx -c /n/nginx.conf\n"
	if err := Mgr.WriteContainerUnit("lerd-nginx", redisUnit); err != nil {
		t.Fatal(err)
	}
	if changed, err := Mgr.WriteServiceUnitIfChanged("lerd-nginx", unit); err != nil || !changed {
		t.Fatalf("WriteServiceUnitIfChanged = %v, %v", changed, err)
	}
	if !IsRunnerUnit("lerd-nginx") || IsContainerUnitFile("lerd-nginx") {
		t.Error("host nginx must run under the supervisor, replacing the container unit")
	}
	if _, err := os.Stat(plistPath("lerd-nginx")); err == nil {
		t.Error("host nginx must not get a plist")
	}
	if changed, _ := Mgr.WriteServiceUnitIfChanged("lerd-nginx", unit); changed {
		t.Error("rewriting the same unit must not read as a change")
	}
	if err := Mgr.WriteServiceUnit("lerd-ui", "[Service]\nExecStart=/x/lerd serve-ui\n"); err != nil {
		t.Fatal(err)
	}
	if IsRunnerUnit("lerd-ui") {
		t.Error("lerd's own daemons stay launchd jobs")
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
