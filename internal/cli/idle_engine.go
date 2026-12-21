package cli

import (
	"fmt"
	"maps"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/geodro/lerd/internal/config"
	nodeDet "github.com/geodro/lerd/internal/node"
	"github.com/geodro/lerd/internal/siteinfo"
	"github.com/geodro/lerd/internal/siteops"
	"github.com/geodro/lerd/internal/webserver"
)

// unitStatesOKFn snapshots every lerd-* unit's state plus a trust flag; a var so
// tests can pin which units exist. A worker absent from the map has had its unit
// removed entirely, which is idle-suspend's signature (it removes units, not just
// stops them) — but only when the snapshot is trustworthy. The flag is false when
// the systemctl enumeration failed, in which case every unit looks absent.
var unitStatesOKFn = siteinfo.AllUnitStatesOK

// SuspendWorkersForIdle stops ALL of the site's running workers (queue, Horizon,
// scheduler, Stripe, vite, ...) and returns the names to persist as
// Site.IdleSuspendedWorkers. An idle site does no background work.
//
// Vite is the one special case: stopping it makes Laravel's @vite directive fall
// back to the built asset manifest, so a site with no build would serve a broken
// page. So before sleeping we ensure a usable build exists (running `npm run
// build` if missing) and clear public/hot; if no build can be produced, vite is
// left running for that site. Idempotent.
//
// The returned set also includes declared workers whose unit was removed entirely
// (see appendLostSuspended), so an idle site whose persisted suspended list was
// wiped while its units stayed gone (e.g. a reinstall) is re-marked as sleepy
// rather than left showing as "off" with no way for the engine to recover it.
func SuspendWorkersForIdle(site *config.Site) []string {
	running := collectRunningWorkers(site)

	// Resolve vite up front (it may run a build), before stopping anything, so
	// the site stays fully up during the one-time build.
	viteSleepable := true
	if containsString(running, "vite") {
		viteSleepable = ensureViteSleepable(site)
	}

	var suspended []string
	for _, w := range running {
		if w == "vite" && !viteSleepable {
			continue // no usable build; keep vite running so the page isn't broken
		}
		if !idleWorkerResumable(site, w) {
			// An orphaned unit (no framework definition) can't be brought back by
			// ResumeWorkersForIdle, so leave it running rather than strand it
			// suspended forever. collectRunningWorkers includes such orphans.
			continue
		}
		suspended = append(suspended, w)
	}
	procs := runningSiteProcesses(site)
	// Recorded before anything stops: the stops are paced, and a lerd install that
	// read sites.yaml meanwhile would put the awake site's vhost back.
	if stopping := slices.Concat(suspended, procs); len(stopping) > 0 {
		if err := config.SetSiteIdleSuspendedWorkers(site.Name, stopping); err != nil {
			fmt.Printf("[WARN] idle-suspend persist %s: %v\n", site.Name, err)
		}
	}
	stopForIdle(site, suspended)
	stopSiteProcesses(site, procs)
	final := append(appendLostSuspended(site, suspended), procs...)
	// A dev server whose unit was already gone stopped no request; swap for it too.
	if !hostProxyVhostSwapApplies(site.IsHostProxy(), suspended) {
		idleSwapDevServerToWaking(site, final)
	}
	return final
}

// Seams for tests: what stopping and swapping to the waking page do.
var (
	idleStopWorkers           = stopWorkersByName
	idleSwapDevServerToWaking = swapHostProxyVhostToWaking
)

// stopForIdle stops the suspended workers. A host-proxy site's dev server is
// its only request-serving process, so the waking page goes up first: a request
// arriving while it stops then wakes the site rather than finding a dead port.
func stopForIdle(site *config.Site, suspended []string) {
	if hostProxyVhostSwapApplies(site.IsHostProxy(), suspended) {
		idleSwapDevServerToWaking(site, suspended)
	}
	idleStopWorkers(site, suspended)
}

// appendLostSuspended adds any of the site's declared workers (.lerd.yaml) whose
// systemd unit is gone entirely and that are resumable. A removed unit is
// idle-suspend's own signature, so such a worker is one whose persisted
// "suspended" marking was lost (e.g. a reinstall cleared the list) while its unit
// stayed gone; re-listing it restores the sleeping state instead of leaving it
// showing as "off". A worker that merely crashed or stopped still has its unit
// (active/failed/inactive), so it is left to worker-healing; one the user stopped
// or removed is dropped from .lerd.yaml entirely, so neither is ever re-marked.
func appendLostSuspended(site *config.Site, suspended []string) []string {
	proj, err := config.LoadProjectConfig(site.Path)
	if err != nil || proj == nil {
		return suspended
	}
	states, ok := unitStatesOKFn()
	if !ok {
		// The systemctl enumeration failed, so absence proves nothing — every unit
		// looks gone. Infer no lost-suspended workers rather than re-mark every
		// declared worker and resume ones the user never had running.
		return suspended
	}
	insts := config.DeclaredInstanceNames(site.Path)
	for _, w := range proj.RunWorkers() {
		if containsString(suspended, w) {
			continue
		}
		units := []string{config.WorkerUnit(w, site.Name, "")}
		for _, inst := range insts {
			units = append(units, config.InstanceWorkerUnit(w, site.Name, inst))
		}
		if slices.ContainsFunc(units, func(u string) bool { _, ok := states[u]; return ok }) {
			continue // a unit still present -> not idle-suspend's doing, leave it alone
		}
		if idleWorkerResumable(site, w) {
			suspended = append(suspended, w)
		}
	}
	return suspended
}

// idleWorkerResumable reports whether ResumeWorkersForIdle (resumeWorkersByName)
// can bring a worker back. Idle-suspend must never stop a worker it can't
// restart, or the worker is stranded suspended forever. Mirrors the branches of
// resumeWorkersByName so the two stay in lockstep.
func idleWorkerResumable(site *config.Site, workerName string) bool {
	switch workerName {
	case "stripe":
		return true
	case hostProxyWorkerName:
		// resumeWorkersByName only restarts the host-proxy worker when the project
		// still declares a proxy command; without this guard a site whose proxy
		// block was removed would be suspended but never resumed.
		proj, _ := config.LoadProjectConfig(site.Path)
		return config.ProjectProxy(site.Path, proj) != nil
	}
	fw, ok := config.GetFrameworkForDir(site.Framework, site.Path)
	if !ok || fw.Workers == nil {
		return false
	}
	_, ok = fw.Workers[workerName]
	return ok
}

// ResumeWorkersForIdle restarts workers previously suspended by idle-suspend.
// Idempotent: starting an already-running worker is harmless, which lets the
// engine self-heal stale suspended state after a `lerd start` restarted them.
func ResumeWorkersForIdle(site *config.Site, workers []string) {
	phpVersion := site.PHPVersion
	if resolved, err := phpVersionForDir(site.Path); err == nil && resolved != "" {
		phpVersion = resolved
	}
	resumeSiteWorkers(site, workers, phpVersion)
	// Restore the host-proxy proxy vhost the suspend swapped to the waking page,
	// once the dev server is listening again.
	restoreHostProxyVhostAfterIdle(site, workers)
}

// hostProxyVhostSwapApplies reports whether idle suspend/resume should swap a
// site's vhost: only for a host-proxy site whose suspended (or resumed) worker
// set includes the app dev server. Every other site or worker set leaves the
// vhost untouched.
func hostProxyVhostSwapApplies(isHostProxy bool, workers []string) bool {
	return isHostProxy && containsString(workers, hostProxyWorkerName)
}

// swapHostProxyVhostToWaking swaps a host-proxy site's proxy vhost to the
// auto-refreshing waking page when idle-suspend stops its dev server, so a
// request to the sleeping site serves a "starting back up" page (the access hit
// drives the resume) instead of a 502 from nginx proxying to the dead port.
// No-op unless the site is host-proxy and its app worker is among the suspended
// set.
func swapHostProxyVhostToWaking(site *config.Site, suspended []string) {
	if !hostProxyVhostSwapApplies(site.IsHostProxy(), suspended) {
		return
	}
	if err := swapSiteToWaking(site); err != nil {
		fmt.Printf("[WARN] idle-suspend waking vhost %s: %v\n", site.Name, err)
		return
	}
	webserver.ReloadOrWarn("")
}

// restoreHostProxyVhostAfterIdle restores a host-proxy site's proxy vhost after
// idle-resume restarts its dev server. It waits for the dev server to be
// listening again first so the waking page's auto-refresh keeps serving until the
// app can answer, rather than flashing nginx's own 502 (which carries no refresh
// and would break the reload loop) during the dev server's warmup.
func restoreHostProxyVhostAfterIdle(site *config.Site, workers []string) {
	if !hostProxyVhostSwapApplies(site.IsHostProxy(), workers) {
		return
	}
	// Poll the dev-server port, bounded to 60s. Vite/Nuxt can take many seconds to
	// bind after launch. Wait on the site's registered proxied port — always set
	// for a host-proxy site — rather than only the committed proxy block's port,
	// which is unset for an auto-allocated dev server and used to skip the wait and
	// flash a bare 502 on warmup.
	if port := hostProxyResumeWaitPort(site); port > 0 {
		waitForServeOrBuild(site.Path, port, 60*time.Second)
	}
	if err := siteops.RegenerateSiteVhost(site, site.PrimaryDomain()); err != nil {
		fmt.Printf("[WARN] idle-resume host-proxy vhost %s: %v\n", site.Name, err)
		return
	}
	webserver.ReloadOrWarn("")
}

// hostProxyResumeWaitPort returns the host port idle-resume waits on before
// restoring a host-proxy site's proxy vhost: the committed proxy block's port when
// it carries one, else the site's registered proxied port (HostPort, always >0 for
// a host-proxy site). The fallback is what stops an auto-allocated dev server —
// whose committed proxy block has no fixed port — from skipping the wait and
// flashing a bare 502 during warmup.
func hostProxyResumeWaitPort(site *config.Site) int {
	if proxy := parentProxyConfig(*site); proxy != nil && proxy.Port > 0 {
		return proxy.Port
	}
	return site.HostPort
}

// waitForHostPort blocks until a TCP connection to the host port succeeds or the
// timeout elapses, polling cheaply. Gates the host-proxy proxy-vhost restore on
// the dev server actually accepting connections again.
func waitForHostPort(port int, timeout time.Duration) {
	waitUntil(timeout, func() bool { return hostPortAnswers(port) })
}

// waitForServeOrBuild waits for the dev server's port, or for lerd to start
// building the checkout: a server that compiles first is then shown by its
// build page, not held on the waking page for the whole build.
func waitForServeOrBuild(path string, port int, timeout time.Duration) {
	// Only a state written around this wake counts: a build cut off by a stop or
	// a suspend leaves "building" on disk long after its wrapper is gone.
	since := time.Now().Add(-10 * time.Second)
	waitUntil(timeout, func() bool {
		if hostPortAnswers(port) {
			return true
		}
		st := config.ReadBuildState(path)
		fresh := st.Started.After(since) || st.Finished.After(since)
		return fresh && (st.State == config.BuildStateBuilding || st.State == config.BuildStateFailed)
	})
}

func waitUntil(timeout time.Duration, done func() bool) {
	for deadline := time.Now().Add(timeout); time.Now().Before(deadline); time.Sleep(250 * time.Millisecond) {
		if done() {
			return
		}
	}
}

// hostPortAnswers dials where the dev server was told to bind: Linux gives it
// the gateway address, which loopback never reaches.
func hostPortAnswers(port int) bool {
	host := hostProxyBindAddr()
	if host == "0.0.0.0" {
		host = "127.0.0.1"
	}
	conn, err := net.DialTimeout("tcp", net.JoinHostPort(host, strconv.Itoa(port)), time.Second)
	if err != nil {
		return false
	}
	_ = conn.Close()
	return true
}

// SuspendWorktreeWorkersForIdle stops the workers running for the worktree at
// wtPath and returns their names to persist. Vite builds in the worktree's own
// checkout first, so a sleeping worktree still serves built assets.
func SuspendWorktreeWorkersForIdle(site *config.Site, wtPath string) []string {
	running := collectRunningWorktreeWorkers(site, wtPath)

	viteSleepable := true
	if containsString(running, "vite") {
		viteSleepable = ensureViteSleepableAt(site, wtPath)
	}

	var suspended []string
	for _, w := range running {
		if w == "vite" && !viteSleepable {
			continue
		}
		WorkerStopForSite(site.Name, wtPath, w) //nolint:errcheck
		suspended = append(suspended, w)
	}
	return suspended
}

// ResumeWorktreeWorkersForIdle restarts a worktree's previously suspended
// workers. Idempotent, like ResumeWorkersForIdle.
func ResumeWorktreeWorkersForIdle(site *config.Site, wtPath string, workers []string) {
	phpVersion := site.PHPVersion
	if resolved, err := phpVersionForDir(wtPath); err == nil && resolved != "" {
		phpVersion = resolved
	}
	defs := worktreeWorkerDefs(site, wtPath)
	for _, w := range workers {
		worker, ok := defs[w]
		if !ok {
			continue
		}
		WorkerStartForSite(site.Name, wtPath, phpVersion, w, worker, true) //nolint:errcheck
	}
}

// IdleSuspendStateIsStale reports whether a site's idle-suspended set has drifted:
// a listed worker runs, or one suspend would stop runs unlisted. Trusting it would
// leave the engine believing the site asleep while those workers run for good.
func IdleSuspendStateIsStale(site *config.Site) bool {
	if len(site.IdleSuspendedWorkers) == 0 {
		return false
	}
	// A plugin process runs only once something started it, so one running means awake.
	if len(runningSiteProcesses(site)) > 0 {
		return true
	}
	for _, w := range collectRunningWorkers(site) {
		if containsString(site.IdleSuspendedWorkers, w) {
			return true
		}
		// One started since the site went to sleep, a dev command added to
		// .lerd.yaml say, means it is awake. Suspend leaves vite without a build
		// and orphaned units running on purpose, so those are not drift.
		if w == "vite" && !viteManifestExists(site.Path, sitePublicDir(site)) {
			continue
		}
		if idleWorkerResumable(site, w) {
			return true
		}
	}
	return false
}

// IdleWorkersStillAsleep is the part of a site's idle-suspended set that is
// not running, the workers a stale set must not forget.
func IdleWorkersStillAsleep(site *config.Site) []string {
	running := append(collectRunningWorkers(site), runningSiteProcesses(site)...)
	var asleep []string
	for _, w := range site.IdleSuspendedWorkers {
		if !containsString(running, w) {
			asleep = append(asleep, w)
		}
	}
	return asleep
}

// WorktreeIdleSuspendStateIsStale is IdleSuspendStateIsStale for a single git
// worktree: it reports whether the worktree's persisted idle-suspended set has
// drifted from reality (a worker it claims suspended is actually running, e.g.
// an install/relink restarted it without clearing the slot). The engine calls it
// at startup so a stale worktree list is discarded rather than seeded from, which
// would wedge the worktree as suspended forever and never re-suspend it.
func WorktreeIdleSuspendStateIsStale(site *config.Site, wtBase string, suspended []string) bool {
	if len(suspended) == 0 {
		return false
	}
	states := siteinfo.AllUnitStates()
	for _, w := range suspended {
		unit := config.WorkerUnit(w, site.Name, wtBase)
		if unitIsActiveOrActivating(unit) || timerIsActive(states, unit) {
			return true
		}
	}
	return false
}

// ensureViteSleepable makes a site safe to stop vite on. Vite needs a built
// asset manifest to fall back to once its dev server stops; if one is missing it
// runs `npm run build` (blocking) and reports whether a manifest now exists.
// When sleepable it clears public/hot so @vite uses the manifest, not the
// stopped dev server. A build that fails leaves vite running, so a sleeping site
// never serves a broken page.
//
// The build runs at most once per checkout, never on every suspend: a manifest
// persists across dev runs, so once one exists later suspends reuse it. Don't
// "freshen" it by rebuilding each suspend — that would thrash a flapping site
// for no benefit, and a sleeping site serving slightly stale assets is fine
// (editing it wakes it, and an edit rebuilds via the dev server anyway).
func ensureViteSleepable(site *config.Site) bool {
	return ensureViteSleepableAt(site, site.Path)
}

// ensureViteSleepableAt is ensureViteSleepable for an arbitrary checkout dir, so
// a git worktree's own vite can sleep against a build in the worktree path rather
// than the main site's.
func ensureViteSleepableAt(site *config.Site, dir string) bool {
	pub := sitePublicDir(site)
	if !viteManifestExists(dir, pub) {
		// Build at most once per checkout per session. A worktree often has no
		// built manifest and its `npm run build` may fail (deps not installed);
		// without this guard the engine would re-run the build on every 30s tick
		// for such a checkout, since a failed build leaves it unsuspended.
		if _, tried := viteBuildAttempted.LoadOrStore(dir, struct{}{}); !tried {
			runViteBuildAt(site, dir)
		}
	}
	if !viteManifestExists(dir, pub) {
		return false
	}
	_ = os.Remove(filepath.Join(dir, pub, "hot"))
	return true
}

// viteBuildAttempted remembers the checkouts the idle engine has already tried a
// one-time `npm run build` for this session, so a failing build is not retried
// every tick. A later successful dev run drops a manifest that ensureViteSleepableAt
// picks up regardless of this set.
var viteBuildAttempted sync.Map

// runViteBuildAt runs `npm run build` in dir (a site or worktree checkout). A
// var so tests can stand in for the host build without invoking the manager/npm.
var runViteBuildAt = func(site *config.Site, dir string) {
	nodeVersion := site.NodeVersion
	if nodeVersion == "" {
		nodeVersion = "default"
	}
	cmd := nodeDet.Active().Command(nodeVersion, "npm", []string{"run", "build"})
	cmd.Dir = dir
	cmd.Env = shimLeadingEnv(os.Environ()) // wayfinder needs lerd's php shim to lead PATH — issue #381
	if out, err := cmd.CombinedOutput(); err != nil {
		fmt.Printf("[idle] %s: `npm run build` failed, keeping vite running: %v\n%s\n",
			site.Name, err, lastBytes(out, 600))
	}
}

// sitePublicDir is the site's public document root relative to its project root.
func sitePublicDir(site *config.Site) string {
	return config.PublicDirFor(*site)
}

// viteManifestExists reports whether a built Vite manifest is present, covering
// both the Vite 5+ location and the older .vite/ one.
func viteManifestExists(sitePath, pub string) bool {
	for _, p := range []string{
		filepath.Join(sitePath, pub, "build", "manifest.json"),
		filepath.Join(sitePath, pub, "build", ".vite", "manifest.json"),
	} {
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			return true
		}
	}
	return false
}

func containsString(ss []string, want string) bool {
	for _, s := range ss {
		if s == want {
			return true
		}
	}
	return false
}

// removeWorker returns ss without the first occurrence of w plus whether it was
// present, preserving the order of the rest. The full-slice expression forces a
// fresh backing array so the caller's slice isn't mutated underneath it.
func removeWorker(ss []string, w string) ([]string, bool) {
	for i, s := range ss {
		if s == w {
			return append(ss[:i:i], ss[i+1:]...), true
		}
	}
	return ss, false
}

// ClearIdleSuspendOnStart drops workerName from the site's (or, for a worktree
// checkout, that worktree's) persisted idle-suspended set whenever the worker is
// (re)started outside the idle engine: an install, a relink, or `lerd worker
// start`. A running worker can't be idle-suspended, so a stale entry would make
// the engine boot believing the site is asleep and never re-suspend it. Cheap
// no-op (one read, no write) when the worker isn't in the set, which is the
// common case for the vast majority of starts.
func ClearIdleSuspendOnStart(siteName, sitePath, workerName string) {
	site, err := config.FindSite(siteName)
	if err != nil {
		return
	}
	if sitePath != "" && !config.SamePath(sitePath, site.Path) {
		wtBase := config.WorktreeUnitSlug(filepath.Base(sitePath))
		if next, changed := removeWorker(site.WorktreeIdleSuspended[wtBase], workerName); changed {
			_ = config.SetWorktreeIdleSuspendedWorkers(siteName, wtBase, next)
			_ = config.ForgetIdleFreedWorker(config.IdleFreedWorktree(siteName, wtBase), workerName)
		}
		return
	}
	if next, changed := removeWorker(site.IdleSuspendedWorkers, workerName); changed {
		_ = config.SetSiteIdleSuspendedWorkers(siteName, next)
		_ = config.ForgetIdleFreedWorker(config.IdleFreedSite(siteName), workerName)
	}
}

func lastBytes(b []byte, n int) []byte {
	if len(b) <= n {
		return b
	}
	return b[len(b)-n:]
}

// worktreeWorkerDefs is every worker a worktree can run: main's, which auto-start
// reads, with the branch's own definitions over them, so a worker either side
// declares sleeps and wakes with the branch's command where it has one.
func worktreeWorkerDefs(site *config.Site, wtPath string) map[string]config.FrameworkWorker {
	defs := map[string]config.FrameworkWorker{}
	for _, dir := range []string{site.Path, wtPath} {
		if fw, ok := config.GetFrameworkForDir(site.Framework, dir); ok {
			maps.Copy(defs, fw.Workers)
		}
	}
	return defs
}
