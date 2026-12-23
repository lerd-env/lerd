package services

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/geodro/lerd/internal/config"
	"github.com/geodro/lerd/internal/podman"
)

func useAppleRuntime(t *testing.T) {
	t.Helper()
	cfg, err := config.LoadGlobal()
	if err != nil {
		t.Fatal(err)
	}
	cfg.Container.Runtime = config.ContainerRuntimeApple
	if err := config.SaveGlobal(cfg); err != nil {
		t.Fatal(err)
	}
}

// useFakeApple records every Apple CLI call and stands in for `container ls`.
func useFakeApple(t *testing.T, list []appleContainer) *[]string {
	t.Helper()
	var calls []string
	prevRun, prevList := appleRunFn, appleListFn
	appleRunFn = func(args ...string) error { calls = append(calls, strings.Join(args, " ")); return nil }
	appleListFn = func() ([]appleContainer, error) { return list, nil }
	forgetAppleList()
	t.Cleanup(func() { appleRunFn, appleListFn = prevRun, prevList; forgetAppleList() })
	return &calls
}

func mysqlServiceUnit() string {
	data := filepath.Join(config.DataDir(), "data", "mysql")
	return podman.CustomServiceQuadletMarker + "\n[Container]\nImage=mysql:8.4\nContainerName=lerd-mysql\n" +
		"Network=lerd\nStopTimeout=60\nPodmanArgs=--init\n" +
		"Volume=" + config.ContainerHostsFile() + ":/etc/hosts:ro,z\n" +
		"PublishPort=127.0.0.1:3306:3306\n" +
		"Volume=" + data + ":/var/lib/mysql:z,U\n" +
		"Environment=MYSQL_ROOT_PASSWORD=lerd\n"
}

func TestAppleRuntimeRunsServiceUnitsThroughContainer(t *testing.T) {
	useTempHome(t)
	useFakeLaunchctl(t)
	useAppleRuntime(t)
	if err := Mgr.WriteContainerUnit("lerd-mysql", mysqlServiceUnit()); err != nil {
		t.Fatal(err)
	}
	args, err := containerArgs("lerd-mysql")
	if err != nil {
		t.Fatal(err)
	}
	got := strings.Join(args, " ")
	if filepath.Base(args[0]) != "container" || args[1] != "run" {
		t.Fatalf("args = %v, want an Apple container run", args)
	}
	data := filepath.Join(config.DataDir(), "data", "mysql")
	for _, want := range []string{
		"--name lerd-mysql",
		"--label lerd.stop-timeout=60",
		"-p 127.0.0.1:3306:3306",
		"-v " + data + ":/var/lib/mysql ",
		"-v " + config.ContainerHostsFile() + ":/etc/hosts:ro",
		fmt.Sprintf("--user %d:%d", os.Getuid(), os.Getgid()),
		"--init",
		"-e MYSQL_ROOT_PASSWORD=lerd",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("args missing %q:\n%s", want, got)
		}
	}
	for _, podmanOnly := range []string{"--network", "--restart", "--replace", ":z", ",U"} {
		if strings.Contains(got, podmanOnly) {
			t.Errorf("args carry podman-only %q:\n%s", podmanOnly, got)
		}
	}
}

// Apple's virtiofs only refuses a chown on a mounted data dir, and an image
// like spamassassin cannot read its own entrypoint as another user.
func TestAppleRuntimeRunsAsHostUserOnlyWithDataDir(t *testing.T) {
	useTempHome(t)
	useFakeLaunchctl(t)
	useAppleRuntime(t)
	unit := podman.CustomServiceQuadletMarker + "\n[Container]\nImage=spamassassin\nContainerName=lerd-spamassassin\n"
	if err := Mgr.WriteContainerUnit("lerd-spamassassin", unit); err != nil {
		t.Fatal(err)
	}
	args, _ := containerArgs("lerd-spamassassin")
	if slices.Contains(args, "--user") {
		t.Errorf("a service without a data dir must keep its image user: %v", args)
	}
}

func TestAppleRuntimeKeepsNonServiceUnitsOnPodman(t *testing.T) {
	useTempHome(t)
	useFakeLaunchctl(t)
	useAppleRuntime(t)
	if err := Mgr.WriteContainerUnit("lerd-redis", redisUnit); err != nil {
		t.Fatal(err)
	}
	args, _ := containerArgs("lerd-redis")
	if !strings.HasSuffix(args[0], "podman") {
		t.Errorf("a unit without the service marker stays on podman, got %v", args)
	}
}

func TestPodmanRuntimeKeepsServiceUnitsOnPodman(t *testing.T) {
	useTempHome(t)
	useFakeLaunchctl(t)
	if err := Mgr.WriteContainerUnit("lerd-mysql", mysqlServiceUnit()); err != nil {
		t.Fatal(err)
	}
	args, _ := containerArgs("lerd-mysql")
	if !strings.HasSuffix(args[0], "podman") {
		t.Errorf("the default runtime is podman, got %v", args)
	}
}

func TestAppleRuntimeRefusesUnknownPodmanOption(t *testing.T) {
	useTempHome(t)
	useFakeLaunchctl(t)
	useAppleRuntime(t)
	unit := mysqlServiceUnit() + "PodmanArgs=--privileged\n"
	err := Mgr.WriteContainerUnit("lerd-mysql", unit)
	if err == nil || !strings.Contains(err.Error(), "--privileged") {
		t.Errorf("err = %v, want a refusal naming --privileged", err)
	}
}

func TestAppleUnitLifecycle(t *testing.T) {
	useTempHome(t)
	useFakeLaunchctl(t)
	useAppleRuntime(t)
	state := map[string]bool{}
	runs := useFakePodman(t, state)
	running := appleContainer{}
	running.Configuration.ID = "lerd-mysql"
	running.Status.State = "running"
	calls := useFakeApple(t, nil)
	if err := os.MkdirAll(filepath.Dir(config.ContainerHostsFile()), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(config.ContainerHostsFile(), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := Mgr.WriteContainerUnit("lerd-mysql", mysqlServiceUnit()); err != nil {
		t.Fatal(err)
	}

	if got, _ := Mgr.UnitStatus("lerd-mysql"); got != "inactive" {
		t.Errorf("no container: UnitStatus = %q, want inactive", got)
	}
	if err := Mgr.Start("lerd-mysql"); err != nil {
		t.Fatal(err)
	}
	if len(*runs) != 1 || filepath.Base((*runs)[0][0]) != "container" {
		t.Fatalf("Start ran %v, want the Apple argv once", *runs)
	}
	if want := []string{"system status", "rm -f lerd-mysql"}; !slices.Equal(*calls, want) {
		t.Errorf("Start calls = %v, want %v", *calls, want)
	}

	appleListFn = func() ([]appleContainer, error) { return []appleContainer{running}, nil }
	forgetAppleList()
	if got, _ := Mgr.UnitStatus("lerd-mysql"); got != "active" {
		t.Errorf("running container: UnitStatus = %q, want active", got)
	}
	if !Mgr.IsActive("lerd-mysql") {
		t.Error("a running Apple container must report active")
	}

	*calls = nil
	if err := Mgr.Stop("lerd-mysql"); err != nil {
		t.Fatal(err)
	}
	want := []string{"stop --time 60 lerd-mysql", "rm -f lerd-mysql"}
	if !slices.Equal(*calls, want) {
		t.Errorf("Stop calls = %v, want %v", *calls, want)
	}
}

func TestAppleServiceHostsMapsRunningContainers(t *testing.T) {
	useTempHome(t)
	useAppleRuntime(t)
	c := appleContainer{}
	c.Configuration.ID = "lerd-mysql"
	c.Status.State = "running"
	c.Status.Networks = []appleNetwork{{"192.168.64.7/24", "192.168.64.1"}}
	stopped := appleContainer{}
	stopped.Configuration.ID = "lerd-redis"
	stopped.Status.State = "stopped"
	useFakeApple(t, []appleContainer{c, stopped})

	gw, ips, err := appleServiceHosts()
	if err != nil || gw != "192.168.64.1" || len(ips) != 1 || ips["lerd-mysql"] != "192.168.64.7" {
		t.Errorf("appleServiceHosts = %q %v %v", gw, ips, err)
	}
}

func TestParseAppleList(t *testing.T) {
	out := `[{"configuration":{"id":"lerd-mysql"},"status":{"state":"running","networks":[{"ipv4Address":"192.168.64.2/24","ipv4Gateway":"192.168.64.1"}]}}]`
	list, err := parseAppleList([]byte(out))
	if err != nil || len(list) != 1 || list[0].Status.Networks[0].IPv4Address != "192.168.64.2/24" {
		t.Errorf("parseAppleList = %+v, %v", list, err)
	}
}

func TestAppleUnitStartBootsTheRuntimeWhenDown(t *testing.T) {
	useTempHome(t)
	useFakeLaunchctl(t)
	useAppleRuntime(t)
	useFakePodman(t, map[string]bool{})
	calls := useFakeApple(t, nil)
	appleRunFn = func(args ...string) error {
		*calls = append(*calls, strings.Join(args, " "))
		if args[0] == "system" && args[1] == "status" {
			return fmt.Errorf("not running")
		}
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(config.ContainerHostsFile()), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(config.ContainerHostsFile(), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := Mgr.WriteContainerUnit("lerd-mysql", mysqlServiceUnit()); err != nil {
		t.Fatal(err)
	}
	if err := Mgr.Start("lerd-mysql"); err != nil {
		t.Fatal(err)
	}
	if want := []string{"system status", "system start", "rm -f lerd-mysql"}; !slices.Equal(*calls, want) {
		t.Errorf("calls = %v, want %v", *calls, want)
	}
}

// Apple drops a mounted directory when a file inside it is mounted too, so the
// file goes in through a hard link of its own and both mounts survive.
func TestSeparateFileMountsLinksAFileFromAMountedDirectory(t *testing.T) {
	useTempHome(t)
	dir := filepath.Join(t.TempDir(), "dumps")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	ini := filepath.Join(dir, "97-lerd-dump.ini")
	if err := os.WriteFile(ini, []byte("a"), 0o644); err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(t.TempDir(), "hosts")
	if err := os.WriteFile(other, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	vols, err := separateFileMounts("lerd-fp-shop", []string{dir + ":/usr/local/etc/lerd:ro", ini + ":/usr/local/etc/php/conf.d/97-lerd-dump.ini:ro", other + ":/etc/hosts:ro"})
	if err != nil {
		t.Fatal(err)
	}
	if vols[0] != dir+":/usr/local/etc/lerd:ro" || vols[2] != other+":/etc/hosts:ro" {
		t.Errorf("unrelated mounts changed: %v", vols)
	}
	link := strings.SplitN(vols[1], ":", 2)[0]
	if filepath.Dir(link) == dir || !strings.HasSuffix(vols[1], ":/usr/local/etc/php/conf.d/97-lerd-dump.ini:ro") {
		t.Fatalf("file mount = %q, want it moved off the mounted directory", vols[1])
	}
	if err := os.WriteFile(ini, []byte("b"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(link); string(got) != "b" {
		t.Errorf("an in-place write must reach the linked mount, got %q", got)
	}
}

// A sweep over every unit lists Apple's containers once, not once per unit.
func TestAppleStateListsOncePerSweep(t *testing.T) {
	useFakeApple(t, nil)
	calls := 0
	appleListFn = func() ([]appleContainer, error) { calls++; return nil, nil }
	for _, u := range []string{"lerd-mysql", "lerd-redis", "lerd-postgres"} {
		appleUnitState(u)
	}
	if calls != 1 {
		t.Errorf("listed %d times for one sweep, want 1", calls)
	}
}

// A container list cached before a start lacks the new IP, so the hosts file
// written after the start reads Apple afresh.
func TestAppleStartWritesTheNewIPToTheHostsFile(t *testing.T) {
	useTempHome(t)
	useFakeLaunchctl(t)
	useAppleRuntime(t)
	useFakePodman(t, map[string]bool{})
	useFakeApple(t, nil)
	if err := os.MkdirAll(filepath.Dir(config.ContainerHostsFile()), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(config.ContainerHostsFile(), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := Mgr.WriteContainerUnit("lerd-mysql", mysqlServiceUnit()); err != nil {
		t.Fatal(err)
	}
	if _, err := appleList(); err != nil {
		t.Fatal(err)
	}
	started := appleContainer{}
	started.Configuration.ID = "lerd-mysql"
	started.Status.State = "running"
	started.Status.Networks = []appleNetwork{{"192.168.64.9/24", "192.168.64.1"}}
	appleListFn = func() ([]appleContainer, error) { return []appleContainer{started}, nil }
	if err := Mgr.Start("lerd-mysql"); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(config.ContainerHostsFile()); !strings.Contains(string(b), "192.168.64.9 lerd-mysql") {
		t.Errorf("hosts file lacks the new IP:\n%s", b)
	}
}

// A config rewrite restarts a service only when it is newer than the running
// container, so Apple's start time has to be read like podman's.
func TestAppleStartedAtReadsTheRunningContainer(t *testing.T) {
	c := appleContainer{}
	c.Configuration.ID = "lerd-mysql"
	c.Status.State = "running"
	c.Status.StartedDate = "2026-12-21T20:12:36Z"
	useFakeApple(t, []appleContainer{c})
	got, ok := appleStartedAt("lerd-mysql")
	if !ok || !got.Equal(time.Date(2026, 12, 21, 20, 12, 36, 0, time.UTC)) {
		t.Errorf("appleStartedAt = %v, %v", got, ok)
	}
	if _, ok := appleStartedAt("lerd-redis"); ok {
		t.Error("a container that is not there has no start time")
	}
}

// A service whose container died is restarted, up to a cap, so a crash loop
// does not spin; one lerd stopped has no container and is left alone.
func TestHealAppleUnitsRestartsDiedServicesWithACap(t *testing.T) {
	useTempHome(t)
	useFakeLaunchctl(t)
	useAppleRuntime(t)
	died := appleContainer{}
	died.Configuration.ID = "lerd-mysql"
	died.Status.State = "stopped"
	useFakeApple(t, []appleContainer{died})
	if err := Mgr.WriteContainerUnit("lerd-mysql", mysqlServiceUnit()); err != nil {
		t.Fatal(err)
	}
	if err := Mgr.WriteContainerUnit("lerd-redis", strings.Replace(mysqlServiceUnit(), "lerd-mysql", "lerd-redis", 1)); err != nil {
		t.Fatal(err)
	}
	prev, prevLock := appleRestartFn, appleHealLockFn
	var restarted []string
	appleRestartFn = func(u string) error { restarted = append(restarted, u); return nil }
	appleHealLockFn = func() (func(), bool, error) { return func() {}, true, nil }
	appleHealMu.Lock()
	appleHealTries = map[string][]time.Time{}
	appleHealMu.Unlock()
	t.Cleanup(func() { appleRestartFn, appleHealLockFn = prev, prevLock })

	now := time.Now()
	for i := 0; i < appleHealMax+2; i++ {
		HealAppleUnits(now.Add(time.Duration(i) * time.Second))
	}
	if len(restarted) != appleHealMax || restarted[0] != "lerd-mysql" {
		t.Errorf("restarted = %v, want lerd-mysql %d times and lerd-redis never", restarted, appleHealMax)
	}
}

// While a start or stop holds the lifecycle lock, the heal leaves every
// container to it rather than race a stop into bringing a service back.
func TestHealAppleUnitsWaitsOutAStartOrStop(t *testing.T) {
	useTempHome(t)
	useFakeLaunchctl(t)
	useAppleRuntime(t)
	died := appleContainer{}
	died.Configuration.ID = "lerd-mysql"
	died.Status.State = "stopped"
	useFakeApple(t, []appleContainer{died})
	if err := Mgr.WriteContainerUnit("lerd-mysql", mysqlServiceUnit()); err != nil {
		t.Fatal(err)
	}
	prev, prevLock := appleRestartFn, appleHealLockFn
	appleRestartFn = func(string) error { t.Error("restarted while a stop held the lock"); return nil }
	appleHealLockFn = func() (func(), bool, error) { return nil, false, nil }
	t.Cleanup(func() { appleRestartFn, appleHealLockFn = prev, prevLock })
	if got := HealAppleUnits(time.Now()); len(got) != 0 {
		t.Errorf("healed %v while locked", got)
	}
}

// The sweep lists Apple once for every unit, and again only for one that died.
func TestHealAppleUnitsListsOncePerSweep(t *testing.T) {
	useTempHome(t)
	useFakeLaunchctl(t)
	useAppleRuntime(t)
	up := appleContainer{}
	up.Configuration.ID = "lerd-mysql"
	up.Status.State = "running"
	useFakeApple(t, nil)
	calls := 0
	appleListFn = func() ([]appleContainer, error) { calls++; return []appleContainer{up}, nil }
	for _, u := range []string{"lerd-mysql", "lerd-redis", "lerd-postgres"} {
		if err := Mgr.WriteContainerUnit(u, strings.Replace(mysqlServiceUnit(), "lerd-mysql", u, 1)); err != nil {
			t.Fatal(err)
		}
	}
	prevLock := appleHealLockFn
	appleHealLockFn = func() (func(), bool, error) { return func() {}, true, nil }
	t.Cleanup(func() { appleHealLockFn = prevLock })
	HealAppleUnits(time.Now())
	if calls != 1 {
		t.Errorf("listed Apple %d times for a sweep with nothing died, want 1", calls)
	}
}

// On Apple the Podman VM is parked and holds nothing, so a unit that is not an
// Apple container is answered without a podman round trip that would time out.
func TestContainerRunningSkipsPodmanOnApple(t *testing.T) {
	useTempHome(t)
	useAppleRuntime(t)
	useFakeApple(t, nil)
	prev := containerRunningFn
	containerRunningFn = func(name string) bool { t.Errorf("podman asked about %s", name); return true }
	t.Cleanup(func() { containerRunningFn = prev })
	if containerRunning("lerd-queue-app", nil) {
		t.Error("a non-Apple unit cannot be running while services are on Apple")
	}
}

func TestIsActiveSkipsPodmanOnApple(t *testing.T) {
	useTempHome(t)
	useFakeLaunchctl(t)
	useAppleRuntime(t)
	useFakeApple(t, nil)
	prev := containerRunningFn
	containerRunningFn = func(name string) bool { t.Errorf("podman asked about %s", name); return true }
	t.Cleanup(func() { containerRunningFn = prev })
	Mgr.IsActive("lerd-php84-fpm")
}

// A container-mode worker is a stored Podman unit that keeps running on Podman
// while services are on Apple, so its state still comes from Podman.
func TestContainerRunningAsksPodmanForPodmanUnitsOnApple(t *testing.T) {
	useTempHome(t)
	useAppleRuntime(t)
	useFakeApple(t, nil)
	if err := writeContainerArgs("lerd-queue-fp", []string{"podman", "run", "--name", "lerd-queue-fp"}); err != nil {
		t.Fatal(err)
	}
	prev := containerRunningFn
	containerRunningFn = func(string) bool { return true }
	t.Cleanup(func() { containerRunningFn = prev })
	if !containerRunning("lerd-queue-fp", nil) {
		t.Error("a running Podman worker container must show as running")
	}
}
