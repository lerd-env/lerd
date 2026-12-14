package siteops

import (
	"fmt"
	"os"
	"time"

	"github.com/geodro/lerd/internal/certs"
	"github.com/geodro/lerd/internal/config"
	gitpkg "github.com/geodro/lerd/internal/git"
	"github.com/geodro/lerd/internal/imagepull"
	nodeDet "github.com/geodro/lerd/internal/node"
	phpDet "github.com/geodro/lerd/internal/php"
	"github.com/geodro/lerd/internal/podman"
	"github.com/geodro/lerd/internal/webserver"
)

// VersionResult holds the detected and suggested versions for a site.
type VersionResult struct {
	PHP            string // best installed PHP version (clamped to framework range)
	Node           string // detected Node version
	PHPMin         string // framework minimum PHP version (empty if no framework or guessed)
	PHPMax         string // framework maximum PHP version (empty if no framework or guessed)
	SuggestedPHP   string // better PHP version to install (empty if current is optimal)
	FrameworkLabel string // human-readable framework name for messages
	// FrameworkGuessed is true when the framework version was clamped to a
	// borrowed definition; its PHP range is not enforced (PHPMin/PHPMax stay
	// empty) since it describes a different version than the project.
	FrameworkGuessed bool
	// RangeOverruled is true when a real definition's range was set aside
	// because no installed version could satisfy it and the project's own
	// composer requirement at once.
	RangeOverruled bool
}

// DetectSiteVersions resolves the framework, PHP version (clamped to framework
// range), and Node version for a project directory. When the best installed PHP
// version is below the framework's max, SuggestedPHP is set to the max version.
func DetectSiteVersions(dir, framework, defaultPHP, defaultNode string) VersionResult {
	result := VersionResult{}

	if framework != "" {
		if fw, ok := config.GetFrameworkForDir(framework, dir); ok {
			result.FrameworkLabel = fw.Label
			result.FrameworkGuessed = fw.VersionGuessed
			// A guessed definition's PHP range must not constrain the project (a
			// Laravel 6 served by the Laravel 10 def must still allow 7.4), so
			// leave Min/Max empty when guessed and no clamping happens.
			if !fw.VersionGuessed {
				result.PHPMin = fw.PHP.Min
				result.PHPMax = fw.PHP.Max
			}
		}
	}

	// A definition can be the right one for the framework and still be the wrong
	// authority for the project in front of it: a Winter CMS install is served
	// the Laravel definition its lock names, capped below what its own
	// composer.json requires. Where nothing installed satisfies both, the
	// project wins, since it is the one that has to boot.
	if project := phpDet.ComposerPHPConstraint(dir); project != "" && (result.PHPMin != "" || result.PHPMax != "") {
		if !phpDet.ConstraintsOverlap(phpRangeConstraint(result.PHPMin, result.PHPMax), project) {
			result.PHPMin, result.PHPMax = "", ""
			result.RangeOverruled = true
		}
	}

	result.PHP = phpDet.DetectVersionClamped(dir, result.PHPMin, result.PHPMax, defaultPHP)

	nodeVersion, err := nodeDet.DetectVersion(dir)
	if err != nil {
		nodeVersion = defaultNode
	}
	result.Node = nodeVersion

	// Suggest installing a better PHP version only when the detected system
	// version was ABOVE the framework's max (i.e. clamping had to downgrade)
	// and a higher version within range could be installed.
	if result.PHPMax != "" && result.PHPMin != "" {
		unclamped := phpDet.DetectVersionClamped(dir, "", "", defaultPHP)
		if compareMajorMinor(unclamped, result.PHPMax) > 0 && compareMajorMinor(result.PHP, result.PHPMax) < 0 {
			installed, _ := phpDet.ListInstalled()
			maxInstalled := false
			for _, v := range installed {
				if v == result.PHPMax {
					maxInstalled = true
					break
				}
			}
			if !maxInstalled {
				result.SuggestedPHP = result.PHPMax
			}
		}
	}

	return result
}

// compareMajorMinor compares two "major.minor" version strings.
// Returns -1 if a < b, 0 if equal, 1 if a > b.
func compareMajorMinor(a, b string) int {
	aMaj, aMin := parseMM(a)
	bMaj, bMin := parseMM(b)
	if aMaj != bMaj {
		if aMaj < bMaj {
			return -1
		}
		return 1
	}
	if aMin != bMin {
		if aMin < bMin {
			return -1
		}
		return 1
	}
	return 0
}

func parseMM(v string) (int, int) {
	var maj, min int
	fmt.Sscanf(v, "%d.%d", &maj, &min)
	return maj, min
}

// CleanupRelink handles the re-link scenario: when a site is being linked at a
// path that already has registrations, it carries over the secured state and
// removes stale entries (e.g. name changed). Returns the carried-over secured flag.
func CleanupRelink(path, newName string) bool {
	secured := false
	reg, err := config.LoadSites()
	if err != nil {
		return false
	}
	for _, existing := range reg.Sites {
		if !config.SamePath(existing.Path, path) {
			continue
		}
		secured = secured || existing.Secured
		if existing.Name != newName {
			_ = webserver.RemoveSite(existing.PrimaryDomain())
			_ = config.RemoveSite(existing.Name)
		}
	}
	return secured
}

// ResolveSecured decides whether a freshly linked site is secured. Both the
// re-link path (relinkSecured, from CleanupRelink) and .lerd.yaml's secured flag
// are honoured only when lerd manages DNS, so a site secured before DNS was
// switched off, or a project authored with secured: true, degrades to http on a
// localhost install rather than being registered as a non-functional HTTPS site
// that the cert layer would refuse with ErrDNSDisabled.
func ResolveSecured(relinkSecured bool, proj *config.ProjectConfig, cfg *config.GlobalConfig) bool {
	if !cfg.DNSManaged() {
		return false
	}
	return relinkSecured || (proj != nil && proj.Secured)
}

// FinishLink performs the post-registration steps for one site: its own vhost
// and quadlet, then the reloads that publish them.
func FinishLink(site config.Site, phpVersion string) error {
	if err := FinishSiteOnly(site, phpVersion); err != nil {
		return err
	}
	return PublishLinks([]string{phpVersion}, site.Name)
}

// FinishSiteOnly writes just the artifacts belonging to this site: its vhost
// (or certificate) and the quadlet for its PHP version. It leaves every shared
// step to PublishLinks, so registering a directory of projects does the global
// work once instead of once per project — those steps rewrite every quadlet and
// every container hosts entry, which turns a park into quadratic work.
func FinishSiteOnly(site config.Site, phpVersion string) error {
	if site.Secured {
		if err := certs.SecureSite(site); err != nil {
			return fmt.Errorf("securing site: %w", err)
		}
	} else {
		if err := webserver.ApplySite(site); err != nil {
			return fmt.Errorf("generating vhost: %w", err)
		}
	}
	if insts, _ := site.Instances(); len(insts) > 0 && !site.Paused {
		for _, w := range ApplyWorktreeVhosts(site) {
			fmt.Printf("[WARN] %s\n", w)
		}
	}

	_ = podman.EnsureXdebugIni(phpVersion)
	_ = podman.WriteFPMQuadlet(phpVersion)
	return nil
}

// ApplyWorktreeVhosts rewrites each worktree's vhost, which serves the site's
// instances there, and returns what to warn of: a failed write, and a worktree
// left out of the instances because its units would be another's.
func ApplyWorktreeVhosts(site config.Site) []string {
	var warnings []string
	wts, _ := gitpkg.DetectWorktrees(site.Path, site.PrimaryDomain())
	for _, wt := range wts {
		if c := site.WorktreeInstanceClash(wt.Path); c.Taken() {
			warnings = append(warnings, fmt.Sprintf("worktree %s is left out of the instances: %s", wt.Branch, c))
		}
		php := config.WorktreePHPVersion(wt.Path, site.PHPVersion)
		if err := webserver.ApplyWorktree(wt.Domain, wt.Path, php, site.PrimaryDomain(), site.Name, wt.Branch, site.Secured); err != nil {
			warnings = append(warnings, fmt.Sprintf("worktree %s: %v", wt.Branch, err))
		}
	}
	return warnings
}

// PublishLinks performs the work a batch of links needs exactly once: reload
// systemd for the quadlets written, rewrite the FPM quadlets and container
// hosts, and reload nginx. names is what the dashboard is told changed.
func PublishLinks(phpVersions []string, names ...string) error {
	if len(phpVersions) > 0 {
		_ = podman.DaemonReloadFn()
	}
	_ = podman.RewriteFPMQuadlets()
	_ = podman.WriteContainerHosts()

	if err := webserver.ReloadWithRetry(10 * time.Second); err != nil {
		return fmt.Errorf("nginx reload: %w", err)
	}

	// Linking a site doesn't start a systemd unit, so the shared
	// AfterUnitChange hook wouldn't otherwise fire. Notify the hook
	// explicitly so the CLI/MCP processes ping lerd-ui (and lerd-ui's
	// own in-process handler invalidates the snapshot cache) and the
	// new site appears in every open dashboard tab.
	if podman.AfterUnitChange != nil {
		for _, name := range names {
			podman.AfterUnitChange("site:" + name)
		}
	}

	return nil
}

// FinishFrankenPHPLink performs the post-registration steps for a site whose
// runtime is "frankenphp": ensure the image is pulled, write a per-site
// quadlet that runs the framework's entrypoint, generate an nginx proxy
// vhost, update container hosts, and reload nginx.
func FinishFrankenPHPLink(site config.Site) error {
	// A VM auto-stop left down can neither build nor find the image, so it boots first.
	if podman.MachineWake != nil {
		release, err := podman.MachineWake(podman.FrankenPHPContainerName(site.Name))
		if err != nil {
			return err
		}
		defer release()
	}
	entrypoint, env := site.FrankenPHPQuadletSpec()

	_ = podman.WriteContainerHosts()

	// Build the derived image (dunglas base + lerd's standard extension set) so
	// the site has redis/gd/pdo/... instead of the bare base. The build pulls the
	// base itself; a failure leaves the site registered to retry on next start.
	if podman.NeedsFrankenPHPRebuild([]string{site.PHPVersion}) {
		imagepull.Plan{imagepull.Build("FrankenPHP "+site.PHPVersion+" image",
			podman.FrankenPHPBaseImage(site.PHPVersion),
			"the site runs on FrankenPHP")}.Fill().Report(os.Stdout)
	}
	buildErr := podman.BuildFrankenPHPImage(site.PHPVersion, false, os.Stdout)
	// Starting a unit whose image is absent is worse than not switching: podman
	// reads the "localhost/" prefix as a registry and the unit restart-loops on a
	// TLS error that says nothing about the real problem.
	if err := frankenPHPPreflight(site.PHPVersion, buildErr,
		podman.RunSilent("image", "exists", podman.FrankenPHPImage(site.PHPVersion)) == nil); err != nil {
		return err
	}

	// WriteFrankenPHPQuadletDiff ensures the debug-tooling bind-mount sources
	// (user ini, xdebug, dump, devtools) exist before referencing them.
	unitName := podman.FrankenPHPContainerName(site.Name)
	changed, err := podman.WriteFrankenPHPQuadletDiff(site.Name, site.Path, site.PHPVersion, entrypoint, env)
	if err != nil {
		return fmt.Errorf("writing FrankenPHP quadlet: %w", err)
	}
	_ = podman.DaemonReloadFn()

	// Always Start (no-op if already running). If the quadlet content changed
	// (new PHP version, worker flip, new entrypoint) we also need to restart
	// so the running container picks up the change, otherwise the updated
	// image/exec sits unused until the next manual restart.
	if err := podman.StartUnit(unitName); err != nil {
		fmt.Printf("[WARN] starting FrankenPHP container: %v\n", err)
	}
	if changed {
		if err := podman.RestartUnit(unitName); err != nil {
			fmt.Printf("[WARN] restarting FrankenPHP container after quadlet change: %v\n", err)
		}
	}
	// systemctl start returns before the unit has settled, so the switch has to
	// look at what the container actually did rather than trust the start call.
	if err := frankenPHPUnitError(unitName, waitContainerRunningFn(unitName)); err != nil {
		return err
	}

	if site.Secured {
		if err := certs.SecureSite(site); err != nil {
			return fmt.Errorf("securing site: %w", err)
		}
	} else {
		if err := webserver.ApplySite(site); err != nil {
			return fmt.Errorf("generating FrankenPHP vhost: %w", err)
		}
	}

	_ = podman.WriteContainerHosts()

	if err := webserver.ReloadWithRetry(10 * time.Second); err != nil {
		return fmt.Errorf("nginx reload: %w", err)
	}

	if podman.AfterUnitChange != nil {
		podman.AfterUnitChange("site:" + site.Name)
	}

	return nil
}

// StopRuntimeWorkers and RecreateFPMWorkers let the cli package (which owns
// worker lifecycle) tear down a FrankenPHP site's workers before its per-site
// container is removed and rebuild them against the shared FPM container once
// the registry has been flipped to FPM. They mirror switchToFPM, wired at init
// the same way as StopSiteWorkers. Without them a demote leaves the workers'
// units still pointed at (and BindsTo) the removed FrankenPHP container, where
// heal can't recover them. StopRuntimeWorkers returns the names it stopped.
var (
	StopRuntimeWorkers func(site *config.Site) []string
	RecreateFPMWorkers func(site *config.Site, workers []string)
)

// DemoteFrankenPHPToFPM drops a FrankenPHP site back to the FPM runtime: it
// stops and tears down the per-site FrankenPHP container, clears the runtime in
// the registry and the project's .lerd.yaml, regenerates the normal fastcgi
// vhost, and recreates any running workers against the shared FPM container. It
// is the fallback the CLI takes (via runLink) when a site's PHP version is
// changed below the FrankenPHP minimum, mirrored here so the UI and MCP never
// silently upgrade PHP behind the user's back. The passed site is mutated to FPM.
func DemoteFrankenPHPToFPM(site *config.Site) error {
	wasNative := site.IsNative()
	var workers []string
	if StopRuntimeWorkers != nil {
		workers = StopRuntimeWorkers(site)
	}

	podman.RemoveFrankenPHPContainer(site.Name)

	site.Runtime = ""
	site.RuntimeWorker = false
	if err := config.AddSite(*site); err != nil {
		return fmt.Errorf("updating site registry: %w", err)
	}
	_ = config.SetProjectRuntime(site.Path, "", false)
	SyncEnvAfterRuntimeSwitch(site, wasNative)

	if site.Secured {
		if err := certs.SecureSite(*site); err != nil {
			return fmt.Errorf("regenerating SSL vhost: %w", err)
		}
	} else if err := webserver.ApplySite(*site); err != nil {
		return fmt.Errorf("regenerating vhost: %w", err)
	}

	if err := webserver.ReloadWithRetry(10 * time.Second); err != nil {
		return fmt.Errorf("nginx reload: %w", err)
	}

	if RecreateFPMWorkers != nil {
		RecreateFPMWorkers(site, workers)
	}
	return nil
}

// FinishCustomFPMLink performs post-registration steps for a PHP site whose
// runtime is "fpm-custom": build the per-site image from the project's
// Containerfile (FROM the lerd base, so it keeps php-fpm and the extensions),
// write a per-site FPM quadlet that reuses every lerd mount, start the
// container, and generate a normal fastcgi vhost pointing at it.
func FinishCustomFPMLink(site config.Site, containerCfg *config.ContainerConfig) error {
	_ = podman.WriteContainerHosts()

	fmt.Printf("Building custom FPM image for %s...\n", site.Name)
	if err := podman.BuildCustomImage(site.Name, site.Path, containerCfg); err != nil {
		return fmt.Errorf("building custom FPM image: %w", err)
	}
	podman.StoreContainerfileHash(site.Name, site.Path, containerCfg)

	if err := podman.WriteCustomFPMQuadlet(site.Name, site.PHPVersion); err != nil {
		return fmt.Errorf("writing custom FPM quadlet: %w", err)
	}
	// Start first so the freshly generated unit is loaded (RestartUnit on a
	// not-yet-active unit races the quadlet generator), then restart so a
	// rebuilt image is picked up instead of the container lingering on the old
	// build. StartUnit is a no-op when already running.
	unitName := podman.CustomFPMContainerName(site.Name)
	if err := podman.StartUnit(unitName); err != nil {
		fmt.Printf("[WARN] starting custom FPM container: %v\n", err)
	} else {
		_ = podman.RestartUnit(unitName)
	}

	if site.Secured {
		if err := certs.SecureSite(site); err != nil {
			return fmt.Errorf("securing site: %w", err)
		}
	} else if err := webserver.ApplySite(site); err != nil {
		return fmt.Errorf("generating vhost: %w", err)
	}

	_ = podman.WriteContainerHosts()
	if err := webserver.ReloadWithRetry(10 * time.Second); err != nil {
		return fmt.Errorf("nginx reload: %w", err)
	}
	if podman.AfterUnitChange != nil {
		podman.AfterUnitChange("site:" + site.Name)
	}
	return nil
}

// FinishHostProxyLink performs the post-registration steps for a host-proxy
// site: no container is built or started. It refreshes the host.containers.internal
// mapping (so nginx can reach the host), generates the proxy vhost, and reloads
// nginx. The dev-server process is started separately by the caller (in the cli
// package) because siteops must not import cli.
func FinishHostProxyLink(site config.Site) error {
	_ = podman.WriteContainerHosts()

	if site.Secured {
		if err := certs.SecureSite(site); err != nil {
			return fmt.Errorf("securing site: %w", err)
		}
	} else {
		if err := webserver.ApplySite(site); err != nil {
			return fmt.Errorf("generating host-proxy vhost: %w", err)
		}
	}

	if err := webserver.ReloadWithRetry(10 * time.Second); err != nil {
		return fmt.Errorf("nginx reload: %w", err)
	}

	if podman.AfterUnitChange != nil {
		podman.AfterUnitChange("site:" + site.Name)
	}

	return nil
}

// runCustomContainer starts the site's container, restarting a running one when
// its image was just rebuilt: a start would leave it on the old image.
func runCustomContainer(siteName string, rebuilt bool) error {
	unit := podman.CustomContainerName(siteName)
	if rebuilt {
		if status, err := podman.UnitStatus(unit); err == nil && status == "active" {
			return podman.RestartUnit(unit)
		}
	}
	return podman.StartUnit(unit)
}

// FinishCustomLink performs the post-registration steps for a custom container
// site: build the image, write a dedicated quadlet, generate a proxy vhost,
// update container hosts, and reload nginx.
func FinishCustomLink(site config.Site, containerCfg *config.ContainerConfig) error {
	rebuilt, err := podman.EnsureCustomImage(site.Name, site.Path, containerCfg)
	if err != nil {
		return fmt.Errorf("building custom image: %w", err)
	}

	// Pre-create the shared hosts file before writing the unit so that the
	// macOS WriteContainerUnit helper (which calls os.MkdirAll on every volume
	// source path) does not create a directory at the hosts-file path if the
	// file doesn't exist yet.  WriteFPMQuadlet does the same pre-creation step.
	_ = podman.WriteContainerHosts()

	if err := podman.WriteCustomContainerQuadlet(site.Name, site.Path, site.ContainerPort); err != nil {
		return fmt.Errorf("writing custom quadlet: %w", err)
	}
	_ = podman.DaemonReloadFn()

	// Start the custom container so the site is immediately reachable.
	if err := runCustomContainer(site.Name, rebuilt); err != nil {
		fmt.Printf("[WARN] starting custom container: %v\n", err)
	}

	if site.Secured {
		if err := certs.SecureSite(site); err != nil {
			return fmt.Errorf("securing site: %w", err)
		}
	} else {
		if err := webserver.ApplySite(site); err != nil {
			return fmt.Errorf("generating custom vhost: %w", err)
		}
	}

	_ = podman.WriteContainerHosts()

	if err := webserver.ReloadWithRetry(10 * time.Second); err != nil {
		return fmt.Errorf("nginx reload: %w", err)
	}

	if podman.AfterUnitChange != nil {
		podman.AfterUnitChange("site:" + site.Name)
	}

	return nil
}
