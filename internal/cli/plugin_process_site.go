package cli

import (
	"errors"
	"fmt"
	"slices"

	"github.com/geodro/lerd/internal/config"
	"github.com/geodro/lerd/internal/feedback"
	"github.com/geodro/lerd/internal/lifecycle"
	"github.com/geodro/lerd/internal/plugins"
	"github.com/geodro/lerd/internal/podman"
	"github.com/geodro/lerd/internal/services"
)

// A site's plugin processes follow it like its workers: suspend and pause
// remove their units, so start or login can't revive them, and list them as
// plugin-<plugin>-<process>, which is what the wake or unpause restarts.

// siteProcessUnits lists the plugin process units started for the site, in
// any state.
func siteProcessUnits(siteName string) []string {
	var out []string
	for _, u := range services.Mgr.ListServiceUnits(plugins.SiteProcessUnit("*", "*", siteName)) {
		// The glob also matches a site whose name ends in _<siteName>.
		if _, _, site, ok := plugins.ParseProcessUnit(u); ok && site == siteName {
			out = append(out, u)
		}
	}
	return out
}

// runningSiteProcesses names, as ProcessWorker does, the site's plugin
// processes that run.
func runningSiteProcesses(site *config.Site) []string {
	var out []string
	for _, u := range siteProcessUnits(site.Name) {
		if unitIsActiveOrActivating(u) {
			plugin, process, _, _ := plugins.ParseProcessUnit(u)
			out = append(out, plugins.ProcessWorker(plugin, process))
		}
	}
	return out
}

// stopSiteProcesses stops and removes the units of the named plugin processes
// of the site, skipping every name that is not one.
func stopSiteProcesses(site *config.Site, workers []string) {
	var units []string
	for _, w := range workers {
		if plugin, process, ok := plugins.ProcessOfWorker(w); ok {
			units = append(units, plugins.SiteProcessUnit(plugin, process, site.Name))
		}
	}
	if err := removeSiteProcessUnits(units); err != nil {
		feedback.Warn("stopping the plugin processes of %s: %v", site.Name, err)
	}
}

// removeSiteProcesses removes every plugin process unit of a site going away.
func removeSiteProcesses(siteName string) {
	if err := removeSiteProcessUnits(siteProcessUnits(siteName)); err != nil {
		feedback.Warn("stopping the plugin processes of %s: %v", siteName, err)
	}
}

func removeSiteProcessUnits(units []string) error {
	if len(units) == 0 {
		return nil
	}
	unlock, err := config.LockPluginProcesses()
	if err != nil {
		return err
	}
	defer unlock()
	var errs []error
	for _, u := range units {
		errs = append(errs, removePluginProcessUnit(u))
	}
	errs = append(errs, podman.DaemonReloadFn())
	return errors.Join(errs...)
}

// resumeSiteProcesses restarts what a suspend or pause stopped. It runs before
// unpause clears the paused mark, so it skips that check; one no longer per
// site, or no longer allowed, stays down.
func resumeSiteProcesses(site *config.Site, workers []string) {
	for _, w := range workers {
		plugin, process, ok := plugins.ProcessOfWorker(w)
		if !ok {
			continue
		}
		if err := resumeSiteProcess(plugin, process, site.Name); err != nil {
			feedback.Warn("not starting %s: %v", processLabel(plugin, process, site.Name), err)
		}
	}
}

func resumeSiteProcess(plugin, process, siteName string) error {
	p, err := plugins.Find(plugin)
	if err != nil {
		return err
	}
	if proc, ok := p.Process(process); !ok || !proc.Site {
		return fmt.Errorf("plugin %s no longer runs %s per site", plugin, process)
	}
	if err := processesAllowed(p); err != nil {
		return err
	}
	unlock, err := config.LockPluginProcesses()
	if err != nil {
		return err
	}
	defer unlock()
	// Checked under the lock a stop takes, so a stop since the list was read holds.
	site, err := config.FindSite(siteName)
	if err != nil {
		return err
	}
	worker := plugins.ProcessWorker(plugin, process)
	if !slices.Contains(site.IdleSuspendedWorkers, worker) && !slices.Contains(site.PausedWorkers, worker) {
		return nil
	}
	return startProcessUnitLocked(plugin, process, siteName)
}

// forgetSiteProcess takes a stopped process off the lists a wake or an unpause
// starts again, so a stop while the site sleeps or is paused holds.
func forgetSiteProcess(siteName, worker string) {
	site, err := config.FindSite(siteName)
	if err != nil {
		return
	}
	without := func(list []string) []string {
		return slices.DeleteFunc(slices.Clone(list), func(w string) bool { return w == worker })
	}
	if slices.Contains(site.IdleSuspendedWorkers, worker) {
		_ = config.SetSiteIdleSuspendedWorkers(siteName, without(site.IdleSuspendedWorkers))
	}
	if site.Paused && slices.Contains(site.PausedWorkers, worker) {
		_ = config.SetSitePaused(siteName, true, without(site.PausedWorkers))
	}
}

// RunningGlobalPluginProcesses lists the running units of plugin processes
// that belong to no site, the ones idle-suspend can put to sleep.
func RunningGlobalPluginProcesses() []string {
	var out []string
	for _, u := range lifecycle.RegisteredPluginProcessUnits() {
		if _, _, site, ok := plugins.ParseProcessUnit(u); ok && site == "" && unitIsActiveOrActivating(u) {
			out = append(out, u)
		}
	}
	return out
}

// SuspendGlobalPluginProcesses puts the units to sleep: marked asleep first,
// then removed, so neither lerd start nor login brings them back. It returns
// the ones it stopped.
func SuspendGlobalPluginProcesses(units []string) []string {
	unlock, err := config.LockPluginProcesses()
	if err != nil {
		return nil
	}
	defer unlock()
	var stopped []string
	for _, u := range units {
		_ = config.SetPluginProcessIdleSuspended(u, true)
		if err := removePluginProcessUnit(u); err != nil {
			_ = config.SetPluginProcessIdleSuspended(u, false)
			fmt.Printf("[WARN] idle-suspend %s: %v\n", u, err)
			continue
		}
		stopped = append(stopped, u)
	}
	if len(stopped) > 0 {
		_ = podman.DaemonReloadFn()
	}
	return stopped
}

// WakeGlobalPluginProcesses starts again the units idle-suspend put to sleep.
// One the plugin no longer declares, or the user no longer allows, stays down.
func WakeGlobalPluginProcesses(units []string) {
	unlock, err := config.LockPluginProcesses()
	if err != nil {
		return
	}
	defer unlock()
	for _, u := range units {
		// Checked under the lock a stop takes, so a stop since the list was read holds.
		if !slices.Contains(config.IdleSuspendedPluginProcesses(), u) {
			continue
		}
		_ = config.SetPluginProcessIdleSuspended(u, false)
		plugin, process, site, ok := plugins.ParseProcessUnit(u)
		if !ok || site != "" {
			continue
		}
		if err := resumeGlobalProcess(plugin, process); err != nil {
			fmt.Printf("[WARN] idle-resume %s: %v\n", u, err)
		}
	}
}

func resumeGlobalProcess(plugin, process string) error {
	p, err := plugins.Find(plugin)
	if err != nil {
		return err
	}
	if proc, ok := p.Process(process); !ok || proc.Site {
		return fmt.Errorf("plugin %s no longer runs %s for no site", plugin, process)
	}
	if err := processesAllowed(p); err != nil {
		return err
	}
	return startProcessUnitLocked(plugin, process, "")
}
