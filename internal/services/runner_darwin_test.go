package services

import (
	"errors"
	"fmt"
	"github.com/geodro/lerd/internal/nativephp"
	"github.com/geodro/lerd/internal/podman"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/geodro/lerd/internal/config"
	"github.com/geodro/lerd/internal/runner"
)

func useTempHome(t *testing.T) string {
	t.Helper()
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmp, "config"))
	t.Setenv("XDG_DATA_HOME", filepath.Join(tmp, "data"))
	return tmp
}

func TestRunnerCommandReadsUnitFile(t *testing.T) {
	home := useTempHome(t)
	if err := os.MkdirAll(config.RunnerUnitDir(), 0o755); err != nil {
		t.Fatal(err)
	}
	unit := "[Service]\nExecStart=/bin/sh /path/to/guard.sh\nRestart=always\n"
	if err := os.WriteFile(filepath.Join(config.RunnerUnitDir(), "lerd-vite-acme.service"), []byte(unit), 0o644); err != nil {
		t.Fatal(err)
	}

	cmd, err := RunnerCommand("lerd-vite-acme")
	if err != nil {
		t.Fatal(err)
	}
	if len(cmd.Argv) != 2 || cmd.Argv[0] != "/bin/sh" || cmd.Argv[1] != "/path/to/guard.sh" {
		t.Errorf("argv = %v", cmd.Argv)
	}
	// Same file the plist wrote to, so the log readers keep working.
	if want := filepath.Join(home, "Library", "Logs", "lerd", "lerd-vite-acme.log"); cmd.Log != want {
		t.Errorf("log = %q, want %q", cmd.Log, want)
	}
	if cmd.Restart != runner.RestartAlways {
		t.Errorf("restart = %v, want always", cmd.Restart)
	}
}

func TestRunnerCommandWithoutUnitFails(t *testing.T) {
	useTempHome(t)
	if _, err := RunnerCommand("lerd-vite-missing"); err == nil {
		t.Fatal("want an error for a unit with no file")
	}
}

// fakeRunner stands in for the watcher's socket: it records requests and
// answers status from pids.
type fakeRunner struct {
	asks []string
	pids map[string]int
}

func useFakeRunner(t *testing.T) *fakeRunner {
	t.Helper()
	f := &fakeRunner{pids: map[string]int{}}
	prevAsk, prevStatus := runnerAsk, runnerStatus
	runnerAsk = func(verb, name string) error {
		f.asks = append(f.asks, verb+" "+name)
		switch verb {
		case "start":
			f.pids[name] = 4242
		case "stop":
			delete(f.pids, name)
		}
		return nil
	}
	runnerStatus = func() (map[string]int, error) { return f.pids, nil }
	t.Cleanup(func() { runnerAsk, runnerStatus = prevAsk, prevStatus })
	return f
}

func useFakeLaunchctl(t *testing.T) *[]string {
	t.Helper()
	var calls []string
	prev := launchctl
	launchctl = func(args ...string) ([]byte, error) {
		calls = append(calls, strings.Join(args, " "))
		return nil, nil
	}
	t.Cleanup(func() { launchctl = prev })
	return &calls
}

const viteUnit = "[Service]\nExecStart=/bin/sh /guard.sh\nRestart=always\n"

func TestWriteRunnerUnitWritesFileAndRetiresPlist(t *testing.T) {
	useTempHome(t)
	calls := useFakeLaunchctl(t)
	if err := os.MkdirAll(launchAgentsDir(), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(plistPath("lerd-vite-acme"), []byte("<plist/>"), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := WriteRunnerUnit("lerd-vite-acme", viteUnit); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(runnerUnitPath("lerd-vite-acme")); string(got) != viteUnit {
		t.Errorf("runner unit = %q", got)
	}
	if _, err := os.Stat(plistPath("lerd-vite-acme")); !os.IsNotExist(err) {
		t.Error("old plist must be removed so launchd stops running the worker too")
	}
	if !strings.Contains(strings.Join(*calls, "\n"), "bootout gui/") {
		t.Errorf("old job must be booted out, launchctl calls: %v", *calls)
	}
}

func TestWriteRunnerUnitRefusesBadUnit(t *testing.T) {
	useTempHome(t)
	if err := WriteRunnerUnit("lerd-vite-acme", "[Service]\n"); err == nil {
		t.Fatal("want an error for a unit without ExecStart")
	}
}

func TestManagerRoutesRunnerUnits(t *testing.T) {
	useTempHome(t)
	calls := useFakeLaunchctl(t)
	f := useFakeRunner(t)
	if err := WriteRunnerUnit("lerd-vite-acme", viteUnit); err != nil {
		t.Fatal(err)
	}
	*calls = nil

	if !Mgr.IsEnabled("lerd-vite-acme") {
		t.Error("IsEnabled: runner unit file exists")
	}
	if st, _ := Mgr.UnitStatus("lerd-vite-acme"); st != "inactive" {
		t.Errorf("UnitStatus before start = %q, want inactive", st)
	}
	if err := Mgr.Start("lerd-vite-acme"); err != nil {
		t.Fatal(err)
	}
	if !Mgr.IsActive("lerd-vite-acme") {
		t.Error("IsActive after start")
	}
	if st, _ := Mgr.UnitStatus("lerd-vite-acme"); st != "active" {
		t.Errorf("UnitStatus = %q, want active", st)
	}
	states := Mgr.(*darwinServiceManager).AllUnitStates()
	if states["lerd-vite-acme"] != "active" || states["lerd-vite-acme.service"] != "active" {
		t.Errorf("AllUnitStates = %v", states)
	}
	if got := Mgr.ListServiceUnits("lerd-vite-*"); len(got) != 1 || got[0] != "lerd-vite-acme" {
		t.Errorf("ListServiceUnits = %v", got)
	}
	if err := Mgr.Restart("lerd-vite-acme"); err != nil {
		t.Fatal(err)
	}
	if err := Mgr.Stop("lerd-vite-acme"); err != nil {
		t.Fatal(err)
	}
	if Mgr.IsActive("lerd-vite-acme") {
		t.Error("IsActive after stop")
	}
	if err := Mgr.RemoveServiceUnit("lerd-vite-acme"); err != nil {
		t.Fatal(err)
	}
	if Mgr.IsEnabled("lerd-vite-acme") {
		t.Error("IsEnabled after remove")
	}

	want := []string{"start lerd-vite-acme", "start lerd-vite-acme", "stop lerd-vite-acme", "stop lerd-vite-acme"}
	if strings.Join(f.asks, ",") != strings.Join(want, ",") {
		t.Errorf("runner asks = %v, want %v", f.asks, want)
	}
	for _, c := range *calls {
		if verb, _, _ := strings.Cut(c, " "); launchctlMutates[verb] {
			t.Errorf("runner units must not change launchd, got %q", c)
		}
	}
}

// A worker the runner keeps restarting has no pid between tries.
func TestRunnerUnitBackingOffIsFailed(t *testing.T) {
	useTempHome(t)
	useFakeLaunchctl(t)
	f := useFakeRunner(t)
	if err := WriteRunnerUnit("lerd-vite-acme", viteUnit); err != nil {
		t.Fatal(err)
	}
	f.pids["lerd-vite-acme"] = 0
	if st, _ := Mgr.UnitStatus("lerd-vite-acme"); st != "failed" {
		t.Errorf("UnitStatus = %q, want failed", st)
	}
}

// launchd mapped an unknown Restart= to "never"; the runner refuses it instead.
func TestRunnerCommandRefusesUnknownRestart(t *testing.T) {
	useTempHome(t)
	if err := os.MkdirAll(config.RunnerUnitDir(), 0o755); err != nil {
		t.Fatal(err)
	}
	unit := "[Service]\nExecStart=/bin/sh /guard.sh\nRestart=on-abort\n"
	if err := os.WriteFile(filepath.Join(config.RunnerUnitDir(), "lerd-vite-acme.service"), []byte(unit), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := RunnerCommand("lerd-vite-acme"); err == nil {
		t.Fatal("want an error naming the unknown policy")
	}
}

func TestWriteRunnerUnitRefusesUnknownRestart(t *testing.T) {
	useTempHome(t)
	if err := WriteRunnerUnit("lerd-vite-acme", "[Service]\nExecStart=/bin/sh /guard.sh\nRestart=on-abort\n"); err == nil {
		t.Fatal("an unknown Restart= must be refused when the unit is written")
	}
	if IsRunnerUnit("lerd-vite-acme") {
		t.Fatal("a refused unit must not be left on disk")
	}
}

// The unit file already arms a runner worker, and every worker caller follows
// Enable with a Start or Restart, so Enable starting it too would launch it twice.
func TestEnableOnlyArmsRunnerUnit(t *testing.T) {
	useTempHome(t)
	useFakeLaunchctl(t)
	f := useFakeRunner(t)
	if err := WriteRunnerUnit("lerd-vite-acme", viteUnit); err != nil {
		t.Fatal(err)
	}
	if err := Mgr.Enable("lerd-vite-acme"); err != nil {
		t.Fatal(err)
	}
	if len(f.asks) != 0 {
		t.Errorf("asks = %v, want none", f.asks)
	}
	if !Mgr.IsEnabled("lerd-vite-acme") {
		t.Error("an enabled runner unit reports enabled")
	}
}

// install and update restart the supervisor through here; its workers must
// ride the restart, so the restart is marked as one.
func TestRestartSupervisorMarksARestart(t *testing.T) {
	useTempHome(t)
	useFakeLaunchctl(t)
	var reloaded string
	prev := reloadSupervisorFn
	reloadSupervisorFn = func(target, domain, plist string) error { reloaded = target; return nil }
	t.Cleanup(func() { reloadSupervisorFn = prev })
	_ = Mgr.Restart(SupervisorUnit)
	if !config.ConsumeSupervisorRestart() {
		t.Fatal("restarting the supervisor must mark the restart")
	}
	// The caller may run under the supervisor (the watcher) and die with it, so
	// the reload is handed to a process that outlives the bootout.
	if !strings.HasSuffix(reloaded, "/com.lerd."+SupervisorUnit) {
		t.Fatalf("restart must go through the detached reload, got %q", reloaded)
	}
}

// install enables the supervisor before restarting it, and Start replaces a
// running job, so that first replace counts as a restart too. Starting one
// that isn't running must leave no marker for a later lerd stop to find.
func TestStartSupervisorMarksARestartOnlyWhenReplacingIt(t *testing.T) {
	useTempHome(t)
	if err := os.MkdirAll(launchAgentsDir(), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(plistPath(SupervisorUnit), []byte("<plist/>"), 0o644); err != nil {
		t.Fatal(err)
	}
	running := false
	prev := launchctl
	launchctl = func(args ...string) ([]byte, error) {
		switch args[0] {
		case "print":
			if !running {
				return nil, errors.New("not in domain")
			}
		case "bootout":
			running = false
		}
		return nil, nil
	}
	t.Cleanup(func() { launchctl = prev })

	_ = Mgr.Start(SupervisorUnit)
	if config.ConsumeSupervisorRestart() {
		t.Fatal("starting a stopped supervisor is not a restart")
	}
	running = true
	_ = Mgr.Enable(SupervisorUnit)
	if !config.ConsumeSupervisorRestart() {
		t.Fatal("replacing a running supervisor must mark the restart")
	}
}

// launchd's default grace is shorter than a worker's TERM to KILL window, so a
// supervisor booted out mid-stop would leave a TERM-ignoring worker behind.
func TestSupervisorExitTimeoutOutlastsWorkerStops(t *testing.T) {
	if supervisorExitTimeout <= watcherExitTimeout {
		t.Errorf("exit grace %ds cannot fit the watcher's %ds logout teardown, which now runs under it", supervisorExitTimeout, watcherExitTimeout)
	}
	plist := buildPlist(plistLabel(SupervisorUnit), []string{"/bin/true"}, true, keepAliveOnFailure, "", "")
	if !strings.Contains(plist, fmt.Sprintf("<key>ExitTimeOut</key>\n\t<integer>%d</integer>", supervisorExitTimeout)) {
		t.Errorf("supervisor plist does not carry the %ds grace:\n%s", supervisorExitTimeout, plist)
	}
}

// lerd start brings native PHP up before it starts lerd-supervisor, so a runner
// start that finds no supervisor has to bring it up rather than fail.
func TestRunnerStartBringsUpAMissingSupervisor(t *testing.T) {
	useTempHome(t)
	useFakeLaunchctl(t)
	if err := WriteRunnerUnit("lerd-native-php84", viteUnit); err != nil {
		t.Fatal(err)
	}
	up, misses := false, 0
	prevAsk, prevStatus, prevStart, prevTick := runnerAsk, runnerStatus, startSupervisorFn, runnerWaitTick
	runnerAsk = func(verb, name string) error {
		if !up {
			misses++
			return runner.ErrNoRunner
		}
		return nil
	}
	runnerStatus = func() (map[string]int, error) {
		if !up {
			return nil, runner.ErrNoRunner
		}
		return map[string]int{}, nil
	}
	startSupervisorFn = func() error { up = true; return nil }
	runnerWaitTick = time.Millisecond
	t.Cleanup(func() {
		runnerAsk, runnerStatus, startSupervisorFn, runnerWaitTick = prevAsk, prevStatus, prevStart, prevTick
	})

	if err := Mgr.Start("lerd-native-php84"); err != nil {
		t.Fatalf("Start = %v, want the supervisor brought up and the start retried", err)
	}
	if misses == 0 || !up {
		t.Fatal("a missing supervisor must be started")
	}
}

// A caller with argv and no unit text (a native PHP pool) gets a runner unit
// that runs exactly that argv, paths with spaces and quotes included.
func TestWriteRunnerArgvRoundTrips(t *testing.T) {
	useTempHome(t)
	useFakeLaunchctl(t)
	argv := []string{"/usr/bin/env", "PHP_INI_SCAN_DIR=/a b:/c", "/x/php-fpm", "-y", "/it's/php-fpm.conf"}
	changed, err := WriteRunnerArgv("lerd-native-php84", argv)
	if err != nil || !changed {
		t.Fatalf("first write = %v, %v; want a change", changed, err)
	}
	cmd, err := RunnerCommand("lerd-native-php84")
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(cmd.Argv, argv) || cmd.Restart != runner.RestartAlways {
		t.Errorf("command = %+v, want argv %v kept running", cmd, argv)
	}
	if changed, _ := WriteRunnerArgv("lerd-native-php84", argv); changed {
		t.Error("rewriting the same argv must not read as a change, or every start restarts the pool")
	}
}

// An older lerd ran each native pool as launchd job "lerd-native-php84", with
// no com.lerd. prefix. Moving it to the supervisor has to boot out that exact
// label, or the old pool keeps the port and the new one can't bind.
func TestNativePoolRetiresItsUnprefixedLaunchdJob(t *testing.T) {
	useTempHome(t)
	loaded := true
	var calls []string
	prev := launchctl
	launchctl = func(args ...string) ([]byte, error) {
		calls = append(calls, strings.Join(args, " "))
		switch args[0] {
		case "print":
			if !loaded || !strings.HasSuffix(args[1], "/lerd-native-php84") {
				return nil, errors.New("not loaded")
			}
		case "bootout":
			loaded = false
		}
		return nil, nil
	}
	t.Cleanup(func() { launchctl = prev })

	if _, err := nativephp.WriteUnitFn("lerd-native-php84", []string{"/x/php-fpm"}); err != nil {
		t.Fatal(err)
	}
	if loaded {
		t.Fatalf("the old job must be booted out by its own label, calls = %v", calls)
	}
}

// lerd's own daemons run under the supervisor too: the tray keeps its env,
// each daemon is flagged so its VM processes outlive a stop, and the watcher
// gets the time its logout teardown needs.
func TestRunnerCommandForDaemons(t *testing.T) {
	tray, err := runnerCommand("lerd-tray", "[Service]\nExecStart=/x/lerd-tray\nEnvironment=LERD_TRAY_DAEMON=1\nEnvironment=\"A=b c\"\nRestart=on-failure\n")
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(tray.Env, []string{"LERD_TRAY_DAEMON=1", "A=b c"}) || !tray.Daemon {
		t.Errorf("tray = %+v", tray)
	}
	watcher, _ := runnerCommand("lerd-watcher", "[Service]\nExecStart=/x/lerd watch\nRestart=on-failure\n")
	if !watcher.Daemon || watcher.StopTimeout < time.Duration(watcherExitTimeout)*time.Second {
		t.Errorf("watcher = %+v, want a daemon with the teardown's time", watcher)
	}
	worker, _ := runnerCommand("lerd-queue-acme", viteUnit)
	if worker.Daemon {
		t.Error("a worker is not a daemon")
	}
}

func TestOnlyTheSupervisorIsALaunchdJob(t *testing.T) {
	useTempHome(t)
	useFakeLaunchctl(t)
	for _, name := range []string{"lerd-ui", "lerd-watcher", "lerd-tray", "lerd-dns", "lerd-autostart"} {
		if err := Mgr.WriteServiceUnit(name, "[Service]\nExecStart=/x/lerd "+name+"\n"); err != nil {
			t.Fatal(err)
		}
		if !IsRunnerUnit(name) {
			t.Errorf("%s must run under the supervisor", name)
		}
	}
	if err := Mgr.WriteServiceUnit(SupervisorUnit, "[Service]\nExecStart=/x/lerd supervise\n"); err != nil {
		t.Fatal(err)
	}
	if IsRunnerUnit(SupervisorUnit) {
		t.Error("the supervisor itself stays a launchd job")
	}
}

// The supervisor is lerd's one Login Item; naming lerd's apps lets macOS show
// it under Lerd's name and icon rather than as "lerd" with a blank one.
func TestSupervisorPlistNamesLerdsApps(t *testing.T) {
	plist := buildPlist(plistLabel(SupervisorUnit), []string{"/bin/true"}, true, keepAliveOnFailure, "", "")
	if !strings.Contains(plist, "<key>AssociatedBundleIdentifiers</key>") || !strings.Contains(plist, "<string>sh.lerd.Desktop</string>") {
		t.Errorf("supervisor plist does not name lerd's app:\n%s", plist)
	}
}

// The watcher reads a plain SIGTERM as a logout and tears lerd down, so every
// stop or replace of it through the runner has to be marked as lerd's own.
func TestRunnerStopOfTheWatcherIsMarkedManaged(t *testing.T) {
	useTempHome(t)
	useFakeLaunchctl(t)
	useFakeRunner(t)
	if err := Mgr.WriteServiceUnit(podman.WatcherUnit, "[Service]\nExecStart=/x/lerd watch\n"); err != nil {
		t.Fatal(err)
	}
	for _, op := range []func(string) error{Mgr.Stop, Mgr.Restart, Mgr.Start, Mgr.Disable} {
		_ = config.ConsumeWatcherManagedStop()
		_ = op(podman.WatcherUnit)
		if !config.ConsumeWatcherManagedStop() {
			t.Fatal("a runner stop or replace of the watcher must mark it managed")
		}
	}
}

// A moved lerd binary is found by reading what each daemon's unit runs; the
// daemons are runner units now, so the heal must read those too.
func TestInstalledUnitBinaryReadsRunnerUnits(t *testing.T) {
	useTempHome(t)
	useFakeLaunchctl(t)
	if err := Mgr.WriteServiceUnit("lerd-ui", "[Service]\nExecStart=/old/bin/lerd serve-ui\n"); err != nil {
		t.Fatal(err)
	}
	if got := InstalledUnitBinary("lerd-ui"); got != "/old/bin/lerd" {
		t.Errorf("InstalledUnitBinary = %q, want /old/bin/lerd", got)
	}
}

// launchd kept a disable across logins; the runner unit has to as well, or
// `lerd tray off` lasts only until the next supervisor boot.
func TestDisabledRunnerUnitStaysDisabled(t *testing.T) {
	useTempHome(t)
	useFakeLaunchctl(t)
	useFakeRunner(t)
	if err := Mgr.WriteServiceUnit("lerd-tray", "[Service]\nExecStart=/x/lerd-tray\n"); err != nil {
		t.Fatal(err)
	}
	if err := Mgr.Disable("lerd-tray"); err != nil {
		t.Fatal(err)
	}
	if !IsRunnerUnitDisabled("lerd-tray") || Mgr.IsEnabled("lerd-tray") {
		t.Fatal("a disabled runner unit must read as disabled")
	}
	if err := Mgr.WriteServiceUnit("lerd-tray", "[Service]\nExecStart=/x/lerd-tray\n"); err != nil {
		t.Fatal(err)
	}
	if !IsRunnerUnitDisabled("lerd-tray") {
		t.Fatal("rewriting the unit (an install) must not undo the disable")
	}
	if err := Mgr.Enable("lerd-tray"); err != nil {
		t.Fatal(err)
	}
	if IsRunnerUnitDisabled("lerd-tray") || !Mgr.IsEnabled("lerd-tray") {
		t.Fatal("Enable must clear the disable")
	}
	_ = Mgr.Disable("lerd-tray")
	if err := Mgr.RemoveServiceUnit("lerd-tray"); err != nil {
		t.Fatal(err)
	}
	if IsRunnerUnitDisabled("lerd-tray") {
		t.Fatal("removing the unit must not leave its disable behind")
	}
}

// lerd start brings lerd-ui and lerd-watcher up in parallel; with no supervisor
// both find no socket, and a second start of the supervisor would replace the
// one the first just started.
func TestParallelRunnerStartsBringUpOneSupervisor(t *testing.T) {
	useTempHome(t)
	useFakeLaunchctl(t)
	for _, n := range []string{"lerd-ui", "lerd-watcher"} {
		if err := WriteRunnerUnit(n, viteUnit); err != nil {
			t.Fatal(err)
		}
	}
	var mu sync.Mutex
	up, starts := false, 0
	prevAsk, prevStatus, prevStart, prevTick := runnerAsk, runnerStatus, startSupervisorFn, runnerWaitTick
	runnerAsk = func(verb, name string) error {
		mu.Lock()
		defer mu.Unlock()
		if !up {
			return runner.ErrNoRunner
		}
		return nil
	}
	runnerStatus = func() (map[string]int, error) {
		if runnerAsk("status", "") != nil {
			return nil, runner.ErrNoRunner
		}
		return map[string]int{}, nil
	}
	startSupervisorFn = func() error {
		time.Sleep(20 * time.Millisecond)
		mu.Lock()
		starts++
		up = true
		mu.Unlock()
		return nil
	}
	runnerWaitTick = time.Millisecond
	t.Cleanup(func() {
		runnerAsk, runnerStatus, startSupervisorFn, runnerWaitTick = prevAsk, prevStatus, prevStart, prevTick
	})

	var wg sync.WaitGroup
	for _, n := range []string{"lerd-ui", "lerd-watcher"} {
		wg.Add(1)
		go func() { defer wg.Done(); _ = runnerStart(n) }()
	}
	wg.Wait()
	if starts != 1 {
		t.Fatalf("supervisor started %d times, want once", starts)
	}
}

// A migrated job's environment must come back exactly: the unit reader only
// undoes an escaped double quote, so the writer may escape nothing else.
func TestMigratedEnvRoundTripsExactly(t *testing.T) {
	useTempHome(t)
	useFakeLaunchctl(t)
	if err := os.MkdirAll(launchAgentsDir(), 0o755); err != nil {
		t.Fatal(err)
	}
	value := "a\\b\tc \"d\""
	plist := strings.Replace(buildPlist(plistLabel("lerd-ui"), []string{"/x/lerd", "serve-ui"}, true, keepAliveAlways, "/l", "/l"),
		"<key>RunAtLoad</key>", "<key>EnvironmentVariables</key>\n\t<dict>\n\t\t<key>K</key>\n\t\t<string>"+xmlEscStr(value)+"</string>\n\t</dict>\n\t<key>RunAtLoad</key>", 1)
	if err := os.WriteFile(plistPath("lerd-ui"), []byte(plist), 0o644); err != nil {
		t.Fatal(err)
	}
	MigrateLaunchdJobs()
	cmd, err := RunnerCommand("lerd-ui")
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(cmd.Env, []string{"K=" + value}) {
		t.Errorf("env = %q, want %q", cmd.Env, []string{"K=" + value})
	}
}

// The supervisor's launchd job starts before its socket answers; a caller
// arriving in that gap must wait for it, not start it a second time.
func TestRunnerStartWaitsOutASupervisorStillComingUp(t *testing.T) {
	useTempHome(t)
	useFakeLaunchctl(t)
	for _, n := range []string{"lerd-ui", "lerd-watcher"} {
		if err := WriteRunnerUnit(n, viteUnit); err != nil {
			t.Fatal(err)
		}
	}
	var mu sync.Mutex
	up, starts := false, 0
	answering := func() bool { mu.Lock(); defer mu.Unlock(); return up }
	prevAsk, prevStatus, prevStart, prevTick := runnerAsk, runnerStatus, startSupervisorFn, runnerWaitTick
	runnerAsk = func(string, string) error {
		if !answering() {
			return runner.ErrNoRunner
		}
		return nil
	}
	runnerStatus = func() (map[string]int, error) {
		if !answering() {
			return nil, runner.ErrNoRunner
		}
		return map[string]int{}, nil
	}
	// launchd returns at once; the socket answers a little later.
	startSupervisorFn = func() error {
		mu.Lock()
		starts++
		mu.Unlock()
		go func() { time.Sleep(30 * time.Millisecond); mu.Lock(); up = true; mu.Unlock() }()
		return nil
	}
	runnerWaitTick = time.Millisecond
	t.Cleanup(func() {
		runnerAsk, runnerStatus, startSupervisorFn, runnerWaitTick = prevAsk, prevStatus, prevStart, prevTick
	})

	var wg sync.WaitGroup
	for _, n := range []string{"lerd-ui", "lerd-watcher"} {
		wg.Add(1)
		go func() { defer wg.Done(); _ = runnerStart(n) }()
	}
	wg.Wait()
	mu.Lock()
	defer mu.Unlock()
	if starts != 1 {
		t.Fatalf("supervisor started %d times, want once", starts)
	}
}

// ListContainerUnits is ListServiceUnits on macOS, so uninstall removes every
// unit through RemoveContainerUnit. A runner unit and its disabled marker must
// go that way too, or a reinstall keeps the unit off at every login.
func TestRemoveContainerUnitRetiresRunnerUnit(t *testing.T) {
	useTempHome(t)
	useFakeLaunchctl(t)
	useFakeRunner(t)
	if err := WriteRunnerUnit("lerd-nginx", viteUnit); err != nil {
		t.Fatal(err)
	}
	if err := setRunnerUnitDisabled("lerd-nginx", true); err != nil {
		t.Fatal(err)
	}
	if err := Mgr.RemoveContainerUnit("lerd-nginx"); err != nil {
		t.Fatalf("RemoveContainerUnit: %v", err)
	}
	if IsRunnerUnit("lerd-nginx") {
		t.Error("the unit file was left behind")
	}
	if _, err := os.Stat(runnerDisabledPath("lerd-nginx")); !os.IsNotExist(err) {
		t.Error("the disabled marker was left behind")
	}
}

// Install's supervisor restart runs in the background. Returning before the new
// supervisor answers let the next unit start reload it a second time, and the
// two reloads left it unloaded. RestartSupervisor waits for the new process.
func TestRestartSupervisorWaitsForTheNewProcess(t *testing.T) {
	useTempHome(t)
	pid := 100
	prevLaunchctl, prevReload, prevStatus, prevTick := launchctl, reloadSupervisorFn, runnerStatus, runnerWaitTick
	t.Cleanup(func() {
		launchctl, reloadSupervisorFn, runnerStatus, runnerWaitTick = prevLaunchctl, prevReload, prevStatus, prevTick
	})
	launchctl = func(args ...string) ([]byte, error) {
		return []byte(fmt.Sprintf("\tstate = running\n\tpid = %d\n", pid)), nil
	}
	polls := 0
	reloadSupervisorFn = func(string, string, string) error { return nil }
	runnerStatus = func() (map[string]int, error) {
		polls++
		if polls == 3 {
			pid = 200
		}
		return map[string]int{}, nil
	}
	runnerWaitTick = time.Millisecond

	if err := RestartSupervisor(); err != nil {
		t.Fatalf("RestartSupervisor = %v", err)
	}
	if pid != 200 {
		t.Fatal("RestartSupervisor returned while the old supervisor still answered")
	}
}

func TestSupervisorPIDReadsLaunchctlPrint(t *testing.T) {
	if got := parseLaunchdPID("\tstate = running\n\tprogram = /x\n\tpid = 4242\n"); got != 4242 {
		t.Errorf("pid = %d, want 4242", got)
	}
	if got := parseLaunchdPID("\tstate = not running\n"); got != 0 {
		t.Errorf("pid = %d, want 0 with no process", got)
	}
}
