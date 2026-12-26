package cli

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/geodro/lerd/internal/config"
	"github.com/geodro/lerd/internal/dns"
	"github.com/geodro/lerd/internal/feedback"
	"github.com/geodro/lerd/internal/podman"
	"github.com/geodro/lerd/internal/serviceops"
	"github.com/geodro/lerd/internal/services"
	"github.com/geodro/lerd/internal/webserver"
)

// NewContainerRuntimeCmd returns the `lerd container:runtime` command.
func NewContainerRuntimeCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "container:runtime [podman|apple]",
		Short: "Show or set what runs service containers (macOS only)",
		Long: `Show or set what runs lerd's service containers (mysql, redis, mailpit...).

  podman  every service shares one Podman Machine VM. Default.

  apple   Apple's container runtime runs each service in its own small VM,
          so a service that sleeps hands its memory back to macOS.
          Needs Apple silicon and the native PHP runtime; lerd installs
          Apple's runtime with Homebrew when it is missing.

Services keep their data, config and ports, and the ones running are restarted
on the new runtime. No argument prints the current value.`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			cfg, err := config.LoadGlobal()
			if err != nil {
				return err
			}
			if len(args) == 0 {
				fmt.Printf("Container runtime: %s\n", cfg.ContainerRuntimeMode())
				return nil
			}
			prev := cfg.ContainerRuntimeMode()
			feedback.Begin()
			if prev == args[0] {
				feedback.Line("Container runtime already " + prev)
				return nil
			}
			if err := ApplyContainerRuntime(args[0]); err != nil {
				return err
			}
			feedback.Done("Container runtime set to " + feedback.Val(args[0]) + " (was " + prev + ")")
			return nil
		},
	}
}

// ApplyContainerRuntime moves every lerd service to the given runtime. Exported
// so the dashboard and the CLI drive one path.
func ApplyContainerRuntime(mode string) error {
	if mode != config.ContainerRuntimePodman && mode != config.ContainerRuntimeApple {
		return fmt.Errorf("unknown container runtime %q: use podman or apple", mode)
	}
	cfg, err := config.LoadGlobal()
	if err != nil {
		return err
	}
	prev := cfg.ContainerRuntimeMode()
	// Already on Apple, but its runtime may have been uninstalled since.
	if prev == mode && (mode != config.ContainerRuntimeApple || appleInstalledFn()) {
		return nil
	}
	if mode == config.ContainerRuntimeApple {
		if err := appleRuntimeReadyFn(cfg); err != nil {
			return err
		}
	}
	if prev == mode {
		return nil
	}
	// The Podman Machine may have been removed while services were on Apple.
	if mode == config.ContainerRuntimePodman {
		if err := ensureMachineFn(); err != nil {
			return err
		}
	}
	plan := planRuntimeSwitch()
	for _, unit := range plan.running {
		_ = stopUnitFn(unit)
	}
	err = moveServicesFn(mode, plan)
	if err == nil {
		if mode == config.ContainerRuntimeApple && len(liveMachineNeedsFn()) == 0 {
			parkMachineFn()
		}
		return nil
	}
	// What already started on the new runtime holds its ports: left running, the
	// units rewritten for the old runtime could no longer stop it, and a service
	// whose port is held would be moved to another one.
	for _, unit := range plan.running {
		_ = stopUnitFn(unit)
	}
	if back := moveServicesFn(prev, plan); back != nil {
		return fmt.Errorf("%w; moving services back to %s also failed: %v", err, prev, back)
	}
	return fmt.Errorf("%w; services stay on %s", err, prev)
}

// The switch's seams, so a test can drive it without a real runtime.
var (
	appleRuntimeReadyFn     = appleRuntimeReady
	moveServicesFn          = moveServices
	serviceActiveFn         = func(unit string) bool { s, _ := podman.UnitStatus(unit); return s == "active" }
	regenerateServiceUnitFn = regenerateServiceUnit
	liveMachineNeedsFn      = liveMachineNeeds
	parkMachineFn           = parkMachine
	appleRuntimeStatusFn    = func() error { return podman.AppleCmd("system", "status").Run() }
	appleForwardingFn       = func() bool {
		out, err := exec.Command("sysctl", "-n", "net.inet.ip.forwarding").Output()
		return err != nil || strings.TrimSpace(string(out)) != "0"
	}
	appleInstalledFn        = func() bool { _, err := exec.LookPath(podman.AppleBin()); return err == nil }
	installAppleRuntimeFn   = installAppleRuntime
	ensureMachineFn         = ensurePodmanForSwitch
	stopUnitFn              = podman.StopUnit
	listServicesFn          = podman.ListManagedServiceNames
	nginxOnHostFn           = config.NginxOnHost
	moveFrankenPHPSiteFn    = moveFrankenPHPSite
	collectRunningWorkersFn = collectRunningWorkers
	stopWorkersFn           = stopWorkersByName
)

// installAppleRuntime installs Apple's container CLI and its runtime through
// Homebrew, the way lerd installs nginx for the host.
func installAppleRuntime() error {
	brew, ok := hostNginxLookFn("brew")
	if !ok {
		return errors.New("Apple's container runtime is not installed, and Homebrew is not there to install it: install Homebrew from https://brew.sh, then switch again")
	}
	step := feedback.Start("installing Apple's container runtime with Homebrew")
	var out bytes.Buffer
	if err := brewInstallFn(brew, "container", &out); err != nil {
		step.Fail(err)
		return fmt.Errorf("brew install container: %v: %s", err, strings.TrimSpace(out.String()))
	}
	rememberPackages([]neededPackage{{name: "container"}})
	step.OK("")
	return nil
}

func regenerateServiceUnit(name string) error {
	if config.IsDefaultPreset(name) {
		return serviceops.EnsureDefaultPresetQuadlet(name)
	}
	svc, err := config.LoadCustomService(name)
	if err != nil {
		return err
	}
	return serviceops.EnsureCustomServiceQuadlet(svc)
}

// runtimeSwitch is what a switch moves: every service and site listener, and
// the units of them that were running, to start again on the new runtime.
type runtimeSwitch struct {
	services  []string
	listeners []config.Site
	running   []string
	// franken are the FrankenPHP sites, each with the workers it had running.
	franken []frankenSwitch
}

type frankenSwitch struct {
	site    config.Site
	workers []string
}

func planRuntimeSwitch() runtimeSwitch {
	plan := runtimeSwitch{services: listServicesFn()}
	for _, name := range plan.services {
		if serviceActiveFn("lerd-" + name) {
			plan.running = append(plan.running, "lerd-"+name)
		}
	}
	reg, err := config.LoadSites()
	if err != nil {
		return plan
	}
	for _, s := range reg.Sites {
		if s.IsFrankenPHP() {
			plan.franken = append(plan.franken, frankenSwitch{site: s, workers: runningWorkers(s)})
			if unit := podman.FrankenPHPContainerName(s.Name); serviceActiveFn(unit) {
				plan.running = append(plan.running, unit)
			}
		}
		unit := "lerd-stripe-" + s.Name
		if !slices.Contains(services.Mgr.ListServiceUnits(unit), unit) {
			continue
		}
		plan.listeners = append(plan.listeners, s)
		if serviceActiveFn(unit) {
			plan.running = append(plan.running, unit)
		}
	}
	return plan
}

// moveServices records the runtime, rewrites every unit for it, then starts the
// units that were running, waiting for each service to be ready.
func moveServices(mode string, plan runtimeSwitch) error {
	cfg, err := config.LoadGlobal()
	if err != nil {
		return err
	}
	cfg.Container.Runtime = mode
	if err := config.SaveGlobal(cfg); err != nil {
		return err
	}
	// Each unit is rendered again from its definition, not copied from its old
	// quadlet, so a preset fix the new runtime relies on reaches it.
	for _, name := range plan.services {
		if err := regenerateServiceUnitFn(name); err != nil {
			return fmt.Errorf("writing %s for %s: %w", name, mode, err)
		}
	}
	for _, s := range plan.listeners {
		restoreStripeWorker(s)
	}
	for _, f := range plan.franken {
		if err := moveFrankenPHPSiteFn(f.site); err != nil {
			return fmt.Errorf("moving %s to %s: %w", f.site.Name, mode, err)
		}
	}
	for _, unit := range plan.running {
		feedback.Line("Starting " + strings.TrimPrefix(unit, "lerd-") + " on " + mode)
		if err := podman.StartUnit(unit); err != nil {
			return err
		}
		if name := strings.TrimPrefix(unit, "lerd-"); slices.Contains(plan.services, name) {
			if err := podman.WaitReady(name, 3*time.Minute); err != nil {
				return err
			}
		}
	}
	// Dashboards that discover their engines read the hosts only once those are up.
	serviceops.RefreshDiscoverFamilyConsumers()
	// Restarting a worker rewrites its script for the runtime its container is on.
	for _, f := range plan.franken {
		if len(f.workers) > 0 {
			resumeSiteWorkers(&f.site, f.workers, f.site.PHPVersion)
		}
	}
	return nil
}

// runningWorkers stops a FrankenPHP site's running workers for the switch and
// returns them, since their scripts exec into the container on one runtime.
func runningWorkers(s config.Site) []string {
	// The Stripe listener moves with the listeners, not with the site's workers.
	running := slices.DeleteFunc(collectRunningWorkersFn(&s), func(w string) bool { return w == "stripe" })
	stopWorkersFn(&s, running)
	return running
}

// moveFrankenPHPSite builds the site's image in the runtime now chosen and
// rewrites its unit for it.
func moveFrankenPHPSite(s config.Site) error {
	if err := podman.BuildFrankenPHPImage(s.PHPVersion, false, os.Stdout); err != nil {
		return err
	}
	entrypoint, env := s.FrankenPHPQuadletSpec()
	return writeFrankenPHPQuadlet(s.Name, s.Path, s.PHPVersion, entrypoint, env)
}

// appleRuntimeReady refuses the switch with the next step to take, and starts
// Apple's runtime when it is installed but not running.
func appleRuntimeReady(cfg *config.GlobalConfig) error {
	// Native PHP is macOS only, so the check below also rules out Linux.
	if runtime.GOARCH != "arm64" {
		return errors.New("Apple containers need Apple silicon")
	}
	if cfg.PHPRuntimeMode() != config.PHPRuntimeNative {
		return errors.New("Apple containers need the native PHP runtime: run `lerd php:runtime native` first")
	}
	// Apple's containers have no network for container nginx to reach them over.
	if !nginxOnHostFn() {
		return fmt.Errorf("Apple containers need nginx on the host, and it stays in its container: %s", webserver.HeldInContainer())
	}
	if sites := containerServedSites(cfg); len(sites) > 0 {
		return fmt.Errorf("these sites run in containers that reach services over Podman's network, which Apple's runtime does not have: %s", strings.Join(sites, ", "))
	}
	if !appleInstalledFn() {
		if err := installAppleRuntimeFn(); err != nil {
			return err
		}
	}
	if appleRuntimeStatusFn() == nil {
		return nil
	}
	if out, err := podman.AppleCmd("system", "start", "--enable-kernel-install").CombinedOutput(); err != nil {
		return fmt.Errorf("starting Apple's container runtime: %v: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

// containerServedSites names the sites still served by a container of their
// own that cannot move to Apple yet: custom FPM and custom containers.
func containerServedSites(cfg *config.GlobalConfig) []string {
	reg, err := config.LoadSites()
	if err != nil {
		return nil
	}
	var names []string
	for _, s := range reg.Sites {
		// FrankenPHP moves with the services: host nginx reaches its loopback port.
		if !s.ServedNatively(cfg.PHPRuntimeMode()) && !s.IsHostProxy() && !s.IsFrankenPHP() {
			names = append(names, s.Name)
		}
	}
	return names
}

// ensurePodmanForSwitch brings up what podman's containers need before any is
// started: the machine, created again if it was removed, and the lerd network,
// which a machine parked or recreated on Apple's watch may lack.
func ensurePodmanForSwitch() error {
	if err := ensurePodmanMachineRunning(); err != nil {
		return err
	}
	return podman.EnsureNetwork("lerd", dns.ReadContainerDNS())
}

// appleNetworkFinding is doctor's warning when macOS stops forwarding, seen
// after a network change: Apple's containers reached the Mac but nothing past it.
func appleNetworkFinding(forwarding bool) string {
	if forwarding {
		return ""
	}
	return "macOS is not forwarding traffic, so containers may not reach the internet: run container system stop && container system start"
}
