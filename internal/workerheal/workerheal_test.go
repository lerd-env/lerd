package workerheal

import (
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/geodro/lerd/internal/config"
	"github.com/geodro/lerd/internal/siteinfo"
)

// stubEnv stages a sites.yaml with the given names in a temp XDG_DATA_HOME
// and swaps out the unit-state and heal hooks so the test never touches
// real systemd or podman.
func stubEnv(t *testing.T, sites []string, paused map[string]bool, states map[string]string, heal func(string) error) {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("XDG_DATA_HOME", dir)

	lerdDir := filepath.Join(dir, "lerd")
	if err := os.MkdirAll(lerdDir, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	body := "sites:\n"
	for _, name := range sites {
		body += "  - name: " + name + "\n"
		body += "    path: /tmp/" + name + "\n"
		body += "    domains: [" + name + ".test]\n"
		if paused[name] {
			body += "    paused: true\n"
		}
	}
	if err := os.WriteFile(filepath.Join(lerdDir, "sites.yaml"), []byte(body), 0o644); err != nil {
		t.Fatalf("write sites.yaml: %v", err)
	}

	prevStates, prevHeal, prevEnabled := unitStatesFn, healFn, unitEnabledFn
	unitStatesFn = func() map[string]string {
		out := make(map[string]string, len(states))
		for k, v := range states {
			out[k] = v
		}
		return out
	}
	healFn = heal
	// Default to "disabled" so existing failed-state tests are unaffected by
	// the expected-but-stopped path; tests that exercise it override this.
	unitEnabledFn = func(string) bool { return false }
	t.Cleanup(func() {
		unitStatesFn = prevStates
		healFn = prevHeal
		unitEnabledFn = prevEnabled
	})
}

func unitNames(ws []UnhealthyWorker) []string {
	out := make([]string, len(ws))
	for i, w := range ws {
		out[i] = w.Unit
	}
	sort.Strings(out)
	return out
}

func TestDetect_FailedWorkerReturned(t *testing.T) {
	stubEnv(t,
		[]string{"myapp"}, nil,
		map[string]string{
			"lerd-queue-myapp.service": "failed",
			"lerd-php85-fpm.service":   "active",
		},
		nil,
	)

	got, err := Detect()
	if err != nil {
		t.Fatalf("Detect: %v", err)
	}
	if names := unitNames(got); len(names) != 1 || names[0] != "lerd-queue-myapp" {
		t.Errorf("got %v, want [lerd-queue-myapp]", names)
	}
	if got[0].Site != "myapp" || got[0].Worker != "queue" {
		t.Errorf("site/worker split: site=%q worker=%q", got[0].Site, got[0].Worker)
	}
	if got[0].Path != "/tmp/myapp" {
		t.Errorf("path = %q, want the site root", got[0].Path)
	}
}

func TestDetect_SuppressedWhenStopped(t *testing.T) {
	stubEnv(t,
		[]string{"myapp"}, nil,
		map[string]string{
			"lerd-queue-myapp.service": "failed",
			"lerd-php85-fpm.service":   "inactive",
		},
		nil,
	)
	prev := isStoppedFn
	isStoppedFn = func() bool { return true }
	t.Cleanup(func() { isStoppedFn = prev })

	got, err := Detect()
	if err != nil {
		t.Fatalf("Detect: %v", err)
	}
	if len(got) != 0 {
		t.Errorf("expected no unhealthy workers while lerd is stopped, got %v", unitNames(got))
	}
}

func TestDetect_PausedSiteExcluded(t *testing.T) {
	stubEnv(t,
		[]string{"alpha", "beta"},
		map[string]bool{"beta": true},
		map[string]string{
			"lerd-queue-alpha.service": "failed",
			"lerd-queue-beta.service":  "failed",
		},
		nil,
	)

	got, err := Detect()
	if err != nil {
		t.Fatalf("Detect: %v", err)
	}
	if names := unitNames(got); len(names) != 1 || names[0] != "lerd-queue-alpha" {
		t.Errorf("paused site bled in: got %v", names)
	}
}

func TestDetect_NonWorkerPerSiteUnitsSkipped(t *testing.T) {
	stubEnv(t,
		[]string{"myapp"}, nil,
		map[string]string{
			"lerd-fp-myapp.service":     "failed", // per-site FrankenPHP container, not a worker
			"lerd-custom-myapp.service": "failed", // per-site custom container, not a worker
			"lerd-queue-myapp.service":  "failed", // worker
		},
		nil,
	)

	got, err := Detect()
	if err != nil {
		t.Fatalf("Detect: %v", err)
	}
	if names := unitNames(got); len(names) != 1 || names[0] != "lerd-queue-myapp" {
		t.Errorf("non-worker per-site units leaked into detection: %v", names)
	}
}

func TestDetect_GlobalUnitsSkipped(t *testing.T) {
	stubEnv(t,
		[]string{"myapp"}, nil,
		map[string]string{
			"lerd-php85-fpm.service": "failed", // global FPM unit
			"lerd-nginx.service":     "failed",
			"lerd-dns.service":       "failed",
		},
		nil,
	)

	got, err := Detect()
	if err != nil {
		t.Fatalf("Detect: %v", err)
	}
	if len(got) != 0 {
		t.Errorf("global units flagged as worker drift: %v", unitNames(got))
	}
}

func TestDetect_HyphenatedWorkerName(t *testing.T) {
	// Custom worker with a hyphen in its name plus a site whose name itself
	// contains hyphens — make sure the longest-suffix match keeps both.
	stubEnv(t,
		[]string{"tallyboard"}, nil,
		map[string]string{
			"lerd-emit-events-tallyboard.service": "failed",
		},
		nil,
	)

	got, err := Detect()
	if err != nil {
		t.Fatalf("Detect: %v", err)
	}
	if len(got) != 1 || got[0].Worker != "emit-events" || got[0].Site != "tallyboard" {
		t.Errorf("split wrong: %+v", got)
	}
}

func TestDetect_DeduplicatesAliasedCacheEntries(t *testing.T) {
	// The siteinfo unit-state cache aliases every .service unit under both
	// "lerd-foo" and "lerd-foo.service". Detect must emit each unit only once.
	stubEnv(t,
		[]string{"myapp"}, nil,
		map[string]string{
			"lerd-queue-myapp":         "failed",
			"lerd-queue-myapp.service": "failed",
		},
		nil,
	)

	got, err := Detect()
	if err != nil {
		t.Fatalf("Detect: %v", err)
	}
	if len(got) != 1 {
		t.Errorf("got %d entries, want 1: %+v", len(got), got)
	}
}

func TestDetect_OnlyFailedStateMatches(t *testing.T) {
	stubEnv(t,
		[]string{"myapp"}, nil,
		map[string]string{
			"lerd-queue-myapp.service":    "active",
			"lerd-schedule-myapp.service": "inactive",
			"lerd-reverb-myapp.service":   "failed",
		},
		nil,
	)

	got, err := Detect()
	if err != nil {
		t.Fatalf("Detect: %v", err)
	}
	if names := unitNames(got); len(names) != 1 || names[0] != "lerd-reverb-myapp" {
		t.Errorf("got %v, want [lerd-reverb-myapp]", names)
	}
}

func TestDetect_EnabledStoppedWorkerFlagged(t *testing.T) {
	stubEnv(t,
		[]string{"myapp"}, nil,
		map[string]string{
			"lerd-queue-myapp.service": "inactive",
			"lerd-php85-fpm.service":   "active",
		},
		nil,
	)
	// Enabled yet inactive = drift (e.g. an FPM restart cascaded through BindsTo).
	unitEnabledFn = func(u string) bool { return u == "lerd-queue-myapp.service" }

	got, err := Detect()
	if err != nil {
		t.Fatalf("Detect: %v", err)
	}
	if len(got) != 1 || got[0].Unit != "lerd-queue-myapp" {
		t.Fatalf("got %+v, want one lerd-queue-myapp", got)
	}
	if got[0].State != "expected-but-stopped" {
		t.Errorf("state = %q, want expected-but-stopped", got[0].State)
	}
}

func TestDetect_DisabledStoppedWorkerIgnored(t *testing.T) {
	stubEnv(t,
		[]string{"myapp"}, nil,
		map[string]string{"lerd-queue-myapp.service": "inactive"},
		nil,
	)
	// stubEnv defaults enabled=false: a disabled stopped worker was stopped on
	// purpose (`lerd worker stop` disables), so it must not be flagged.
	got, err := Detect()
	if err != nil {
		t.Fatalf("Detect: %v", err)
	}
	if len(got) != 0 {
		t.Errorf("disabled stopped worker should be ignored, got %+v", got)
	}
}

func TestDetect_TimerDrivenServiceNotFlagged(t *testing.T) {
	stubEnv(t,
		[]string{"myapp"}, nil,
		map[string]string{
			"lerd-schedule-myapp.service": "inactive",
			"lerd-schedule-myapp.timer":   "active",
		},
		nil,
	)
	// Even enabled, a timer-driven oneshot is normally idle between ticks.
	unitEnabledFn = func(string) bool { return true }

	got, err := Detect()
	if err != nil {
		t.Fatalf("Detect: %v", err)
	}
	if len(got) != 0 {
		t.Errorf("timer-driven idle oneshot must not be flagged, got %+v", got)
	}
}

func TestHealAll_EmitsEventsAndReports(t *testing.T) {
	healed := []string{}
	stubEnv(t,
		[]string{"myapp"}, nil,
		map[string]string{
			"lerd-queue-myapp.service":  "failed",
			"lerd-reverb-myapp.service": "failed",
		},
		func(unit string) error {
			healed = append(healed, unit)
			return nil
		},
	)

	var events []Event
	report, err := HealAll(func(e Event) { events = append(events, e) })
	if err != nil {
		t.Fatalf("HealAll: %v", err)
	}

	if len(report.Healed) != 2 || len(report.Failed) != 0 {
		t.Errorf("report: %+v", report)
	}
	sort.Strings(healed)
	if len(healed) != 2 || healed[0] != "lerd-queue-myapp" || healed[1] != "lerd-reverb-myapp" {
		t.Errorf("heal calls: %v", healed)
	}
	// Each worker should produce at least starting + healed; the loop ends
	// with a single done event.
	if events[len(events)-1].Phase != "done" {
		t.Errorf("missing done event; got %+v", events)
	}
	var startCount, healCount int
	for _, e := range events {
		switch e.Phase {
		case "starting":
			startCount++
		case "healed":
			healCount++
		}
	}
	if startCount != 2 || healCount != 2 {
		t.Errorf("events: %d starting, %d healed (want 2 each)", startCount, healCount)
	}
}

func TestHealAll_CapturesPerUnitFailures(t *testing.T) {
	stubEnv(t,
		[]string{"myapp"}, nil,
		map[string]string{
			"lerd-queue-myapp.service":  "failed",
			"lerd-reverb-myapp.service": "failed",
		},
		func(unit string) error {
			if unit == "lerd-reverb-myapp" {
				return errors.New("boom")
			}
			return nil
		},
	)

	report, err := HealAll(nil)
	if err != nil {
		t.Fatalf("HealAll: %v", err)
	}
	if len(report.Healed) != 1 || report.Healed[0].Unit != "lerd-queue-myapp" {
		t.Errorf("healed: %+v", report.Healed)
	}
	if len(report.Failed) != 1 || report.Failed[0].Worker.Unit != "lerd-reverb-myapp" {
		t.Errorf("failed: %+v", report.Failed)
	}
	if got := Summary(report); got != "Healed 1 worker(s), 1 failed." {
		t.Errorf("summary = %q", got)
	}
}

func TestSummary_NoUnhealthy(t *testing.T) {
	if got := Summary(Result{}); got != "No unhealthy workers." {
		t.Errorf("Summary(empty) = %q", got)
	}
}

func TestEnrich_PopulatesLastError(t *testing.T) {
	prev := lastErrorFn
	t.Cleanup(func() { lastErrorFn = prev })
	lastErrorFn = func(unit string) string { return "boom on " + unit }

	in := []UnhealthyWorker{
		{Unit: "lerd-queue-foo", Site: "foo", Worker: "queue", State: "failed"},
		{Unit: "lerd-schedule-bar", Site: "bar", Worker: "schedule", State: "failed"},
	}
	out := Enrich(in)
	if out[0].LastError != "boom on lerd-queue-foo" {
		t.Errorf("queue last_error = %q", out[0].LastError)
	}
	if out[1].LastError != "boom on lerd-schedule-bar" {
		t.Errorf("schedule last_error = %q", out[1].LastError)
	}
}

func TestEnrich_KeepsPreSetErrorAndSkipsCall(t *testing.T) {
	prev := lastErrorFn
	t.Cleanup(func() { lastErrorFn = prev })
	calls := 0
	lastErrorFn = func(unit string) string {
		calls++
		return "fresh"
	}

	in := []UnhealthyWorker{
		{Unit: "a", LastError: "preserved"},
		{Unit: "b"},
	}
	out := Enrich(in)
	if out[0].LastError != "preserved" {
		t.Errorf("pre-set error overwritten: %q", out[0].LastError)
	}
	if out[1].LastError != "fresh" {
		t.Errorf("missing fill: %q", out[1].LastError)
	}
	if calls != 1 {
		t.Errorf("lastErrorFn calls = %d, want 1", calls)
	}
}

func TestEnrich_UnreachableGetsDedicatedLineNotJournal(t *testing.T) {
	prev := lastErrorFn
	t.Cleanup(func() { lastErrorFn = prev })
	// The journal line for an active server would read as a false cause; Enrich
	// must not call it for an unreachable worker.
	lastErrorFn = func(string) string {
		t.Fatal("readLastError must not be called for an unreachable worker")
		return ""
	}

	out := Enrich([]UnhealthyWorker{{Unit: "lerd-vite-foo", Site: "foo", Worker: "vite", State: "unreachable"}})
	if out[0].LastError == "" || out[0].LastError == "boom" {
		t.Errorf("unreachable last_error = %q, want the dedicated not-accepting line", out[0].LastError)
	}
}

func TestEnrich_NilAndEmpty(t *testing.T) {
	if got := Enrich(nil); got != nil {
		t.Errorf("Enrich(nil) = %v, want nil", got)
	}
	if got := Enrich([]UnhealthyWorker{}); len(got) != 0 {
		t.Errorf("Enrich(empty) = %v, want empty", got)
	}
}

// An active worker whose declared server has died (process up, port refused) is
// flagged "unreachable"; a plain active worker with no health probe is not.
func TestDetect_UnreachableActiveWorkerFlagged(t *testing.T) {
	stubEnv(t,
		[]string{"myapp"}, nil,
		map[string]string{
			"lerd-vite-myapp.service":  "active",
			"lerd-queue-myapp.service": "active",
		},
		nil,
	)
	prev := workerReachableFn
	workerReachableFn = func(_ string, _ *config.Framework, worker string, _ time.Time) (reachable, probed bool) {
		if worker == "vite" {
			return false, true // process up, server not accepting
		}
		return false, false // no health probe for other workers
	}
	t.Cleanup(func() { workerReachableFn = prev })

	got, err := Detect()
	if err != nil {
		t.Fatalf("Detect: %v", err)
	}
	if len(got) != 1 || got[0].Unit != "lerd-vite-myapp" {
		t.Fatalf("got %v, want [lerd-vite-myapp]", unitNames(got))
	}
	if got[0].State != "unreachable" {
		t.Errorf("state = %q, want unreachable", got[0].State)
	}
}

func TestResolveWorkerUnit(t *testing.T) {
	sites := map[string]string{"ws": "/home/u/ws", "feat": "/home/u/feat", "app": "/home/u/app"}

	if s, w, p := resolveWorkerUnit("vite-app", sites, nil, ""); s != "app" || w != "vite" || p != "" {
		t.Errorf("parent: got %q/%q/%q, want app/vite/empty", s, w, p)
	}
	if s, w, p := resolveWorkerUnit("vite-ws-feat-x", sites, nil, "/home/u/wt/feat-x"); s != "ws" || w != "vite" || p != "/home/u/wt/feat-x" {
		t.Errorf("worktree: got %q/%q/%q, want ws/vite//home/u/wt/feat-x", s, w, p)
	}
	// Without a WorkingDirectory a worktree unit is unresolvable, so it is skipped
	// rather than mis-parsed.
	if s, _, _ := resolveWorkerUnit("vite-ws-feat-x", sites, nil, ""); s != "" {
		t.Errorf("no workingdir: got site %q, want empty", s)
	}
	// A worktree of "app" checked out into a directory named after the registered
	// site "feat": the unit ends with "-feat", so a suffix match would hand it to
	// feat as a worker named "vite-app". WorkingDirectory settles it.
	if s, w, p := resolveWorkerUnit("vite-app-feat", sites, nil, "/home/u/wt/feat"); s != "app" || w != "vite" || p != "/home/u/wt/feat" {
		t.Errorf("colliding worktree dir: got %q/%q/%q, want app/vite//home/u/wt/feat", s, w, p)
	}
	// A parent host worker's WorkingDirectory is its own checkout, which must not be
	// read as a worktree slug: here the worker name itself ends with another site's
	// name, so treating the checkout as a worktree would resolve site "feat".
	if s, w, p := resolveWorkerUnit("queue-feat-app", sites, nil, "/home/u/app"); s != "app" || w != "queue-feat" || p != "" {
		t.Errorf("parent whose worker name ends in a site name: got %q/%q/%q, want app/queue-feat/empty", s, w, p)
	}
	if s, w, p := resolveWorkerUnit("vite-app", sites, nil, "/home/u/app"); s != "app" || w != "vite" || p != "" {
		t.Errorf("parent with workingdir: got %q/%q/%q, want app/vite/empty", s, w, p)
	}
	// A container worker sets no WorkingDirectory, so systemd reports the inherited
	// home with a "!" marker. It is not a checkout and must not resolve as one.
	if s, w, p := resolveWorkerUnit("cron-app", sites, nil, "!/home/app"); s != "app" || w != "cron" || p != "" {
		t.Errorf("inherited workingdir: got %q/%q/%q, want app/cron/empty", s, w, p)
	}
	// An instance's unit ends with the instance, here also a registered site's
	// name, so the suffix match would hand it to site feat as worker queue-app.
	instances := map[string][]string{"app": {"eu", "feat"}}
	if s, w, p := resolveWorkerUnit("queue-app-feat", sites, instances, "!/home/app"); s != "app" || w != "queue" || p != "" {
		t.Errorf("instance unit: got %q/%q/%q, want app/queue/empty", s, w, p)
	}
	// A worktree's instance unit names the instance before the worktree.
	if s, w, p := resolveWorkerUnit("vite-app-eu-feat-x", sites, instances, "/home/u/wt/feat-x"); s != "app" || w != "vite" || p != "/home/u/wt/feat-x" {
		t.Errorf("worktree instance unit: got %q/%q/%q, want app/vite//home/u/wt/feat-x", s, w, p)
	}
	// Site shop-app's instance eu ends like app's, so the longest site wins,
	// whatever order the map is read in.
	sites["shop-app"] = "/home/u/shop-app"
	instances["shop-app"] = []string{"eu"}
	for range 20 {
		if s, w, _ := resolveWorkerUnit("queue-shop-app-eu", sites, instances, ""); s != "shop-app" || w != "queue" {
			t.Fatalf("shop-app's instance unit: got %q/%q, want shop-app/queue", s, w)
		}
	}
}

func TestDetect_UnreachableWorktreeWorkerFlagged(t *testing.T) {
	stubEnv(t,
		[]string{"myapp"}, nil,
		map[string]string{"lerd-vite-myapp-featx.service": "active"},
		nil,
	)
	// The checkout has to be real: a worktree unit whose directory is gone is an
	// orphan now, whatever its server is doing, so a fake path would test that
	// instead of unreachability.
	wt := filepath.Join(t.TempDir(), "featx")
	if err := os.MkdirAll(wt, 0o755); err != nil {
		t.Fatal(err)
	}
	prevReach, prevMeta := workerReachableFn, unitMetaFn
	workerReachableFn = func(_ string, _ *config.Framework, worker string, _ time.Time) (bool, bool) {
		return false, worker == "vite" // vite: process up, not accepting
	}
	unitMetaFn = func() map[string]siteinfo.UnitMeta {
		return map[string]siteinfo.UnitMeta{
			"lerd-vite-myapp-featx.service": {WorkingDir: wt},
		}
	}
	t.Cleanup(func() { workerReachableFn = prevReach; unitMetaFn = prevMeta })

	got, err := Detect()
	if err != nil {
		t.Fatalf("Detect: %v", err)
	}
	if len(got) != 1 || got[0].Unit != "lerd-vite-myapp-featx" || got[0].State != "unreachable" {
		t.Fatalf("got %v, want [lerd-vite-myapp-featx unreachable]", unitNames(got))
	}
	if got[0].Path != wt {
		t.Errorf("path = %q, want the worktree checkout %q", got[0].Path, wt)
	}
}

func TestDetect_ReachableActiveWorkerNotFlagged(t *testing.T) {
	stubEnv(t,
		[]string{"myapp"}, nil,
		map[string]string{"lerd-vite-myapp.service": "active"},
		nil,
	)
	prev := workerReachableFn
	workerReachableFn = func(_ string, _ *config.Framework, _ string, _ time.Time) (bool, bool) { return true, true } // serving
	t.Cleanup(func() { workerReachableFn = prev })

	got, err := Detect()
	if err != nil {
		t.Fatalf("Detect: %v", err)
	}
	if len(got) != 0 {
		t.Errorf("a reachable server must not be flagged, got %v", unitNames(got))
	}
}

// An unreachable worker's process is still up, so heal must restart it (a start
// is a no-op on an active unit), while failed/stopped workers still start.
func TestHealAll_RestartsUnreachableWorker(t *testing.T) {
	stubEnv(t,
		[]string{"myapp"}, nil,
		map[string]string{"lerd-vite-myapp.service": "active"},
		func(string) error { t.Fatal("unreachable worker must be restarted, not started"); return nil },
	)
	prevReach, prevRestart := workerReachableFn, restartFn
	workerReachableFn = func(_ string, _ *config.Framework, _ string, _ time.Time) (bool, bool) { return false, true }
	var restarted string
	restartFn = func(unit string) error { restarted = unit; return nil }
	t.Cleanup(func() { workerReachableFn = prevReach; restartFn = prevRestart })

	res, err := HealAll(nil)
	if err != nil {
		t.Fatalf("HealAll: %v", err)
	}
	if restarted != "lerd-vite-myapp" {
		t.Errorf("restarted %q, want lerd-vite-myapp", restarted)
	}
	if len(res.Healed) != 1 {
		t.Errorf("healed %d, want 1", len(res.Healed))
	}
}

// ── orphaned worktree units ──────────────────────────────────────────────────

// A per-worktree unit pins WorkingDirectory to the checkout. When the worktree
// is removed outside lerd (an agent deleting its own directory, a plain rm),
// the unit survives and systemd retries it forever, failing at CHDIR before the
// command ever runs. Restarting it can only fail again, so it must not be
// reported as merely failed, which is what invites a heal that cannot work.
func TestDetect_MissingWorktreeDirIsOrphanedNotFailed(t *testing.T) {
	stubEnv(t,
		[]string{"myapp"}, nil,
		map[string]string{"lerd-vite-myapp-featx.service": "failed"},
		nil,
	)
	prevMeta := unitMetaFn
	unitMetaFn = func() map[string]siteinfo.UnitMeta {
		return map[string]siteinfo.UnitMeta{
			"lerd-vite-myapp-featx.service": {WorkingDir: "/definitely/not/here/featx"},
		}
	}
	t.Cleanup(func() { unitMetaFn = prevMeta })

	got, err := Detect()
	if err != nil {
		t.Fatalf("Detect: %v", err)
	}
	if len(got) != 1 {
		t.Fatalf("got %v, want one entry", unitNames(got))
	}
	if got[0].State != StateOrphaned {
		t.Errorf("state = %q, want %q", got[0].State, StateOrphaned)
	}
}

// The checkout still being there means an ordinary failure, which heal can fix.
func TestDetect_PresentWorktreeDirStaysFailed(t *testing.T) {
	wt := t.TempDir()
	stubEnv(t,
		[]string{"myapp"}, nil,
		map[string]string{"lerd-vite-myapp-" + filepath.Base(wt) + ".service": "failed"},
		nil,
	)
	prevMeta := unitMetaFn
	unitMetaFn = func() map[string]siteinfo.UnitMeta {
		return map[string]siteinfo.UnitMeta{
			"lerd-vite-myapp-" + filepath.Base(wt) + ".service": {WorkingDir: wt},
		}
	}
	t.Cleanup(func() { unitMetaFn = prevMeta })

	got, err := Detect()
	if err != nil {
		t.Fatalf("Detect: %v", err)
	}
	if len(got) != 1 || got[0].State != "failed" {
		t.Fatalf("got %v with state %q, want one failed entry", unitNames(got), stateOf(got))
	}
}

// Heal must leave orphans alone: there is nothing to start, and reporting them
// as healed or failed both misdescribe what happened. Pruning owns that case.
func TestHealAll_SkipsOrphanedUnits(t *testing.T) {
	var healed []string
	stubEnv(t,
		[]string{"myapp"}, nil,
		map[string]string{
			"lerd-vite-myapp-featx.service": "failed",
			"lerd-queue-myapp.service":      "failed",
		},
		func(unit string) error { healed = append(healed, unit); return nil },
	)
	prevMeta := unitMetaFn
	unitMetaFn = func() map[string]siteinfo.UnitMeta {
		return map[string]siteinfo.UnitMeta{
			"lerd-vite-myapp-featx.service": {WorkingDir: "/definitely/not/here/featx"},
		}
	}
	t.Cleanup(func() { unitMetaFn = prevMeta })

	report, err := HealAll(nil)
	if err != nil {
		t.Fatalf("HealAll: %v", err)
	}
	for _, u := range healed {
		if strings.Contains(u, "featx") {
			t.Errorf("orphaned unit %q must not be healed", u)
		}
	}
	for _, u := range report.Healed {
		if u.State == StateOrphaned {
			t.Errorf("orphaned unit %q reported as healed", u.Unit)
		}
	}
	if len(report.Failed) != 0 {
		t.Errorf("orphaned unit must not be reported as a heal failure, got %v", report.Failed)
	}
}

func stateOf(w []UnhealthyWorker) string {
	if len(w) == 0 {
		return ""
	}
	return w[0].State
}

// The case the whole change exists for, and the one a state filter misses. A
// unit that cannot chdir restarts on RestartSec forever without ever settling
// into "failed": on a live system it flaps between activating and active while
// the restart counter climbs into the thousands. Detection therefore has to
// rest on the checkout being gone, not on systemd having given up.
func TestDetect_OrphanCaughtWhileRestartLooping(t *testing.T) {
	for _, state := range []string{"activating", "active", "failed", "inactive"} {
		t.Run(state, func(t *testing.T) {
			stubEnv(t,
				[]string{"myapp"}, nil,
				map[string]string{"lerd-vite-myapp-featx.service": state},
				nil,
			)
			prevMeta := unitMetaFn
			unitMetaFn = func() map[string]siteinfo.UnitMeta {
				return map[string]siteinfo.UnitMeta{
					"lerd-vite-myapp-featx.service": {WorkingDir: "/definitely/not/here/featx"},
				}
			}
			t.Cleanup(func() { unitMetaFn = prevMeta })

			got, err := Detect()
			if err != nil {
				t.Fatalf("Detect: %v", err)
			}
			if len(got) != 1 || got[0].State != StateOrphaned {
				t.Fatalf("state %q: got %v, want one orphaned entry", state, got)
			}
		})
	}
}

// A worker still coming up is not a problem, so "activating" must not leak into
// the report now that the filter lets it through for the orphan case.
func TestDetect_ActivatingNonOrphanIsNotFlagged(t *testing.T) {
	stubEnv(t,
		[]string{"myapp"}, nil,
		map[string]string{"lerd-queue-myapp.service": "activating"},
		nil,
	)
	got, err := Detect()
	if err != nil {
		t.Fatalf("Detect: %v", err)
	}
	if len(got) != 0 {
		t.Errorf("got %v, want nothing: a starting worker is not unhealthy", unitNames(got))
	}
}

// A stat that fails for any reason other than the path being absent says
// nothing about the checkout: an unreadable parent, an sshfs mount that dropped,
// a disk not mounted yet. Calling that an orphan hands the unit to the pruner,
// which deletes its unit files, so anything short of ENOENT must keep it.
func TestDefaultDirExists_KeepsUnitWhenStatFailsForAnotherReason(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "notadir")
	if err := os.WriteFile(file, []byte("x"), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
	// Stat through a regular file yields ENOTDIR, which is not ErrNotExist.
	if !defaultDirExists(filepath.Join(file, "featx")) {
		t.Error("a non-ENOENT stat error read as a missing checkout")
	}
	if defaultDirExists(filepath.Join(dir, "gone")) {
		t.Error("an absent path must read as missing")
	}
	if !defaultDirExists(dir) {
		t.Error("an existing directory must read as present")
	}
	if defaultDirExists(file) {
		t.Error("a regular file is not a checkout")
	}
}

// Same rule seen from Detect: an unreadable worktree path is still a worker,
// reported by whatever systemd says about it, never as an orphan.
func TestDetect_UnstatableWorktreeDirIsNotOrphaned(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "notadir")
	if err := os.WriteFile(file, []byte("x"), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
	stubEnv(t,
		[]string{"myapp"}, nil,
		map[string]string{"lerd-vite-myapp-featx.service": "failed"},
		nil,
	)
	prevMeta := unitMetaFn
	unitMetaFn = func() map[string]siteinfo.UnitMeta {
		return map[string]siteinfo.UnitMeta{
			"lerd-vite-myapp-featx.service": {WorkingDir: filepath.Join(file, "featx")},
		}
	}
	t.Cleanup(func() { unitMetaFn = prevMeta })

	got, err := Detect()
	if err != nil {
		t.Fatalf("Detect: %v", err)
	}
	if len(got) != 1 || got[0].State != "failed" {
		t.Fatalf("got %v with state %q, want one failed entry", unitNames(got), stateOf(got))
	}
}

// Every surface that offers a heal has to describe the same set the heal will
// touch, or the banner outlives the button.
func TestHealable_DropsOrphans(t *testing.T) {
	in := []UnhealthyWorker{
		{Unit: "lerd-vite-myapp-featx", State: StateOrphaned},
		{Unit: "lerd-queue-myapp", State: "failed"},
	}
	got := Healable(in)
	if len(got) != 1 || got[0].Unit != "lerd-queue-myapp" {
		t.Fatalf("got %v, want only the failed worker", unitNames(got))
	}
	if len(Healable(nil)) != 0 {
		t.Error("nil in, empty out")
	}
}

// An orphan can never be started, so spending a journal read on it is a fork
// per orphan per snapshot for a line nobody can act on.
func TestEnrich_SkipsOrphans(t *testing.T) {
	prev := lastErrorFn
	lastErrorFn = func(unit string) string { t.Fatalf("journal read for %q", unit); return "" }
	t.Cleanup(func() { lastErrorFn = prev })

	got := Enrich([]UnhealthyWorker{{Unit: "lerd-vite-myapp-featx", State: StateOrphaned}})
	if got[0].LastError != "" {
		t.Errorf("LastError = %q, want empty", got[0].LastError)
	}
}
