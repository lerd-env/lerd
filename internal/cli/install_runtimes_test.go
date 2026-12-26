package cli

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/geodro/lerd/internal/config"
	"github.com/geodro/lerd/internal/installui"
)

// freshMac isolates the config and records what an install sets up. fail names the
// steps that do not work.
func freshMac(t *testing.T, fail ...string) *[]string {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	var calls []string
	did := func(name string) error {
		calls = append(calls, name)
		if slices.Contains(fail, name) {
			return errors.New(name + " is broken")
		}
		return nil
	}
	ready, place, running, containers := readyNativePHPFn, installPlaceNginxFn, installNginxRunningFn, installContainerRuntimeFn
	apple, parked := servicesOnAppleFn, machineParkedFn
	t.Cleanup(func() {
		readyNativePHPFn, installPlaceNginxFn, installNginxRunningFn, installContainerRuntimeFn = ready, place, running, containers
		servicesOnAppleFn, machineParkedFn = apple, parked
	})
	readyNativePHPFn = func() error { return did("php") }
	installPlaceNginxFn = func() (bool, error) { return true, did("nginx") }
	installNginxRunningFn = func() bool { return false }
	installContainerRuntimeFn = func(mode string) error {
		if err := did(mode); err != nil {
			return err
		}
		return config.UpdateGlobal(func(c *config.GlobalConfig) { c.Container.Runtime = mode })
	}
	servicesOnAppleFn = func() bool {
		c, err := config.LoadGlobal()
		return err == nil && c.Container.Runtime == config.ContainerRuntimeApple
	}
	machineParkedFn = servicesOnAppleFn
	return &calls
}

func picks(php, containers string) installChoices {
	return installChoices{Answers: installui.Answers{askPHP: php, askContainers: containers}}
}

func runtimesSaved(t *testing.T) string {
	t.Helper()
	c, err := config.LoadGlobal()
	if err != nil {
		t.Fatal(err)
	}
	return c.PHP.Runtime + " " + c.Container.Runtime
}

func TestAFreshMacStartsOnThePickedRuntimes(t *testing.T) {
	for _, c := range []struct {
		name            string
		php, containers string
		fail            string
		calls, saved    string
		native          bool
	}{
		{"native", "native", "podman", "", "php nginx", "native podman", true},
		{"native and Apple", "native", "apple", "", "php nginx apple", "native apple", true},
		{"containers", "container", "podman", "", "", "container podman", false},
		{"no native build", "native", "apple", "php", "php", "container podman", false},
		{"no Apple runtime", "native", "apple", "apple", "php nginx apple", "native ", true},
	} {
		t.Run(c.name, func(t *testing.T) {
			calls := freshMac(t, c.fail)
			native, moved, err := picks(c.php, c.containers).startOnRuntimes()
			if err != nil || native != c.native || moved != c.native {
				t.Errorf("native %v, nginx moved %v, %v", native, moved, err)
			}
			if got := strings.Join(*calls, " "); got != c.calls {
				t.Errorf("did %q, want %q", got, c.calls)
			}
			if got := runtimesSaved(t); got != c.saved {
				t.Errorf("saved %q, want %q", got, c.saved)
			}
		})
	}
}

// "Try again" can come with other answers than the try that stopped.
func TestAnotherTryTakesBackTheRuntimesOfTheFirst(t *testing.T) {
	freshMac(t)
	if _, _, err := picks("native", "apple").startOnRuntimes(); err != nil {
		t.Fatal(err)
	}
	for pick, want := range map[[2]string]string{{"native", "podman"}: "native podman", {"container", "podman"}: "container podman"} {
		c := picks(pick[0], pick[1])
		if c.skipsPodman() {
			t.Errorf("%v goes on without Podman", pick)
		}
		if _, _, err := c.startOnRuntimes(); err != nil {
			t.Fatal(err)
		}
		if got := runtimesSaved(t); got != want {
			t.Errorf("%v saved %q", pick, got)
		}
	}
}

func TestPodmanIsLeftOutOnlyWhenNothingNeedsIt(t *testing.T) {
	freshMac(t)
	if !picks("native", "apple").skipsPodman() {
		t.Error("Apple containers still set up Podman")
	}
	for _, c := range []installChoices{picks("native", "podman"), picks("container", "podman"), {}} {
		if c.skipsPodman() {
			t.Errorf("%v has no engine", c.Answers)
		}
	}

	// An update of a Mac on Apple containers asks nothing and needs nothing.
	servicesOnAppleFn, machineParkedFn = func() bool { return true }, func() bool { return true }
	if !(installChoices{}).skipsPodman() {
		t.Error("an update brings Podman in")
	}
	machineParkedFn = func() bool { return false }
	if (installChoices{}).skipsPodman() {
		t.Error("a container site lost its machine")
	}
}

// Sites kept from an earlier install have to be moved, once Podman is there.
func TestKeptSitesMoveAfterTheInstall(t *testing.T) {
	freshMac(t)
	if err := config.AddSite(config.Site{Name: "kept", Path: t.TempDir(), Domains: []string{"kept.test"}}); err != nil {
		t.Fatal(err)
	}
	if c := picks("native", "apple"); c.runtimesFirst() || c.skipsPodman() {
		t.Error("kept sites were left behind")
	}
}

func TestApplePickAsksForNoPodman(t *testing.T) {
	f := freshFacts()
	f.mac, f.appleReady = true, true
	f.packages = func(bool) []neededPackage { return []neededPackage{enginePkg} }
	for containers, want := range map[string]string{"apple": "", "podman": "install"} {
		a := answersFor(f, installui.Answers{askPHP: "native", askContainers: containers})
		if a[askContainers] != containers || a[askPackages] != want {
			t.Errorf("%s: %v", containers, a)
		}
	}
}

func TestPodmanComesInWhenSomethingNeedsIt(t *testing.T) {
	got := fakePackages(t, true, enginePkg, extraPkg)
	if err := ensureRequiredPackages(); err != nil || strings.Join(*got, " ") != "engine" {
		t.Errorf("%v %v", *got, err)
	}
	fakePackages(t, false, enginePkg)
	if err := ensureRequiredPackages(); err == nil || !strings.Contains(err.Error(), "get engine") {
		t.Errorf("%v", err)
	}
	got = fakePackages(t, false)
	if err := ensureRequiredPackages(); err != nil || len(*got) != 0 {
		t.Errorf("%v %v", *got, err)
	}
}

func TestPodmanIsNotReportedMissingOnApple(t *testing.T) {
	freshMac(t)
	fakePackages(t, true, enginePkg)
	if err := checkPackages(); err == nil {
		t.Error("a Mac on Podman passed without it")
	}
	servicesOnAppleFn, machineParkedFn = func() bool { return true }, func() bool { return true }
	if err := checkPackages(); err != nil {
		t.Error(err)
	}
	if status, _, _ := podmanMissingFinding(true); status != "info" {
		t.Errorf("doctor says %s", status)
	}
	if status, _, hint := podmanMissingFinding(false); status != "fail" || hint == "" {
		t.Errorf("doctor says %s, %q", status, hint)
	}
}

// A rerun on a Mac whose saved runtime lost what runs it asks again, with the
// saved answers picked, so enter keeps them.
func TestARerunAsksAgainWhenItsRuntimeIsGone(t *testing.T) {
	f := freshFacts()
	f.first = false
	if a := answersFor(f, nil); a[askPHP] != "" || a[askContainers] != "" {
		t.Errorf("a rerun with everything there asked about runtimes: %v", a)
	}
	f.reask, f.appleReady, f.savedPHP, f.savedContainers = true, true, config.PHPRuntimeNative, config.ContainerRuntimeApple
	if a := answersFor(f, nil); a[askPHP] != "native" || a[askContainers] != "apple" {
		t.Errorf("the saved runtimes are not picked: %v", a)
	}
}

func TestARuntimeIsGoneWhenWhatRunsItIs(t *testing.T) {
	prev := appleInstalledFn
	t.Cleanup(func() { appleInstalledFn = prev })
	appleInstalledFn = func() bool { return false }
	if !runtimeGone(config.ContainerRuntimeApple) {
		t.Error("Apple containers without container count as there")
	}
	appleInstalledFn = func() bool { return true }
	if runtimeGone(config.ContainerRuntimeApple) {
		t.Error("Apple containers with container count as gone")
	}
}

// Kept sites on Apple containers need no Podman when the rerun keeps them there.
func TestARerunKeepingAppleNeedsNoPodman(t *testing.T) {
	freshMac(t)
	if err := config.AddSite(config.Site{Name: "kept", Path: t.TempDir(), Domains: []string{"kept.test"}}); err != nil {
		t.Fatal(err)
	}
	if err := config.UpdateGlobal(func(c *config.GlobalConfig) { c.Container.Runtime = config.ContainerRuntimeApple }); err != nil {
		t.Fatal(err)
	}
	if !picks("native", "apple").skipsPodman() {
		t.Error("keeping Apple containers brought Podman in")
	}
	if picks("native", "podman").skipsPodman() {
		t.Error("moving to Podman went on without it")
	}
}

// Keeping the runtimes on a rerun moves nothing, and brings back what runs them.
func TestARerunKeepingTheRuntimesOnlyRestoresThem(t *testing.T) {
	calls := freshMac(t)
	if err := config.UpdateGlobal(func(c *config.GlobalConfig) { c.Container.Runtime = config.ContainerRuntimeApple }); err != nil {
		t.Fatal(err)
	}
	prevPHP, prevCur := installPHPRuntimeFn, currentPHPRuntimeFn
	t.Cleanup(func() { installPHPRuntimeFn, currentPHPRuntimeFn = prevPHP, prevCur })
	installPHPRuntimeFn = func(mode string) error { *calls = append(*calls, "php:"+mode); return nil }
	currentPHPRuntimeFn = func() (string, error) { return config.PHPRuntimeNative, nil }
	picks("native", "apple").applyRuntimes()
	if got := strings.Join(*calls, " "); got != "apple" {
		t.Errorf("did %q, want only apple", got)
	}
}

// Kept on Apple without its runtime, a rerun brings the runtime back before the
// vhosts and services that use it, and only then.
func TestARerunRestoresAppleBeforeAnythingUsesIt(t *testing.T) {
	calls := freshMac(t)
	if err := config.UpdateGlobal(func(c *config.GlobalConfig) { c.Container.Runtime = config.ContainerRuntimeApple }); err != nil {
		t.Fatal(err)
	}
	prev := appleInstalledFn
	t.Cleanup(func() { appleInstalledFn = prev })
	appleInstalledFn = func() bool { return true }
	picks("native", "apple").settleContainers()
	installChoices{}.settleContainers()
	if len(*calls) != 0 {
		t.Errorf("did %v with nothing to restore", *calls)
	}
	appleInstalledFn = func() bool { return false }
	picks("native", "apple").settleContainers()
	if got := strings.Join(*calls, " "); got != "apple" {
		t.Errorf("did %q, want apple", got)
	}
}

// Asked again, a rerun that leaves Apple has to take the services along before
// anything starts, and PHP can only go into containers after that.
func TestARerunLeavingAppleMovesServicesThenPHP(t *testing.T) {
	for _, c := range []struct{ php, want string }{
		{"native", "podman"},
		{"container", "podman php:container"},
	} {
		calls := freshMac(t)
		if err := config.UpdateGlobal(func(c *config.GlobalConfig) { c.Container.Runtime = config.ContainerRuntimeApple }); err != nil {
			t.Fatal(err)
		}
		prevPHP, prevCur := installPHPRuntimeFn, currentPHPRuntimeFn
		t.Cleanup(func() { installPHPRuntimeFn, currentPHPRuntimeFn = prevPHP, prevCur })
		installPHPRuntimeFn = func(mode string) error { *calls = append(*calls, "php:"+mode); return nil }
		currentPHPRuntimeFn = func() (string, error) { return config.PHPRuntimeNative, nil }
		again := picks(c.php, "podman")
		again.settleContainers()
		again.applyRuntimes()
		if got := strings.Join(*calls, " "); got != c.want {
			t.Errorf("PHP %s: did %q, want %q", c.php, got, c.want)
		}
	}
}
