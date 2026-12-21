package watcher

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/geodro/lerd/internal/config"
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
	prevLastSeen, prevBuf, prevGap := reqLastSeen, reqBuf, coldGap
	prevTracker, prevEng, prevActive := activityTracker, idleEng, idleActive.Load()
	prevResume := resumeWorkers
	t.Cleanup(func() {
		if idleEng != nil {
			idleEng.wait()
		}
		reqAggregator, siteForHost, reqStore = prevAgg, prevResolve, prevStore
		reqLastSeen, reqBuf, coldGap = prevLastSeen, prevBuf, prevGap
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
	prevLastSeen, prevBuf, prevGap := reqLastSeen, reqBuf, coldGap
	prevTracker, prevEng, prevActive := activityTracker, idleEng, idleActive.Load()
	prevWake, prevRestore := wakeServices, restoreServiceSites
	t.Cleanup(func() {
		if idleEng != nil {
			idleEng.wait()
		}
		reqAggregator, siteForHost, reqStore = prevAgg, prevResolve, prevStore
		reqLastSeen, reqBuf, coldGap = prevLastSeen, prevBuf, prevGap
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
