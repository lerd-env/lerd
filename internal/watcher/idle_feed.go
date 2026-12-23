package watcher

import (
	"context"
	"net"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/geodro/lerd/internal/config"
	"github.com/geodro/lerd/internal/idle"
	"github.com/geodro/lerd/internal/platform"
	"github.com/geodro/lerd/internal/push"
	"github.com/geodro/lerd/internal/reqstats"
)

// activityTracker records per-site last-active times fed by the access feed and
// control socket, read by the engine and persisted to config.IdleActivityFile()
// for lerd-ui and the CLI to render. Allocated once by StartIdle.
var activityTracker *idle.Tracker

// reqAggregator holds rolling per-site request-timing windows fed by the same
// access feed. It runs regardless of idle-suspend and is persisted to
// config.RequestStatsFile() for lerd-ui to read. Allocated once by StartIdle.
var reqAggregator *reqstats.Aggregator

// reqStore is the durable SQLite record of individual requests, written from the
// access feed for the analytics view. Buffered between save ticks and flushed in
// one batch so a busy site isn't a transaction per request. Best-effort: a failed
// open leaves it nil and the aggregator snapshot still drives the live panel.
var (
	reqStore       *reqstats.Store
	reqBufMu       sync.Mutex
	reqBuf         []reqstats.Record
	lastPrune      time.Time
	reqLastSeen    = map[string]time.Time{} // per-site last request time, for cold-start detection
	reqPendingCold = map[string]time.Time{} // stats keys woken from idle whose next app request is cold
	coldGap        time.Duration            // a gap this long or longer marks the next request a cold start
	// reqExcluded mirrors the store's route exclusions so the flush can sieve a
	// silenced route out without a query per request. Refreshed on the save tick,
	// just before the sieve reads it.
	reqExcluded map[string]map[string]bool
)

// reqStatsSaveInterval is how often the request-timing snapshot is flushed to
// disk for lerd-ui. Shorter than the idle tick so the panel feels live.
const reqStatsSaveInterval = 10 * time.Second

// reqStoreFlushInterval is how soon a request reaches the durable store, which
// the dashboard watches to update a site's recent requests as they happen.
const reqStoreFlushInterval = time.Second

// reqStatsPruneInterval throttles how often rows past reqstats.Retention are
// pruned, which is what keeps the DB small.
const reqStatsPruneInterval = time.Hour

// slowNotifier fires a one-time push per newly-flagged slow route on each save
// tick. Allocated once by StartIdle.
var slowNotifier = newSlowRouteNotifier()

// Idle-suspend lifecycle. The control socket is always bound (the toggle/wake
// point); everything else lives in an enabled session started by enableIdle and
// torn down by disableIdle, so a disabled feature does no work at all.
var (
	idleMu       sync.Mutex
	idleCancel   context.CancelFunc // non-nil exactly while a session runs
	idleActive   atomic.Bool        // gate for control-socket activity pings
	idleStartSrc func(stop <-chan struct{}) error
)

// StartIdle wires the idle subsystem: the control socket is always bound, while
// the session (access feed, tick, source watcher) only runs when enabled.
// sourceWatcher runs until its stop channel closes.
func StartIdle(notify func(), sourceWatcher func(stop <-chan struct{}) error) {
	if notify != nil {
		idleNotifyUI = notify
	}
	idleStartSrc = sourceWatcher
	activityTracker = idle.NewTracker(resolveHostToSite)
	idleEng = newIdleEngine(activityTracker)
	reqAggregator = reqstats.New(resolveHostToStatsKey)
	// Worktree domains resolve from an index that lives as long as the daemon, not
	// as long as an idle-suspend session, so request timing attributes worktree
	// traffic whether or not the feature is on.
	wtIndex.refresh()
	go wtIndex.run()
	if st, err := reqstats.OpenStore(config.RequestStatsDB()); err == nil {
		reqStore = st
		// Seed the cold-start clock from the durable store so the first request
		// after a daemon restart is judged against the real last-seen time instead
		// of counting the wake as warm and skewing the route p95.
		if seen, err := st.LastSeenBySite(); err == nil {
			reqLastSeen = seen
		}
		refreshReqExcludes()
	}
	// A request after the site has been idle at least this long is a cold start;
	// tie it to the idle-suspend timeout, the point lerd already treats a site as
	// gone quiet, so a wake's inflated time is kept out of the timing view.
	coldGap = reqstats.DefaultColdGap
	if cfg, err := config.LoadGlobal(); err == nil {
		coldGap = cfg.IdleSuspendTimeout()
	}
	go runNotifier()
	startControlSocket()
	startServiceWakeSocket()

	// The access feed is bound once, for the daemon's life, and fans out to both
	// request stats (always) and idle activity (only while enabled). Idle used to
	// bind it inside its session, but timing stats must run even with idle off, so
	// there is a single always-on reader here.
	startAccessFeed()
	go runReqStatsSaver()
	go runAppleHeal()

	// Boot memory is the persisted config flag, not the ephemeral socket. When
	// off, still resume any workers a prior session left suspended (e.g. toggled
	// off while the watcher was down) so they're never stranded stopped.
	if cfg, err := config.LoadGlobal(); err == nil && cfg.IdleSuspend.Enabled {
		enableIdle()
	} else {
		idleEng.startResumeUntilClear()
	}
}

// enableIdle starts the idle session: seed activity, bind the nginx access feed,
// run the engine tick, and start the source-file watcher, all tied to one cancel
// context. Idempotent and safe to call from boot or a control "enable".
func enableIdle() {
	idleMu.Lock()
	defer idleMu.Unlock()
	if idleCancel != nil {
		return // already running
	}
	ctx, cancel := context.WithCancel(context.Background())
	idleCancel = cancel
	idleActive.Store(true)

	seedActiveSites(activityTracker)
	_ = os.MkdirAll(config.RunDir(), 0755)
	_ = activityTracker.Save(config.IdleActivityFile())

	idleEng.start(ctx)

	// The access feed is bound once in StartIdle and gated on idleActive, so
	// enabling just flips the gate: browsing a quiet site now wakes it. The
	// source-file watcher is the only thing this session still starts.
	if idleStartSrc != nil {
		idleEng.spawn("source-watcher", func() { _ = idleStartSrc(ctx.Done()) })
	}
}

// disableIdle stops the session (tick, access feed, source watcher), then resumes
// every suspended worker in the background via resumeUntilClear, which retries so
// a suspend mid-flight isn't skipped now that no later tick will catch it.
func disableIdle() {
	idleMu.Lock()
	if idleCancel != nil {
		idleActive.Store(false)
		idleCancel()
		idleCancel = nil
	}
	idleMu.Unlock()
	idleEng.startResumeUntilClear()
}

// markNextRequestCold flags a stats key so its next app request counts as cold.
func markNextRequestCold(site string) {
	if site == "" {
		return
	}
	reqBufMu.Lock()
	reqPendingCold[site] = time.Now()
	reqBufMu.Unlock()
}

// idleKeyToStatsKeys maps an idle key (site or site/wtBase) to every stats key
// it covers, including site and worktree instances.
func idleKeyToStatsKeys(key string) []string {
	if key == "" || strings.HasPrefix(key, svcKeyPrefix) {
		return nil
	}
	seen := map[string]struct{}{}
	var keys []string
	add := func(k string) {
		if k == "" {
			return
		}
		if _, ok := seen[k]; !ok {
			seen[k] = struct{}{}
			keys = append(keys, k)
		}
	}
	if site, wtBase, isWt := splitWtKey(key); isWt {
		for _, ref := range wtIndex.forSite(site) {
			if ref.Base == wtBase {
				add(ref.statsKey())
			}
		}
		for _, ref := range wtIndex.hosts() {
			if ref.Site == site && ref.Base == wtBase {
				add(ref.statsKey())
			}
		}
		return keys
	}
	add(key)
	if s, err := config.FindSite(key); err == nil {
		if insts, err := s.Instances(); err == nil {
			for _, inst := range insts {
				add(reqstats.InstanceKey(s.Name, "", inst.Name))
			}
		}
	}
	return keys
}

// handleAccessDatagram fans one nginx access datagram to idle-suspend and
// request timing. Idle runs first so a request waking a site flags it cold.
func handleAccessDatagram(b []byte) {
	woke := false
	if idleActive.Load() {
		if host := idle.ParseAccessHost(b); host != "" {
			if site := activityTracker.TouchHost(host, time.Now()); site != "" {
				woke = idleEng.OnActivity(site)
			}
		}
	}
	if reqAggregator != nil {
		if rec, ok := reqstats.ParseAccessRecord(b); ok {
			if woke {
				if statsKey, ok := siteForHost(rec.Host); ok {
					markNextRequestCold(statsKey)
				}
			}
			ingestAccessRecord(rec)
		}
	}
}

// siteForHost is the seam the request-stats fan-out resolves through; a var so a
// test can inject a resolver without a live site registry.
var siteForHost = resolveHostToStatsKey

// ingestAccessRecord records one parsed request in the store and live
// aggregator, keeping cold starts (idle wakes or gaps past coldGap) out of
// the aggregator so wake latency never trips slow-route alerts.
func ingestAccessRecord(rec reqstats.AccessRecord) {
	appServed := reqstats.IsAppRequest(rec.Status, rec.URI, rec.SecondsToMillis())
	site, resolved := siteForHost(rec.Host)
	cold := false
	if appServed && resolved {
		now := time.Now()
		reqBufMu.Lock()
		last, seen := reqLastSeen[site]
		markedAt, wokeCold := reqPendingCold[site]
		delete(reqPendingCold, site)
		if wokeCold && coldGap > 0 && now.Sub(markedAt) >= coldGap {
			wokeCold = false
		}
		cold = wokeCold || reqstats.IsColdStart(last, seen, now, coldGap)
		reqLastSeen[site] = now
		if reqStore != nil {
			sr := reqstats.RecordFrom(rec, site, now)
			sr.Cold = cold
			reqBuf = append(reqBuf, sr)
		}
		reqBufMu.Unlock()
	}
	if !cold {
		reqAggregator.Record(rec)
	}
}

// runReqStatsSaver flushes the request-timing snapshot to disk on a fixed tick
// for lerd-ui to read, and fires a one-time push for any route newly flagged as
// slow. Runs for the daemon's life, independent of idle. push.Send is a no-op
// when no subscription has opted into the slow_route kind.
func runReqStatsSaver() {
	save := time.NewTicker(reqStatsSaveInterval)
	defer save.Stop()
	flush := time.NewTicker(reqStoreFlushInterval)
	defer flush.Stop()
	for {
		select {
		case <-flush.C:
			flushPendingRequests()
			continue
		case <-save.C:
		}
		if reqAggregator == nil {
			continue
		}
		refreshReqExcludes()
		snap := reqAggregator.Snapshot()
		_ = reqstats.SaveSnapshot(snap, config.RequestStatsFile())
		flushReqStore()
		domainOf := lazyResolver(siteDomainResolver)
		for _, n := range slowNotifier.notifications(snap, domainOf) {
			_ = push.Send(n)
		}
	}
}

// flushPendingRequests writes buffered requests between save ticks. A quiet
// second costs nothing; only a non-empty buffer reads the exclusions and writes.
func flushPendingRequests() {
	reqBufMu.Lock()
	pending := len(reqBuf)
	reqBufMu.Unlock()
	if pending == 0 || reqAggregator == nil {
		return
	}
	refreshReqExcludes()
	flushReqStore()
}

// flushReqStore writes the buffered access records to the durable store in one
// batch and prunes rows past the retention window on a throttled cadence, so the
// store stays bounded without a delete on every tick.
func flushReqStore() {
	if reqStore == nil {
		return
	}
	reqBufMu.Lock()
	batch := reqBuf
	reqBuf = nil
	reqBufMu.Unlock()
	// The sieve is the only thing keeping an excluded route out of the store, and
	// it runs after the set was refreshed on this tick, so the buffer is judged by
	// what the user wants now: an exclusion reaches back over the seconds already
	// taken in, and lifting one lets them through instead of dropping them.
	batch = slices.DeleteFunc(batch, func(r reqstats.Record) bool {
		return isExcludedRoute(r.Site, r.Route)
	})
	if len(batch) > 0 {
		_ = reqStore.Insert(batch)
	}
	if now := time.Now(); now.Sub(lastPrune) >= reqStatsPruneInterval {
		_, _ = reqStore.Prune(now.Add(-reqstats.Retention))
		lastPrune = now
	}
}

// refreshReqExcludes reloads the route exclusions the dashboard writes into the
// store, which is the only channel between the two processes. Failure leaves the
// previous set in place rather than un-silencing every route on a transient
// read error.
func refreshReqExcludes() {
	if reqStore == nil {
		return
	}
	all, err := reqStore.AllExcludedRoutes()
	if err != nil {
		return
	}
	reqBufMu.Lock()
	reqExcluded = all
	reqBufMu.Unlock()
	if reqAggregator != nil {
		reqAggregator.SetExcluded(all)
	}
}

// isExcludedRoute reports whether the user has silenced a route for a stats key,
// resolving a worktree key to its site so one exclusion covers every branch.
// Read at flush time, never at ingest: a record has to be buffered to still be
// there when a lifted exclusion arrives mid-tick.
func isExcludedRoute(key, route string) bool {
	site, _ := reqstats.SplitKey(key)
	reqBufMu.Lock()
	defer reqBufMu.Unlock()
	return reqExcluded[site][route]
}

// accessFeedRetryInterval is how often startAccessFeed retries a failed bind so
// a transient boot-time failure recovers without a full daemon restart.
const accessFeedRetryInterval = 30 * time.Second

// startAccessFeed binds the always-on access-feed reader. A bind that fails at
// boot (a transient FS/permission hiccup on the socket path) is retried in the
// background so the feed and its consumers recover on their own; until it binds
// both consumers degrade to their other signals.
func startAccessFeed() {
	if conn, ok := accessFeedConn(); ok {
		go readDatagrams(conn, handleAccessDatagram)
		return
	}
	go func() {
		t := time.NewTicker(accessFeedRetryInterval)
		defer t.Stop()
		for range t.C {
			if conn, ok := accessFeedConn(); ok {
				go readDatagrams(conn, handleAccessDatagram)
				return
			}
		}
	}()
}

// accessFeedConn binds the nginx access feed listener per platform: a unix
// datagram socket on Linux (bind-mounted into the rootless nginx container), or
// UDP on macOS where nginx is in the VM and the host socket isn't reachable.
func accessFeedConn() (net.PacketConn, bool) {
	if platform.Current.UsesMachineVM {
		return listenUDP(config.AccessFeedListenAddr())
	}
	return listenDatagram(config.AccessSocketPath())
}

// listenUDP binds a UDP socket at addr for the macOS access feed. ok=false on
// failure, matching listenDatagram so callers skip the feed the same way.
func listenUDP(addr string) (net.PacketConn, bool) {
	conn, err := net.ListenPacket("udp", addr)
	if err != nil {
		return nil, false
	}
	return conn, true
}

// listenDatagram binds a unix datagram socket at path under RunDir, replacing any
// stale one. ok=false on failure (idle-suspend is best-effort, so callers skip).
// 0660 matches nginx's writer uid on the access socket and the UI stream socket.
func listenDatagram(path string) (net.PacketConn, bool) {
	if err := os.MkdirAll(config.RunDir(), 0755); err != nil {
		return nil, false
	}
	_ = os.Remove(path)
	conn, err := net.ListenPacket("unixgram", path)
	if err != nil {
		return nil, false
	}
	_ = os.Chmod(path, 0660)
	return conn, true
}

// readDatagrams delivers each datagram to handle until the socket closes (daemon
// shutdown), at which point ReadFrom errors and the loop exits.
func readDatagrams(conn net.PacketConn, handle func([]byte)) {
	buf := make([]byte, 4096)
	for {
		n, _, err := conn.ReadFrom(buf)
		if err != nil {
			return
		}
		handle(buf[:n])
	}
}

// resolveHostToSite maps a request host to its idle key: the worktree's, so its
// traffic wakes it and not the parent, or the site's. A subdomain only a wildcard
// serves belongs to the closest domain above it; ok=false means no site's host.
func resolveHostToSite(host string) (string, bool) {
	if key, ok := serviceKeyForHost(host); ok {
		return key, true
	}
	for _, h := range config.HostAndParents(host) {
		if wt, ok := wtIndex.lookup(h); ok {
			return wtKey(wt.Site, wt.Base), true
		}
		if site, err := config.FindSiteByOwnDomain(h); err == nil {
			return site.Name, true
		}
	}
	return "", false
}

// serviceKeyForHost maps a service's own domain to its idle key, so traffic to
// it keeps the service awake and wakes it when asleep.
func serviceKeyForHost(host string) (string, bool) {
	for name, domain := range config.ServiceDomains() {
		if domain == host {
			return svcKey(name), true
		}
	}
	return "", false
}

// resolveHostToStatsKey maps a request host to its request-store key. It is the
// idle key's twin, and separate on purpose: a worktree's stats key carries the
// sanitized branch, the identity the HTTP API, MCP and the worktree registries
// already share, while its idle key carries the checkout dir the worker units are
// named after. Readers ask by branch, so the writer must record by branch.
func resolveHostToStatsKey(host string) (string, bool) {
	if _, ok := serviceKeyForHost(host); ok {
		return "", false
	}
	for _, h := range config.HostAndParents(host) {
		if wt, ok := wtIndex.lookup(h); ok {
			return wt.statsKey(), true
		}
		if site, err := config.FindSiteByOwnDomain(h); err == nil {
			return siteStatsKey(site, h), true
		}
	}
	return "", false
}

// siteStatsKey times an instance's own domains apart from the main's.
func siteStatsKey(site *config.Site, host string) string {
	insts, _ := site.Instances()
	for _, inst := range insts {
		if slices.ContainsFunc(inst.Domains, func(d string) bool { return strings.EqualFold(d, host) }) {
			return reqstats.InstanceKey(site.Name, "", inst.Name)
		}
	}
	return site.Name
}

// seedActiveSites restores each site's last-active time on startup: from the
// persisted file when present (so a restart/deploy keeps the countdown going),
// otherwise seeded to now (a new or never-seen site gets the grace window rather
// than looking instantly idle).
func seedActiveSites(t *idle.Tracker) {
	saved := idle.LoadActivity(config.IdleActivityFile())
	reg, err := config.LoadSites()
	if err != nil {
		return
	}
	now := time.Now()
	for _, s := range reg.Sites {
		if ts, ok := saved[s.Name]; ok && ts > 0 {
			t.TouchSite(s.Name, time.Unix(ts, 0))
		} else {
			t.TouchSite(s.Name, now)
		}
	}
	// Restore persisted worktree and service countdowns too, so a restart doesn't
	// hand each a fresh grace window (which would also wake a sleeping service).
	// A stale key is harmless: the engine only acts on what it re-detects.
	for key, ts := range saved {
		if ts > 0 && (strings.IndexByte(key, '/') >= 0 || strings.HasPrefix(key, svcKeyPrefix)) {
			t.TouchSite(key, time.Unix(ts, 0))
		}
	}
}
