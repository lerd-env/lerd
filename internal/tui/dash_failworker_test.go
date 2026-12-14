package tui

import (
	"strings"
	"testing"

	"github.com/geodro/lerd/internal/siteinfo"
)

// Two crashed workers on one site are two cards, each restartable on its own.
func TestDashAlerts_OneCardPerCrashedWorker(t *testing.T) {
	m := NewModel("test")
	m.snap = Snapshot{
		Sites:  []siteinfo.EnrichedSite{{Name: "alpha", QueueFailing: true, ScheduleFailing: true}},
		Status: StatusRow{DNSOk: true, NginxRunning: true, WatcherRunning: true},
	}
	alerts := m.dashAlerts()
	if len(alerts) != 2 || alerts[0].worker != "queue" || alerts[1].worker != "schedule" {
		t.Fatalf("expected queue and schedule cards, got %+v", alerts)
	}
}

// Navigating to a site by name must clear a leftover filter that would hide the
// target, so a dashboard click can't silently fail to select.
func TestSelectSiteByName_ClearsHidingFilter(t *testing.T) {
	m := NewModel("test")
	m.snap = fakeSnap() // sites: alpha, beta
	m.siteFilter = "alpha"

	m.selectSiteByName("beta")

	if m.siteFilter != "" {
		t.Fatalf("filter %q hid the target; it should have been cleared", m.siteFilter)
	}
	vis := m.visibleSites()
	if m.siteCursor < 0 || m.siteCursor >= len(vis) || vis[m.siteCursor].Name != "beta" {
		t.Fatalf("cursor %d does not point at beta in %d visible sites", m.siteCursor, len(vis))
	}
}

func TestSelectServiceByName_ClearsHidingFilter(t *testing.T) {
	m := NewModel("test")
	m.snap = fakeSnap() // services: mysql, redis, mailpit
	m.svcFilter = "mysql"

	m.selectServiceByName("redis")

	if m.svcFilter != "" {
		t.Fatalf("filter %q hid the target; it should have been cleared", m.svcFilter)
	}
	vis := m.visibleServices()
	if m.svcCursor < 0 || m.svcCursor >= len(vis) || vis[m.svcCursor].Name != "redis" {
		t.Fatalf("cursor %d does not point at redis in %d visible services", m.svcCursor, len(vis))
	}
}

// A crashed instance worker is its own card, and r restarts that instance's
// unit, not the site's worker of the same name.
func TestDashAlerts_InstanceWorkerRestartsItsOwnRow(t *testing.T) {
	m := NewModel("test")
	m.snap = Snapshot{
		Sites: []siteinfo.EnrichedSite{{Name: "alpha", Path: "/sites/alpha", HasQueueWorker: true, QueueFailing: true,
			Instances: []siteinfo.InstanceInfo{{Name: "eu", Workers: []siteinfo.WorkerInfo{{Name: "queue", Failing: true}}}}}},
		Status: StatusRow{DNSOk: true, NginxRunning: true, WatcherRunning: true},
	}
	m.snap.Services = workerRows(m.snap.Sites)
	alerts := m.dashAlerts()
	if len(alerts) != 1 || alerts[0].worker != "queue" || alerts[0].instance != "eu" {
		t.Fatalf("expected one eu queue card, got %+v", alerts)
	}
	if cmd := m.dashFix(alerts[0]); cmd == nil || !strings.Contains(m.status, "queue worker for alpha (eu)") {
		t.Fatalf("r should restart the eu queue, status %q", m.status)
	}
	if fw := failingWorkers(m.snap); len(fw) != 1 || fw[0].name != "queue-alpha-eu" {
		t.Fatalf("failingWorkers = %+v", fw)
	}
	if !siteHasFailingWorker(m.snap.Sites[0]) {
		t.Fatal("the site should read as failing while an instance worker is")
	}
}
