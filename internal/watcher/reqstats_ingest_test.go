package watcher

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/geodro/lerd/internal/config"
	gitpkg "github.com/geodro/lerd/internal/git"
	"github.com/geodro/lerd/internal/idle"
	"github.com/geodro/lerd/internal/reqstats"
)

// A cold start (the first request after the site sat idle past coldGap) must not
// reach the live aggregator, so the slow-route notifier and the doctor never fire
// on a wake's inflated time. A warm request still counts.
func TestIngestAccessRecord_ColdStartExcludedFromAggregator(t *testing.T) {
	resolve := func(h string) (string, bool) {
		if h == "app.test" {
			return "app", true
		}
		return "", false
	}
	prevAgg, prevResolve, prevStore := reqAggregator, siteForHost, reqStore
	prevLastSeen, prevGap := reqLastSeen, coldGap
	t.Cleanup(func() {
		reqAggregator, siteForHost, reqStore = prevAgg, prevResolve, prevStore
		reqLastSeen, coldGap = prevLastSeen, prevGap
	})
	siteForHost = resolve
	reqAggregator = reqstats.New(resolve)
	reqStore = nil
	reqLastSeen = map[string]time.Time{}
	coldGap = 30 * time.Minute

	rec := reqstats.AccessRecord{Host: "app.test", Method: "GET", URI: "/dash", RequestTime: 1.5, Status: 200}

	ingestAccessRecord(rec) // warm: first ever request, not a cold start
	// Back-date the site's last-seen so the next request lands past coldGap.
	reqLastSeen["app"] = time.Now().Add(-time.Hour)
	ingestAccessRecord(rec) // cold: must be dropped from the aggregator

	snap, ok := reqAggregator.SiteSnapshot("app")
	if !ok {
		t.Fatal("aggregator should have the warm sample")
	}
	if snap.Samples != 1 {
		t.Fatalf("aggregator samples = %d, want 1 (the cold start excluded)", snap.Samples)
	}
}

// A WebSocket upgrade reaches neither the durable store nor the cold-start clock:
// its request time is the socket's lifetime, not work the app did. The aggregator
// filters upgrades itself, so what only this fan-out decides is the store write
// and the clock, and those are what this asserts.
func TestIngestAccessRecord_WebSocketUpgradeNotRecorded(t *testing.T) {
	resolve := func(h string) (string, bool) {
		if h == "app.test" {
			return "app", true
		}
		return "", false
	}
	store, err := reqstats.OpenStore(filepath.Join(t.TempDir(), "reqstats.db"))
	if err != nil {
		t.Fatalf("OpenStore: %v", err)
	}
	prevAgg, prevResolve, prevStore := reqAggregator, siteForHost, reqStore
	prevLastSeen, prevBuf := reqLastSeen, reqBuf
	t.Cleanup(func() {
		reqAggregator, siteForHost, reqStore = prevAgg, prevResolve, prevStore
		reqLastSeen, reqBuf = prevLastSeen, prevBuf
		store.Close()
	})
	siteForHost = resolve
	reqAggregator = reqstats.New(resolve)
	reqStore = store
	reqLastSeen = map[string]time.Time{}
	reqBuf = nil

	ingestAccessRecord(reqstats.AccessRecord{Host: "app.test", Method: "GET", URI: "/dash", RequestTime: 0.04, Status: 200})
	if len(reqBuf) != 1 {
		t.Fatalf("buffered %d records, want the page request", len(reqBuf))
	}

	// Back-date the clock to a value the upgrade must leave untouched.
	warmAt := time.Now().Add(-time.Hour)
	reqLastSeen["app"] = warmAt
	ingestAccessRecord(reqstats.AccessRecord{Host: "app.test", Method: "GET", URI: "/app/cb1dxmnqqfb88d7hnchk", RequestTime: 3623.181, Status: 101})

	if len(reqBuf) != 1 {
		t.Errorf("buffered %d records, want 1: the upgrade must not be stored", len(reqBuf))
	}
	if !reqLastSeen["app"].Equal(warmAt) {
		t.Error("the upgrade advanced the cold-start clock, so the next real request would count as warm")
	}
	snap, ok := reqAggregator.SiteSnapshot("app")
	if !ok {
		t.Fatal("aggregator should have the page request")
	}
	if snap.Samples != 1 {
		t.Errorf("aggregator samples = %d, want 1 (the upgrade excluded)", snap.Samples)
	}
}

// A request that wakes an idle-suspended site must be flagged cold even when the
// site has no prior request history (last-seen empty), keeping the wake's inflated
// latency out of the live aggregator while the next request counts as warm.
func TestHandleAccessDatagram_WakingIdleSiteIsColdWithoutHistory(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())

	resolve := func(h string) (string, bool) {
		if h == "app.test" {
			return "app", true
		}
		return "", false
	}
	store, err := reqstats.OpenStore(filepath.Join(t.TempDir(), "reqstats.db"))
	if err != nil {
		t.Fatalf("OpenStore: %v", err)
	}
	prevAgg, prevResolve, prevStore := reqAggregator, siteForHost, reqStore
	prevLastSeen, prevPending, prevBuf, prevGap := reqLastSeen, reqPendingCold, reqBuf, coldGap
	prevTracker, prevEng, prevActive := activityTracker, idleEng, idleActive.Load()
	prevResume := resumeWorkers
	t.Cleanup(func() {
		if idleEng != nil {
			idleEng.wait()
		}
		reqAggregator, siteForHost, reqStore = prevAgg, prevResolve, prevStore
		reqLastSeen, reqPendingCold, reqBuf, coldGap = prevLastSeen, prevPending, prevBuf, prevGap
		activityTracker, idleEng = prevTracker, prevEng
		idleActive.Store(prevActive)
		resumeWorkers = prevResume
		store.Close()
	})

	resumeWorkers = func(*config.Site, []string) {}
	if err := config.AddSite(config.Site{
		Name:                 "app",
		Domains:              []string{"app.test"},
		Path:                 t.TempDir(),
		Framework:            "laravel",
		IdleSuspendedWorkers: []string{"queue"},
	}); err != nil {
		t.Fatalf("AddSite: %v", err)
	}

	siteForHost = resolve
	reqAggregator = reqstats.New(resolve)
	reqStore = store
	reqLastSeen = map[string]time.Time{}
	reqPendingCold = map[string]time.Time{}
	reqBuf = nil
	coldGap = 30 * time.Minute
	activityTracker = idle.NewTracker(resolve)
	idleEng = newIdleEngine(activityTracker)
	idleActive.Store(true)

	// First ever request to a suspended site (no history): must be flagged cold.
	wakeLine := []byte("<190>Jun 12 10:00:00 lerdaccess: app.test|200|1.050|GET|/dash")
	handleAccessDatagram(wakeLine)
	idleEng.wait()

	reqBufMu.Lock()
	if len(reqBuf) != 1 {
		reqBufMu.Unlock()
		t.Fatalf("buffered %d records, want 1", len(reqBuf))
	}
	if !reqBuf[0].Cold {
		reqBufMu.Unlock()
		t.Fatal("first request waking an idle-suspended site with no history must be marked cold")
	}
	reqBufMu.Unlock()
	if snap, ok := reqAggregator.SiteSnapshot("app"); ok && snap.Samples != 0 {
		t.Fatalf("aggregator samples = %d after cold wake, want 0", snap.Samples)
	}

	// Subsequent request after the site is awake: must be warm.
	warmLine := []byte("<190>Jun 12 10:00:02 lerdaccess: app.test|200|0.040|GET|/dash")
	handleAccessDatagram(warmLine)

	reqBufMu.Lock()
	if len(reqBuf) != 2 {
		reqBufMu.Unlock()
		t.Fatalf("buffered %d records, want 2", len(reqBuf))
	}
	if reqBuf[1].Cold {
		reqBufMu.Unlock()
		t.Fatal("second request after wake must be warm")
	}
	reqBufMu.Unlock()
	snap, ok := reqAggregator.SiteSnapshot("app")
	if !ok || snap.Samples != 1 {
		t.Fatalf("aggregator samples = %d (ok=%v), want 1 warm sample", snap.Samples, ok)
	}
}

// A site with no suspended workers of its own whose sleeping service is woken by
// the request must also be flagged cold even with no prior request history.
func TestHandleAccessDatagram_WakingSleepingServiceIsColdWithoutHistory(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())

	resolve := func(h string) (string, bool) {
		if h == "shop.test" {
			return "shop", true
		}
		return "", false
	}
	store, err := reqstats.OpenStore(filepath.Join(t.TempDir(), "reqstats.db"))
	if err != nil {
		t.Fatalf("OpenStore: %v", err)
	}
	prevAgg, prevResolve, prevStore := reqAggregator, siteForHost, reqStore
	prevLastSeen, prevPending, prevBuf, prevGap := reqLastSeen, reqPendingCold, reqBuf, coldGap
	prevTracker, prevEng, prevActive := activityTracker, idleEng, idleActive.Load()
	prevWake, prevRestore := wakeServices, restoreServiceSites
	t.Cleanup(func() {
		if idleEng != nil {
			idleEng.wait()
		}
		reqAggregator, siteForHost, reqStore = prevAgg, prevResolve, prevStore
		reqLastSeen, reqPendingCold, reqBuf, coldGap = prevLastSeen, prevPending, prevBuf, prevGap
		activityTracker, idleEng = prevTracker, prevEng
		idleActive.Store(prevActive)
		wakeServices, restoreServiceSites = prevWake, prevRestore
		store.Close()
	})

	wakeServices = func(names []string) error {
		for _, n := range names {
			_ = config.SetServiceIdleSuspended(n, false)
		}
		return nil
	}
	restoreServiceSites = func([]string) {}
	_ = config.SetServiceIdleSuspended("mysql", true)

	siteForHost = resolve
	reqAggregator = reqstats.New(resolve)
	reqStore = store
	reqLastSeen = map[string]time.Time{}
	reqPendingCold = map[string]time.Time{}
	reqBuf = nil
	coldGap = 30 * time.Minute
	activityTracker = idle.NewTracker(resolve)
	idleEng = newIdleEngine(activityTracker)
	idleEng.svcKeys["mysql"] = []string{"shop"}
	idleActive.Store(true)

	wakeLine := []byte("<190>Jun 12 10:00:00 lerdaccess: shop.test|200|0.980|GET|/products")
	handleAccessDatagram(wakeLine)
	idleEng.wait()

	reqBufMu.Lock()
	if len(reqBuf) != 1 || !reqBuf[0].Cold {
		reqBufMu.Unlock()
		t.Fatalf("first request waking a sleeping service must be marked cold (got %+v)", reqBuf)
	}
	reqBufMu.Unlock()
	if snap, ok := reqAggregator.SiteSnapshot("shop"); ok && snap.Samples != 0 {
		t.Fatalf("aggregator samples = %d after service wake, want 0", snap.Samples)
	}
}

// A worktree wakes under site/<dir> (idle key) while timing records under
// site/<branch> (stats key); the waking request must still be flagged cold.
func TestHandleAccessDatagram_WakingIdleWorktreeIsColdWithoutHistory(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())

	idleResolve := func(h string) (string, bool) {
		if h == "feature-auth.myapp.test" {
			return wtKey("myapp", "myapp-feature-auth"), true
		}
		return "", false
	}
	statsResolve := func(h string) (string, bool) {
		if h == "feature-auth.myapp.test" {
			return reqstats.Key("myapp", "feature-auth"), true
		}
		return "", false
	}
	store, err := reqstats.OpenStore(filepath.Join(t.TempDir(), "reqstats.db"))
	if err != nil {
		t.Fatalf("OpenStore: %v", err)
	}
	prevAgg, prevResolve, prevStore := reqAggregator, siteForHost, reqStore
	prevLastSeen, prevPending, prevBuf, prevGap := reqLastSeen, reqPendingCold, reqBuf, coldGap
	prevTracker, prevEng, prevActive := activityTracker, idleEng, idleActive.Load()
	t.Cleanup(func() {
		if idleEng != nil {
			idleEng.wait()
		}
		reqAggregator, siteForHost, reqStore = prevAgg, prevResolve, prevStore
		reqLastSeen, reqPendingCold, reqBuf, coldGap = prevLastSeen, prevPending, prevBuf, prevGap
		activityTracker, idleEng = prevTracker, prevEng
		idleActive.Store(prevActive)
		store.Close()
	})

	siteForHost = statsResolve
	reqAggregator = reqstats.New(statsResolve)
	reqStore = store
	reqLastSeen = map[string]time.Time{}
	reqPendingCold = map[string]time.Time{}
	reqBuf = nil
	coldGap = 30 * time.Minute
	activityTracker = idle.NewTracker(idleResolve)
	idleEng = newIdleEngine(activityTracker)
	idleEng.suspended[wtKey("myapp", "myapp-feature-auth")] = true
	idleActive.Store(true)

	wakeLine := []byte("<190>Jun 12 10:00:00 lerdaccess: feature-auth.myapp.test|200|1.120|GET|/login")
	handleAccessDatagram(wakeLine)
	idleEng.wait()

	reqBufMu.Lock()
	if len(reqBuf) != 1 || !reqBuf[0].Cold || reqBuf[0].Site != "myapp/feature-auth" {
		reqBufMu.Unlock()
		t.Fatalf("worktree wake record = %+v, want 1 cold record for myapp/feature-auth", reqBuf)
	}
	if len(reqPendingCold) != 0 {
		reqBufMu.Unlock()
		t.Fatalf("reqPendingCold not drained after worktree wake: %+v", reqPendingCold)
	}
	reqBufMu.Unlock()
	if snap, ok := reqAggregator.SiteSnapshot("myapp/feature-auth"); ok && snap.Samples != 0 {
		t.Fatalf("aggregator samples = %d after worktree cold wake, want 0", snap.Samples)
	}

	// Mark awake and send a follow-up request; it must count as warm.
	idleEng.mu.Lock()
	delete(idleEng.suspended, wtKey("myapp", "myapp-feature-auth"))
	idleEng.mu.Unlock()

	warmLine := []byte("<190>Jun 12 10:00:02 lerdaccess: feature-auth.myapp.test|200|0.035|GET|/login")
	handleAccessDatagram(warmLine)

	reqBufMu.Lock()
	if len(reqBuf) != 2 || reqBuf[1].Cold {
		reqBufMu.Unlock()
		t.Fatalf("second worktree request must be warm (got %+v)", reqBuf)
	}
	reqBufMu.Unlock()
	snap, ok := reqAggregator.SiteSnapshot("myapp/feature-auth")
	if !ok || snap.Samples != 1 {
		t.Fatalf("aggregator samples = %d (ok=%v), want 1 warm sample", snap.Samples, ok)
	}
}

// An instance domain wakes the parent site's idle key while timing records under
// site/@instance; the waking request must still be flagged cold.
func TestHandleAccessDatagram_WakingIdleInstanceIsColdWithoutHistory(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())

	idleResolve := func(h string) (string, bool) {
		if h == "admin.app.test" {
			return "app", true
		}
		return "", false
	}
	statsResolve := func(h string) (string, bool) {
		if h == "admin.app.test" {
			return reqstats.InstanceKey("app", "", "admin"), true
		}
		return "", false
	}
	store, err := reqstats.OpenStore(filepath.Join(t.TempDir(), "reqstats.db"))
	if err != nil {
		t.Fatalf("OpenStore: %v", err)
	}
	prevAgg, prevResolve, prevStore := reqAggregator, siteForHost, reqStore
	prevLastSeen, prevPending, prevBuf, prevGap := reqLastSeen, reqPendingCold, reqBuf, coldGap
	prevTracker, prevEng, prevActive := activityTracker, idleEng, idleActive.Load()
	prevResume := resumeWorkers
	t.Cleanup(func() {
		if idleEng != nil {
			idleEng.wait()
		}
		reqAggregator, siteForHost, reqStore = prevAgg, prevResolve, prevStore
		reqLastSeen, reqPendingCold, reqBuf, coldGap = prevLastSeen, prevPending, prevBuf, prevGap
		activityTracker, idleEng = prevTracker, prevEng
		idleActive.Store(prevActive)
		resumeWorkers = prevResume
		store.Close()
	})

	resumeWorkers = func(*config.Site, []string) {}
	siteForHost = statsResolve
	reqAggregator = reqstats.New(statsResolve)
	reqStore = store
	reqLastSeen = map[string]time.Time{}
	reqPendingCold = map[string]time.Time{}
	reqBuf = nil
	coldGap = 30 * time.Minute
	activityTracker = idle.NewTracker(idleResolve)
	idleEng = newIdleEngine(activityTracker)
	idleEng.suspended["app"] = true
	idleActive.Store(true)

	wakeLine := []byte("<190>Jun 12 10:00:00 lerdaccess: admin.app.test|200|0.900|GET|/users")
	handleAccessDatagram(wakeLine)
	idleEng.wait()

	reqBufMu.Lock()
	if len(reqBuf) != 1 || !reqBuf[0].Cold || reqBuf[0].Site != "app/@admin" {
		reqBufMu.Unlock()
		t.Fatalf("instance wake record = %+v, want 1 cold record for app/@admin", reqBuf)
	}
	reqBufMu.Unlock()
}

// A pending cold flag older than coldGap (for instance from an earlier control
// wake) expires, and forgetSiteState sweeps site, worktree, and instance keys.
func TestPendingCold_ExpiresPastColdGapAndClearsOnForget(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())

	resolve := func(h string) (string, bool) {
		if h == "app.test" {
			return "app", true
		}
		return "", false
	}
	store, err := reqstats.OpenStore(filepath.Join(t.TempDir(), "reqstats.db"))
	if err != nil {
		t.Fatalf("OpenStore: %v", err)
	}
	prevAgg, prevResolve, prevStore := reqAggregator, siteForHost, reqStore
	prevLastSeen, prevPending, prevBuf, prevGap := reqLastSeen, reqPendingCold, reqBuf, coldGap
	prevTracker := activityTracker
	t.Cleanup(func() {
		reqAggregator, siteForHost, reqStore = prevAgg, prevResolve, prevStore
		reqLastSeen, reqPendingCold, reqBuf, coldGap = prevLastSeen, prevPending, prevBuf, prevGap
		activityTracker = prevTracker
		store.Close()
	})

	siteForHost = resolve
	reqAggregator = reqstats.New(resolve)
	reqStore = store
	reqLastSeen = map[string]time.Time{}
	reqPendingCold = map[string]time.Time{"app": time.Now().Add(-time.Hour)}
	reqBuf = nil
	coldGap = 30 * time.Minute
	activityTracker = nil

	ingestAccessRecord(reqstats.AccessRecord{
		Host: "app.test", Method: "GET", URI: "/dash", Status: 200, RequestTime: 0.05,
	})
	reqBufMu.Lock()
	if len(reqBuf) != 1 || reqBuf[0].Cold {
		reqBufMu.Unlock()
		t.Fatalf("stale pending cold flag should have expired (got %+v)", reqBuf)
	}
	reqBufMu.Unlock()

	now := time.Now()
	reqBufMu.Lock()
	reqLastSeen["myapp"] = now
	reqLastSeen["myapp/feature-auth"] = now
	reqLastSeen["myapp/@admin"] = now
	reqLastSeen["other"] = now
	reqPendingCold["myapp"] = now
	reqPendingCold["myapp/feature-auth"] = now
	reqPendingCold["myapp/@admin"] = now
	reqPendingCold["other"] = now
	reqBufMu.Unlock()

	forgetSiteState("myapp")

	reqBufMu.Lock()
	defer reqBufMu.Unlock()
	for _, k := range []string{"myapp", "myapp/feature-auth", "myapp/@admin"} {
		if _, ok := reqLastSeen[k]; ok {
			t.Errorf("reqLastSeen still has %q after forgetSiteState", k)
		}
		if _, ok := reqPendingCold[k]; ok {
			t.Errorf("reqPendingCold still has %q after forgetSiteState", k)
		}
	}
	if _, ok := reqLastSeen["other"]; !ok {
		t.Error("forgetSiteState removed unrelated site from reqLastSeen")
	}
	if _, ok := reqPendingCold["other"]; !ok {
		t.Error("forgetSiteState removed unrelated site from reqPendingCold")
	}
}

// A control-socket wake marks main and worktree instance stats keys cold so
// the next request on an instance domain is still treated as a cold start.
func TestDispatchControl_WakingSiteMarksInstanceKeysCold(t *testing.T) {
	seedSiteWithWorktree(t, nil, nil)
	dir := t.TempDir()
	wtDir := filepath.Join(t.TempDir(), "acme-feat")
	if err := os.WriteFile(filepath.Join(dir, ".lerd.yaml"), []byte("instances:\n  eu:\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := config.AddSite(config.Site{Name: "acme", Path: dir, PHPVersion: "8.4", Domains: []string{"acme.test"}}); err != nil {
		t.Fatal(err)
	}

	prevDetect, prevIndex := detectWorktrees, wtIndex
	prevPending := reqPendingCold
	prevTracker, prevEng, prevActive := activityTracker, idleEng, idleActive.Load()
	prevResume := resumeWorkers
	t.Cleanup(func() {
		if idleEng != nil {
			idleEng.wait()
		}
		detectWorktrees, wtIndex = prevDetect, prevIndex
		reqPendingCold = prevPending
		activityTracker, idleEng = prevTracker, prevEng
		idleActive.Store(prevActive)
		resumeWorkers = prevResume
	})

	detectWorktrees = func(sitePath, primaryDomain string) ([]gitpkg.Worktree, error) {
		if !config.SamePath(sitePath, dir) {
			return nil, nil
		}
		return []gitpkg.Worktree{{Branch: "feat", Path: wtDir, Domain: "feat.acme.test"}}, nil
	}
	wtIndex = newWorktreeIndex()
	wtIndex.refresh()

	resumeWorkers = func(*config.Site, []string) {}
	reqPendingCold = map[string]time.Time{}
	activityTracker = idle.NewTracker(func(string) (string, bool) { return "", false })
	idleEng = newIdleEngine(activityTracker)
	idleEng.suspended["acme"] = true
	idleEng.suspended["acme/acme-feat"] = true
	idleActive.Store(true)

	dispatchControl("activity acme")
	dispatchControl("activity acme/acme-feat")
	idleEng.wait()

	reqBufMu.Lock()
	defer reqBufMu.Unlock()
	for _, want := range []string{
		"acme",
		reqstats.InstanceKey("acme", "", "eu"),
		"acme/feat",
		reqstats.InstanceKey("acme", "feat", "eu"),
	} {
		if _, ok := reqPendingCold[want]; !ok {
			t.Errorf("reqPendingCold missing %q after control wake (got %v)", want, reqPendingCold)
		}
	}
}
