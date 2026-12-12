package services

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/geodro/lerd/internal/config"
	"github.com/geodro/lerd/internal/podman"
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

// An upgrade moves every job an older lerd left in launchd but the supervisor:
// a detached podman run to a container unit, anything else (workers, Stripe,
// lerd's daemons, native pools) to a runner unit, argv and env kept.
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
		"lerd-queue-acme":  buildPlist(plistLabel("lerd-queue-acme"), []string{"/bin/sh", guard}, true, keepAliveAlways, "/l", "/l"),
		"lerd-native-acme": buildPlist(plistLabel("lerd-native-acme"), []string{"/bin/sh", "/w/native.sh"}, true, keepAliveOnFailure, "/l", "/l"),
		"lerd-redis":       buildPlist(plistLabel("lerd-redis"), redis, false, keepAliveNever, "/dev/null", "/l"),
		"lerd-stripe-acme": buildPlist(plistLabel("lerd-stripe-acme"), stripe, true, keepAliveOnFailure, "/l", "/l"),
		"lerd-ui":          buildPlist(plistLabel("lerd-ui"), []string{"/x/lerd", "serve-ui"}, true, keepAliveAlways, "/l", "/l"),
		"lerd-native-php84": strings.Replace(buildPlist("lerd-native-php84", []string{"/x/php-fpm"}, true, keepAliveAlways, "/l", "/l"),
			"<key>RunAtLoad</key>", "<key>EnvironmentVariables</key>\n\t<dict>\n\t\t<key>PHP_INI_SCAN_DIR</key>\n\t\t<string>/a&amp;b</string>\n\t</dict>\n\t<key>RunAtLoad</key>", 1),
		SupervisorUnit: buildPlist(plistLabel(SupervisorUnit), []string{"/x/lerd", "supervise"}, true, keepAliveOnFailure, "/l", "/l"),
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
		"lerd-ui":          {[]string{"/x/lerd", "serve-ui"}, runner.RestartAlways},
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
	if pool, err := RunnerCommand("lerd-native-php84"); err != nil || !reflect.DeepEqual(pool.Env, []string{"PHP_INI_SCAN_DIR=/a&b"}) {
		t.Errorf("native pool = %+v, %v; want its env carried over", pool, err)
	}
	for _, name := range []string{"lerd-queue-acme", "lerd-native-acme", "lerd-redis", "lerd-stripe-acme", "lerd-ui", "lerd-native-php84"} {
		if _, err := os.Stat(plistPath(name)); !os.IsNotExist(err) {
			t.Errorf("%s plist must be gone", name)
		}
	}
	if IsRunnerUnit(SupervisorUnit) {
		t.Error("the supervisor stays a launchd job")
	}
	if _, err := os.Stat(plistPath(SupervisorUnit)); err != nil {
		t.Error("the supervisor plist must be left alone")
	}
	if !strings.Contains(strings.Join(*calls, "\n"), "bootout gui/501/lerd-native-php84") && !strings.Contains(strings.Join(*calls, "\n"), "/lerd-native-php84") {
		t.Errorf("a native pool is booted out by its own label: %v", *calls)
	}
	if n := strings.Count(strings.Join(*calls, "\n"), "bootout"); n != 6 {
		t.Errorf("bootouts = %d, want one per migrated job: %v", n, *calls)
	}
}

// On macOS only the supervisor is a launchd job; any other service unit (host
// nginx here) goes to it, replacing a container unit of the same name.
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
	if err := Mgr.WriteServiceUnit(SupervisorUnit, "[Service]\nExecStart=/x/lerd supervise\n"); err != nil {
		t.Fatal(err)
	}
	if IsRunnerUnit(SupervisorUnit) {
		t.Error("the supervisor stays a launchd job")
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

// Every container start on macOS runs through here, so this is where a VM the
// user let stay stopped is woken, before podman is asked for anything.
func TestContainerUnitStartWakesAStoppedMachineFirst(t *testing.T) {
	useTempHome(t)
	useFakeLaunchctl(t)
	state := map[string]bool{}
	runs := useFakePodman(t, state)
	if err := Mgr.WriteContainerUnit("lerd-redis", redisUnit); err != nil {
		t.Fatal(err)
	}
	var woke []string
	prev := podman.MachineWake
	t.Cleanup(func() { podman.MachineWake = prev })
	released := false
	podman.MachineWake = func(unit string) (func(), error) {
		if len(*runs) != 0 {
			t.Error("the machine was woken after podman was already asked to run")
		}
		woke = append(woke, unit)
		return func() {
			if len(*runs) != 1 {
				t.Error("the park lock was released before podman ran the container")
			}
			released = true
		}, nil
	}

	if err := Mgr.Start("lerd-redis"); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(woke, []string{"lerd-redis"}) || len(*runs) != 1 || !released {
		t.Errorf("woke = %v, runs = %d, released = %v, want one wake for lerd-redis, its run, then release", woke, len(*runs), released)
	}
}

// A VM that will not boot fails the start with its own reason rather than a
// podman connection error.
func TestContainerUnitStartStopsWhenTheMachineWillNotWake(t *testing.T) {
	useTempHome(t)
	useFakeLaunchctl(t)
	runs := useFakePodman(t, map[string]bool{})
	if err := Mgr.WriteContainerUnit("lerd-redis", redisUnit); err != nil {
		t.Fatal(err)
	}
	prev := podman.MachineWake
	t.Cleanup(func() { podman.MachineWake = prev })
	podman.MachineWake = func(string) (func(), error) { return nil, errors.New("vm would not boot") }

	err := Mgr.Start("lerd-redis")
	if err == nil || !strings.Contains(err.Error(), "vm would not boot") {
		t.Errorf("err = %v, want the wake failure", err)
	}
	if len(*runs) != 0 {
		t.Errorf("podman ran %d times with the VM down", len(*runs))
	}
}
