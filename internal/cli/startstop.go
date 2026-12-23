package cli

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/geodro/lerd/internal/config"
	"github.com/geodro/lerd/internal/dns"
	"github.com/geodro/lerd/internal/feedback"
	gitpkg "github.com/geodro/lerd/internal/git"
	"github.com/geodro/lerd/internal/imagepull"
	"github.com/geodro/lerd/internal/lifecycle"
	phpPkg "github.com/geodro/lerd/internal/php"
	"github.com/geodro/lerd/internal/plugins"
	"github.com/geodro/lerd/internal/podman"
	"github.com/geodro/lerd/internal/portforward"
	"github.com/geodro/lerd/internal/serviceops"
	"github.com/geodro/lerd/internal/services"
	"github.com/geodro/lerd/internal/shims"
	lerdSystemd "github.com/geodro/lerd/internal/systemd"
	"github.com/geodro/lerd/internal/webserver"
	"github.com/spf13/cobra"
	"golang.org/x/term"
)

// quadletImage reads the Image= value from an installed quadlet file.
// Returns "" if the file cannot be read or has no Image= line.
func quadletImage(unit string) string {
	path := filepath.Join(config.QuadletDir(), unit+".container")
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(string(data), "\n") {
		if after, ok := strings.CutPrefix(line, "Image="); ok {
			return strings.TrimSpace(after)
		}
	}
	return ""
}

// imageWork pairs the job that produces an image with the disclosure of what
// that job downloads, so a new case can never add a silent download.
type imageWork struct {
	job  BuildJob
	item imagepull.Item
}

// ensureImages checks all images required by units that are about to start,
// discloses everything it is about to download, and then builds or pulls any
// that are missing using the parallel spinner UI. It returns the units whose
// image is still missing afterwards.
func ensureImages() []string {
	work := pendingImageWork()
	if len(work) == 0 {
		return nil
	}
	plan := make(imagepull.Plan, len(work))
	jobs := make([]BuildJob, len(work))
	for i, w := range work {
		plan[i], jobs[i] = w.item, w.job
	}
	plan.Fill().Report(os.Stdout)
	if imagepull.DryRun() {
		return nil
	}
	if RunParallel(jobs) == nil {
		return nil
	}
	return unitsMissingImage(imageUnits(), func(image string) bool {
		return podman.RunSilent("image", "exists", image) == nil
	})
}

// imageUnits lists the units whose image a start has to have in podman's store.
// A unit on Apple's runtime is left out: `container run` pulls its own image.
func imageUnits() []string {
	units := append(lifecycle.CoreUnits(), lifecycle.InstalledServiceUnits()...)
	units = append(units, lifecycle.InstalledCustomContainerUnits()...)
	return slices.DeleteFunc(units, podman.AppleUnitFn)
}

// unitImage returns the image unit runs, or "" when it names none.
func unitImage(unit string) string {
	image := quadletImage(unit)
	// On macOS there are no quadlet files, so quadletImage returns "".
	// Derive the image name from the unit name for PHP-FPM units so that
	// images are rebuilt after a VM reset without requiring manual intervention.
	if image == "" && strings.HasPrefix(unit, "lerd-php") && strings.HasSuffix(unit, "-fpm") {
		short := strings.TrimSuffix(strings.TrimPrefix(unit, "lerd-php"), "-fpm")
		image = "lerd-php" + short + "-fpm:local"
	}
	return image
}

// unitsMissingImage returns the units whose image exists does not find.
func unitsMissingImage(units []string, exists func(string) bool) []string {
	var missing []string
	for _, unit := range units {
		if image := unitImage(unit); image != "" && !exists(image) {
			missing = append(missing, unit)
		}
	}
	return missing
}

// pendingImageWork lists every image a start would have to build or pull
// because it is not in the local store.
func pendingImageWork() []imageWork {
	var work []imageWork
	seen := map[string]bool{}

	for _, unit := range imageUnits() {
		image := unitImage(unit)
		if image == "" || seen[image] {
			continue
		}
		seen[image] = true

		if podman.RunSilent("image", "exists", image) == nil {
			continue // already present
		}

		img := image
		reason := "missing, needed by " + strings.TrimPrefix(unit, "lerd-")
		switch {
		case strings.HasPrefix(img, "lerd-php") && strings.HasSuffix(img, "-fpm:local"):
			// Extract version from image name, e.g. lerd-php84-fpm:local → 8.4
			short := strings.TrimSuffix(strings.TrimPrefix(img, "lerd-php"), "-fpm:local")
			ver := short[:1] + "." + short[1:]
			v := ver
			work = append(work, imageWork{
				job: BuildJob{
					Label: "PHP " + v,
					Run: func(w io.Writer) error {
						_, err := podman.BuildFPMImageTo(v, false, w)
						return err
					},
				},
				item: imagepull.Build("PHP "+v+" image", podman.PHPBaseImageRef(v), reason),
			})

		case strings.HasPrefix(img, "localhost/lerd-frankenphp") && strings.HasSuffix(img, ":local"):
			// Build the derived FrankenPHP image, e.g.
			// localhost/lerd-frankenphp84:local → 8.4
			short := strings.TrimSuffix(strings.TrimPrefix(img, "localhost/lerd-frankenphp"), ":local")
			if len(short) < 2 {
				continue // malformed tag with no version digits; skip rather than panic
			}
			v := short[:1] + "." + short[1:]
			work = append(work, imageWork{
				job: BuildJob{
					Label: "FrankenPHP " + v,
					Run:   func(w io.Writer) error { return podman.BuildFrankenPHPImage(v, false, w) },
				},
				item: imagepull.Build("FrankenPHP "+v+" image", podman.FrankenPHPBaseImage(v), reason),
			})

		case strings.HasPrefix(img, "lerd-custom-") && strings.HasSuffix(img, ":local"):
			// Rebuild custom container from the site's Containerfile.
			siteName := strings.TrimSuffix(strings.TrimPrefix(img, "lerd-custom-"), ":local")
			sn := siteName
			work = append(work, imageWork{
				job: BuildJob{
					Label: "Custom: " + sn,
					Run: func(w io.Writer) error {
						site, err := config.FindSite(sn)
						if err != nil {
							return err
						}
						proj, err := config.LoadProjectConfig(site.Path)
						if err != nil {
							return err
						}
						return podman.BuildCustomImageTo(sn, site.Path, proj.Container, w)
					},
				},
				// The site's own Containerfile decides what this downloads, so
				// there is no single base image to size up.
				item: imagepull.Build("Custom container: "+sn, "", reason),
			})

		default:
			label := podman.PlatformImage(img)
			work = append(work, imageWork{
				job: BuildJob{
					Label: "Pulling " + label,
					Run: func(w io.Writer) error {
						return podman.PullImageTo(label, w)
					},
				},
				item: imagepull.Pull(label, reason),
			})
		}
	}

	return work
}

// prepareImages makes sure every image is there and then brings the custom
// containers' quadlets up to date, since what an image carries decides what its
// container mounts. It returns the units left without an image and those changed.
func prepareImages() (noImage, changed []string) {
	noImage = ensureImages()
	reg, err := config.LoadSites()
	if err != nil {
		return noImage, nil
	}
	for _, s := range reg.Sites {
		unit := podman.CustomContainerName(s.Name)
		if s.IsCustomContainer() && services.Mgr.ContainerUnitInstalled(unit) && refreshUnpausedQuadlet(s.Name, false) {
			changed = append(changed, unit)
		}
	}
	return noImage, changed
}

// refreshUnpausedQuadlet is refreshCustomQuadlet for a site that is not paused,
// whose container it would put back on the boot target. A pause or unpause under
// way is waited for, or with wait=false left to write the quadlet itself.
func refreshUnpausedQuadlet(name string, wait bool) bool {
	unlock, ok := lockSitePause(name, wait)
	if !ok && !wait {
		return false
	}
	defer unlock()
	site, err := config.FindSite(name)
	return err == nil && !site.Paused && refreshCustomQuadlet(*site)
}

// refreshCustomQuadlet writes a custom container's quadlet again ahead of a
// start, which fails on a composer home deleted since, and reports a change. An
// unlinked site stays gone, and so does a project folder, which macOS would create.
func refreshCustomQuadlet(site config.Site) bool {
	if _, err := os.Stat(site.Path); err != nil || site.Ignored {
		return false
	}
	changed, err := podman.WriteCustomContainerQuadlet(site.Name, site.Path, site.ContainerPort)
	if err != nil {
		feedback.Warn("updating the quadlet for %s: %v", site.Name, err)
	}
	if changed {
		_ = podman.DaemonReloadFn()
	}
	return changed
}

// NewStartCmd returns the start command.
func NewStartCmd() *cobra.Command {
	var dryRun bool
	cmd := &cobra.Command{
		Use:   "start",
		Short: "Start Lerd (DNS, nginx, PHP-FPM, and installed services)",
		RunE: func(*cobra.Command, []string) error {
			if dryRun {
				imagepull.SetDryRun(true)
				ReportPendingDownloads(os.Stdout)
				return nil
			}
			return startLerd(nil, nil)
		},
	}
	cmd.Flags().BoolVar(&dryRun, "dry-run", false,
		"Report the images a start would pull or rebuild, with their sizes, and exit")
	return cmd
}

// ReportPendingDownloads discloses everything a start would download without
// downloading or starting anything.
func ReportPendingDownloads(w io.Writer) {
	work := pendingImageWork()
	if len(work) == 0 {
		feedback.LineOn(w, "Nothing to download: every image lerd needs is already in the local store.")
		return
	}
	plan := make(imagepull.Plan, len(work))
	for i, it := range work {
		plan[i] = it.item
	}
	plan.Fill().Report(w)
}

// NewStopCmd returns the stop command.
func NewStopCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "stop",
		Short: "Stop Lerd containers (DNS, nginx, PHP-FPM, and running services)",
		RunE:  runStop,
	}
}

// NewQuitCmd returns the quit command.
func NewQuitCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "quit",
		Short: "Stop all Lerd processes and containers (including UI, watcher, and tray)",
		RunE:  runQuit,
	}
}

// ensureDefaultPHPInstalled builds the FPM image and writes the unit file for
// the configured default PHP version if it has never been installed. This
// handles the case where the user sets a new default (e.g. 8.5) before running
// `lerd php install`, so `lerd start` transparently installs it.
func ensureDefaultPHPInstalled() {
	cfg, err := config.LoadGlobal()
	if err != nil || cfg == nil || cfg.PHP.DefaultVersion == "" {
		return
	}
	// Under native there is no image to build; startNativeRuntime fetches the default.
	if !lifecycle.FPMContainersWanted() {
		return
	}
	defaultVer := cfg.PHP.DefaultVersion
	installed, _ := phpPkg.ListInstalled()
	for _, v := range installed {
		if v == defaultVer {
			return // already installed
		}
	}
	fmt.Printf("  --> Installing PHP %s (configured default, not yet installed) ...\n", defaultVer)
	if err := podman.BuildFPMImage(defaultVer, false); err != nil {
		fmt.Printf("  WARN: build PHP %s image: %v\n", defaultVer, err)
		return
	}
	if err := podman.WriteFPMQuadlet(defaultVer); err != nil {
		fmt.Printf("  WARN: write PHP %s unit: %v\n", defaultVer, err)
	}
}

// PortCheck pairs a host port with a human-readable label and container name.
type PortCheck struct {
	Port      string // host port number
	Label     string // e.g. "nginx HTTP", "mysql"
	Container string // lerd container name
}

// builtinExtraPorts lists secondary host ports for built-in services that are
// hardcoded in the quadlet files but not reflected in config.ServiceConfig.Port.
var builtinExtraPorts = map[string][]string{
	"rustfs":  {"9001"},
	"mailpit": {"8025"},
}

// hostPort extracts the host port from a port mapping string ("host:container").
// If no colon is present the whole string is returned.
func hostPort(mapping string) string {
	if i := strings.Index(mapping, ":"); i >= 0 {
		return mapping[:i]
	}
	return mapping
}

// CollectPortChecks builds the list of ports to verify for the given units.
func CollectPortChecks(units []string) []PortCheck {
	unitSet := make(map[string]bool, len(units))
	for _, u := range units {
		unitSet[u] = true
	}

	var checks []PortCheck

	// Nginx ports (configurable).
	if unitSet[podman.WebServerUnit] {
		httpPort, httpsPort := config.NginxPorts()
		checks = append(checks,
			PortCheck{strconv.Itoa(httpPort), "nginx HTTP", podman.WebServerUnit},
			PortCheck{strconv.Itoa(httpsPort), "nginx HTTPS", podman.WebServerUnit},
		)
	}

	// DNS port.
	if unitSet["lerd-dns"] {
		checks = append(checks, PortCheck{"5300", "dns", "lerd-dns"})
	}

	// Built-in services.
	cfg, _ := config.LoadGlobal()
	for _, svc := range knownServices() {
		if !unitSet["lerd-"+svc] {
			continue
		}
		container := "lerd-" + svc
		if cfg != nil {
			if sc, ok := cfg.Services[svc]; ok {
				// A PublishedPort override moves the primary published port, so
				// check the real bound port rather than the preset default.
				port := sc.Port
				if sc.PublishedPort > 0 {
					port = sc.PublishedPort
				}
				if port > 0 {
					checks = append(checks, PortCheck{strconv.Itoa(port), svc, container})
				}
				for _, ep := range sc.ExtraPorts {
					checks = append(checks, PortCheck{hostPort(ep), svc, container})
				}
			}
		}
		for _, ep := range builtinExtraPorts[svc] {
			checks = append(checks, PortCheck{ep, svc, container})
		}
	}

	// Custom services.
	customs, _ := config.ListCustomServices()
	for _, svc := range customs {
		if !unitSet["lerd-"+svc.Name] {
			continue
		}
		container := "lerd-" + svc.Name
		for _, p := range svc.Ports {
			checks = append(checks, PortCheck{hostPort(p), svc.Name, container})
		}
	}

	return checks
}

// checkPortConflicts warns about ports already in use by non-lerd processes.
func checkPortConflicts(units []string) {
	checks := CollectPortChecks(units)
	if len(checks) == 0 {
		return
	}

	ss := PortListOutput()
	if ss == "" {
		return
	}

	var conflicts []string
	for _, c := range checks {
		if isPortConflict(c, ss, podmanContainerRunning, lerdDNSAnswering) {
			conflicts = append(conflicts,
				fmt.Sprintf("  WARN: port %s (%s) already in use, may fail to start (check: %s)", c.Port, c.Label, FindListenerCmd(c.Port)))
		}
	}
	if other := OtherUserLerd(); other != "" {
		conflicts = append(conflicts, "  WARN: "+otherUserLerdNote(other))
	}
	if len(conflicts) > 0 {
		fmt.Println("Port conflicts detected:")
		for _, msg := range conflicts {
			fmt.Println(msg)
		}
		fmt.Println()
	}
}

// isPortConflict reports whether a port check is a genuine clash with a foreign
// process. A lerd service that already owns its port is never a conflict, in
// three ways: a running container owns it directly; lerd-dns owns it when its
// own dnsmasq is already answering; and on macOS the podman machine's gvproxy
// owns any published port by forwarding it into the VM.
//
// The dnsmasq case matters because on macOS lerd-dns runs as a launchd-managed
// dnsmasq process, not a podman container, so containerRunning is always false
// for it; without the dnsAnswering guard the still-listening dnsmasq from the
// previous session looks like a foreign conflict and mis-fires the "port 5300
// already in use" warning on every `lerd start`. The gvproxy case matters
// because lerd's service containers never bind host ports directly on macOS
// (no -p in their plists); host reachability comes from gvproxy forwarding into
// the VM, so a gvproxy-held service port is lerd's own forward from a prior
// session, not a foreign process. The func seams keep this pure and unit-testable.
func isPortConflict(c PortCheck, portList string, containerRunning func(string) bool, dnsAnswering func() bool) bool {
	if containerRunning(c.Container) {
		return false
	}
	if c.Container == "lerd-dns" && dnsAnswering() {
		return false
	}
	if !PortInUseIn(c.Port, portList) {
		return false
	}
	return !portOwnedByMachineProxy(c.Port, portList)
}

// portOwnedByMachineProxy reports whether port is held by gvproxy or by a
// `lerd port-forward` job with a plist for it (lsof also names the dashboard
// `lerd`). Linux has neither, so it never matches.
func portOwnedByMachineProxy(port, portList string) bool {
	for _, line := range strings.Split(portList, "\n") {
		ours := strings.HasPrefix(line, "gvproxy") || (strings.HasPrefix(line, "lerd ") && portForwardJob(port))
		if ours && strings.Contains(line, ":"+port+" ") {
			return true
		}
	}
	return false
}

// portForwardJob reports whether a launchd port-forward job is installed for port.
func portForwardJob(port string) bool {
	p, err := strconv.Atoi(port)
	if err != nil {
		return false
	}
	_, err = os.Stat(portforward.PlistPath(p))
	return err == nil
}

// podmanContainerRunning adapts podman.ContainerRunning to the bool-only seam
// isPortConflict expects, treating a probe error as "not running".
func podmanContainerRunning(name string) bool {
	running, _ := podman.ContainerRunning(name)
	return running
}

// lerdDNSAnswering reports whether lerd's own dnsmasq is currently answering for
// the configured TLD, which means a listener on the DNS port is lerd-dns itself
// rather than a foreign process.
func lerdDNSAnswering() bool {
	return dns.CheckStatus(dns.ConfiguredTLD()) != dns.StatusDown
}

// StartEvent is one step of the start sequence. The dashboard streams these so
// a start driven from the UI reads like the CLI's spinner instead of a button
// that hangs for a minute with nothing to show for it.
type StartEvent struct {
	// Phase is "step" for a stage of the sequence, "unit" for one unit that has
	// finished starting (Error set if it failed), and "done" at the end.
	Phase string `json:"phase"`
	Step  string `json:"step,omitempty"`
	Unit  string `json:"unit,omitempty"`
	// Total is the number of units the run will start, sent once before the
	// first of them so the dashboard can show progress out of a known total.
	Total int    `json:"total,omitempty"`
	Error string `json:"error,omitempty"`
}

// startLerd is the full start sequence. emit, when set, receives a StartEvent
// per stage and per unit; it is called from the parallel start jobs, so it is
// serialised here rather than in every caller.
//
// skip names units the run must not touch, for a daemon starting lerd from
// inside one of them: starting a unit boots it out of launchd first, which is
// the same SIGTERM a stop is, so lerd-ui asking for its own unit killed the
// start half way and left the dashboard unreachable behind a 502.
func startLerd(emit func(StartEvent), skip []string) error {
	release, err := podman.LockLifecycle()
	if err != nil {
		return fmt.Errorf("lifecycle lock: %w", err)
	}
	defer release()
	// Both under the lock, so a user switch released in flight is seen: the
	// screen is checked after it, and the start it owed is settled after it.
	if cfg, _ := config.LoadGlobal(); cfg != nil {
		if err := seatRefusesStart(cfg.MultiUser, lerdSystemd.SeatForeground()); err != nil {
			return err
		}
	}
	_ = config.ClearSeatReleased()

	var emitMu sync.Mutex
	report := func(e StartEvent) {
		if emit == nil {
			return
		}
		emitMu.Lock()
		defer emitMu.Unlock()
		emit(e)
	}
	report(StartEvent{Phase: "step", Step: "preparing"})
	// Clear the intentional-stop marker up front: we're bringing lerd up, so the
	// worker health watcher should resume reporting real drift once units are back.
	_ = config.ClearStopped()

	// Pre-ensure LastUp lets healMachineRestartIfNeeded distinguish an
	// external podman-machine restart (which orphans gvproxy port forwards)
	// from a stop+start the ensure itself performs. No-op on Linux.
	preEnsureLastUp := currentMachineLastUp()
	// With auto-stop on and nothing to run in it, the VM is left down and the
	// steps below that talk to it are skipped; a container start boots it.
	parked := machineStoppedByChoice()
	if parked {
		parkMachine()
		feedback.Note("Podman Machine left stopped, no container service or site is installed and unpaused (lerd machine auto-stop)")
	} else if err := ensurePodmanMachineRunning(); err != nil {
		return err
	}
	migrateExecWorkerPlists()
	healMachineRestartIfNeeded(preEnsureLastUp)

	// Podman orders every rootless quadlet after its network-online wait unit.
	// Where network-online.target never activates (Fedora Silverblue and other
	// atomic images) that unit only ever times out, so each container start,
	// and the boot itself, stalls for 90s. Override it before starting anything.
	if applied, err := lerdSystemd.EnsureNoNetworkWaitStall(); err != nil {
		fmt.Printf("  WARN: skip podman network-online wait: %v\n", err)
	} else if applied {
		fmt.Println("  Skipping podman's network-online wait (this host never reaches that target)")
	}

	// Self-heal a podman upgrade before touching the network or starting
	// containers. A major-version or backend change since the last run
	// reshuffles rootless storage/networking and otherwise surfaces as the
	// cryptic "rootless netns" container start failure (#635). No-op unless
	// drift is detected. The heal force-removes the lerd containers; the start
	// sequence below brings them back up, so the returned list is not needed
	// here.
	containerDNS := dns.ReadContainerDNS()
	_ = healPodmanUpgrade(containerDNS)

	// A boot where the network came up late leaves pasta's namespace without
	// a default route, cutting every container off the internet (#2047).
	if healed, err := podman.HealRoutelessNetns(); err != nil {
		fmt.Printf("  WARN: rebuilding the container network: %v\n", err)
	} else if healed {
		fmt.Println("  Rebuilt the container network, it was set up before the host had a route out")
	}

	// Ensure the lerd bridge network exists. On macOS the network is stored
	// inside the Podman Machine VM; it may be absent after a fresh machine
	// init or if it was pruned. All service containers use --network lerd so
	// this must succeed before any container is started.
	warnLerdNetwork(ensureNetworkUnlessParked(parked, containerDNS))

	// Repair units and shims left pointing at a lerd binary that moved, which
	// is what a package-manager upgrade of lerd itself does to an install.
	if units, shims := healLerdBinaryMove(); len(units)+len(shims) > 0 {
		fmt.Println("  " + repairSummary(units, shims))
	}

	if healArmedTrayUnit() {
		fmt.Println("  Disarmed the lerd-tray unit, which was still set to start at login with the tray switched off")
	}

	// Restore quadlets and worker units that may be missing after an
	// uninstall/reinstall cycle. Reads .lerd.yaml from each active site.
	skip = append(skip, restoreSiteInfrastructure()...)

	// Reconcile custom services against their YAMLs (issue #678): regenerate a
	// missing quadlet, drop an orphan quadlet with no YAML. Data dirs untouched.
	reconcileCustomServices()

	// The restore can write units that run in the VM, so a start that left it
	// down boots it now, before images are prepared and units started.
	if restoredUnitsNeedMachine(parked) {
		parked = false
		if err := ensurePodmanMachineRunning(); err != nil {
			return err
		}
		warnLerdNetwork(podman.EnsureNetwork("lerd", containerDNS))
	}

	// Heal quadlets whose IPv6 publish lines the host can no longer bind. A
	// VPN client that turns IPv6 off host-wide takes ::1 with it, and every
	// unit still carrying a [::1] line dies with exit 126 (#1634).
	if healed, err := podman.HealIPv6Binds(); err != nil {
		fmt.Printf("  WARN: healing IPv6 binds: %v\n", err)
	} else if len(healed) > 0 {
		fmt.Printf("  Rewrote %d unit(s) to match the host's IPv6 support\n", len(healed))
		_ = podman.DaemonReloadFn()
		for _, name := range healed {
			if status, _ := services.Mgr.UnitStatus(name); status == "active" || status == "activating" {
				if err := podman.RestartUnit(name); err != nil {
					fmt.Printf("  WARN: restarting %s: %v\n", name, err)
				}
			}
		}
	}

	// If the configured default PHP version has never been installed (no plist /
	// quadlet / container), install it now so CoreUnits can include it.
	ensureDefaultPHPInstalled()

	// Pre-flight port conflict check.
	units := append(lifecycle.CoreUnits(), lifecycle.InstalledServiceUnits()...)
	checkPortConflicts(units)

	// Under the native runtime the FPM containers are deliberately absent from
	// CoreUnits, so the host listeners are what nginx will fastcgi to. Bring
	// them up here or a fresh start leaves every site with nothing serving.
	startNativeRuntime()

	// Build or pull any missing images before starting containers.
	report(StartEvent{Phase: "step", Step: "images"})
	// A unit whose image could not be fetched is not started: its quadlet would
	// only pull again inside systemd and time out minutes later.
	noImage, changed := prepareImages()
	skip = append(skip, noImage...)
	var runningWorkers []string
	if len(changed) > 0 {
		runningWorkers = runningInContainerWorkers()
	}
	for _, unit := range changed {
		// A start leaves a running container on its old mounts.
		if status, _ := services.Mgr.UnitStatus(unit); status == "active" {
			if err := podman.RestartUnit(unit); err != nil {
				fmt.Printf("  WARN: restarting %s: %v\n", unit, err)
			}
		}
	}
	restoreInContainerWorkers(runningWorkers)

	// Rewrite nginx.conf so any config changes in new binary versions take effect.
	if err := webserver.EnsureConfig(); err != nil {
		fmt.Printf("  WARN: nginx config: %v\n", err)
	}
	// The quadlet carries the host ports nginx publishes, so a start has to
	// rewrite it too, and restart the container when it changed: a running
	// nginx keeps the mapping it was created with, so writing the unit alone
	// leaves a moved nginx.http_port unapplied until something else restarts
	// it (#1544).
	if quadletChanged, err := webserver.RewriteUnit(); err != nil {
		fmt.Printf("  WARN: nginx quadlet: %v\n", err)
	} else if quadletChanged {
		_ = podman.DaemonReloadFn()
		if err := podman.RestartUnit(podman.WebServerUnit); err != nil {
			fmt.Printf("  WARN: restarting nginx on the new ports: %v\n", err)
		}
	}
	if err := webserver.EnsureDashboard(); err != nil {
		fmt.Printf("  WARN: lerd vhost: %v\n", err)
	}
	if err := webserver.EnsureProfiler(); err != nil {
		fmt.Printf("  WARN: profiler vhost: %v\n", err)
	}
	// The lerd-nginx quadlet bind-mounts RunDir so the lerd.localhost vhost
	// can reach lerd-ui over a unix socket. The directory must exist before
	// the container starts or podman will create it root-owned.
	if err := os.MkdirAll(config.RunDir(), 0755); err != nil {
		fmt.Printf("  WARN: run dir: %v\n", err)
	}

	// Refresh dnsmasq upstream config from the current system DNS before lerd-dns starts.
	// This ensures the config reflects any DNS changes (new servers added, DHCP change)
	// that occurred since the last run without requiring a full reinstall.
	if err := dns.WriteDnsmasqConfig(config.DnsmasqDir()); err != nil {
		fmt.Printf("  WARN: dns config: %v\n", err)
	}

	// Write the shared hosts file mounted into PHP containers at /etc/hosts.
	if err := writeContainerHostsUnlessParked(parked); err != nil {
		fmt.Printf("  WARN: container hosts file: %v\n", err)
	}

	// Pre-flight: drop bind mounts whose host directory has gone (a branch
	// checkout that removed it, a deleted project). Podman refuses to start a
	// container with a missing bind source, so one such path otherwise takes
	// nginx and every site down with it (#1083).
	for _, r := range podman.RepairMissingMounts() {
		if r.Site != "" {
			fmt.Printf("  WARN: %s no longer exists (site %s), removed from %s\n", r.Path, r.Site, r.Unit)
		} else {
			fmt.Printf("  WARN: %s no longer exists, removed from %s\n", r.Path, r.Unit)
		}
	}

	// A service domain is served by no site, so nothing else rebuilds its vhost
	// or renews its certificate; do it before the repair sweep so a cert that
	// aged out is reissued rather than found missing.
	if err := serviceops.ApplyServiceDomains(); err != nil {
		fmt.Printf("  WARN: %v\n", err)
	}

	// Pre-flight: repair SSL vhosts with missing cert files so nginx can start.
	if repairs := webserver.RepairSites(); len(repairs) > 0 {
		for _, r := range repairs {
			switch r.Reason {
			case "missing-cert":
				fmt.Printf("  WARN: missing TLS certificate for %s — switched to HTTP\n", r.Domain)
			case "orphan-ssl":
				fmt.Printf("  WARN: removed orphan SSL vhost for %s\n", r.Domain)
			}
		}
	}

	// Reload nginx if it is already running so regenerated base vhosts (the
	// dashboard and profiler vhosts) take effect without a full restart.
	if webserver.Running() {
		_ = webserver.Reload()
	}

	// Phase 1: start all infrastructure (containers, FPM, custom containers,
	// UI, watcher) before workers. Workers exec into containers, so they must
	// be up first.
	serviceUnits := append(lifecycle.CoreUnits(), lifecycle.InstalledServiceUnits()...)
	serviceUnits = append(serviceUnits, lifecycle.InstalledCustomContainerUnits()...)
	// On macOS these run under lerd-supervisor, which a start of either brings
	// up; starting the supervisor here would replace it, autostart's parent.
	serviceUnits = append(serviceUnits, "lerd-ui", "lerd-watcher")
	serviceUnits = dropSkipped(serviceUnits, skip)
	serviceUnits = dropIdleSuspendedServiceUnits(serviceUnits)

	// Phase 2: worker units that depend on running containers.
	workerUnits := append(lifecycle.RegisteredQueueUnits(), lifecycle.RegisteredStripeUnits()...)
	workerUnits = append(workerUnits, lifecycle.RegisteredScheduleUnits()...)
	workerUnits = append(workerUnits, lifecycle.RegisteredReverbUnits()...)
	// Also include non-standard framework workers (horizon, vite-dev, etc.)
	// declared in the site registry, so restored unit files get started here
	// rather than waiting for the next session.
	workerUnits = append(workerUnits, lifecycle.RegisteredFrameworkWorkerUnits()...)
	workerUnits = append(workerUnits, lifecycle.RegisteredTimerUnits()...)
	workerUnits = append(workerUnits, lifecycle.RegisteredPluginProcessUnits()...)
	workerUnits = collapseTimerSiblings(dedupeStrings(workerUnits))
	// Don't resurrect workers the idle engine has gracefully suspended. Without
	// this, a boot or a manual start after stop would start a deliberately-asleep
	// worker while the registry still records it suspended, drifting the dashboard
	// (site shown asleep, workers actually running) and making workerheal skip it.
	// Mirrors the worktree autostart filter; real activity wakes it via the engine.
	workerUnits = dropIdleSuspendedUnits(workerUnits)
	workerUnits = dropSkipped(workerUnits, skip)

	feedback.Begin()
	feedback.Line("starting lerd")
	report(StartEvent{Phase: "step", Step: "units", Total: len(serviceUnits) + len(workerUnits)})

	serviceSet := map[string]bool{}
	for _, u := range lifecycle.InstalledServiceUnits() {
		serviceSet[u] = true
	}
	makeJobs := func(us []string) []BuildJob {
		jobs := make([]BuildJob, len(us))
		for i, u := range us {
			unit := u
			label := strings.TrimSuffix(strings.TrimPrefix(unit, "lerd-"), ".timer")
			jobs[i] = BuildJob{
				Label: label,
				Run: func(w io.Writer) error {
					err := startUnitShared(unit, serviceSet)
					ev := StartEvent{Phase: "unit", Unit: label}
					if err != nil {
						ev.Error = err.Error()
					}
					report(ev)
					return err
				},
			}
		}
		return jobs
	}

	startedServiceUnits := dropIdleSuspendedServiceUnits(lifecycle.InstalledServiceUnits())
	serviceErr := RunParallel(makeJobs(serviceUnits))
	// When the Podman Machine's container storage is left corrupt after an
	// unclean host shutdown, every container start fails. Remount storage and
	// rebuild the stale containers (data is host bind-mounted, so this is safe),
	// then retry the start pass once. A ghost container (libpod DB entry intact
	// but its storage layer gone) is the other unclean-shutdown failure; purge it
	// inside the VM and retry the same way. The two signatures are exclusive.
	if healOverlayCorruptionIfNeeded(serviceErr) || healGhostContainersIfNeeded(serviceErr) {
		serviceErr = RunParallel(makeJobs(serviceUnits))
	}
	// Bulk start does not go through lerd service start, so discover_family
	// consumers (phpMyAdmin, pgAdmin) never got a post-engine regen. Reconcile
	// may also have written empty host lists before any engine was up. Refresh
	// once engines are running so PMA_HOSTS / LERD_POSTGRES_HOSTS match reality.
	serviceops.RefreshDiscoverFamilyConsumers()
	// systemd reports a unit active as soon as its container starts, but the
	// engine inside is not accepting connections yet. Without this wait, start
	// hands back control while mysql is still booting and the first request to
	// a database-backed site returns 500 until the engine catches up.
	waitServicesReady(startedServiceUnits, serviceReadyTimeout)
	// If the storage is still corrupt the heal couldn't fix it; every worker
	// (and the DNS and tray steps below) would fail the same way and bury the
	// recovery guidance. reportOverlayHealOutcome prints the guidance and
	// reports true only on the platform where this error occurs (macOS), so we
	// stop there; on every other platform it is a no-op that returns false and
	// the start continues as normal.
	if reportOverlayHealOutcome(serviceErr) {
		report(StartEvent{Phase: "done"})
		return nil
	}
	if len(workerUnits) > 0 {
		RunParallel(makeJobs(workerUnits)) //nolint:errcheck
	}

	// Regenerate the browser-testing hosts file now that nginx has its IP.
	// The file was written earlier with a possibly stale address; update it
	// so containers like Selenium resolve .test domains to the current
	// lerd-nginx container IP.
	if err := writeContainerHostsUnlessParked(parked); err != nil {
		fmt.Printf("  WARN: browser hosts file: %v\n", err)
	}

	// A service whose URLs reach a browser is broken until it has a name both
	// sides resolve, so the domain its preset declares is taken here rather than
	// waiting for the user to find a command. Runs after the services are up
	// because the env sweep that follows provisions against them.
	adoptDefaultServiceDomains()

	// Sync the pasta DNS proxy (169.254.1.1) as the aardvark-dns upstream for the lerd
	// network. This address chains through systemd-resolved, which resolves both .test
	// domains (via lerd-dns) and internet domains. Using 169.254.1.1 instead of the
	// host's real upstream avoids NXDOMAIN for .test while retaining internet access.
	if err := ensureNetworkDNSUnlessParked(parked); err != nil {
		fmt.Printf("  WARN: network DNS: %v\n", err)
	}

	// The bridge exists now that containers run on it; pin its MAC so a service
	// starting or stopping later cannot cut containers off aardvark-dns.
	if err := podman.PinBridgeMAC("lerd"); err != nil {
		fmt.Printf("  WARN: pin the lerd bridge address: %v\n", err)
	}

	// Wait for lerd-dns to be ready before configuring the resolver.
	// systemctl start returns when the unit is active, but dnsmasq inside the
	// container may not be listening yet. If we set resolvectl to use port 5300
	// before it's up, systemd-resolved marks it failed and falls back to the
	// upstream DNS server, breaking .test resolution until manually fixed.
	if err := dns.WaitReady(10 * time.Second); err != nil {
		fmt.Printf("  WARN: %v\n", err)
	}

	// Refresh the sudoers drop-in before reapplying DNS config, but only where a
	// password prompt can be answered. A release that adds a privileged step ships
	// new grants, and writing /etc/sudoers.d/lerd needs a real authentication:
	// granting `tee` on sudoers.d would itself be an escalation, so it can never be
	// passwordless. Headless (lerd-ui driving a start), sudo has no tty and the
	// write just fails, so we skip it and let ConfigureResolver report what is
	// missing rather than burying a prompt no one can see. Content-hashed, so on an
	// unchanged drop-in this is a no-op either way.
	if dnsEnabled() && canPromptForPassword() {
		if err := dns.InstallSudoers(); err != nil {
			fmt.Printf("  WARN: refreshing DNS sudoers rule: %v\n", err)
		}
	}
	applyLoopbackRedirect()

	// Re-apply DNS routing so .test resolves via lerd-dns on every start.
	// resolvectl settings are ephemeral and reset on reboot; the NM dispatcher
	// script fires on interface "up" but that event precedes lerd-dns starting.
	// The NixOS note lives here (and on install), not inside ConfigureResolver:
	// the watcher calls that whenever .test fails.
	report(StartEvent{Phase: "step", Step: "dns"})
	dns.NoteNixOSOwnsResolver()
	if err := dns.ConfigureResolver(); err != nil {
		fmt.Printf("  WARN: DNS resolver config: %v\n", err)
	}

	autoStopUnusedFPMs()

	// Both launch paths below bring the tray back, which is why masking the
	// unit never kept it away; the preference has to be checked here instead.
	if trayEnabled() {
		tray := feedback.Start("starting lerd-tray")
		if !traySessionAvailable() {
			tray.OK("no desktop session, it starts at the next login")
		} else if err := launchTray(); err != nil {
			tray.Fail(err)
		} else {
			tray.OK("")
		}
	}

	report(StartEvent{Phase: "done"})
	if len(noImage) > 0 {
		return fmt.Errorf("not started, their image could not be pulled or built: %s", strings.Join(noImage, ", "))
	}
	plugins.Emit(plugins.EventLerdStarted, nil)
	return nil
}

// startRestoredServices pulls images and starts service units that have a quadlet
// installed but are not yet running. Called from lerd install to bring back services
// (mysql, redis, etc.) that were restored from .lerd.yaml.
func startRestoredServices() {
	units := dropIdleSuspendedServiceUnits(lifecycle.InstalledServiceUnits())
	if len(units) == 0 {
		return
	}

	// Pull missing images first, disclosing the download before it starts.
	var pullJobs []BuildJob
	var plan imagepull.Plan
	seen := map[string]bool{}
	for _, unit := range units {
		// PlatformImage covers a quadlet still on the upstream image from before
		// the rewrite landed (idempotent once the unit is rewritten on start).
		image := podman.PlatformImage(quadletImage(unit))
		if image == "" || seen[image] {
			continue
		}
		seen[image] = true
		if podman.ImageExists(image) {
			continue
		}
		img := image
		plan = append(plan, imagepull.Pull(img, "missing, needed by "+strings.TrimPrefix(unit, "lerd-")))
		pullJobs = append(pullJobs, BuildJob{
			Label: "Pulling " + img,
			Run:   func(w io.Writer) error { return podman.PullImageTo(img, w) },
		})
	}
	if len(pullJobs) > 0 {
		plan.Fill().Report(os.Stdout)
		RunParallel(pullJobs) //nolint:errcheck
	}

	// Start the services, each through the start other callers of it share.
	var startJobs []BuildJob
	for _, u := range units {
		unit := u
		label := strings.TrimSuffix(strings.TrimPrefix(unit, "lerd-"), ".timer")
		startJobs = append(startJobs, BuildJob{
			Label: label,
			Run: func(_ io.Writer) error {
				return startSharedFn(strings.TrimPrefix(unit, "lerd-"), func() error { return podman.StartUnit(unit) })
			},
		})
	}
	feedback.Header("Starting services")
	RunParallel(startJobs) //nolint:errcheck
	// Same discover_family refresh as runStart: engines and admin UIs come up
	// together here without going through StartService.
	serviceops.RefreshDiscoverFamilyConsumers()

	// Workers exec into the FPM containers and depend on lerd-redis et al.
	// Start them after the service containers are up — same ordering as
	// runStart's phase 1 → phase 2 split. Without this, `lerd install` would
	// leave workers enabled-but-stopped after restoreSiteInfrastructure, since
	// restoreWorker only writes the unit file and defers Start to here.
	workerUnits := append(lifecycle.RegisteredQueueUnits(), lifecycle.RegisteredStripeUnits()...)
	workerUnits = append(workerUnits, lifecycle.RegisteredScheduleUnits()...)
	workerUnits = append(workerUnits, lifecycle.RegisteredReverbUnits()...)
	workerUnits = append(workerUnits, lifecycle.RegisteredFrameworkWorkerUnits()...)
	workerUnits = append(workerUnits, lifecycle.RegisteredTimerUnits()...)
	workerUnits = append(workerUnits, lifecycle.RegisteredPluginProcessUnits()...)
	workerUnits = collapseTimerSiblings(dedupeStrings(workerUnits))
	// Don't resurrect workers the idle engine has gracefully suspended, exactly
	// as runStart does. Without this, `lerd install`/`update` (which re-creates
	// and re-enables every worker via restoreSiteInfrastructure) restarts a
	// deliberately-asleep worker on an idle site and wedges the engine: the
	// registry still records it suspended, so the dashboard shows the site asleep
	// while its workers run and the engine never re-suspends them.
	workerUnits = dropIdleSuspendedUnits(workerUnits)
	if len(workerUnits) == 0 {
		return
	}
	var workerJobs []BuildJob
	for _, u := range workerUnits {
		unit := u
		label := strings.TrimSuffix(strings.TrimPrefix(unit, "lerd-"), ".timer")
		workerJobs = append(workerJobs, BuildJob{
			Label: label,
			Run:   func(_ io.Writer) error { return podman.StartUnit(unit) },
		})
	}
	feedback.Header("Starting workers")
	RunParallel(workerJobs) //nolint:errcheck
}

// launchTray restarts the tray applet, stopping any existing instance first.
// Prefers the systemd service when enabled, otherwise launches the helper
// directly. Start (bootout+bootstrap) rather than Restart (kickstart -k), or
// launchctl hangs waiting for the tray process to die.
func launchTray() error {
	killTray()
	if !traySessionAvailable() {
		return nil
	}
	if services.Mgr.IsEnabled("lerd-tray") {
		return services.Mgr.Start("lerd-tray")
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	cmd := exec.Command(exe, "tray")
	if err := cmd.Start(); err != nil {
		return err
	}
	// Reaped in the background: unwaited, it stays a zombie under the
	// long-running lerd-ui, and a start run from the tray menu inherits the
	// daemon env, so this child is the applet itself and never exits.
	go cmd.Wait() //nolint:errcheck
	return nil
}

// trayProcessPatterns match the applet, bare or with --mono / --mono=false.
// End anchors keep `lerd tray off` and its shell from matching themselves.
var trayProcessPatterns = []string{`lerd tray( --mono(=false)?)?$`, `lerd-tray( --mono(=false)?)?$`}

// killTray kills any running lerd tray process and waits for it to exit, so a
// replacement launched next does not find the old applet still holding the
// instance lock and quit, leaving no tray at all.
func killTray() {
	signal := func(sig string) {
		for _, pattern := range trayProcessPatterns {
			exec.Command("pkill", "-"+sig, "-f", pattern).Run() //nolint:errcheck
		}
	}
	stopTray(signal, trayRunning, 3*time.Second)
}

// stopTray sends TERM and escalates to KILL when the applet outlives grace,
// since a hung applet keeps the lock and its replacement would quit.
func stopTray(signal func(sig string), running func() bool, grace time.Duration) {
	signal("TERM")
	if waitTrayGone(running, grace) {
		return
	}
	signal("KILL")
	waitTrayGone(running, time.Second)
}

func trayRunning() bool {
	for _, pattern := range trayProcessPatterns {
		if exec.Command("pgrep", "-f", pattern).Run() == nil {
			return true
		}
	}
	return false
}

// waitTrayGone polls until running reports false or the timeout passes, and
// says whether the applet is gone.
func waitTrayGone(running func() bool, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for running() {
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(50 * time.Millisecond)
	}
	return true
}

// reconcileCustomServices heals custom-service drift on start (issue #678).
// Failures are non-fatal so one bad service can't block the start sequence.
func reconcileCustomServices() {
	res, err := serviceops.ReconcileServices(nil)
	if err != nil {
		feedback.Warn("reconciling services: %v", err)
	}
	// A refreshed definition may add client tools (client_shims), so bring the
	// shim dir in line non-interactively.
	if len(res.DefinitionsRefreshed) > 0 {
		_ = shims.Reconcile(nil)
	}
	for _, name := range res.ConfigsApplied {
		feedback.Warn("applied an updated config to %s and restarted it", name)
	}
	// Default-stack services (mysql, redis…) don't flow through the custom reconcile
	// above, so give them the same pass: a preset change shipped in a new binary, to
	// a config file or to the unit itself, reaches a running service on start.
	for _, name := range config.DefaultPresetNames() {
		if applied, err := serviceops.ReconcileDefaultService(name); err != nil {
			feedback.Warn("applying config for %s: %v", name, err)
		} else if applied {
			feedback.Warn("applied an updated config to %s and restarted it", name)
		}
	}
	for _, name := range res.QuadletsRegenerated {
		feedback.Warn("regenerated missing unit for %s from its config", name)
	}
	for _, name := range res.OrphansRemoved {
		feedback.Warn("removed orphan service %s (unit with no config; data left intact)", name)
	}
	for _, name := range res.RunningOrphansSkipped {
		feedback.Warn("orphan service %s has no config but its container is running; left as-is (remove with: lerd service remove %s)", name, name)
	}
}

// restoreSiteInfrastructure ensures FPM quadlets, service quadlets, and worker
// units exist for all registered (non-paused) sites. This repairs state after
// an uninstall/reinstall cycle where unit files were deleted but site configs
// (sites.yaml, .lerd.yaml) were preserved.
// Seams for restoreFrankenPHPQuadlet, so tests need no unit files.
var (
	frankenPHPUnitInstalled = func(name string) bool { return services.Mgr.ContainerUnitInstalled(name) }
	writeFrankenPHPQuadlet  = podman.WriteFrankenPHPQuadlet
)

// restoreFrankenPHPQuadlet writes a FrankenPHP site's unit when it is missing,
// as after a reinstall or a sites:restore. Only lerd install wrote it before,
// so lerd start left the site proxying to a container that did not exist.
func restoreFrankenPHPQuadlet(s config.Site) {
	if !s.IsFrankenPHP() || !config.IsFrankenPHPVersion(s.PHPVersion) ||
		frankenPHPUnitInstalled(podman.FrankenPHPContainerName(s.Name)) {
		return
	}
	entrypoint, env := s.FrankenPHPQuadletSpec()
	if err := writeFrankenPHPQuadlet(s.Name, s.Path, s.PHPVersion, entrypoint, env); err != nil {
		feedback.Warn("restoring %s unit: %v", podman.FrankenPHPContainerName(s.Name), err)
	}
}

// stopSavedWorker stops a saved worker's units, the site's and each instance's,
// when any runs, and returns them so lerd start leaves them down.
func stopSavedWorker(siteName, sitePath, workerName string) []string {
	units := append([]string{config.WorkerUnit(workerName, siteName, "")}, instanceWorkerUnits(siteName, sitePath, workerName)...)
	if slices.ContainsFunc(units, services.Mgr.IsEnabled) {
		_ = WorkerStopForSite(siteName, sitePath, workerName)
	}
	return units
}

// restoreSavedWorker brings a worker saved in .lerd.yaml back on its site, or
// stops it when its rules no longer hold there and returns its units, the site's
// and each instance's. .lerd.yaml keeps it, so it returns once the rules hold.
func restoreSavedWorker(siteName, sitePath, phpVersion, workerName string, w config.FrameworkWorker) (ruledOut []string) {
	insts := workerInstances(siteName, sitePath, workerName, w)
	if len(insts) == 0 {
		// Every instance's workers: list leaves it out, so what still runs is
		// stopped as lerd worker stop would.
		return stopSavedWorker(siteName, sitePath, workerName)
	}
	blocked := map[string]error{}
	for _, inst := range insts {
		if err := workerRulesBlock(sitePath, instanceEnv(siteName, sitePath, inst), workerName, w); err != nil {
			blocked[inst] = err
		}
	}
	if len(blocked) == len(insts) {
		units := stopSavedWorker(siteName, sitePath, workerName)
		feedback.Warn("%s: %v", siteName, blocked[insts[0]])
		return units
	}
	// Each unit on its own, so one instance's unit, the site's from before it
	// had instances, or one whose instance dropped the worker, stands for no other.
	retireStrayWorkerUnits(siteName, sitePath, workerName, insts)
	for _, inst := range insts {
		unit, _ := instanceWorkerNames(siteName, sitePath, inst, workerName)
		if err := blocked[inst]; err != nil {
			if services.Mgr.IsEnabled(unit) {
				_ = stopWorkerUnit(unit, workerName+" ("+inst+")", siteName)
			}
			feedback.Warn("%s, instance %s: %v", siteName, inst, err)
			ruledOut = append(ruledOut, unit)
		} else if !services.Mgr.IsEnabled(unit) {
			restoreWorkerAs(siteName, sitePath, inst, phpVersion, workerName, w)
		}
	}
	return ruledOut
}

// restoreSiteInfrastructure returns the saved worker units whose rules no
// longer hold on their site, which it has stopped, so the start pass leaves
// them down.
func restoreSiteInfrastructure() (ruledOut []string) {
	reg, err := config.LoadSites()
	if err != nil {
		return nil
	}

	// FPM mounts the provided-env dir, so it has to exist before FPM starts.
	ensureProvidedEnvDir()
	defer beginProvidedEnvPass()()

	seenPHP := map[string]bool{}
	seenSvc := map[string]bool{}
	dirty := false

	// Backfill framework for all sites (including paused) that were linked
	// before detection was added.
	for i, s := range reg.Sites {
		if s.Ignored || s.Framework != "" {
			continue
		}
		if name, ok := config.DetectFrameworkForDir(s.Path); ok {
			reg.Sites[i].Framework = name
			dirty = true
		}
	}

	for i, s := range reg.Sites {
		if s.Paused || s.Ignored {
			continue
		}

		// Restore custom container plist/quadlet for custom container sites.
		// On macOS the plist lives in ~/Library/LaunchAgents; on Linux it is a
		// systemd quadlet. After a reinstall the unit file may be gone even though
		// the site is still registered in sites.yaml and .lerd.yaml is on disk.
		if s.IsCustomContainer() {
			unitName := podman.CustomContainerName(s.Name)
			if !services.Mgr.ContainerUnitInstalled(unitName) {
				proj, _ := config.LoadProjectConfig(s.Path)
				if proj != nil && proj.Container != nil {
					if _, err := podman.WriteCustomContainerQuadlet(s.Name, s.Path, s.ContainerPort); err != nil {
						feedback.Warn("restoring custom container unit for %s: %v", s.Name, err)
					}
				}
			}
		}

		// The provided-env file lives on tmpfs and is gone after a reboot.
		if err := refreshProvidedEnv(s, false); err != nil {
			feedback.Warn("%s: %v", s.Name, err)
		}

		// Restore the per-site quadlet (and image, if missing) for custom-FPM
		// PHP sites, so they come back up on `lerd start` after a reinstall.
		if s.IsCustomFPM() {
			unitName := podman.CustomFPMContainerName(s.Name)
			if !services.Mgr.ContainerUnitInstalled(unitName) {
				proj, _ := config.LoadProjectConfig(s.Path)
				if proj != nil && proj.Container != nil {
					if !podman.CustomImageExists(s.Name) {
						_ = podman.BuildCustomImage(s.Name, s.Path, proj.Container)
					}
					if err := podman.WriteCustomFPMQuadlet(s.Name, s.PHPVersion); err != nil {
						feedback.Warn("restoring custom FPM unit for %s: %v", s.Name, err)
					}
				}
			}
		}

		restoreFrankenPHPQuadlet(s)

		// Restore FPM quadlet for this site's PHP version (shared-FPM PHP sites
		// only; custom-FPM sites use their per-site container handled above).
		if !s.IsCustomContainer() && !s.IsHostProxy() && !s.IsCustomFPM() {
			phpVer := s.PHPVersion
			if phpVer == "" {
				cfg, _ := config.LoadGlobal()
				phpVer = cfg.PHP.DefaultVersion
			}
			if phpVer != "" && !seenPHP[phpVer] {
				seenPHP[phpVer] = true
				ensureFPMQuadlet(phpVer) //nolint:errcheck
			}
		}

		// Read .lerd.yaml for service and worker info.
		proj, _ := config.LoadProjectConfig(s.Path)
		if proj == nil {
			continue
		}

		// Restore the host-proxy dev-server worker unit. Phase 2 of runStart
		// launches it (it is enumerated by RegisteredFrameworkWorkerUnits).
		// Bind to the command the user approved at link time: if .lerd.yaml's
		// dev command drifted since (e.g. a git pull), don't silently run the
		// new one, warn and wait for a re-link to re-approve it.
		if proxy := config.ProjectProxy(s.Path, proj); s.IsHostProxy() && proxy != nil {
			approved, ok := approvedDevCommand(s.HostCommand, proxy.Command, proj)
			if approved != s.HostCommand {
				dirty = true
			}
			s.HostCommand, reg.Sites[i].HostCommand = approved, approved
			if !ok {
				feedback.Warn("%s: dev command in .lerd.yaml changed since link; not auto-starting. Run `lerd link` to review and approve.", s.Name)
			} else if moved := !containsString(s.IdleSuspendedWorkers, hostProxyWorkerName) && settleDevServerPort(&s, proxy); moved {
				// reg is saved at the end of the pass, so it has to agree.
				reg.Sites[i].HostPort, reg.Sites[i].HostPortMovedFrom = s.HostPort, s.HostPortMovedFrom
				if w, ok := hostProxyWorker(liveProxy(s, proxy)); ok {
					restoreWorker(s.Name, s.Path, "", hostProxyWorkerName, w)
				}
			} else if w, ok := hostProxyWorker(liveProxy(s, proxy)); ok {
				// Rewritten when it differs, as every worker's unit is, so an
				// upgrade reaches a dev server that is already enabled.
				restoreWorker(s.Name, s.Path, "", hostProxyWorkerName, w)
			}
		}

		// Resolve() returns the rendered CustomService for inline + preset
		// references (e.g. mariadb-11) and (nil, nil) for built-ins. Without
		// it, preset references slipped through to the built-in template path.
		for _, svc := range servicesToRestore(proj.Services, seenSvc) {
			cs, err := svc.Resolve()
			if err != nil {
				feedback.Warn("resolving service %q for %s: %v", svc.Name, s.Name, err)
				continue
			}
			if cs != nil {
				ensureCustomServiceQuadlet(cs) //nolint:errcheck
			} else {
				ensureServiceQuadlet(svc.Name) //nolint:errcheck
			}
		}

		// Restore worker units from saved worker names. The platform helper
		// decides whether to start immediately (Linux) or just write the unit
		// file and let phase 2 of runStart launch it (macOS).
		for _, w := range proj.RunWorkers() {
			// Leave a worker the idle engine suspended fully down: don't recreate,
			// enable, or start it. Restoring it here re-enables it (so a later boot
			// resurrects it) and feeds it to the start passes, which is how an idle
			// site ends up with running workers after `lerd install`. The engine
			// owns a suspended worker's lifecycle and resumes it on real activity.
			if containsString(s.IdleSuspendedWorkers, w) {
				continue
			}
			phpVersion := s.PHPVersion
			if phpVersion == "" {
				cfg, _ := config.LoadGlobal()
				phpVersion = cfg.PHP.DefaultVersion
			}
			if w == "stripe" {
				restoreStripeWorker(s)
				continue
			}
			fwName := s.Framework
			fw, fwOK := config.GetFrameworkForDir(fwName, s.Path)
			if !fwOK || fw.Workers == nil {
				continue
			}
			wDef, ok := fw.Workers[w]
			if !ok {
				continue
			}
			// Skip restore entirely when the platform can't run this worker
			// shape — writeWorkerUnitFile would print a WARN and return
			// (false, nil) for every worktree, every boot.
			if ok, _ := workerSupportedOnPlatform(wDef); !ok {
				continue
			}
			ruledOut = append(ruledOut, restoreSavedWorker(s.Name, s.Path, phpVersion, w, wDef)...)
			// Per-worktree host workers: rewrite each worktree's unit so
			// stop/start cycles don't leave them stale. The parent unit
			// alone is not enough because PR #319 shipped per-worktree
			// units (lerd-<w>-<site>-<wtBase>) with a separate lifecycle.
			if !wDef.Host {
				continue
			}
			worktrees, err := gitpkg.DetectWorktrees(s.Path, s.PrimaryDomain())
			if err != nil {
				continue
			}
			for _, wt := range worktrees {
				// Leave a worktree worker the idle engine suspended fully down, the
				// same as the main-site guard above: restoreWorker re-enables it (so a
				// later boot's default.target pulls it in, past dropIdleSuspendedUnits)
				// and the engine, not install, owns resuming it on real activity.
				if worktreeWorkerIdleSuspended(&s, wt.Path, w) {
					continue
				}
				if services.Mgr.IsEnabled(WorkerUnitName(s.Name, wt.Path, w)) {
					continue
				}
				// Each checkout answers its own rules: a worktree can have the
				// dependency its parent lacks.
				if workerRulesBlock(wt.Path, nil, w, wDef) != nil {
					continue
				}
				wtPHP := config.WorktreePHPVersion(wt.Path, phpVersion)
				restoreWorker(s.Name, wt.Path, wtPHP, w, wDef)
			}
		}
	}
	if dirty {
		config.SaveSites(reg) //nolint:errcheck
	}

	// Restore unit files for standalone custom services (installed globally via
	// `lerd service add`) whose config exists in ~/.config/lerd/services/ but
	// whose unit file (plist on macOS, quadlet on Linux) is missing — e.g. after
	// a reinstall that wiped ~/Library/LaunchAgents or ~/.config/containers/systemd/.
	if customs, err := config.ListCustomServices(); err == nil {
		for _, svc := range customs {
			if !services.Mgr.ContainerUnitInstalled("lerd-" + svc.Name) {
				ensureCustomServiceQuadlet(svc) //nolint:errcheck
			}
		}
	}

	cleanOrphanTimerUnits()

	podman.DaemonReloadFn() //nolint:errcheck
	return ruledOut
}

// cleanOrphanTimerUnits removes lerd-*.timer files whose sibling .service
// is missing — they can't fire and break parallel start with exit 1.
func cleanOrphanTimerUnits() {
	dir := config.SystemdUserDir()
	entries, _ := filepath.Glob(filepath.Join(dir, "lerd-*.timer"))
	for _, e := range entries {
		base := strings.TrimSuffix(filepath.Base(e), ".timer")
		if _, err := os.Stat(filepath.Join(dir, base+".service")); err == nil {
			continue
		}
		_ = services.Mgr.RemoveTimerUnit(base)
	}
}

// suspendedWorkerUnitSet returns the worker unit names (without any .timer
// suffix) the idle engine currently has suspended across all sites, covering
// both main-site workers (lerd-{worker}-{site}) and per-worktree workers
// (lerd-{worker}-{site}-{wtslug}). Naming matches workerNames.
func suspendedWorkerUnitSet() map[string]bool {
	reg, err := config.LoadSites()
	if err != nil || reg == nil {
		return nil
	}
	out := map[string]bool{}
	for _, s := range reg.Sites {
		for _, w := range s.IdleSuspendedWorkers {
			out[config.WorkerUnit(w, s.Name, "")] = true
		}
		for wtBase, workers := range s.WorktreeIdleSuspended {
			for _, w := range workers {
				out[config.WorkerUnit(w, s.Name, wtBase)] = true
			}
		}
	}
	return out
}

// IdleSuspendedWorkerUnits names the worker units the idle engine has put to
// sleep, for lerd-supervisor's boot to leave asleep as lerd start does.
func IdleSuspendedWorkerUnits() map[string]bool { return suspendedWorkerUnitSet() }

// dropIdleSuspendedUnits removes idle-suspended worker units from a start list,
// matching on the unit name with any .timer suffix stripped so a suspended
// scheduled worker's timer is dropped too.
func dropIdleSuspendedUnits(units []string) []string {
	return filterSuspendedUnits(units, suspendedWorkerUnitSet())
}

// dropIdleSuspendedServiceUnits leaves the services idle-suspend put to sleep
// out of a start list; the next request to a site using one wakes it.
func dropIdleSuspendedServiceUnits(units []string) []string {
	asleep := map[string]bool{}
	for _, name := range config.IdleSuspendedServices() {
		asleep["lerd-"+name] = true
	}
	return filterSuspendedUnits(units, asleep)
}

// filterSuspendedUnits is the pure filter behind dropIdleSuspendedUnits: it
// removes any unit whose .timer-stripped name is in suspended.
func filterSuspendedUnits(units []string, suspended map[string]bool) []string {
	if len(suspended) == 0 {
		return units
	}
	out := make([]string, 0, len(units))
	for _, u := range units {
		if suspended[strings.TrimSuffix(u, ".timer")] {
			continue
		}
		out = append(out, u)
	}
	return out
}

// collapseTimerSiblings drops a worker's bare .service entry when its
// .timer sibling is also in the list — the timer is what drives the
// oneshot, the bare .service would just fire schedule:run a second time.
func collapseTimerSiblings(in []string) []string {
	hasTimer := map[string]bool{}
	for _, u := range in {
		if strings.HasSuffix(u, ".timer") {
			hasTimer[strings.TrimSuffix(u, ".timer")] = true
		}
	}
	out := make([]string, 0, len(in))
	for _, u := range in {
		if !strings.HasSuffix(u, ".timer") && hasTimer[u] {
			continue
		}
		out = append(out, u)
	}
	return out
}

// mergeMigrationRestarts unions the containers torn down by the podman-upgrade
// heal with those recreated by a network migration, de-duplicated and order
// preserved, so a run that triggers BOTH restarts every affected container
// exactly once. Overwriting one list with the other left heal-torn-down services
// stopped after install.
func mergeMigrationRestarts(healed, recreated []string) []string {
	return dedupeStrings(append(append([]string(nil), healed...), recreated...))
}

func dedupeStrings(in []string) []string {
	seen := make(map[string]struct{}, len(in))
	out := make([]string, 0, len(in))
	for _, s := range in {
		if _, ok := seen[s]; ok {
			continue
		}
		seen[s] = struct{}{}
		out = append(out, s)
	}
	return out
}

// RunStart starts all lerd services (exported for use by the UI server). emit,
// when set, receives one StartEvent per stage and per unit. Pass the caller's
// own unit in skip so the start does not boot the caller out.
func RunStart(emit func(StartEvent), skip ...string) error { return startLerd(emit, skip) }

// dropSkipped removes skip's units from us, leaving the order of the rest.
func dropSkipped(us, skip []string) []string {
	if len(skip) == 0 {
		return us
	}
	return slices.DeleteFunc(us, func(u string) bool { return slices.Contains(skip, u) })
}

// RunStop stops lerd containers (exported for use by the UI server).
func RunStop() error { return runStop(nil, nil) }

// RunQuit stops all lerd processes and containers (exported for use by the UI server).
func RunQuit() error { return runQuit(nil, nil) }

// spinnerRunner runs lifecycle teardown jobs through the CLI's parallel
// spinner UI, so `lerd stop` and `lerd quit` render progress per unit.
func spinnerRunner(jobs []lifecycle.Job) error {
	bjs := make([]BuildJob, len(jobs))
	for i, j := range jobs {
		bjs[i] = BuildJob{Label: j.Label, Run: j.Run}
	}
	return RunParallel(bjs)
}

func runStop(_ *cobra.Command, _ []string) error {
	release, err := podman.LockLifecycle()
	if err != nil {
		return fmt.Errorf("lifecycle lock: %w", err)
	}
	defer release()
	// A stop by hand cancels a start a user switch owed.
	_ = config.ClearSeatReleased()
	return lifecycle.Stop(spinnerRunner)
}

func runQuit(_ *cobra.Command, _ []string) error {
	// killTray runs before the VM stop: it clears any directly-launched tray
	// instance launchd and systemd know nothing about, and leaving the icon on
	// screen for the seconds `podman machine stop` takes reads as a hung quit.
	release, err := podman.LockLifecycle()
	if err != nil {
		return fmt.Errorf("lifecycle lock: %w", err)
	}
	defer release()
	_ = config.ClearSeatReleased()
	return lifecycle.Quit(spinnerRunner, killTray)
}

// hasControllingTerminal reports whether this run has a terminal behind it.
// /dev/tty rather than stdin is the signal: `lerd start < /dev/null` in a
// terminal still has one, and a launchd job or a Finder-launched app has
// neither. term.IsTerminal on stdin alone gets both wrong.
func hasControllingTerminal() bool {
	if term.IsTerminal(int(os.Stdin.Fd())) {
		return true
	}
	tty, err := os.Open("/dev/tty")
	if err != nil {
		return false
	}
	tty.Close()
	return true
}

// canPromptForPassword reports whether sudo would have someone to ask: it reads
// the password from the controlling terminal, not from stdin.
func canPromptForPassword() bool { return hasControllingTerminal() }

// dnsEnabled reports whether the user has lerd manage DNS. When off, start must
// not install DNS sudoers grants or touch any resolver state.
func dnsEnabled() bool {
	cfg, err := config.LoadGlobal()
	return err == nil && cfg != nil && cfg.DNS.Enabled
}

// servicesToRestore is the part of a site's service list the restore pass may
// write units for: each name once across sites, and never one the user removed,
// which a site still listing it must not undo.
func servicesToRestore(svcs []config.ProjectService, seen map[string]bool) []config.ProjectService {
	var out []config.ProjectService
	for _, svc := range svcs {
		if seen[svc.Name] {
			continue
		}
		seen[svc.Name] = true
		if config.ServiceIsRemoved(svc.Name) {
			continue
		}
		out = append(out, svc)
	}
	return out
}

var containerRunningFn = podman.ContainerRunning

// How startUnitShared starts a unit; vars so tests stand in for systemd.
var (
	startSharedFn = serviceops.StartShared
	startOneUnit  = startUnit
)

// startUnitShared starts one unit for lerd start or install. A service goes
// through the start every other caller of it shares, so a db:shell or the
// dashboard meeting lerd start does not start it a second time.
func startUnitShared(unit string, services map[string]bool) error {
	if !services[unit] {
		return startOneUnit(unit)
	}
	return startSharedFn(strings.TrimPrefix(unit, "lerd-"), func() error { return startOneUnit(unit) })
}

// startUnit brings one unit up for lerd start. A running container is left
// alone: on macOS a start re-creates it, so nginx would drop :80 and fail to
// rebind if another process took the port meanwhile. lerd-dns always restarts.
func startUnit(unit string) error {
	if unit == "lerd-dns" {
		return restartUnitFn(unit)
	}
	if running, _ := containerRunningFn(unit); running {
		return nil
	}
	return startUnitFn(unit)
}

// approvedDevCommand returns the dev command a site may start, and whether. A
// .lerd.yaml one must match what link approved; a definition's one follows the
// store, which changes it for every site at once with no project file moved.
func approvedDevCommand(approved, command string, proj *config.ProjectConfig) (string, bool) {
	if approved == "" || command == approved {
		return approved, true
	}
	if proj != nil && proj.Proxy != nil && proj.Proxy.Command != "" {
		return approved, false
	}
	return command, true
}
