package watcher

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/geodro/lerd/internal/cli"
	"github.com/geodro/lerd/internal/config"
	gitpkg "github.com/geodro/lerd/internal/git"
	"github.com/geodro/lerd/internal/idle"
	"github.com/geodro/lerd/internal/stats"
)

// wtKey is the idle key for a git worktree: its parent site name and the
// worktree's unit-slug base, joined by "/". A site name can't contain "/", so the
// key parses back unambiguously. The main site's idle key is just its name.
func wtKey(site, wtBase string) string { return site + "/" + wtBase }

// splitWtKey parses a key back into (site, wtBase). isWt is false for a main-site
// key (no "/"), in which case wtBase is empty.
func splitWtKey(key string) (site, wtBase string, isWt bool) {
	if i := strings.IndexByte(key, '/'); i >= 0 {
		return key[:i], key[i+1:], true
	}
	return key, "", false
}

// idleNotifyUI crosses the process boundary to refresh lerd-ui's sites snapshot
// after a suspend/resume (the watcher's in-process eventbus never reaches the
// UI). Wired by the watch command; a no-op in tests and when lerd-ui is down.
var idleNotifyUI = func() {}

// notifyDirty wakes the coalescing notifier. Buffered to 1 so a burst of
// suspend/resume/activity events collapses to one pending refresh rather than
// one synchronous loopback POST (and goroutine) per event.
var notifyDirty = make(chan struct{}, 1)

// notifyDebounce is the quiet period after a refresh POST, bounding the UI poke
// rate so an activity-ping burst can't flood lerd-ui.
const notifyDebounce = 250 * time.Millisecond

// publishSitesChanged requests a debounced dashboard refresh. Non-blocking: a
// pending request already covers this one, so it never stalls the datagram read
// loop or the engine tick.
func publishSitesChanged() {
	select {
	case notifyDirty <- struct{}{}:
	default:
	}
}

// runNotifier collapses refresh requests into at most one idleNotifyUI POST per
// notifyDebounce, so bursts can't fan out into many concurrent loopback POSTs.
func runNotifier() {
	for range notifyDirty {
		idleNotifyUI()
		time.Sleep(notifyDebounce)
	}
}

// idleTickInterval is how often the engine re-evaluates every site for
// suspension. Resume is also triggered immediately on activity (OnActivity), so
// this interval only bounds how long an idle site waits past its timeout before
// suspending — not how fast it wakes.
const idleTickInterval = 30 * time.Second

// idleEng is the suspend engine, created once by StartIdle. nil until then.
var idleEng *idleEngine

// detectWorktrees is the worktree detector the engine uses, a var so tests can
// stand in fake worktrees without a real git checkout.
var detectWorktrees = gitpkg.DetectWorktrees

// The slow worker operations the engine backgrounds, vars for the same reason as
// detectWorktrees: a test can stand in for one and hold it open, which is how it
// observes that the goroutine running it is waited on.
var (
	suspendWorkers         = cli.SuspendWorkersForIdle
	resumeWorkers          = cli.ResumeWorkersForIdle
	suspendWorktreeWorkers = cli.SuspendWorktreeWorkersForIdle
	resumeWorktreeWorkers  = cli.ResumeWorktreeWorkersForIdle
)

// idleEngine suspends a site's suspendable workers once it has been idle past
// its timeout and resumes them on activity. It holds an in-memory mirror of
// which sites are currently suspended (also persisted in Site.IdleSuspendedWorkers)
// so OnActivity can decide whether to resume with a cheap map lookup per request.
type idleEngine struct {
	tracker   *idle.Tracker
	mu        sync.Mutex
	suspended map[string]bool
	// inFlight guards a site whose suspend or resume is running in a goroutine
	// (a suspend may run a slow one-time `npm run build`), so the tick and other
	// sites' wakes never block on it and the same site isn't worked twice at once.
	inFlight map[string]bool
	// sleeping mirrors the services idle-suspend holds asleep, and svcKeys the
	// activity keys that keep each one awake, refreshed every tick.
	sleeping map[string]bool
	svcKeys  map[string][]string
	// procsAsleep says plugin processes that belong to no site are asleep, so a
	// request wakes them without reading the disk.
	procsAsleep bool
	// svcMu runs one service suspend or wake at a time, so a site's workers
	// resume only after the services they need are up.
	svcMu sync.Mutex
	// wg counts every goroutine the engine has started, so wait() can block on them.
	wg sync.WaitGroup
}

// spawn runs one of the engine's background jobs in a goroutine wait() covers.
// Every goroutine the engine starts goes through here.
func (e *idleEngine) spawn(what string, fn func()) {
	if e == nil {
		return
	}
	e.wg.Add(1)
	go func() {
		defer e.wg.Done()
		defer recoverEngine(what)
		fn()
	}()
}

// wait blocks until the goroutines the engine started have returned, so none of
// them outlives the caller. A session's tick loop only ends on cancel, so cancel
// first. Wakes must be quiet too: a WaitGroup grown while Wait runs panics.
func (e *idleEngine) wait() {
	if e == nil {
		return
	}
	e.wg.Wait()
}

func newIdleEngine(t *idle.Tracker) *idleEngine {
	e := &idleEngine{
		tracker:   t,
		suspended: map[string]bool{},
		inFlight:  map[string]bool{},
		sleeping:  map[string]bool{},
		svcKeys:   map[string][]string{},
	}
	for _, name := range config.IdleSuspendedServices() {
		e.sleeping[name] = true
	}
	e.procsAsleep = len(config.IdleSuspendedPluginProcesses()) > 0
	// Seed from persisted state so a lerd-ui restart remembers which sites and
	// worktrees are suspended and resumes them on the next request rather than
	// leaving their workers stopped with no memory.
	if reg, err := config.LoadSites(); err == nil {
		for i := range reg.Sites {
			s := reg.Sites[i]
			if len(s.IdleSuspendedWorkers) > 0 {
				// A stale list is dropped so the engine re-evaluates the site, unless
				// workers on it are still asleep: the tick wakes those instead.
				if cli.IdleSuspendStateIsStale(&s) && len(cli.IdleWorkersStillAsleep(&s)) == 0 {
					_ = config.SetSiteIdleSuspendedWorkers(s.Name, nil)
				} else {
					e.suspended[s.Name] = true
				}
			}
			for wtBase, workers := range s.WorktreeIdleSuspended {
				if len(workers) == 0 {
					continue
				}
				// Same reality check as the main site above: drop a worktree slot whose
				// workers are actually running so the engine doesn't believe a live
				// worktree is asleep and never re-suspend it.
				if cli.WorktreeIdleSuspendStateIsStale(&s, wtBase, workers) {
					_ = config.SetWorktreeIdleSuspendedWorkers(s.Name, wtBase, nil)
					continue
				}
				e.suspended[wtKey(s.Name, wtBase)] = true
			}
		}
	}
	return e
}

// start runs the tick loop for a session, tracked so wait() covers it.
func (e *idleEngine) start(ctx context.Context) {
	e.spawn("ticker", func() { e.run(ctx) })
}

// run drives the suspend evaluation until the session is cancelled. It evaluates
// once immediately so enabling idle-suspend sleeps already-idle sites at once
// rather than waiting a full tick interval, then re-evaluates periodically.
func (e *idleEngine) run(ctx context.Context) {
	t := time.NewTicker(idleTickInterval)
	defer t.Stop()
	for {
		if ctx.Err() != nil { // cancelled: don't evaluate after disable
			return
		}
		e.tick()
		// Persist last-active so a restart/deploy restores the countdowns
		// instead of re-seeding to now.
		_ = e.tracker.Save(config.IdleActivityFile())
		select {
		case <-ctx.Done(): // idle-suspend disabled: stop ticking
			return
		case <-t.C:
		}
	}
}

// neverIdles reports whether a site is exempt from suspension: the user pinned
// it, or it is proxy-only, meaning lerd supervises no process for it (nginx just
// forwards to a dev server the user started) and suspending it would swap the
// vhost to the waking page while the app is still serving.
func neverIdles(s *config.Site) bool {
	return s.Pinned || s.IsProxyOnly()
}

func (e *idleEngine) tick() {
	defer recoverEngine("tick")
	cfg, err := config.LoadGlobal()
	if err != nil {
		return
	}
	reg, err := config.LoadSites()
	if err != nil {
		return
	}
	// Idle-suspend is a single global policy; it applies identically to every
	// site, so resolve it once per tick rather than per site.
	enabled := cfg.IdleSuspend.Enabled
	timeout := cfg.IdleSuspendTimeout()
	now := time.Now()
	// Decide against a freshly detected worktree view, so a worktree removed since
	// the last tick is pruned rather than kept alive on a stale entry.
	wtIndex.refresh()
	for i := range reg.Sites {
		s := reg.Sites[i]
		if s.Ignored || s.Paused {
			continue
		}
		e.mu.Lock()
		inFlight := e.inFlight[s.Name]
		suspended := e.suspended[s.Name]
		e.mu.Unlock()
		if !inFlight {
			// Reconcile our cached belief against reality, not just the persisted
			// list. A restore/install/boot path can re-create, re-enable, and
			// re-start the workers we suspended without clearing the list (they're
			// left enabled), so trusting the list alone would wedge the site as
			// "believed asleep" while its workers actually run, never re-suspending.
			// When the list claims suspended but a listed worker is in fact running,
			// drop the stale list so this same tick re-suspends the idle site.
			// IdleSuspendStateIsStale shells out (systemctl/launchctl per worker), so
			// it runs outside e.mu to keep the nginx access-datagram wake path off the
			// subprocess critical path; we re-lock to store and re-check inFlight so a
			// suspend/resume goroutine that started meanwhile isn't second-guessed.
			believed := len(s.IdleSuspendedWorkers) > 0
			wake := false
			if believed && cli.IdleSuspendStateIsStale(&s) {
				// Workers still asleep, a dev server kept only on this list say, would
				// be stranded by clearing it; wake them so all sleep again together.
				if len(cli.IdleWorkersStillAsleep(&s)) > 0 {
					wake = true
				} else {
					_ = config.SetSiteIdleSuspendedWorkers(s.Name, nil)
					believed = false
				}
			}
			e.mu.Lock()
			if !e.inFlight[s.Name] {
				e.suspended[s.Name] = believed
			}
			suspended = e.suspended[s.Name]
			e.mu.Unlock()
			if wake {
				e.resume(s.Name)
			}
		}
		if neverIdles(&s) {
			// Exempt sites never go idle. If one was pinned while already
			// suspended, wake it so the pin takes effect immediately. Still tick
			// its worktrees: the pin covers them too (tickWorktrees resumes a
			// suspended worktree and skips suspending), and the pass keeps their
			// domains resolvable for the access feed.
			if suspended {
				e.resume(s.Name)
			}
			e.tickWorktrees(&s, enabled, timeout, now)
			continue
		}
		idleFor, hasRecord := e.tracker.IdleFor(s.Name, now)
		switch idle.Decide(enabled, timeout, idleFor, hasRecord, suspended) {
		case idle.ActionSuspend:
			e.suspend(s.Name)
		case idle.ActionResume:
			e.resume(s.Name)
		}

		// Each git worktree idles on its own timer, independent of the main site.
		e.tickWorktrees(&s, enabled, timeout, now)
	}
	e.tickServices(enabled && cfg.IdleSuspend.Services, timeout, now)
	e.tickPluginProcesses(enabled && cfg.IdleSuspend.Services, timeout, now, reg.Sites)
}

// tickWorktrees evaluates each of the site's worktrees for suspend/resume, read
// from the shared index the tick just refreshed. A worktree gets the same startup
// grace as a site: never-before-seen keys are seeded to now so they aren't
// suspended inside their first window. A site whose detection failed keeps its
// last good worktrees in the index, so a transient git error can't prune one that
// still exists.
func (e *idleEngine) tickWorktrees(s *config.Site, enabled bool, timeout time.Duration, now time.Time) {
	wts := wtIndex.forSite(s.Name)
	// Track which worktree keys still exist so stale suspended state for a deleted
	// worktree can be cleared below; a deleted worktree is never revisited
	// otherwise and would show as suspended forever.
	detected := make(map[string]bool, len(wts))
	for _, wt := range wts {
		wtBase := wt.Base // the checkout dir's slug: what this worktree's units are named after
		key := wtKey(s.Name, wtBase)
		detected[key] = true

		e.mu.Lock()
		inFlight := e.inFlight[key]
		suspended := e.suspended[key]
		e.mu.Unlock()
		if !inFlight {
			// Same reality-based reconcile as the main site: if the slot claims
			// suspended but the worktree's worker is actually running (a restore
			// path restarted it without clearing the slot), drop the stale slot so
			// this tick re-suspends it instead of believing it asleep forever. The
			// staleness probe shells out, so it runs outside e.mu and we re-lock to
			// store, re-checking inFlight so an in-flight goroutine wins.
			believed := len(s.WorktreeIdleSuspended[wtBase]) > 0
			if believed && cli.WorktreeIdleSuspendStateIsStale(s, wtBase, s.WorktreeIdleSuspended[wtBase]) {
				_ = config.SetWorktreeIdleSuspendedWorkers(s.Name, wtBase, nil)
				believed = false
			}
			e.mu.Lock()
			if !e.inFlight[key] {
				e.suspended[key] = believed
			}
			suspended = e.suspended[key]
			e.mu.Unlock()
		}

		if neverIdles(s) {
			if suspended {
				e.resumeWorktree(s.Name, wtBase, wt.Path)
			}
			continue
		}

		idleFor, hasRecord := e.tracker.IdleFor(key, now)
		if !hasRecord {
			e.tracker.TouchSite(key, now) // first sighting: start its grace window
			continue
		}
		switch idle.Decide(enabled, timeout, idleFor, hasRecord, suspended) {
		case idle.ActionSuspend:
			e.suspendWorktree(s.Name, wtBase, wt.Path)
		case idle.ActionResume:
			e.resumeWorktree(s.Name, wtBase, wt.Path)
		}
	}
	e.pruneStaleWorktrees(s.Name, detected)
}

// pruneStaleWorktrees clears in-memory and persisted suspended state for the
// site's worktrees that no longer exist (detected is the set of worktree keys
// present this tick), so a removed worktree stops showing as suspended forever.
func (e *idleEngine) pruneStaleWorktrees(siteName string, detected map[string]bool) {
	e.mu.Lock()
	var stale []string
	for key, susp := range e.suspended {
		site, _, isWt := splitWtKey(key)
		if !isWt || site != siteName || !susp {
			continue
		}
		if !detected[key] {
			stale = append(stale, key)
		}
	}
	for _, key := range stale {
		delete(e.suspended, key)
	}
	e.mu.Unlock()
	for _, key := range stale {
		if _, wtBase, ok := splitWtKey(key); ok {
			_ = config.SetWorktreeIdleSuspendedWorkers(siteName, wtBase, nil)
		}
	}
}

// OnActivity resumes a suspended target or sleeping service for an idle key
// (site name or worktree key) and reports whether anything was woken.
func (e *idleEngine) OnActivity(key string) bool {
	if e == nil {
		return false
	}
	if name, ok := strings.CutPrefix(key, svcKeyPrefix); ok {
		e.wakeServicesAsync([]string{name})
		return false
	}
	sleeping := e.sleepingFor(key)
	e.wakeServicesAsync(sleeping)
	e.wakePluginProcessesAsync()
	e.mu.Lock()
	suspended := e.suspended[key]
	resuming := suspended && e.inFlight[key]
	e.mu.Unlock()
	// Only the request that starts a resume is a wake: PHP serves the ones after
	// it while the workers restart. A service still asleep holds up every request.
	woke := len(sleeping) > 0 || (suspended && !resuming)
	if !suspended {
		return woke
	}
	// If a suspend is mid-flight (slow build), resume() below no-ops on the
	// inFlight guard and this wake is dropped. That is fine: the activity already
	// updated last-active, so once the suspend settles the next tick sees the site
	// active again and resumes it (idle < timeout && suspended -> ActionResume).
	if site, wtBase, isWt := splitWtKey(key); isWt {
		if wtPath := wtIndex.pathFor(site, wtBase); wtPath != "" {
			e.resumeWorktree(site, wtBase, wtPath) // resumeWorktree runs its own goroutine
		}
		return woke
	}
	e.resume(key) // resume runs its own goroutine
	return woke
}

// startResumeUntilClear runs the disable-path drain, tracked so wait() covers it.
func (e *idleEngine) startResumeUntilClear() {
	e.spawn("drain", func() { e.resumeUntilClear() })
}

// resumeUntilClear is the disable path's safety net (replacing the tick that used
// to re-resume disabled-but-suspended sites): it retries until nothing is left
// suspended, catching a site whose slow mid-flight suspend resume() had skipped.
func (e *idleEngine) resumeUntilClear() {
	if e == nil {
		return
	}
	deadline := time.Now().Add(5 * time.Minute)
	for time.Now().Before(deadline) {
		if idleActive.Load() {
			return // re-enabled: the live session owns suspend/resume again
		}
		e.ResumeAllSuspended()
		// Keep going while a suspend is still in-flight: it may not have written
		// its list yet, so an empty config alone doesn't mean nothing's suspended.
		if !persistedIdleSuspendExists() && !e.anyInFlight() {
			return
		}
		time.Sleep(500 * time.Millisecond)
	}
}

// anyInFlight reports whether any site's suspend or resume goroutine is running.
func (e *idleEngine) anyInFlight() bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return len(e.inFlight) > 0
}

// persistedIdleSuspendExists reports whether any site or worktree still records a
// non-empty idle-suspended worker list on disk. A read error returns true so the
// drain keeps retrying rather than giving up and stranding a worker.
func persistedIdleSuspendExists() bool {
	if len(config.IdleSuspendedServices()) > 0 || len(config.IdleSuspendedPluginProcesses()) > 0 {
		return true
	}
	reg, err := config.LoadSites()
	if err != nil {
		return true
	}
	for i := range reg.Sites {
		if len(reg.Sites[i].IdleSuspendedWorkers) > 0 {
			return true
		}
		for _, w := range reg.Sites[i].WorktreeIdleSuspended {
			if len(w) > 0 {
				return true
			}
		}
	}
	return false
}

// ResumeAllSuspended resumes every currently-suspended site at once and clears
// any stale persisted suspended-worker lists. Called when idle-suspend is turned
// off so workers come straight back immediately, and so a site whose on-disk
// state drifted from the engine's in-memory view can't keep looking asleep.
func (e *idleEngine) ResumeAllSuspended() {
	if e == nil {
		return
	}
	reg, err := config.LoadSites()
	if err != nil {
		return
	}
	changed := false
	for i := range reg.Sites {
		s := reg.Sites[i]
		// Resume the main site straight from its persisted list, forcing e.suspended
		// so resume() proceeds even if our view drifted (idempotent: a stale running
		// list is a no-op start, then resume clears it and publishes its own refresh).
		if len(s.IdleSuspendedWorkers) > 0 {
			e.mu.Lock()
			e.suspended[s.Name] = true
			e.mu.Unlock()
			e.resume(s.Name)
		}

		// Resume every suspended worktree; if its checkout is gone, just clear the
		// stale slot.
		for wtBase, workers := range s.WorktreeIdleSuspended {
			if len(workers) == 0 {
				continue
			}
			key := wtKey(s.Name, wtBase)
			e.mu.Lock()
			e.suspended[key] = true // ensure resumeWorktree proceeds
			e.mu.Unlock()
			wtPath, err := e.worktreePathForBase(&s, wtBase)
			if err != nil {
				// Transient git error: leave the worker suspended rather than clear
				// the slot and flip state, which would strand it down forever. The
				// next tick resumes it (Decide returns Resume while disabled).
				continue
			}
			if wtPath != "" {
				e.resumeWorktree(s.Name, wtBase, wtPath)
			} else {
				_ = config.SetWorktreeIdleSuspendedWorkers(s.Name, wtBase, nil)
				e.mu.Lock()
				e.suspended[key] = false
				e.mu.Unlock()
			}
			changed = true
		}
	}
	if changed {
		publishSitesChanged()
	}
	e.wakeServicesNow(e.sleepingNames())
	if asleep := asleepGlobalProcesses(); len(asleep) > 0 {
		wakeGlobalProcesses(asleep)
		e.mu.Lock()
		e.procsAsleep = len(asleepGlobalProcesses()) > 0
		e.mu.Unlock()
	}
}

// worktreePathForBase resolves a worktree's checkout dir from its unit-slug base
// by detecting the site's current worktrees. Returns ("", nil) when detection
// succeeds but the worktree is genuinely gone, and ("", err) on a transient git
// error so callers can tell the two apart instead of treating a hiccup as a
// removal and stranding a suspended worker.
func (e *idleEngine) worktreePathForBase(s *config.Site, wtBase string) (string, error) {
	wts, err := detectWorktrees(s.Path, s.PrimaryDomain())
	if err != nil {
		return "", err
	}
	for _, wt := range wts {
		if config.WorktreeUnitSlug(filepath.Base(wt.Path)) == wtBase {
			return wt.Path, nil
		}
	}
	return "", nil
}

// suspend stops a site's workers in the background (a vite site may run a
// one-time build first). The quick state checks happen under the mutex; the slow
// work runs in a goroutine guarded by inFlight so the tick and other sites' wakes
// are never blocked.
func (e *idleEngine) suspend(siteName string) {
	e.mu.Lock()
	if e.suspended[siteName] || e.inFlight[siteName] {
		e.mu.Unlock()
		return
	}
	e.inFlight[siteName] = true
	e.mu.Unlock()

	e.spawn("suspend", func() {
		defer e.clearInFlight(siteName)
		site, err := config.FindSite(siteName)
		if err != nil {
			return
		}
		before := readStats()
		workers := suspendWorkers(site)
		if len(workers) == 0 {
			return // nothing stoppable (e.g. only vite, no build yet)
		}
		recordFreed(before, map[string]func(stats.ContainerStat) bool{config.IdleFreedSite(siteName): ownsSiteWorkers(siteName, "", workers)})
		if err := config.SetSiteIdleSuspendedWorkers(siteName, workers); err != nil {
			fmt.Printf("[WARN] idle-suspend persist %s: %v\n", siteName, err)
		}
		e.mu.Lock()
		e.suspended[siteName] = true
		e.mu.Unlock()
		fmt.Printf("[idle] suspended %s: %v\n", siteName, workers)
		publishSitesChanged()
	})
}

// resume restarts a suspended site's workers in the background.
func (e *idleEngine) resume(siteName string) {
	e.mu.Lock()
	if !e.suspended[siteName] || e.inFlight[siteName] {
		e.mu.Unlock()
		return
	}
	e.inFlight[siteName] = true
	e.mu.Unlock()

	e.spawn("resume", func() {
		defer e.clearInFlight(siteName)
		site, err := config.FindSite(siteName)
		if err != nil {
			return
		}
		if e.handOverToPause(siteName, site) {
			return
		}
		e.wakeServicesNow(e.sleepingFor(siteName)) // workers need their services up
		workers := site.IdleSuspendedWorkers
		resumeWorkers(site, workers)
		if err := config.SetSiteIdleSuspendedWorkers(siteName, nil); err != nil {
			fmt.Printf("[WARN] idle-resume persist %s: %v\n", siteName, err)
		}
		clearFreed(config.IdleFreedSite(siteName))
		e.mu.Lock()
		e.suspended[siteName] = false
		e.mu.Unlock()
		fmt.Printf("[idle] resumed %s: %v\n", siteName, workers)
		publishSitesChanged()
	})
}

// suspendWorktree stops a worktree's own workers in the background, mirroring
// suspend() but targeting the worktree's units (lerd-<w>-<site>-<wtBase>) and
// persisting under the worktree's slot.
func (e *idleEngine) suspendWorktree(siteName, wtBase, wtPath string) {
	key := wtKey(siteName, wtBase)
	e.mu.Lock()
	if e.suspended[key] || e.inFlight[key] {
		e.mu.Unlock()
		return
	}
	e.inFlight[key] = true
	e.mu.Unlock()

	e.spawn("suspend-wt", func() {
		defer e.clearInFlight(key)
		site, err := config.FindSite(siteName)
		if err != nil {
			return
		}
		before := readStats()
		workers := suspendWorktreeWorkers(site, wtPath)
		if len(workers) == 0 {
			return
		}
		recordFreed(before, map[string]func(stats.ContainerStat) bool{config.IdleFreedWorktree(siteName, wtBase): ownsSiteWorkers(siteName, wtBase, workers)})
		if err := config.SetWorktreeIdleSuspendedWorkers(siteName, wtBase, workers); err != nil {
			fmt.Printf("[WARN] idle-suspend persist %s worktree %s: %v\n", siteName, wtBase, err)
		}
		e.mu.Lock()
		e.suspended[key] = true
		e.mu.Unlock()
		fmt.Printf("[idle] suspended %s (worktree %s): %v\n", siteName, wtBase, workers)
		publishSitesChanged()
	})
}

// resumeWorktree restarts a worktree's previously suspended workers.
func (e *idleEngine) resumeWorktree(siteName, wtBase, wtPath string) {
	key := wtKey(siteName, wtBase)
	e.mu.Lock()
	if !e.suspended[key] || e.inFlight[key] {
		e.mu.Unlock()
		return
	}
	e.inFlight[key] = true
	e.mu.Unlock()

	e.spawn("resume-wt", func() {
		defer e.clearInFlight(key)
		site, err := config.FindSite(siteName)
		if err != nil {
			return
		}
		if e.handOverToPause(key, site) {
			return
		}
		e.wakeServicesNow(e.sleepingFor(key))
		var workers []string
		if site.WorktreeIdleSuspended != nil {
			workers = site.WorktreeIdleSuspended[wtBase]
		}
		resumeWorktreeWorkers(site, wtPath, workers)
		if err := config.SetWorktreeIdleSuspendedWorkers(siteName, wtBase, nil); err != nil {
			fmt.Printf("[WARN] idle-resume persist %s worktree %s: %v\n", siteName, wtBase, err)
		}
		clearFreed(config.IdleFreedWorktree(siteName, wtBase))
		e.mu.Lock()
		e.suspended[key] = false
		e.mu.Unlock()
		fmt.Printf("[idle] resumed %s (worktree %s): %v\n", siteName, wtBase, workers)
		publishSitesChanged()
	})
}

// handOverToPause keeps a paused site asleep: its sleep lists, left by a lerd
// that predates the pause taking them over, move into its paused workers so
// unpause restarts them. Reports whether the site was paused.
func (e *idleEngine) handOverToPause(key string, site *config.Site) bool {
	if !site.Paused {
		return false
	}
	if err := config.HandIdleWorkersToPause(site.Name); err != nil {
		fmt.Printf("[WARN] idle hand-over to pause %s: %v\n", site.Name, err)
	}
	e.mu.Lock()
	e.suspended[key] = false
	e.mu.Unlock()
	return true
}

func (e *idleEngine) clearInFlight(siteName string) {
	e.mu.Lock()
	delete(e.inFlight, siteName)
	e.mu.Unlock()
}

// recoverEngine keeps an engine panic from taking down lerd-ui. The feature is
// best-effort; a bad tick logs and the next one tries again.
func recoverEngine(what string) {
	if r := recover(); r != nil {
		fmt.Printf("[WARN] idle engine (%s) recovered: %v\n", what, r)
	}
}
