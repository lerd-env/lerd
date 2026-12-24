package cli

import (
	"context"
	"fmt"
	"html"
	"io"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/geodro/lerd/internal/config"
	"github.com/geodro/lerd/internal/dashboard"
	"github.com/geodro/lerd/internal/envfile"
	"github.com/geodro/lerd/internal/feedback"
	gitpkg "github.com/geodro/lerd/internal/git"
	"github.com/geodro/lerd/internal/lifecycle"
	phpDet "github.com/geodro/lerd/internal/php"
	"github.com/geodro/lerd/internal/podman"
	"github.com/geodro/lerd/internal/siteinfo"
	"github.com/geodro/lerd/internal/siteops"
	lerdSystemd "github.com/geodro/lerd/internal/systemd"
	"github.com/geodro/lerd/internal/webserver"
	"github.com/spf13/cobra"
)

// NewPauseCmd returns the pause command.
func NewPauseCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "pause [site]",
		Short: "Pause a site: stop its workers and replace the vhost with a landing page",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			if dir, root, err := projectRootAtCwd(args); err != nil || root != nil {
				if err != nil {
					return err
				}
				feedback.Begin()
				return eachProjectSite(dir, root, PauseSite)
			}
			name, err := resolveSiteName(args)
			if err != nil {
				return err
			}
			feedback.Begin()
			return PauseSite(name)
		},
	}
}

// NewUnpauseCmd returns the unpause command.
func NewUnpauseCmd() *cobra.Command {
	return &cobra.Command{
		Use:     "unpause [site]",
		Aliases: []string{"resume"},
		Short:   "Resume a paused site: restore its vhost and restart previously running workers",
		Args:    cobra.MaximumNArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			if dir, root, err := projectRootAtCwd(args); err != nil || root != nil {
				if err != nil {
					return err
				}
				feedback.Begin()
				return eachProjectSite(dir, root, UnpauseSite)
			}
			name, err := resolveSiteName(args)
			if err != nil {
				return err
			}
			feedback.Begin()
			return UnpauseSite(name)
		},
	}
}

// PauseSite stops all running workers for the site, replaces its nginx vhost with a
// landing page, and marks it paused in the registry.
func PauseSite(name string) error {
	unlock, _ := lockSitePause(name, true)
	defer unlock()
	site, err := config.FindSite(name)
	if err != nil {
		return fmt.Errorf("site %q not found", name)
	}
	if site.Paused {
		feedback.Line(name + " is already paused")
		return nil
	}

	running := stopSiteWorkersForPause(site)

	// Stop the custom container when pausing a custom container site.
	if site.IsCustomContainer() {
		_ = podman.StopUnit(podman.CustomContainerName(site.Name))
	}
	if site.IsFrankenPHP() {
		_ = podman.StopUnit(podman.FrankenPHPContainerName(site.Name))
	}
	if site.IsCustomFPM() {
		_ = podman.StopUnit(podman.CustomFPMContainerName(site.Name))
	}

	// Strip the container's quadlet [Install] so a paused runtime site's
	// container doesn't come back at the next login via the podman generator.
	// StopUnit above only stops the running instance; the generator re-wires an
	// [Install]-bearing quadlet into default.target.wants on every boot.
	if setSiteContainerAutostart(site, false) {
		_ = podman.DaemonReloadFn()
	}

	// Release the share ports while paused. The stored ports are preserved so
	// unpause restores the same addresses.
	LANShareStopServer(site.Name)
	PublicShareStopServer(site.Name)

	if err := writePausedHTML(site); err != nil {
		return fmt.Errorf("writing paused page: %w", err)
	}

	if err := webserver.ApplyPausedSite(*site); err != nil {
		return fmt.Errorf("generating paused vhost: %w", err)
	}

	site.Paused = true
	site.PausedWorkers = running
	if err := config.SetSitePaused(site.Name, true, running); err != nil {
		return fmt.Errorf("updating registry: %w", err)
	}

	pauseWorktrees(site)

	pauseNginxReload("")

	feedback.Start("pausing " + name).OK(feedback.Val(site.PrimaryDomain()))

	autoStopUnusedServices()
	autoStopUnusedFPMs()

	return nil
}

// stopSiteWorkersForPause stops the site's running workers and plugin
// processes and returns their names, for unpause to start again.
func stopSiteWorkersForPause(site *config.Site) []string {
	running := collectRunningWorkers(site)
	stopWorkersByName(site, running)
	// Every unit goes, so lerd start can't run a failed one while paused;
	// only the running ones come back on unpause.
	procs := runningSiteProcesses(site)
	removeSiteProcesses(site.Name)
	return append(running, procs...)
}

// resumeSiteWorkers starts again the workers and plugin processes a pause or
// an idle suspend stopped.
func resumeSiteWorkers(site *config.Site, workers []string, phpVersion string) {
	resumeWorkersByName(site, workers, phpVersion)
	resumeSiteProcesses(site, workers)
}

// siteContainerUnit returns the per-site container unit name for a
// runtime-backed site (FrankenPHP, custom container, custom FPM), or "" for a
// plain FPM site that runs in the shared container and has no dedicated unit.
func siteContainerUnit(site *config.Site) string {
	switch {
	case site.IsCustomContainer():
		return podman.CustomContainerName(site.Name)
	case site.IsFrankenPHP():
		return podman.FrankenPHPContainerName(site.Name)
	case site.IsCustomFPM():
		return podman.CustomFPMContainerName(site.Name)
	}
	return ""
}

// setSiteContainerAutostart strips (on=false) or restores (on=true) the
// [Install] section of a site container's quadlet, the same lever `lerd
// autostart` uses globally, so a paused runtime site's container stops
// autostarting at boot. Restoring is gated on the global autostart flag so
// unpause never re-arms a container the user disabled globally. Returns whether
// the file changed. No-op when the site has no container quadlet (plain FPM, or
// the macOS plist path). Caller daemon-reloads when it returns true.
func setSiteContainerAutostart(site *config.Site, on bool) bool {
	unit := siteContainerUnit(site)
	if unit == "" {
		return false
	}
	return podman.SetQuadletAutostart(unit, on)
}

// unpauseWriteCustomFPM rewrites a custom-FPM site's quadlet, a seam for tests.
var unpauseWriteCustomFPM = podman.WriteCustomFPMQuadlet

// pauseNginxReload is the nginx reload pause and unpause use, a seam for tests.
var pauseNginxReload = webserver.ReloadOrWarn

// hostProxyEnvRefresh regenerates a site's .env by re-running `lerd env`. A
// package var so tests can stub the re-exec; production points it at runLerdEnvKeepingDB.
var hostProxyEnvRefresh = runLerdEnvKeepingDB

// refreshHostProxyEnvOnResume regenerates the .env of a site that reaches services
// over loopback as it unpauses, so a published port that moved while it was paused
// is picked up before its dev server comes back. Container sites reach services by
// name on the unchanged internal port, so this no-ops for them.
// Reports whether a refresh ran.
func refreshHostProxyEnvOnResume(site *config.Site, mode string) bool {
	if site == nil || !usesLoopbackServicesIn(site, mode) {
		return false
	}
	announceKeptDBs([]config.Site{*site})
	if err := hostProxyEnvRefresh(site.Path); err != nil {
		feedback.Warn("refreshing host-proxy env on resume: %v", err)
	}
	return true
}

// ensureSitePHP brings up the PHP a site being linked or resumed needs, installing
// it when it was removed. A failed build is only an error when there is no earlier
// image to serve from.
func ensureSitePHP(version string, w io.Writer) error {
	if !lifecycle.FPMContainersWanted() {
		return bringUpNativePHP(version, w)
	}
	err := ensureFPMQuadletTo(version, w)
	if err == nil || !fpmImageExistsFn(version) {
		return err
	}
	feedback.Warn("ensuring FPM for PHP %s: %v", version, err)
	return startUnit(podman.FPMUnitName(version))
}

// resumePHPVersion is the PHP a resuming site runs on, within the range linking
// would hold it to. A custom-FPM site's comes from its Containerfile and is never
// re-detected.
func resumePHPVersion(site *config.Site) string {
	if !siteops.ServedByFPM(*site) || site.IsCustomFPM() {
		return site.PHPVersion
	}
	link := siteops.DetectSiteVersions(site.Path, site.Framework, site.PHPVersion, site.NodeVersion)
	return phpDet.ResumeVersion(site.Path, link.PHPMin, link.PHPMax, site.PHPVersion)
}

// ensureResumePHPs brings up every PHP a resuming site and its worktrees need,
// before anything is restored, so a failure leaves the whole site paused.
func ensureResumePHPs(site *config.Site, phpVersion string) error {
	var versions []string
	// A custom-FPM site runs its own container, not the shared one.
	if !site.IsCustomFPM() && phpVersion != "" {
		versions = append(versions, phpVersion)
	}
	worktrees, _ := gitpkg.DetectWorktrees(site.Path, site.PrimaryDomain())
	for _, wt := range worktrees {
		if v := config.WorktreePHPVersion(wt.Path, phpVersion); v != phpVersion && !slices.Contains(versions, v) {
			versions = append(versions, v)
		}
	}
	for _, v := range versions {
		if err := ensureSitePHP(v, os.Stdout); err != nil {
			return fmt.Errorf("%s stays paused, PHP %s could not be brought up: %w", site.Name, v, err)
		}
	}
	return nil
}

// UnpauseSite restores the site's nginx vhost, restarts any workers that were
// running when the site was paused, and clears the paused state.
func UnpauseSite(name string) error {
	unlock, _ := lockSitePause(name, true)
	defer unlock()
	site, err := config.FindSite(name)
	if err != nil {
		return fmt.Errorf("site %q not found", name)
	}
	if !site.Paused {
		feedback.Line(name + " is not paused")
		return nil
	}

	phpVersion := resumePHPVersion(site)
	if siteops.ServedByFPM(*site) {
		if err := ensureResumePHPs(site, phpVersion); err != nil {
			return err
		}
	}

	if err := ensureSiteNode(*site, cliReporter{}); err != nil {
		return fmt.Errorf("%s stays paused: %w", site.Name, err)
	}

	// Pool and ini switches rewrite only running custom-FPM sites, so a paused
	// one is brought up to date here, before the autostart below is re-armed.
	if site.IsCustomFPM() {
		if err := unpauseWriteCustomFPM(site.Name, site.PHPVersion); err != nil {
			feedback.Warn("updating the quadlet for %s: %v", site.Name, err)
		}
	}

	// A rebuild and an update leave a paused site's quadlet alone.
	if site.IsCustomContainer() {
		refreshCustomQuadlet(*site)
	}

	// Re-arm the container's quadlet [Install] that PauseSite stripped, before
	// starting it, so it autostarts at login again. Gated on the global autostart
	// flag inside the helper, so unpause never re-arms a globally-disabled site.
	if setSiteContainerAutostart(site, true) {
		_ = podman.DaemonReloadFn()
	}

	switch {
	case site.IsCustomContainer():
		// Start the custom container and restore the proxy vhost.
		_ = podman.StartUnit(podman.CustomContainerName(site.Name))
		if err := webserver.ApplySite(*site); err != nil {
			return fmt.Errorf("restoring custom vhost: %w", err)
		}
	case site.IsHostProxy():
		// No container; the dev-server worker is restarted below from
		// PausedWorkers. Just restore the proxy vhost.
		if err := webserver.ApplySite(*site); err != nil {
			return fmt.Errorf("restoring host-proxy vhost: %w", err)
		}
		// pauseWorktrees swapped each worktree to the paused page; the PHP
		// unpauseWorktrees below never runs for host-proxy sites, so restore
		// their host-proxy vhosts and dev servers here.
		unpauseHostProxyWorktrees(site)
	case site.IsFrankenPHP():
		// Paused through the move to the host, its container predates the loopback
		// port; publishing starts it, and a second start would replace it again.
		if !webserver.OnHost() || !publishFrankenPHP(*site) {
			_ = podman.StartUnit(podman.FrankenPHPContainerName(site.Name))
		}
		if err := webserver.ApplySite(*site); err != nil {
			return fmt.Errorf("restoring FrankenPHP vhost: %w", err)
		}
	default:
		if site.IsCustomFPM() {
			// Per-site FPM container; the shared lerd-php<ver>-fpm is not used.
			_ = podman.StartUnit(podman.CustomFPMContainerName(site.Name))
		}

		// The vhost follows the version the project pins now, which may have
		// changed while the site was paused.
		serving := *site
		serving.PHPVersion = phpVersion
		if err := webserver.ApplySite(serving); err != nil {
			return fmt.Errorf("restoring vhost: %w", err)
		}

		unpauseWorktrees(site, phpVersion)
	}

	// Commands and workers resolve the version from the registry.
	if phpVersion != site.PHPVersion {
		site.PHPVersion = phpVersion
		if err := config.AddSite(*site); err != nil {
			return fmt.Errorf("updating registry: %w", err)
		}
	}

	// Restart the per-worktree workers PauseSite stopped (Vite). Universal across
	// runtimes; a no-op for host-proxy, whose worktree dev servers are restored by
	// unpauseHostProxyWorktrees above.
	restartWorktreeWorkers(site, phpVersion)
	resumePausedWorktrees(site)

	pauseNginxReload("")

	startServicesForSite(site.Path)

	// A port move that landed while this site was paused skipped it (the follow
	// excludes paused sites), so a host-proxy site's .env can still point at a
	// vacated published port. Regenerate before the dev server resumes below.
	resumeMode := config.PHPRuntimeContainer
	if cfg, err := config.LoadGlobal(); err == nil {
		resumeMode = cfg.PHPRuntimeMode()
	}
	refreshHostProxyEnvOnResume(site, resumeMode)

	resumeSiteWorkers(site, site.PausedWorkers, phpVersion)

	site.Paused = false
	site.PausedWorkers = nil
	if err := config.SetSitePaused(site.Name, false, nil); err != nil {
		return fmt.Errorf("updating registry: %w", err)
	}

	if site.LANPort != 0 {
		if _, err := LANShareStart(site.Name); err != nil {
			feedback.Warn("restoring LAN share: %v", err)
		}
	}
	if site.PublicPort != 0 {
		if _, err := PublicShareStart(site.Name); err != nil {
			feedback.Warn("restoring public share: %v", err)
		}
	}
	restoreCheckoutShares(site)

	// The shared paused.html is left in place for other paused sites.

	feedback.Start("resuming " + name).OK(feedback.Val(site.PrimaryDomain()))
	return nil
}

// ensureServicesForCwd starts any services referenced in the site's .env that
// are not already running. When the site is paused it prints a notice; when it
// is active it starts any missing services silently.
func ensureServicesForCwd(cwd string) {
	site, err := config.FindSiteByPath(cwd)
	if err != nil {
		return
	}
	siteName := ""
	if site.Paused {
		siteName = site.Name
	}
	startServicesForSiteNoticed(cwd, siteName)
}

// ensureServiceRunningFn is the service-start seam startServicesForSiteNoticed
// uses, so tests can exercise the notice path without touching podman.
var ensureServiceRunningFn = ensureServiceRunning

// startServicesForSite reads the site's .env file and ensures every lerd service
// it references is running. Called when resuming a paused site.
func startServicesForSite(sitePath string) {
	startServicesForSiteNoticed(sitePath, "")
}

// EnsureSiteServices brings back the services the site's .env references and
// waits until each is ready, for the watcher after a wake. A service the user
// stopped or the idle engine put to sleep stays down; it gives up once ctx ends.
func EnsureSiteServices(ctx context.Context, sitePath string) {
	for _, name := range siteServiceNames(sitePath) {
		if ctx.Err() != nil || config.IsStopped() {
			return
		}
		if config.ServiceIsPaused(name) || config.ServiceIsIdleSuspended(name) {
			continue
		}
		if err := ensureServiceRunningFn(name); err != nil {
			feedback.WarnOn(os.Stderr, "could not start %s: %v", name, err)
		}
	}
}

// siteServiceNames lists the lerd services the site's .env references.
// A service the user removed stays removed: the dashboard offers it back,
// and warning about it on every php or composer run is only noise.
func siteServiceNames(sitePath string) []string {
	envFile, _ := config.EnvFileFor(sitePath)
	envData, err := os.ReadFile(filepath.Join(sitePath, envFile))
	if err != nil {
		return nil
	}
	envContent := string(envData)

	candidates := knownServices()
	if customs, cErr := config.ListCustomServices(); cErr == nil {
		for _, c := range customs {
			candidates = append(candidates, c.Name)
		}
	}
	var names []string
	for _, name := range candidates {
		if envfile.ReferencesContainer(envContent, name) && !config.ServiceIsRemoved(name) {
			names = append(names, name)
		}
	}
	return names
}

// startServicesForSiteNoticed is like startServicesForSite but prints a header
// notice (using siteName) only when at least one service actually needs starting.
// Pass an empty siteName to suppress the header.
func startServicesForSiteNoticed(sitePath, siteName string) {
	headerPrinted := false
	for _, name := range siteServiceNames(sitePath) {
		if siteName != "" && !headerPrinted {
			if status, _ := podman.UnitStatus("lerd-" + name); status != "active" {
				fmt.Fprintf(os.Stderr, "[lerd] site %q is paused — starting required services...\n", siteName)
				headerPrinted = true
			}
		}
		if err := ensureServiceRunningFn(name); err != nil {
			feedback.WarnOn(os.Stderr, "could not start %s: %v", name, err)
		}
	}
}

// CollectRunningWorkerNames returns the names of active workers for the site,
// including stripe. Used to snapshot what to bring back after a restart.
func CollectRunningWorkerNames(site *config.Site) []string {
	return collectRunningWorkers(site)
}

// collectRunningWorkers returns the names of all active or restarting workers
// for the site. Uses IsServiceActiveOrRestarting so crash-looping workers are
// also detected and can be stopped on unlink/pause.
func collectRunningWorkers(site *config.Site) []string {
	var active []string

	// Enumerate the framework's workers through podman.UnitStatus, not
	// systemd.IsServiceActiveOrRestarting: that is a no-op stub on darwin.
	if fw, ok := config.GetFrameworkForDir(site.Framework, site.Path); ok && fw.Workers != nil {
		names := make([]string, 0, len(fw.Workers))
		for wName := range fw.Workers {
			names = append(names, wName)
		}
		sort.Strings(names)
		states := siteinfo.AllUnitStates()
		for _, wName := range names {
			units := append([]string{config.WorkerUnit(wName, site.Name, "")}, instanceWorkerUnits(site.Name, site.Path, wName)...)
			// Scheduled workers' .service sits at inactive between timer firings.
			if slices.ContainsFunc(units, func(unit string) bool {
				return unitIsActiveOrActivating(unit) || timerIsActive(states, unit)
			}) {
				active = append(active, wName)
			}
		}
	}

	// Stripe is not a framework worker — check it separately.
	if unitIsActiveOrActivating("lerd-stripe-" + site.Name) {
		active = append(active, "stripe")
	}

	// Host-proxy sites supervise a single "app" dev-server worker that is
	// neither a framework worker nor in proj.Workers, and on macOS lives as a
	// launchd plist rather than a SystemdUserDir .service file (so the orphan
	// scan below won't see it). Check it explicitly.
	if site.IsHostProxy() && unitIsActiveOrActivating(hostProxyWorkerUnit(site.Name)) {
		active = append(active, hostProxyWorkerName)
	}

	// Detect orphaned workers — running units with no framework definition.
	known := make(map[string]bool, len(active))
	for _, a := range active {
		known[a] = true
	}
	active = append(active, lerdSystemd.FindOrphanedWorkers(site.Name, known)...)

	return active
}

// collectRunningWorktreeWorkers returns the workers running for the worktree at
// wtPath under its own lerd-<w>-<site>-<wtBase> units. The worktree's definition
// names them, so a worker only the branch declares counts too.
func collectRunningWorktreeWorkers(site *config.Site, wtPath string) []string {
	wtBase := config.WorktreeUnitSlug(filepath.Base(wtPath))
	clash := site.WorktreeInstanceClash(wtPath)
	if clash.OwnUnits {
		return nil
	}
	var active []string
	states := siteinfo.AllUnitStates()
	for wName, w := range worktreeWorkerDefs(site, wtPath) {
		if clash.Taken() && w.IsPerInstance() {
			continue
		}
		units := []string{config.WorkerUnit(wName, site.Name, wtBase)}
		for _, inst := range config.DeclaredInstanceNames(site.Path) {
			units = append(units, config.WorktreeInstanceWorkerUnit(wName, site.Name, inst, wtBase))
		}
		if slices.ContainsFunc(units, func(unit string) bool {
			return unitIsActiveOrActivating(unit) || timerIsActive(states, unit)
		}) {
			active = append(active, wName)
		}
	}
	sort.Strings(active)
	return active
}

// timerIsActive answers from the cached unit snapshot, not a per-unit DBus call:
// the idle engine asks for every suspended worker each tick, and per-unit lookups
// were the daemon's largest source of idle wakeups.
func timerIsActive(states map[string]string, unit string) bool {
	return states[unit+".timer"] == "active"
}

// unitIsActiveOrActivating routes through podman.UnitStatus so the check
// works on macOS too (UnitLifecycle is the darwin service manager, which
// reads launchctl). systemd.IsServiceActiveOrRestarting falls through to
// the DBus stub on darwin and always reports "inactive".
func unitIsActiveOrActivating(unit string) bool {
	state, _ := podman.UnitStatus(unit)
	return state == "active" || state == "activating"
}

// stopWorkersByName stops the named workers of a site. Each unit is torn down
// first and one daemon-reload follows for all of them, instead of one each.
func stopWorkersByName(site *config.Site, workers []string) {
	removed := false
	for _, w := range workers {
		if w != "stripe" {
			removed = tearDownWorker(site.Name, site.Path, "", w) || removed
			continue
		}
		if step, err := removeWorkerUnit("lerd-stripe-"+site.Name, "stripe listener"); err == nil {
			step.OK("")
			removed = true
		}
	}
	if err := podman.DaemonReloadIfNeeded(removed); err != nil {
		feedback.Warn("daemon-reload: %v", err)
	}
}

// waitForDevServerFn blocks until a host-proxy site's dev server listens, or
// starts building, when its build page takes over; a seam so a test records
// the wait rather than dialling a port.
var waitForDevServerFn = func(site *config.Site) {
	if port := hostProxyResumeWaitPort(site); port > 0 {
		waitForServeOrBuild(site.Path, port, 60*time.Second)
	}
}

// resumeWorkersByName writes every unit, reloads once, then starts the dev server
// and, once it listens, the rest, since a Stripe listener calls the app. A new
// resumable kind must be taught to idleWorkerResumable too.
func resumeWorkersByName(site *config.Site, workers []string, phpVersion string) {
	var batch []func() error
	var devServer func() error
	reload := false
	for _, name := range workers {
		if !idleWorkerResumable(site, name) {
			continue
		}
		if name == "stripe" {
			changed, start, err := prepareStripeStart(site.Name, site.Path, config.SiteURL(site.PrimaryDomain(), site.Secured))
			if err != nil {
				continue
			}
			reload = reload || changed
			batch = append(batch, start)
			continue
		}
		if name != hostProxyWorkerName {
			fw, _ := config.GetFrameworkForDir(site.Framework, site.Path)
			for _, inst := range workerInstances(site.Name, site.Path, name, fw.Workers[name]) {
				l, _ := prepareWorkerStart(site.Name, site.Path, inst, phpVersion, name, fw.Workers[name])
				if l == nil {
					continue
				}
				reload = reload || l.reload
				// Waking restores what was running, which is not a new choice to record.
				batch = append(batch, func() error { return launchWorker(l, false) })
			}
			continue
		}
		// The dev server comes from the proxy block, not the project's worker list.
		proj, _ := config.LoadProjectConfig(site.Path)
		proxy := config.ProjectProxy(site.Path, proj)
		if proxy == nil {
			continue
		}
		l, err := prepareHostProxyStart(site, proxy)
		if err != nil {
			feedback.Warn("dev server not started: %v", err)
		}
		if l == nil {
			continue
		}
		reload = reload || l.reload
		devServer = func() error { return launchWorker(l, false) }
	}
	if err := podman.DaemonReloadIfNeeded(reload); err != nil {
		feedback.Warn("daemon-reload: %v", err)
	}
	if devServer != nil && devServer() == nil {
		waitForDevServerFn(site)
	}
	for _, start := range batch {
		start() //nolint:errcheck
	}
}

// pausedPageHTML is the static HTML for the shared paused-site landing page.
// A single file is served for all paused sites; JavaScript reads the hostname
// and calls the correct unpause API endpoint.
var pausedPageHTML = `<!DOCTYPE html>
<html lang="en">
<head>
  <meta charset="utf-8">
  <meta name="viewport" content="width=device-width, initial-scale=1">
  <title>Site Paused — Lerd</title>
  <style>
` + webserver.StatusPageFrameCSS + webserver.StatusPageTextCSS + webserver.StatusPageButtonCSS + `    .btn-primary { background: #FF2D20; color: #fff; }
    .btn-primary:hover:not(:disabled) { background: #e02419; }
    .btn-primary:disabled { background: #374151; cursor: not-allowed; color: #9ca3af; }
    .btn-secondary { background: #262a36; color: #e5e7eb; border: 1px solid #2d3142; }
    .btn-secondary:hover { background: #2d3142; }
  </style>
</head>
<body>
  <div class="card">
    ` + webserver.StatusPageLogo + `
    <h1>Site Paused</h1>
    <p class="host" id="host"></p>
    <p>This site has been paused. Resume it to restore the application and restart any workers.</p>
    <div class="actions">
      <button id="btn" class="btn-primary" onclick="resume()">Resume</button>
      <a href="` + dashboard.DirectURL + `" class="btn-secondary">Dashboard</a>
    </div>
  </div>
  <script>
    document.getElementById('host').textContent = location.hostname;
    async function resume() {
      const btn = document.getElementById('btn');
      btn.disabled = true;
      btn.textContent = 'Resuming\u2026';
      try {
        const r = await fetch('http://127.0.0.1:7073/api/sites/' + location.hostname + '/unpause', { method: 'POST' });
        const data = await r.json();
        if (data.ok) {
          btn.textContent = 'Redirecting\u2026';
          setTimeout(() => location.reload(), 1200);
        } else {
          throw new Error(data.error || 'unknown error');
        }
      } catch (e) {
        btn.disabled = false;
        btn.textContent = 'Resume';
        alert('Error: ' + e.message);
      }
    }
  </script>
</body>
</html>
`

// writePausedHTML ensures the shared paused landing page exists.
func writePausedHTML(_ *config.Site) error {
	dir := config.PausedDir()
	if err := os.MkdirAll(dir, 0755); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, "paused.html"), []byte(pausedPageHTML), 0644)
}

// WakingPage is the landing page served while something idle-suspend put to
// sleep starts back up: a site (its dev server or its services) or a service
// dashboard. Unlike the paused page it has no Resume button: the request that
// loaded it already drove the wake, so it just auto-refreshes (native meta
// refresh) until the reload lands on the live page. label names what is waking;
// empty shows the page's own host.
func WakingPage(label string) string {
	return strings.Replace(wakingPageHTML, "{{label}}", html.EscapeString(label), 1)
}

var wakingPageHTML = `<!DOCTYPE html>
<html lang="en">
<head>
  <meta charset="utf-8">
  <meta name="viewport" content="width=device-width, initial-scale=1">
  <meta http-equiv="refresh" content="1">
  <title>Waking up</title>
  <style>
` + webserver.StatusPageFrameCSS + `    .spinner {
      width: 40px;
      height: 40px;
      margin: 0 auto 1.25rem;
      border: 3px solid #2d3142;
      border-top-color: #FF2D20;
      border-radius: 50%;
      animation: spin 0.8s linear infinite;
    }
    @keyframes spin { to { transform: rotate(360deg); } }
    h1 { font-size: 1.2rem; font-weight: 600; margin: 0 0 0.5rem; }
    .host {
      font-size: 0.85rem;
      color: #FF2D20;
      font-family: ui-monospace, 'Cascadia Code', monospace;
      margin: 0 0 1rem;
      word-break: break-all;
    }
    p { font-size: 0.85rem; color: #9ca3af; margin: 0; line-height: 1.5; }
  </style>
</head>
<body>
  <div class="card">
    <div class="spinner"></div>
    <h1>Waking up</h1>
    <p class="host" id="host">{{label}}</p>
    <p>This was idle and is starting back up. This page refreshes automatically.</p>
  </div>
  <script>var h = document.getElementById('host'); if (!h.textContent) h.textContent = location.hostname;</script>
</body>
</html>
`

// writeWakingHTML ensures the shared idle-waking landing page exists in the same
// directory as the paused page.
func writeWakingHTML(_ *config.Site) error {
	dir := config.PausedDir()
	if err := os.MkdirAll(dir, 0755); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, "waking.html"), []byte(WakingPage("")), 0644)
}

// pauseWorktrees generates paused HTML and nginx vhosts for every worktree of
// a site that is being paused. The resume button on each worktree page unpauses
// the parent site (which restores all worktree vhosts as well).
func pauseWorktrees(site *config.Site) {
	worktrees, err := gitpkg.DetectWorktrees(site.Path, site.PrimaryDomain())
	if err != nil || len(worktrees) == 0 {
		return
	}
	for _, wt := range worktrees {
		// Record what runs first, so unpause restarts it like the main checkout's.
		running := collectRunningWorktreeWorkers(site, wt.Path)
		if err := config.AddPausedWorkers(site.Name, config.WorktreeUnitSlug(filepath.Base(wt.Path)), running); err != nil {
			feedback.Warn("recording worktree workers %s: %v", wt.Domain, err)
		}
		// Stop the worktree's own workers so a paused site does no background work,
		// matching the main checkout. Covers per-worktree workers (Vite) and a
		// host-proxy worktree's dev server (which also frees its host port). The
		// unit suffix is the slugged checkout basename, so pass that.
		if err := StopAllWorkersForWorktree(site.Name, filepath.Base(wt.Path)); err != nil {
			feedback.Warn("stopping worktree workers %s: %v", wt.Domain, err)
		}
		if err := writePausedWorktreeHTML(wt, site); err != nil {
			feedback.Warn("paused page for worktree %s: %v", wt.Domain, err)
			continue
		}
		if err := webserver.ApplyPausedWorktree(wt.Domain, site.PrimaryDomain(), config.PausedDir(), site.Secured); err != nil {
			feedback.Warn("paused vhost for worktree %s: %v", wt.Domain, err)
		}
	}
}

// unpauseHostProxyWorktrees restores the host-proxy vhost and dev server for
// every worktree of a site that has just been unpaused. SetupHostProxyWorktree
// mirrors the parent's proxy config (registry fallback), so it works even when
// the worktree checkout has no .lerd.yaml of its own.
func unpauseHostProxyWorktrees(site *config.Site) {
	worktrees, err := gitpkg.DetectWorktrees(site.Path, site.PrimaryDomain())
	if err != nil || len(worktrees) == 0 {
		return
	}
	for _, wt := range worktrees {
		if err := SetupHostProxyWorktree(*site, wt.Path, wt.Domain); err != nil {
			feedback.Warn("restoring worktree %s: %v", wt.Domain, err)
		}
	}
}

// unpauseWorktrees restores the normal nginx vhosts for every worktree of a
// site that has just been unpaused and removes their paused HTML files.
func unpauseWorktrees(site *config.Site, phpVersion string) {
	worktrees, err := gitpkg.DetectWorktrees(site.Path, site.PrimaryDomain())
	if err != nil || len(worktrees) == 0 {
		return
	}
	for _, wt := range worktrees {
		effectivePHP := config.WorktreePHPVersion(wt.Path, phpVersion)
		var vhostErr error
		if site.Secured {
			vhostErr = webserver.ApplyWorktree(wt.Domain, wt.Path, effectivePHP, site.PrimaryDomain(), site.Name, wt.Branch, true)
		} else {
			vhostErr = webserver.ApplyWorktree(wt.Domain, wt.Path, effectivePHP, "", site.Name, wt.Branch, false)
		}
		if vhostErr != nil {
			feedback.Warn("restoring worktree vhost %s: %v", wt.Domain, vhostErr)
		}
	}
}

// restartWorktreeWorkers restarts every worktree's per-worktree workers (e.g.
// Vite) that PauseSite stopped, using the same opt-in path that started them on
// worktree add. No-op for worktrees with no framework per-worktree workers.
func restartWorktreeWorkers(site *config.Site, phpVersion string) {
	worktrees, err := gitpkg.DetectWorktrees(site.Path, site.PrimaryDomain())
	if err != nil || len(worktrees) == 0 {
		return
	}
	for _, wt := range worktrees {
		AutoStartOptedInWorktreeWorkers(site, wt.Path, config.WorktreePHPVersion(wt.Path, phpVersion))
	}
}

// writePausedWorktreeHTML ensures the shared paused landing page exists (same file).
func writePausedWorktreeHTML(_ gitpkg.Worktree, parent *config.Site) error {
	return writePausedHTML(parent)
}

// resumePausedWorktree restarts the workers a pause recorded for a worktree; a
// seam so a test records it instead of writing units.
var resumePausedWorktree = ResumeWorktreeWorkersForIdle

// resumePausedWorktrees restarts each worktree's recorded workers, the ones
// restartWorktreeWorkers does not start because they are not opted in.
func resumePausedWorktrees(site *config.Site) {
	if len(site.PausedWorktreeWorkers) == 0 {
		return
	}
	worktrees, err := gitpkg.DetectWorktrees(site.Path, site.PrimaryDomain())
	if err != nil {
		return
	}
	for _, wt := range worktrees {
		if workers := site.PausedWorktreeWorkers[config.WorktreeUnitSlug(filepath.Base(wt.Path))]; len(workers) > 0 {
			resumePausedWorktree(site, wt.Path, workers)
		}
	}
}
