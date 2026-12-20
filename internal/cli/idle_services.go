package cli

import (
	"fmt"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/geodro/lerd/internal/activityping"
	"github.com/geodro/lerd/internal/config"
	"github.com/geodro/lerd/internal/lifecycle"
	"github.com/geodro/lerd/internal/podman"
	"github.com/geodro/lerd/internal/serviceops"
	"github.com/geodro/lerd/internal/siteops"
	"github.com/geodro/lerd/internal/webserver"
)

// The service operations idle-suspend drives, vars so tests can stand in for
// the containers and nginx.
var (
	idleStopService          = serviceops.StopWithDependents
	idleEnsureService        = serviceops.WakeService
	idleServiceUp            = serviceUnitUp
	idleSitesUsing           = config.SitesUsingService
	idleSwapToWaking         = swapSiteToWaking
	idleRestoreVhost         = func(s *config.Site) error { return siteops.RegenerateSiteVhost(s, s.PrimaryDomain()) }
	idleReloadNginx          = func() { webserver.ReloadOrWarn("") }
	idleDependentsOf         = serviceops.DependentsOf
	idleAdminToolsFor        = serviceops.AdminToolsFor
	idleDiscoveringConsumers = serviceops.DiscoveringConsumers
	idleServiceFlagged       = config.ServiceIsIdleSuspended
	idleSetSuspended         = serviceops.SetIdleSuspended
	idleWakePing             = func(name string) { activityping.Site("svc:" + name) }
	idleWatcherUp            = func() bool { s, _ := podman.UnitStatus("lerd-watcher"); return s == "active" }
	idleWakeMax              = 60 * time.Second
)

// awaitIdleWake hands a service idle-suspend has asleep, or is putting to sleep,
// to the watcher and waits until it is up. Starting it here instead races the
// watcher's stop job, which cancels the start. False means start it yourself.
func awaitIdleWake(name string) bool {
	if !idleServiceFlagged(name) || !idleWatcherUp() {
		return false
	}
	idleWakePing(name)
	for deadline := time.Now().Add(idleWakeMax); time.Now().Before(deadline); time.Sleep(200 * time.Millisecond) {
		if !idleServiceFlagged(name) && idleServiceUp(name) {
			return true
		}
	}
	return false
}

// RunningServicesForIdle lists the installed, unpaused services whose unit is
// up, the only ones idle-suspend can put to sleep.
func RunningServicesForIdle() []string {
	var out []string
	for _, unit := range lifecycle.InstalledServiceUnits() {
		name := strings.TrimPrefix(unit, "lerd-")
		if idleServiceUp(name) {
			out = append(out, name)
		}
	}
	return out
}

// IdleServiceUsers returns the sites using a service and the services that rely
// on it (dependents, admin tools administering it, services discovering it
// through their env), whose own users keep it awake.
func IdleServiceUsers(name string) (sites []config.Site, consumers []string) {
	return idleServiceUsers(name, idleSitesUsing)
}

// IdleServiceUsersIn is IdleServiceUsers read from one reading of every site,
// for a caller asking about many services at once.
func IdleServiceUsersIn(usage *config.ServiceUsage, name string) (sites []config.Site, consumers []string) {
	return idleServiceUsers(name, usage.Sites)
}

func idleServiceUsers(name string, sitesUsing func(string) []config.Site) (sites []config.Site, consumers []string) {
	seen := map[string]bool{}
	for _, list := range [][]string{idleDependentsOf(name), idleAdminToolsFor(name), idleDiscoveringConsumers(name)} {
		for _, c := range list {
			if !seen[c] {
				seen[c] = true
				consumers = append(consumers, c)
			}
		}
	}
	return sitesUsing(name), consumers
}

// walkServiceUsers visits a service and every service relying on it, each once,
// with the sites using it, the way the idle engine collects what keeps it awake.
func walkServiceUsers(name string, visit func(service string, sites []config.Site)) {
	seen := map[string]bool{}
	var walk func(string)
	walk = func(n string) {
		if seen[n] {
			return
		}
		seen[n] = true
		sites, consumers := IdleServiceUsers(n)
		visit(n, sites)
		for _, c := range consumers {
			walk(c)
		}
	}
	walk(name)
}

// IdleServicePinnedSites names the pinned sites keeping a service awake,
// directly or through a service relying on it, so the dashboard can say why a
// service never sleeps.
func IdleServicePinnedSites(name string) []string {
	var out []string
	walkServiceUsers(name, func(_ string, sites []config.Site) {
		for _, s := range sites {
			if s.Pinned && !slices.Contains(out, s.Name) {
				out = append(out, s.Name)
			}
		}
	})
	sort.Strings(out)
	return out
}

// SleepableServices returns which of the named services sleeping services would
// stop by the recorded activity, leaving out those no site uses.
func SleepableServices(names []string, activity map[string]int64, timeout time.Duration, now time.Time) []string {
	var out []string
	for _, name := range names {
		if serviceSleepable(name, activity, timeout, now) {
			out = append(out, name)
		}
	}
	sort.Strings(out)
	return out
}

func serviceSleepable(name string, activity map[string]int64, timeout time.Duration, now time.Time) bool {
	idle := func(ts int64) bool { return now.Sub(time.Unix(ts, 0)) >= timeout }
	used, awake := false, false
	walkServiceUsers(name, func(svc string, sites []config.Site) {
		// A service has a record only once its dashboard has been opened.
		if ts, ok := activity["svc:"+svc]; config.ServiceIsPinned(svc) || (ok && !idle(ts)) {
			awake = true
		}
		for i := range sites {
			s := &sites[i]
			used = true
			if ts, ok := activity[s.Name]; s.Pinned || s.IsProxyOnly() || !ok || !idle(ts) {
				awake = true
			}
			for key, ts := range activity {
				if strings.HasPrefix(key, s.Name+"/") && !idle(ts) {
					awake = true
				}
			}
		}
	})
	return used && !awake
}

// SuspendServicesForIdle puts services to sleep one after another and returns
// every service it stopped, for the caller to hold asleep. A failed stop is
// reported but does not keep the rest awake.
func SuspendServicesForIdle(names []string) ([]string, error) {
	var stopped []string
	var firstErr error
	for _, name := range names {
		group, err := suspendServiceForIdle(name)
		if err != nil {
			if firstErr == nil {
				firstErr = fmt.Errorf("%s: %w", name, err)
			}
			continue
		}
		stopped = append(stopped, group...)
	}
	return stopped, firstErr
}

// suspendServiceForIdle gives the service's sites the waking page, then flags it
// and its running dependents asleep and stops them at once: flagging a whole
// batch first left the rest flagged but running if the watcher restarted.
func suspendServiceForIdle(name string) ([]string, error) {
	stopped := []string{name}
	for _, dep := range idleDependentsOf(name) {
		if idleServiceUp(dep) {
			stopped = append(stopped, dep)
		}
	}
	sites := idleSitesUsing(name)
	for i := range sites {
		if err := idleSwapToWaking(&sites[i]); err != nil {
			fmt.Printf("[WARN] idle-suspend waking vhost %s: %v\n", sites[i].Name, err)
		}
	}
	if len(sites) > 0 {
		idleReloadNginx()
	}
	// Flag first, so nothing watching sees the service stopped but not asleep
	// and reports it as stopped.
	idleSetSuspended(stopped, true)
	if err := idleStopService(name); err != nil {
		idleSetSuspended(stopped, false)
		return nil, err
	}
	now := time.Now()
	for _, s := range stopped {
		_ = config.SetServiceSleptAt(s, now)
	}
	return stopped, nil
}

// WakeServicesForIdle starts services idle-suspend put to sleep, waiting until
// each is ready, then gives back the real vhost to every site whose services
// are all up again. Safe to call for a service something else already started.
func WakeServicesForIdle(names []string) error {
	// In parallel so the readiness waits overlap; the start jobs themselves are
	// queued one at a time by the systemd gate, so the bus never sees a burst.
	errs := make([]error, len(names))
	var wg sync.WaitGroup
	for i, name := range names {
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs[i] = idleEnsureService(name)
		}()
	}
	wg.Wait()
	var firstErr error
	var woken []string
	for i, name := range names {
		if errs[i] != nil {
			if firstErr == nil {
				firstErr = fmt.Errorf("waking %s: %w", name, errs[i])
			}
			continue
		}
		woken = append(woken, name)
	}
	idleSetSuspended(woken, false)
	RestoreSitesAfterServiceWake(names)
	return firstErr
}

// RestoreSitesAfterServiceWake regenerates the vhost of every site using one of
// the woken services, unless the site still waits on another sleeping service
// or on its own sleeping dev server, whose resume restores it instead.
func RestoreSitesAfterServiceWake(names []string) {
	seen := map[string]bool{}
	restored := false
	for _, name := range names {
		for _, site := range idleSitesUsing(name) {
			if seen[site.Name] {
				continue
			}
			seen[site.Name] = true
			if siteWaitsOnSleepingService(site.Name) {
				continue
			}
			if hostProxyVhostSwapApplies(site.IsHostProxy(), site.IdleSuspendedWorkers) {
				continue
			}
			s := site
			if err := idleRestoreVhost(&s); err != nil {
				fmt.Printf("[WARN] idle-resume vhost %s: %v\n", site.Name, err)
				continue
			}
			restored = true
		}
	}
	if restored {
		idleReloadNginx()
	}
}

// rewakeSleepingSites puts the waking vhost back on every site whose services or
// host-proxy dev server sleep. A vhost refresh writes the real vhost, which would
// send the next request to a stopped backend instead of waking it.
func rewakeSleepingSites(sites []config.Site) {
	swapped := false
	for i := range sites {
		if sites[i].Paused || sites[i].Ignored {
			continue
		}
		if !siteWaitsOnSleepingService(sites[i].Name) && !hostProxyVhostSwapApplies(sites[i].IsHostProxy(), sites[i].IdleSuspendedWorkers) {
			continue
		}
		if err := idleSwapToWaking(&sites[i]); err != nil {
			fmt.Printf("[WARN] waking vhost %s: %v\n", sites[i].Name, err)
			continue
		}
		swapped = true
	}
	if swapped {
		idleReloadNginx()
	}
}

// siteWaitsOnSleepingService reports whether any service the site uses is
// still held asleep by idle-suspend.
func siteWaitsOnSleepingService(siteName string) bool {
	for _, svc := range config.IdleSuspendedServices() {
		for _, s := range idleSitesUsing(svc) {
			if s.Name == siteName {
				return true
			}
		}
	}
	return false
}

// IdleServiceStateIsStale reports whether a service recorded asleep is in fact
// running, started by the CLI, the dashboard or a login. The engine then wakes
// it formally so the sites using it get their vhost back.
func IdleServiceStateIsStale(name string) bool {
	return idleServiceFlagged(name) && idleServiceUp(name)
}

// swapSiteToWaking points a site's vhost at the auto-refreshing waking page.
func swapSiteToWaking(site *config.Site) error {
	if err := writeWakingHTML(site); err != nil {
		return err
	}
	return webserver.ApplyWakingSite(*site)
}

func serviceUnitUp(name string) bool {
	status, _ := podman.UnitStatus("lerd-" + name)
	return status == "active" || status == "activating"
}
