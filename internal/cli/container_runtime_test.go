package cli

import (
	"errors"
	"io"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/geodro/lerd/internal/config"
)

func useContainerRuntimeSeams(t *testing.T, ready error, move func(mode string) error) *[]string {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	var moves []string
	prevReady, prevMove, prevActive := appleRuntimeReadyFn, moveServicesFn, serviceActiveFn
	appleRuntimeReadyFn = func(*config.GlobalConfig) error { return ready }
	moveServicesFn = func(mode string, _ runtimeSwitch) error {
		moves = append(moves, mode)
		return move(mode)
	}
	serviceActiveFn = func(string) bool { return false }
	prevStop := stopUnitFn
	stopUnitFn = func(unit string) error { moves = append(moves, "stop "+unit); return nil }
	t.Cleanup(func() { stopUnitFn = prevStop })
	prevEnsure := ensureMachineFn
	ensureMachineFn = func() error { moves = append(moves, "machine"); return nil }
	t.Cleanup(func() { ensureMachineFn = prevEnsure })
	prevNeeds, prevPark := liveMachineNeedsFn, parkMachineFn
	liveMachineNeedsFn = func() []string { return nil }
	parkMachineFn = func() { moves = append(moves, "park") }
	t.Cleanup(func() {
		appleRuntimeReadyFn, moveServicesFn, serviceActiveFn = prevReady, prevMove, prevActive
		liveMachineNeedsFn, parkMachineFn = prevNeeds, prevPark
	})
	return &moves
}

func TestApplyContainerRuntimeRefusesUnknownMode(t *testing.T) {
	useContainerRuntimeSeams(t, nil, func(string) error { return nil })
	if err := ApplyContainerRuntime("docker"); err == nil || !strings.Contains(err.Error(), `"docker"`) {
		t.Errorf("err = %v, want a refusal naming docker", err)
	}
}

func TestApplyContainerRuntimeStopsWhenAppleIsNotReady(t *testing.T) {
	moves := useContainerRuntimeSeams(t, errors.New("run `brew install container`"), func(string) error { return nil })
	err := ApplyContainerRuntime(config.ContainerRuntimeApple)
	if err == nil || !strings.Contains(err.Error(), "brew install container") {
		t.Errorf("err = %v, want the readiness refusal", err)
	}
	if len(*moves) != 0 {
		t.Errorf("no service may move when Apple is not ready, moved %v", *moves)
	}
}

func TestApplyContainerRuntimeMovesBackOnFailure(t *testing.T) {
	moves := useContainerRuntimeSeams(t, nil, func(mode string) error {
		if mode == config.ContainerRuntimeApple {
			return errors.New("mysql did not become ready")
		}
		return nil
	})
	err := ApplyContainerRuntime(config.ContainerRuntimeApple)
	if err == nil || !strings.Contains(err.Error(), "services stay on podman") {
		t.Errorf("err = %v, want a failure that says services stay on podman", err)
	}
	if got := strings.Join(*moves, ","); got != "apple,podman" {
		t.Errorf("moves = %s, want apple then back to podman", got)
	}
}

// A switch back to podman brings its machine up first, creating it when the
// user removed it while services ran on Apple.
func TestApplyContainerRuntimeToPodmanEnsuresTheMachine(t *testing.T) {
	moves := useContainerRuntimeSeams(t, nil, func(string) error { return nil })
	cfg, _ := config.LoadGlobal()
	cfg.Container.Runtime = config.ContainerRuntimeApple
	if err := config.SaveGlobal(cfg); err != nil {
		t.Fatal(err)
	}
	if !config.AppleContainers() {
		t.Skip("Apple containers exist only on Apple silicon macOS")
	}
	if err := ApplyContainerRuntime(config.ContainerRuntimePodman); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(*moves, ","); got != "machine,podman" {
		t.Errorf("moves = %s, want the machine ensured before the move", got)
	}
}

func TestPHPRuntimeContainerRefusedWhileServicesOnApple(t *testing.T) {
	useContainerRuntimeSeams(t, nil, func(string) error { return nil })
	cfg, _ := config.LoadGlobal()
	cfg.Container.Runtime = config.ContainerRuntimeApple
	if err := config.SaveGlobal(cfg); err != nil {
		t.Fatal(err)
	}
	if !config.AppleContainers() {
		t.Skip("Apple containers exist only on Apple silicon macOS")
	}
	prev := servicesOnAppleFn
	servicesOnAppleFn = config.AppleContainers
	t.Cleanup(func() { servicesOnAppleFn = prev })
	err := ApplyPHPRuntime(config.PHPRuntimeContainer)
	if err == nil || !strings.Contains(err.Error(), "container:runtime podman") {
		t.Errorf("err = %v, want a refusal pointing at container:runtime podman", err)
	}
}

// Apple replaces the Podman Machine, so once nothing is left on it the switch stops it.
func TestApplyContainerRuntimeParksTheMachineOnApple(t *testing.T) {
	moves := useContainerRuntimeSeams(t, nil, func(string) error { return nil })
	if err := ApplyContainerRuntime(config.ContainerRuntimeApple); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(*moves, ","); got != "apple,park" {
		t.Errorf("moves = %s, want apple then the machine parked", got)
	}
}

func TestInstallAppleRuntimeNeedsHomebrew(t *testing.T) {
	prevLook := hostNginxLookFn
	t.Cleanup(func() { hostNginxLookFn = prevLook })
	hostNginxLookFn = func(string) (string, bool) { return "", false }
	if err := installAppleRuntime(); err == nil || !strings.Contains(err.Error(), "brew.sh") {
		t.Errorf("err = %v, want the Homebrew pointer", err)
	}
}

// A failed switch stops what it already started on the new runtime before it
// moves back, or those containers would keep their ports beyond lerd's reach.
func TestApplyContainerRuntimeStopsTheNewRuntimeBeforeMovingBack(t *testing.T) {
	moves := useContainerRuntimeSeams(t, nil, func(mode string) error {
		if mode == config.ContainerRuntimeApple {
			return errors.New("redis did not become ready")
		}
		return nil
	})
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	serviceActiveFn = func(unit string) bool { return unit == "lerd-redis" }
	prevList := listServicesFn
	listServicesFn = func() []string { return []string{"redis"} }
	t.Cleanup(func() { listServicesFn = prevList })
	_ = ApplyContainerRuntime(config.ContainerRuntimeApple)
	want := "stop lerd-redis,apple,stop lerd-redis,podman"
	if got := strings.Join(*moves, ","); got != want {
		t.Errorf("order = %s, want %s", got, want)
	}
}

// A FrankenPHP site moves with the services: its image and unit are rewritten
// for the runtime the switch records.
func TestMoveServicesRewritesFrankenPHPSites(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	prev := moveFrankenPHPSiteFn
	t.Cleanup(func() { moveFrankenPHPSiteFn = prev })
	var moved []string
	moveFrankenPHPSiteFn = func(s config.Site) error {
		cfg, _ := config.LoadGlobal()
		moved = append(moved, s.Name+"@"+cfg.Container.Runtime)
		return nil
	}
	plan := runtimeSwitch{franken: []frankenSwitch{{site: config.Site{Name: "shop", Runtime: "frankenphp"}}}}
	if err := moveServices(config.ContainerRuntimeApple, plan); err != nil {
		t.Fatal(err)
	}
	if strings.Join(moved, ",") != "shop@apple" {
		t.Errorf("moved = %v, want shop rewritten after apple was recorded", moved)
	}
}

func TestAppleNetworkFindingPointsAtTheRestart(t *testing.T) {
	if appleNetworkFinding(true) != "" {
		t.Error("forwarding on needs no finding")
	}
	if msg := appleNetworkFinding(false); !strings.Contains(msg, "container system stop && container system start") {
		t.Errorf("finding = %q, want the restart named", msg)
	}
}

// A FrankenPHP site's running workers are found the instance-aware way and
// stopped for the switch; its Stripe listener moves with the listeners instead.
func TestRunningWorkersStopsWhatRunsButTheListener(t *testing.T) {
	prevCollect, prevStop := collectRunningWorkersFn, stopWorkersFn
	t.Cleanup(func() { collectRunningWorkersFn, stopWorkersFn = prevCollect, prevStop })
	collectRunningWorkersFn = func(*config.Site) []string { return []string{"queue", "stripe", "horizon"} }
	var stopped []string
	stopWorkersFn = func(_ *config.Site, w []string) { stopped = w }
	got := runningWorkers(config.Site{Name: "shop"})
	if strings.Join(got, ",") != "queue,horizon" || strings.Join(stopped, ",") != "queue,horizon" {
		t.Errorf("running = %v, stopped = %v", got, stopped)
	}
}

func TestInstallAppleRuntimeRemembersWhatItInstalled(t *testing.T) {
	toolHome(t)
	prevLook, prevRun := hostNginxLookFn, brewInstallFn
	t.Cleanup(func() { hostNginxLookFn, brewInstallFn = prevLook, prevRun })
	hostNginxLookFn = func(string) (string, bool) { return "/opt/homebrew/bin/brew", true }
	brewInstallFn = func(string, string, io.Writer) error { return nil }
	if err := installAppleRuntime(); err != nil {
		t.Fatal(err)
	}
	if got := rememberedPackages(); !slices.Equal(got, []string{"container"}) {
		t.Errorf("remembered %v, want container", got)
	}
}

// Already on Apple but without its runtime, the switch brings the runtime back.
func TestApplyContainerRuntimeRestoresAMissingAppleRuntime(t *testing.T) {
	if runtime.GOOS != "darwin" || runtime.GOARCH != "arm64" {
		t.Skip("services only run on Apple containers on Apple silicon")
	}
	moves := useContainerRuntimeSeams(t, nil, func(string) error { return nil })
	if err := config.UpdateGlobal(func(c *config.GlobalConfig) { c.Container.Runtime = config.ContainerRuntimeApple }); err != nil {
		t.Fatal(err)
	}
	prevInstalled, prevReady := appleInstalledFn, appleRuntimeReadyFn
	t.Cleanup(func() { appleInstalledFn, appleRuntimeReadyFn = prevInstalled, prevReady })
	readied := false
	appleInstalledFn = func() bool { return false }
	appleRuntimeReadyFn = func(*config.GlobalConfig) error { readied = true; return nil }
	if err := ApplyContainerRuntime(config.ContainerRuntimeApple); err != nil {
		t.Fatal(err)
	}
	if !readied || len(*moves) != 0 {
		t.Errorf("readied %v, moves %v: want the runtime back and nothing moved", readied, *moves)
	}
}
