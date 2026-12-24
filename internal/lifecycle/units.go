package lifecycle

import (
	"path/filepath"
	"slices"
	"strings"

	"github.com/geodro/lerd/internal/config"
	gitpkg "github.com/geodro/lerd/internal/git"
	phpPkg "github.com/geodro/lerd/internal/php"
	"github.com/geodro/lerd/internal/platform"
	"github.com/geodro/lerd/internal/plugins"
	"github.com/geodro/lerd/internal/podman"
	"github.com/geodro/lerd/internal/services"
)

// CoreUnits returns the container units managed by lerd start/stop.
// Does not include lerd-ui or lerd-watcher — those are added separately in runStart.
// The configured default PHP version is ALWAYS included so the `php`, `composer`,
// and `laravel new` shims have a working FPM container even on a fresh install
// with zero registered sites. Other installed versions are only started when
// at least one site references them; unused versions are left stopped.
// FPMContainersWanted reports whether this install is served by the shared FPM
// containers. False under the native runtime, where PHP runs on the host and
// starting them would undo the teardown the switch performed.
func FPMContainersWanted() bool {
	cfg, err := config.LoadGlobal()
	if err != nil {
		return true
	}
	return cfg.PHPRuntimeMode() != config.PHPRuntimeNative
}

func CoreUnits() []string {
	cfg, _ := config.LoadGlobal()
	units := []string{podman.WebServerUnit}
	if cfg == nil || cfg.DNS.Enabled {
		units = append([]string{"lerd-dns"}, units...)
	}
	// Under the native runtime PHP runs on the host, so the shared FPM
	// containers have nothing to serve and starting them would undo the
	// teardown the runtime switch performed. nginx still serves every site and
	// stays either way.
	if !FPMContainersWanted() {
		for _, v := range FrankenPHPWorktreeVersions() {
			units = append(units, podman.FPMUnitName(v))
		}
		return units
	}
	active := ActivePHPVersions()
	if cfg != nil && cfg.PHP.DefaultVersion != "" {
		active[cfg.PHP.DefaultVersion] = true
	}
	versions, _ := phpPkg.ListInstalled()
	for _, v := range versions {
		if !active[v] {
			continue
		}
		short := strings.ReplaceAll(v, ".", "")
		units = append(units, "lerd-php"+short+"-fpm")
	}
	return units
}

// InstalledCustomContainerUnits returns units for per-project custom containers
// and per-site FrankenPHP containers that have a unit file installed (plist on
// macOS, quadlet on Linux). These are started alongside FPM and services.
func InstalledCustomContainerUnits() []string {
	var units []string
	reg, err := config.LoadSites()
	if err != nil {
		return nil
	}
	for _, site := range reg.Sites {
		if site.Paused {
			continue
		}
		var unitName string
		switch {
		case site.IsCustomContainer():
			unitName = podman.CustomContainerName(site.Name)
		case site.IsFrankenPHP():
			unitName = podman.FrankenPHPContainerName(site.Name)
		case site.IsCustomFPM():
			unitName = podman.CustomFPMContainerName(site.Name)
		default:
			continue
		}
		// Use the platform-aware check (plist on macOS, .container quadlet on Linux)
		// rather than podman.QuadletInstalled which only checks for .container files
		// and always returns false on macOS where plists are used instead.
		if services.Mgr.ContainerUnitInstalled(unitName) {
			units = append(units, unitName)
		}
	}
	return units
}

// InstalledServiceUnits returns service units that have a unit file installed
// and have not been manually stopped by the user. Used for lerd start.
func InstalledServiceUnits() []string {
	var units []string
	for _, name := range installedServiceNames() {
		if !config.ServiceIsPaused(name) {
			units = append(units, "lerd-"+name)
		}
	}
	return units
}

// AllInstalledServiceUnits returns all service units that have a unit file
// installed, regardless of paused state. Used for lerd stop.
func AllInstalledServiceUnits() []string {
	var units []string
	for _, name := range installedServiceNames() {
		units = append(units, "lerd-"+name)
	}
	return units
}

// installedServiceNames lists the default and custom services with a unit file.
// While the default definitions are missing it goes by the units themselves, so
// a service installed earlier still starts and stops.
func installedServiceNames() []string {
	names := config.DefaultPresetNames()
	customs, _ := config.ListCustomServices()
	for _, svc := range customs {
		names = append(names, svc.Name)
	}
	if !config.DefaultPresetsCached() {
		for _, name := range podman.ListManagedServiceNames() {
			if !slices.Contains(names, name) {
				names = append(names, name)
			}
		}
	}
	return slices.DeleteFunc(names, func(name string) bool {
		return !services.Mgr.ContainerUnitInstalled("lerd-" + name)
	})
}

// RegisteredStripeUnits returns unit names for all lerd-stripe-* service units.
func RegisteredStripeUnits() []string {
	return services.Mgr.ListServiceUnits("lerd-stripe-*")
}

// RegisteredQueueUnits returns unit names for all lerd-queue-* service units
// (i.e. started via `lerd queue:start`).
func RegisteredQueueUnits() []string {
	return services.Mgr.ListServiceUnits("lerd-queue-*")
}

// RegisteredScheduleUnits returns unit names for all lerd-schedule-* service units.
func RegisteredScheduleUnits() []string {
	return services.Mgr.ListServiceUnits("lerd-schedule-*")
}

// RegisteredReverbUnits returns unit names for all lerd-reverb-* service units.
func RegisteredReverbUnits() []string {
	return services.Mgr.ListServiceUnits("lerd-reverb-*")
}

// RegisteredPluginProcessUnits returns the units of the plugin processes that
// were started and not stopped since, site ones included, which lerd start and
// stop take along.
func RegisteredPluginProcessUnits() []string {
	return slices.DeleteFunc(services.Mgr.ListServiceUnits(plugins.ProcessUnit("*", "*")), func(u string) bool {
		_, _, _, ok := plugins.ParseProcessUnit(u)
		return !ok
	})
}

// RegisteredTimerUnits returns names for every lerd-* timer unit on disk,
// each with the explicit `.timer` suffix so callers pass them straight to
// systemctl. These drive scheduled (cron-style) framework workers like
// Laravel <=10's `php artisan schedule:run`.
func RegisteredTimerUnits() []string {
	return services.Mgr.ListTimerUnits("lerd-*")
}

// RegisteredFrameworkWorkerUnits returns lerd-{worker}-{site} unit names for
// every site/worker pair declared in the site registry. Used to make sure
// non-standard workers (horizon, vite-dev, etc.) get started in phase 2 of
// runStart, not just the queue/stripe/schedule/reverb glob.
func RegisteredFrameworkWorkerUnits() []string {
	reg, err := config.LoadSites()
	if err != nil || reg == nil {
		return nil
	}
	out := make([]string, 0)
	for _, s := range reg.Sites {
		if s.Ignored || s.Paused {
			continue
		}
		proj, err := config.LoadProjectConfig(s.Path)
		if err != nil || proj == nil {
			continue
		}
		fw, _ := config.GetFrameworkForDirLocal(s.Framework, s.Path)
		insts, _ := s.Instances()
		declared := config.DeclaredInstanceNames(s.Path)
		for _, w := range proj.RunWorkers() {
			if w == "stripe" {
				continue
			}
			var def config.FrameworkWorker
			if fw != nil {
				def = fw.Workers[w]
			}
			// A worker run per instance has no unit of the site's own, as lerd worker start writes none.
			if _, perInstance := s.WorkerInstancesAmong(insts, w, def); !perInstance {
				out = append(out, config.WorkerUnit(w, s.Name, ""))
			}
			// An instance's unit exists only for a worker that runs per instance.
			for _, inst := range declared {
				out = append(out, services.Mgr.ListServiceUnits(config.InstanceWorkerUnit(w, s.Name, inst))...)
			}
		}
		// Enumerate the dev-server unit unconditionally: this list also drives
		// stop/quit, so a drifted unit must stay visible to be stoppable. The
		// drift guard lives in restoreSiteInfrastructure, which won't write the
		// drifted command, so start can only ever launch the approved one.
		if proxy := config.ProjectProxy(s.Path, proj); s.IsHostProxy() && proxy != nil && proxy.Command != "" {
			out = append(out, config.HostProxyWorkerUnit(s.Name))
		}
	}
	return out
}

// RegisteredWorktreeWorkerUnits returns the worker units of every registered
// site's git worktrees, named lerd-<worker>-<site>-<slug>. No registry list
// names them, so they are found through each site's worktrees.
func RegisteredWorktreeWorkerUnits() []string {
	reg, err := config.LoadSites()
	if err != nil || reg == nil {
		return nil
	}
	var out []string
	for _, s := range reg.Sites {
		if s.Ignored {
			continue
		}
		wts, err := gitpkg.DetectWorktrees(s.Path, s.PrimaryDomain())
		if err != nil {
			continue
		}
		for _, wt := range wts {
			out = append(out, WorktreeWorkerUnits(s.Name, filepath.Base(wt.Path))...)
		}
	}
	return out
}

// WorktreeWorkerUnits returns the worker units of one worktree, identified by
// its site and the base name of its checkout directory.
func WorktreeWorkerUnits(siteName, wtBase string) []string {
	if siteName == "" || wtBase == "" {
		return nil
	}
	slug := config.WorktreeUnitSlug(wtBase)
	suffixes := []string{"-" + siteName + "-" + slug}
	if s, err := config.FindSite(siteName); err == nil {
		// A worktree left out of the instances writes no instance unit, and one
		// whose own unit names are an instance's has none of its own to stop.
		switch c := s.WorktreeInstanceClash(wtBase); {
		case c.OwnUnits:
			return nil
		case !c.Taken():
			for _, inst := range config.DeclaredInstanceNames(s.Path) {
				suffixes = append(suffixes, "-"+siteName+"-"+inst+"-"+slug)
			}
		}
	}
	var out []string
	for _, suffix := range suffixes {
		for _, u := range services.Mgr.ListServiceUnits("lerd-*" + suffix) {
			if strings.HasSuffix(u, suffix) && !plugins.IsProcessUnit(u) && !slices.Contains(out, u) {
				out = append(out, u)
			}
		}
	}
	return out
}

// QuitProcessUnits is the ordered set of host process units `lerd quit` tears
// down after Stop. Unlike `lerd stop`, quit is a full teardown, so it includes
// lerd-dns. lerd-watcher precedes lerd-dns because the watcher is the only
// thing that restarts lerd-dns; stopping it first keeps dns down. skip removes
// units the caller must not stop, for a daemon quitting from inside one of them.
func QuitProcessUnits(skip ...string) []string {
	units := []string{"lerd-ui", "lerd-watcher", "lerd-tray", "lerd-dns"}
	// Last: on macOS every unit above runs under it.
	if platform.Current.WorkerSupervisor {
		units = append(units, "lerd-supervisor")
	}
	return slices.DeleteFunc(units, func(u string) bool { return slices.Contains(skip, u) })
}

// StopUnitSet returns every unit `lerd stop` tears down. lerd-dns is
// deliberately excluded: the resolver points .test at it until uninstall, so
// it stays up as install-level DNS plumbing (the watcher would restart it).
func StopUnitSet(skip ...string) []string {
	units := append(CoreUnits(), AllInstalledServiceUnits()...)
	// A start skips the FPMs no active site uses; a command can still start one.
	if FPMContainersWanted() {
		versions, _ := phpPkg.ListInstalled()
		for _, v := range versions {
			if unit := podman.FPMUnitName(v); !slices.Contains(units, unit) {
				units = append(units, unit)
			}
		}
	}
	units = append(units, InstalledCustomContainerUnits()...)
	units = append(units, RegisteredQueueUnits()...)
	units = append(units, RegisteredStripeUnits()...)
	units = append(units, RegisteredScheduleUnits()...)
	units = append(units, RegisteredReverbUnits()...)
	units = append(units, RegisteredFrameworkWorkerUnits()...)
	units = append(units, RegisteredPluginProcessUnits()...)
	// Stop scheduled-worker timers explicitly. Stopping the sibling
	// oneshot .service is a no-op (it isn't running between firings),
	// so without this the timer keeps dispatching after `lerd stop`.
	units = append(units, RegisteredTimerUnits()...)
	return slices.DeleteFunc(units, func(u string) bool {
		return u == "lerd-dns" || slices.Contains(skip, u)
	})
}

// detectWorktrees is a seam so a test needs no git checkout.
var detectWorktrees = gitpkg.DetectWorktrees

// FrankenPHPWorktreeVersions lists the PHP versions a FrankenPHP site's worktrees
// run on. They are served by the shared FPM containers on either runtime, since
// FrankenPHP serves only the site itself.
func FrankenPHPWorktreeVersions() []string {
	reg, err := config.LoadSites()
	if err != nil {
		return nil
	}
	var out []string
	for _, s := range reg.Sites {
		if !s.IsFrankenPHP() || s.Ignored || s.Paused {
			continue
		}
		worktrees, _ := detectWorktrees(s.Path, s.PrimaryDomain())
		for _, wt := range worktrees {
			if v := config.WorktreePHPVersion(wt.Path, s.PHPVersion); v != "" && !slices.Contains(out, v) {
				out = append(out, v)
			}
		}
	}
	return out
}

// ActivePHPVersions returns the set of PHP versions actually in use by
// non-ignored, non-paused sites and their worktrees, using live disk detection (.php-version file)
// with the stored registry value as fallback.
func ActivePHPVersions() map[string]bool {
	reg, err := config.LoadSites()
	if err != nil {
		return nil
	}
	active := make(map[string]bool)
	for _, s := range reg.Sites {
		if s.Ignored || s.Paused {
			continue
		}
		phpMin, phpMax := "", ""
		if s.Framework != "" {
			// A guessed framework definition's PHP range must not constrain the
			// site (a Laravel 6 served by the Laravel 10 def still runs on 7.4),
			// so skip its range and let the real detected version drive which
			// FPM unit CoreUnits starts.
			if fw, fwOk := config.GetFrameworkForDir(s.Framework, s.Path); fwOk && !fw.VersionGuessed {
				phpMin, phpMax = fw.PHP.Min, fw.PHP.Max
			}
		}
		v := phpPkg.DetectVersionKeeping(s.Path, phpMin, phpMax, s.PHPVersion)
		if v != "" {
			active[v] = true
		}
		worktrees, _ := gitpkg.DetectWorktrees(s.Path, s.PrimaryDomain())
		for _, wt := range worktrees {
			if wv := config.WorktreePHPVersion(wt.Path, ""); wv != "" {
				active[wv] = true
			}
		}
	}
	return active
}
