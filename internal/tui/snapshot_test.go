package tui

import (
	"strings"
	"testing"

	"github.com/geodro/lerd/internal/siteinfo"
)

func TestWorkerRows_SynthesizesFromSites(t *testing.T) {
	sites := []siteinfo.EnrichedSite{
		{
			Name: "alpha", Path: "/sites/alpha",
			HasQueueWorker: true, QueueRunning: true,
			HasHorizon: true, HorizonRunning: false,
		},
		{
			Name: "beta", Path: "/sites/beta",
			HasScheduleWorker: true, ScheduleRunning: true,
			FrameworkWorkers: []siteinfo.WorkerInfo{
				{Name: "broadcaster", Running: true},
			},
		},
	}
	rows := workerRows(sites)

	want := map[string]ServiceState{
		"queue-alpha":      stateRunning,
		"horizon-alpha":    stateStopped,
		"schedule-beta":    stateRunning,
		"broadcaster-beta": stateRunning,
	}
	if len(rows) != len(want) {
		t.Fatalf("expected %d worker rows, got %d: %+v", len(want), len(rows), rowsNames(rows))
	}
	for _, row := range rows {
		wantState, ok := want[row.Name]
		if !ok {
			t.Errorf("unexpected worker row %q", row.Name)
			continue
		}
		if row.State != wantState {
			t.Errorf("%s: state %v, want %v", row.Name, row.State, wantState)
		}
		if row.WorkerSite == "" || row.WorkerKind == "" || row.WorkerPath == "" {
			t.Errorf("%s: worker fields missing: %+v", row.Name, row)
		}
	}
}

func TestWorkerRows_MarksIdleSuspended(t *testing.T) {
	sites := []siteinfo.EnrichedSite{{
		Name: "alpha", Path: "/sites/alpha",
		HasQueueWorker:       true,
		QueueRunning:         false,
		IdleSuspendedWorkers: []string{"queue", "vite"},
		FrameworkWorkers:     []siteinfo.WorkerInfo{{Name: "vite"}},
	}}
	want := map[string]ServiceState{
		"queue-alpha": stateSuspended,
		"vite-alpha":  stateSuspended,
	}
	for _, row := range workerRows(sites) {
		if got := want[row.Name]; row.State != got {
			t.Errorf("%s: state %v, want %v (suspended)", row.Name, row.State, got)
		}
	}
}

func TestSidebarServiceRow_OmitsSiteCount(t *testing.T) {
	// The site count lives in the service view; a sidebar row carries the
	// name and version only.
	m := NewModel("test")
	m.width, m.height = 160, 40
	m.snap.Services = []ServiceRow{{Name: "mysql", SiteCount: 3, State: stateRunning, Version: "8.0"}}
	out := stripANSI(strings.Join(m.renderSidebar(34, 30), "\n"))
	if !strings.Contains(out, "mysql") || !strings.Contains(out, "8.0") {
		t.Errorf("service row should show its name and version:\n%s", out)
	}
	if strings.Contains(out, "3 site") {
		t.Errorf("service row should not show a site count:\n%s", out)
	}
}

func TestWorkerRows_FrameworkWorkerSkipsBuiltinNames(t *testing.T) {
	// When a framework redeclares queue / schedule / horizon / reverb in
	// FrameworkWorkers it's covered by the well-known branches already;
	// don't synthesise a duplicate row.
	sites := []siteinfo.EnrichedSite{{
		Name: "alpha", Path: "/x",
		FrameworkWorkers: []siteinfo.WorkerInfo{
			{Name: "queue", Running: true},
			{Name: "custom", Running: true},
		},
	}}
	rows := workerRows(sites)
	for _, r := range rows {
		if r.Name == "queue-alpha" {
			t.Errorf("framework-declared queue should be skipped, well-known branch handles it")
		}
	}
	if !hasName(rows, "custom-alpha") {
		t.Errorf("custom framework worker missing: %+v", rowsNames(rows))
	}
}

func rowsNames(rows []ServiceRow) []string {
	out := make([]string, len(rows))
	for i, r := range rows {
		out[i] = r.Name
	}
	return out
}

func hasName(rows []ServiceRow, name string) bool {
	for _, r := range rows {
		if r.Name == name {
			return true
		}
	}
	return false
}

// Each instance runs its own copy of a worker, so each copy gets a row that
// starts, stops, and tails that instance's unit rather than the site's.
func TestWorkerRows_OneRowPerInstanceWorker(t *testing.T) {
	sites := []siteinfo.EnrichedSite{{
		Name: "alpha", Path: "/sites/alpha",
		HasQueueWorker: true, QueueRunning: true, QueueFailing: true,
		Instances: []siteinfo.InstanceInfo{
			{Name: "eu", Workers: []siteinfo.WorkerInfo{{Name: "queue", Running: true}}},
			{Name: "us", Workers: []siteinfo.WorkerInfo{{Name: "queue", Failing: true}}},
		},
	}}
	rows := workerRows(sites)
	got := map[string]ServiceRow{}
	for _, r := range rows {
		got[r.Name] = r
	}
	eu, ok := got["queue-alpha-eu"]
	if !ok || eu.WorkerInstance != "eu" || eu.WorkerKind != "queue" || eu.State != stateRunning {
		t.Fatalf("eu row = %+v, rows %v", eu, rowsNames(rows))
	}
	if us := got["queue-alpha-us"]; us.WorkerInstance != "us" || us.State != stateStopped {
		t.Fatalf("us row = %+v", us)
	}
	if _, ok := got["queue-alpha"]; ok {
		t.Fatal("an instance's worker must not read as the site's own")
	}
}

func TestWorkerVerbArgs_PassesTheInstance(t *testing.T) {
	cases := []struct {
		row  ServiceRow
		want string
	}{
		{ServiceRow{WorkerKind: "queue"}, "queue stop"},
		{ServiceRow{WorkerKind: "vite"}, "worker stop vite"},
		{ServiceRow{WorkerKind: "queue", WorkerInstance: "eu"}, "worker stop queue -i eu"},
	}
	for _, c := range cases {
		if got := strings.Join(workerVerbArgs(&c.row, "stop"), " "); got != c.want {
			t.Errorf("workerVerbArgs(%+v) = %q, want %q", c.row, got, c.want)
		}
	}
}
