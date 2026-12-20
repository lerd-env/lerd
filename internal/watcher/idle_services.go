package watcher

import (
	"fmt"
	"sort"
	"time"

	"github.com/geodro/lerd/internal/cli"
	"github.com/geodro/lerd/internal/config"
	"github.com/geodro/lerd/internal/serviceops"
	"github.com/geodro/lerd/internal/stats"
)

// svcKeyPrefix marks an idle key that belongs to a service rather than a site:
// traffic to its dashboard or its own domain. A site name never contains ":".
const svcKeyPrefix = "svc:"

func svcKey(name string) string { return svcKeyPrefix + name }

// The service operations the engine drives, vars so tests can stand in for
// containers and nginx.
var (
	runningServices = cli.RunningServicesForIdle
	serviceUsersFor = func() func(string) ([]config.Site, []string) {
		usage := config.LoadServiceUsage()
		return func(name string) ([]config.Site, []string) { return cli.IdleServiceUsersIn(usage, name) }
	}
	suspendServices = cli.SuspendServicesForIdle
	wakeServices    = cli.WakeServicesForIdle
	serviceStale    = cli.IdleServiceStateIsStale
	serviceStartRaw = serviceops.WakeService
	serviceStopRaw  = serviceops.StopWithDependents
	servicePinned   = config.ServiceIsPinned
	serviceAsleep   = config.ServiceIsIdleSuspended
	serviceFamily   = serviceops.ServiceFamily
	refreshFamily   = serviceops.RegenerateFamilyConsumers
	// restoreServiceSites gives the sites of a service the user stopped while
	// it slept their real vhost back, since nothing will wake it for them.
	restoreServiceSites = cli.RestoreSitesAfterServiceWake
)

// tickServices puts a service to sleep once every key that keeps it awake (the
// sites using it, their worktrees, its own dashboard and the dashboards of the
// services built on it) has been idle past the timeout, and wakes it again when
// one of them is active. With the feature off it only wakes what it slept.
func (e *idleEngine) tickServices(on bool, timeout time.Duration, now time.Time) {
	e.syncSleeping()
	if !on {
		if names := e.sleepingNames(); len(names) > 0 {
			e.wakeServicesAsync(names)
		}
		return
	}
	candidates := map[string]bool{}
	for _, name := range runningServices() {
		candidates[name] = true
	}
	for _, name := range e.sleepingNames() {
		candidates[name] = true
	}
	if len(candidates) == 0 {
		return
	}
	// One reading of every site's files serves every service this tick.
	users := serviceUsersFor()
	var wake, sleep []string
	for name := range candidates {
		keys, exempt := e.serviceKeys(name, users)
		e.mu.Lock()
		e.svcKeys[name] = keys
		asleep := e.sleeping[name]
		// Mid-suspend it is already flagged but still up; that is not stale.
		busy := e.inFlight[svcKey(name)]
		e.mu.Unlock()
		if busy {
			continue
		}
		if asleep {
			// A service asleep but running was started behind the engine's back
			// (the CLI, a dashboard, a login): wake it formally so its sites get
			// their vhost back.
			if exempt || serviceStale(name) || e.minIdle(keys, now) < timeout {
				wake = append(wake, name)
			}
			continue
		}
		if !exempt && e.minIdle(keys, now) >= timeout {
			sleep = append(sleep, name)
		}
	}
	if len(sleep) > 0 {
		sort.Strings(sleep)
		e.suspendServicesAsync(sleep)
	}
	if len(wake) > 0 {
		sort.Strings(wake)
		e.wakeServicesAsync(wake)
	}
}

// serviceKeys returns the activity keys that keep a service awake, and whether
// it is exempt because it is pinned or a site using it never idles. A service
// others rely on inherits their keys, all the way down the chain, so
// spamassassin stays up exactly as long as the sites sending mail to mailpit.
func (e *idleEngine) serviceKeys(name string, users func(string) ([]config.Site, []string)) (keys []string, exempt bool) {
	return e.collectServiceKeys(name, users, map[string]bool{})
}

func (e *idleEngine) collectServiceKeys(name string, users func(string) ([]config.Site, []string), seen map[string]bool) (keys []string, exempt bool) {
	if seen[name] {
		return nil, false
	}
	seen[name] = true
	sites, consumers := users(name)
	keys = []string{svcKey(name)}
	exempt = servicePinned(name)
	for _, c := range consumers {
		k, ex := e.collectServiceKeys(c, users, seen)
		keys = append(keys, k...)
		exempt = exempt || ex
	}
	for i := range sites {
		s := &sites[i]
		if neverIdles(s) {
			exempt = true
		}
		keys = append(keys, s.Name)
		for _, wt := range wtIndex.forSite(s.Name) {
			keys = append(keys, wtKey(s.Name, wt.Base))
		}
	}
	return keys, exempt
}

// minIdle is how long the most recently active key has been idle. A key never
// seen before starts its grace window now, as a new worktree does.
func (e *idleEngine) minIdle(keys []string, now time.Time) time.Duration {
	least := time.Duration(1<<63 - 1)
	for _, k := range keys {
		d, ok := e.tracker.IdleFor(k, now)
		if !ok {
			e.tracker.TouchSite(k, now)
			d = 0
		}
		if d < least {
			least = d
		}
	}
	return least
}

// sleepingFor returns the sleeping services a site or worktree key keeps awake.
func (e *idleEngine) sleepingFor(key string) []string {
	site, _, _ := splitWtKey(key)
	e.mu.Lock()
	defer e.mu.Unlock()
	var out []string
	for name := range e.svcKeys {
		if !e.asleepLocked(name) {
			continue
		}
		for _, k := range e.svcKeys[name] {
			if k == key || k == site {
				out = append(out, name)
				break
			}
		}
	}
	sort.Strings(out)
	return out
}

// syncSleeping reloads the sleeping set from disk, the source of truth: a user
// stopping a sleeping service clears its flag, and the engine must then leave
// it down rather than wake it.
func (e *idleEngine) syncSleeping() {
	names := config.IdleSuspendedServices()
	e.mu.Lock()
	was := e.sleeping
	e.sleeping = make(map[string]bool, len(names))
	for _, n := range names {
		e.sleeping[n] = true
	}
	var released []string
	for n, asleep := range was {
		if asleep && !e.sleeping[n] && !e.inFlight[svcKey(n)] {
			released = append(released, n)
		}
	}
	e.mu.Unlock()
	// Flags cleared behind the engine's back are `lerd service stop`; a wake
	// clears them too, and restoring its sites again is harmless.
	if len(released) > 0 {
		sort.Strings(released)
		e.spawn("release-svc", func() { restoreServiceSites(released) })
	}
}

func (e *idleEngine) sleepingNames() []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	var out []string
	for name, asleep := range e.sleeping {
		if asleep {
			out = append(out, name)
		}
	}
	sort.Strings(out)
	return out
}

// suspendServicesAsync puts the named services to sleep together in the
// background, skipping any already mid-suspend.
func (e *idleEngine) suspendServicesAsync(names []string) {
	var batch []string
	e.mu.Lock()
	for _, name := range names {
		if !e.inFlight[svcKey(name)] {
			e.inFlight[svcKey(name)] = true
			batch = append(batch, name)
		}
	}
	e.mu.Unlock()
	if len(batch) == 0 {
		return
	}

	e.spawn("suspend-svc", func() {
		e.svcMu.Lock()
		defer e.svcMu.Unlock()
		// Cleared before svcMu is released: a wake queued on svcMu that still
		// saw the suspend in flight would count the service asleep and wake it twice.
		defer func() {
			for _, name := range batch {
				e.clearInFlight(svcKey(name))
			}
		}()
		// Read under svcMu, so a wake landing meanwhile queues behind the stop
		// and undoes it rather than running first and being undone by it.
		before := readStats()
		stopped, err := suspendServices(batch)
		if err != nil {
			fmt.Printf("[WARN] idle-suspend services %v: %v\n", batch, err)
		}
		if len(stopped) == 0 {
			return
		}
		owners := map[string]func(stats.ContainerStat) bool{}
		for _, s := range stopped {
			owners[config.IdleFreedService(s)] = ownsService(s)
		}
		recordFreed(before, owners)
		e.mu.Lock()
		for _, s := range stopped {
			e.sleeping[s] = true
		}
		e.mu.Unlock()
		fmt.Printf("[idle] suspended services: %v\n", stopped)
		publishSitesChanged()
	})
}

// wakeServicesAsync wakes the named services in the background. A no-op for
// names that are not asleep, which is the common case on every request.
func (e *idleEngine) wakeServicesAsync(names []string) {
	if e == nil || len(e.asleepOf(names)) == 0 {
		return
	}
	e.spawn("wake-svc", func() { e.wakeServicesNow(names) })
}

// wakeServicesNow wakes the named services that are still asleep and returns
// once they are ready, so a caller can start the workers that need them. The
// error is the wake's, for a caller that answers someone waiting on it.
func (e *idleEngine) wakeServicesNow(names []string) error {
	if e == nil {
		return nil
	}
	e.svcMu.Lock()
	defer e.svcMu.Unlock()
	names = e.asleepOf(names) // an earlier wake queued on svcMu may have done it
	if len(names) == 0 {
		return nil
	}
	err := wakeServices(names)
	if err != nil {
		fmt.Printf("[WARN] idle-resume services: %v\n", err)
	}
	// A wake is use: without this a service started from outside (a dashboard,
	// the CLI) is reconciled awake and put straight back to sleep next tick.
	now := time.Now()
	for _, n := range names {
		e.tracker.TouchSite(svcKey(n), now)
	}
	var woke []string
	e.mu.Lock()
	for _, n := range names {
		e.sleeping[n] = serviceAsleep(n)
		if !e.sleeping[n] {
			woke = append(woke, n)
		}
	}
	e.mu.Unlock()
	for _, n := range woke {
		clearFreed(config.IdleFreedService(n))
	}
	fmt.Printf("[idle] resumed services: %v\n", names)
	publishSitesChanged()
	e.refreshAdminUIs(names)
	return err
}

// refreshAdminUIs rewrites admin UIs rendered while their servers slept, which
// left phpMyAdmin with none to log into. Off the request path, under svcMu.
func (e *idleEngine) refreshAdminUIs(woken []string) {
	seen := map[string]bool{}
	var families []string
	for _, n := range woken {
		if f := serviceFamily(n); f != "" && !seen[f] {
			seen[f] = true
			families = append(families, f)
		}
	}
	if len(families) == 0 {
		return
	}
	e.spawn("refresh-admin-ui", func() {
		e.svcMu.Lock()
		defer e.svcMu.Unlock()
		for _, f := range families {
			refreshFamily(f)
		}
	})
}

func (e *idleEngine) asleepOf(names []string) []string {
	e.mu.Lock()
	var out, released []string
	for _, n := range names {
		if !e.asleepLocked(n) {
			continue
		}
		// `lerd service stop` cleared the flag since the last tick: the user
		// owns the service now, so it stays stopped.
		if !e.inFlight[svcKey(n)] && !serviceAsleep(n) {
			delete(e.sleeping, n)
			released = append(released, n)
			continue
		}
		out = append(out, n)
	}
	e.mu.Unlock()
	if len(released) > 0 {
		e.spawn("release-svc", func() { restoreServiceSites(released) })
	}
	return out
}

// asleepLocked counts a service still being put to sleep as asleep: a request
// landing mid-stop must wake it once the stop is done, which a wake queued on
// svcMu then does, rather than leave it down until the next tick. Needs e.mu.
func (e *idleEngine) asleepLocked(name string) bool {
	return e.sleeping[name] || e.inFlight[svcKey(name)]
}

// withServiceBriefly starts a sleeping service just long enough to run fn and
// stops it again, leaving it asleep: its flag, its sites' waking vhosts and its
// countdown are untouched. The tick skips it meanwhile, and a request that
// wakes it for real queues behind svcMu and wakes it properly after.
func (e *idleEngine) withServiceBriefly(name string, fn func() error) error {
	if e == nil {
		return fmt.Errorf("idle-suspend is not running")
	}
	key := svcKey(name)
	e.mu.Lock()
	if e.inFlight[key] {
		e.mu.Unlock()
		return fmt.Errorf("%s is busy", name)
	}
	e.inFlight[key] = true
	e.mu.Unlock()
	defer e.clearInFlight(key)

	e.svcMu.Lock()
	defer e.svcMu.Unlock()
	if seatHeldByOther() {
		return fmt.Errorf("another user's desktop is on screen, %s stays asleep", name)
	}
	if err := serviceStartRaw(name); err != nil {
		return err
	}
	fnErr := fn()
	if err := serviceStopRaw(name); err != nil && fnErr == nil {
		return err
	}
	return fnErr
}
