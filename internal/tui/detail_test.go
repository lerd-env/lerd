package tui

import (
	"slices"
	"strings"
	"testing"

	"github.com/geodro/lerd/internal/siteinfo"
)

func TestDetailRows_IncludesDomainsWorkersAndToggles(t *testing.T) {
	s := &siteinfo.EnrichedSite{
		Name:           "alpha",
		Domains:        []string{"alpha.test", "alpha-admin.test"},
		PHPVersion:     "8.3",
		NodeVersion:    "20",
		HasQueueWorker: true,
		HasHorizon:     true,
	}
	rows := detailRows(s)
	kinds := rowKinds(rows)

	// First kindInfo is a header placeholder, then 2 domain rows, then
	// the add-domain row, then workers, PHP, Node, HTTPS, LAN share.
	assertKindCount(t, kinds, kindDomain, 2)
	assertKindCount(t, kinds, kindDomainAdd, 1)
	assertKindCount(t, kinds, kindWorker, 2)
	assertKindCount(t, kinds, kindPHP, 1)
	assertKindCount(t, kinds, kindNode, 1)
	assertKindCount(t, kinds, kindHTTPS, 1)
	assertKindCount(t, kinds, kindLANShare, 1)
}

func TestDetailRows_CustomContainerSkipsPHP(t *testing.T) {
	s := &siteinfo.EnrichedSite{
		Name:          "nodeapp",
		Domains:       []string{"nodeapp.test"},
		ContainerPort: 3000,
	}
	rows := detailRows(s)
	kinds := rowKinds(rows)
	assertKindCount(t, kinds, kindPHP, 0)
	assertKindCount(t, kinds, kindNode, 0) // NodeVersion empty
	assertKindCount(t, kinds, kindHTTPS, 1)
	assertKindCount(t, kinds, kindLANShare, 1)
}

func TestWorkerStateText_SuspendedBeatsStopped(t *testing.T) {
	s := &siteinfo.EnrichedSite{
		Name:                 "alpha",
		HasQueueWorker:       true,
		IdleSuspendedWorkers: []string{"queue", "vite"},
		FrameworkWorkers:     []siteinfo.WorkerInfo{{Name: "vite"}},
	}
	if got := workerStateText(s, "queue"); !strings.Contains(got, "suspended") {
		t.Errorf("idle-suspended queue should read suspended, got %q", got)
	}
	if got := workerStateText(s, "vite"); !strings.Contains(got, "suspended") {
		t.Errorf("idle-suspended framework worker should read suspended, got %q", got)
	}
	if !strings.Contains(workerGlyphFor(s, "queue"), glyphSuspended) {
		t.Errorf("suspended worker glyph should be %q", glyphSuspended)
	}
}

func TestWorkerStateText_RunningBeatsSuspended(t *testing.T) {
	// A worker the engine resumed is briefly still in the suspend list until
	// config clears it; a live unit must win so the row never lies.
	s := &siteinfo.EnrichedSite{
		Name:                 "alpha",
		HasQueueWorker:       true,
		QueueRunning:         true,
		IdleSuspendedWorkers: []string{"queue"},
	}
	if got := workerStateText(s, "queue"); !strings.Contains(got, "running") {
		t.Errorf("running worker should read running even if still listed suspended, got %q", got)
	}
}

func TestWorktreeWorkerStateText_Suspended(t *testing.T) {
	wt := &siteinfo.WorktreeInfo{
		Branch:           "feature",
		FrameworkWorkers: []siteinfo.WorkerInfo{{Name: "vite"}},
		IdleSuspended:    []string{"vite"},
	}
	if got := worktreeWorkerStateText(wt, "vite"); !strings.Contains(got, "suspended") {
		t.Errorf("idle-suspended worktree worker should read suspended, got %q", got)
	}
}

func TestSiteHeader_ShowsAppName(t *testing.T) {
	m := NewModel("test")
	s := &siteinfo.EnrichedSite{
		Name:    "shop",
		Domains: []string{"shop.test"},
		AppName: "My Shop",
	}
	joined := stripANSI(strings.Join(m.siteHeader(s, 80), "\n"))
	if !strings.Contains(joined, "My Shop") {
		t.Errorf("detail header should surface the app name, got:\n%s", joined)
	}
}

func TestNavigableRows_SkipsInfo(t *testing.T) {
	rows := []detailRow{
		{kind: kindInfo},
		{kind: kindWorker, workerName: "queue"},
		{kind: kindInfo},
		{kind: kindHTTPS},
	}
	nav := navigableRows(rows)
	if len(nav) != 2 {
		t.Fatalf("expected 2 navigable rows, got %d", len(nav))
	}
	if rows[nav[0]].kind != kindWorker || rows[nav[1]].kind != kindHTTPS {
		t.Fatalf("nav picked wrong rows: %+v", nav)
	}
}

func TestTrimTLD_StripsConfiguredTLD(t *testing.T) {
	// Relies on the installed config; if the TLD isn't "test", the
	// fallback path still trims the last dotted component. Both outcomes
	// strip the suffix from "name.test".
	if got := trimTLD("name.test"); got != "name" {
		t.Errorf("trimTLD(name.test) = %q, want name", got)
	}
	if got := trimTLD("sub.name.test"); got != "sub.name" {
		t.Errorf("trimTLD(sub.name.test) = %q, want sub.name", got)
	}
	if got := trimTLD("plain"); got != "plain" {
		t.Errorf("trimTLD(plain) = %q, want plain (no dot, no change)", got)
	}
}

func TestDomainRole_MarksPrimary(t *testing.T) {
	s := &siteinfo.EnrichedSite{Domains: []string{"first.test", "second.test"}}
	if got := domainRole(s, "first.test"); !strings.Contains(got, "primary") {
		t.Errorf("first domain should be primary, got %q", got)
	}
	if got := domainRole(s, "second.test"); !strings.Contains(got, "alias") {
		t.Errorf("second domain should be alias, got %q", got)
	}
}

func TestLogTargetsForSite_IncludesFPMAndWorkers(t *testing.T) {
	s := &siteinfo.EnrichedSite{
		Name:           "alpha",
		Path:           "/tmp/missing-so-no-app-logs",
		PHPVersion:     "8.3",
		HasQueueWorker: true,
		HasHorizon:     true,
	}
	targets := logTargetsForSite(s, nil, nil)
	if len(targets) < 3 {
		t.Fatalf("expected at least 3 targets (fpm+queue+horizon), got %d", len(targets))
	}
	if targets[0].Kind != kindPodman || !strings.Contains(targets[0].ID, "lerd-php83-fpm") {
		t.Errorf("first target should be fpm container, got %+v", targets[0])
	}
	// Every worker target should be a journal tail, not a podman one.
	for _, t2 := range targets[1:] {
		if t2.Kind != kindJournal && t2.Kind != kindFile {
			t.Errorf("non-fpm target %s should be journal or file, got %v", t2.ID, t2.Kind)
		}
	}
}

func TestLogTargetsForSite_FrankenPHP(t *testing.T) {
	s := &siteinfo.EnrichedSite{
		Name:       "beta",
		Path:       "/tmp/missing-so-no-app-logs",
		PHPVersion: "8.3",
		Runtime:    "frankenphp",
	}
	targets := logTargetsForSite(s, nil, nil)
	if len(targets) < 1 {
		t.Fatalf("expected at least 1 target, got %d", len(targets))
	}
	if targets[0].Kind != kindPodman || targets[0].ID != "lerd-fp-beta" {
		t.Errorf("first target should be frankenphp container, got %+v", targets[0])
	}
	if !strings.Contains(targets[0].Label, "frankenphp") {
		t.Errorf("label should mention frankenphp, got %q", targets[0].Label)
	}
	if strings.Contains(targets[0].Label, "fpm 8.3") {
		t.Errorf("label should not say 'fpm' for frankenphp runtime, got %q", targets[0].Label)
	}
}

func TestLogTargetsForSite_CustomContainer(t *testing.T) {
	s := &siteinfo.EnrichedSite{
		Name:          "nodeapp",
		ContainerPort: 3000,
	}
	targets := logTargetsForSite(s, nil, nil)
	if len(targets) != 1 || targets[0].Kind != kindPodman {
		t.Fatalf("custom container should get exactly one podman target, got %+v", targets)
	}
	if !strings.Contains(targets[0].ID, "lerd-custom-nodeapp") {
		t.Errorf("expected lerd-custom-nodeapp, got %s", targets[0].ID)
	}
}

func TestContainerForSite(t *testing.T) {
	if got := containerForSite(&siteinfo.EnrichedSite{ContainerPort: 3000, Name: "x"}); !strings.Contains(got, "lerd-custom-x") {
		t.Errorf("custom container, got %s", got)
	}
	if got := containerForSite(&siteinfo.EnrichedSite{PHPVersion: "8.3"}); got != "lerd-php83-fpm" {
		t.Errorf("php site, got %s", got)
	}
	if got := containerForSite(&siteinfo.EnrichedSite{}); got != "" {
		t.Errorf("empty site should return empty, got %s", got)
	}
}

func TestServiceStatesByName(t *testing.T) {
	m := NewModel("test")
	m.snap = Snapshot{
		Services: []ServiceRow{
			{Name: "mysql", State: stateRunning},
			{Name: "redis", State: stateStopped},
		},
	}
	states := m.serviceStatesByName()
	if states["mysql"] != stateRunning {
		t.Errorf("mysql state wrong")
	}
	if states["redis"] != stateStopped {
		t.Errorf("redis state wrong")
	}
	if _, ok := states["nope"]; ok {
		t.Errorf("unknown service shouldn't be in map")
	}
}

// TestDetailRows_WorktreesEmitWorkerAndDBRows pins that each worktree gets
// a header row plus one worker row per per-worktree FrameworkWorker, plus a
// DB-isolation row when the parent uses a managed DB service.
func TestDetailRows_WorktreesEmitWorkerAndDBRows(t *testing.T) {
	s := &siteinfo.EnrichedSite{
		Name:       "alpha",
		Domains:    []string{"alpha.test"},
		PHPVersion: "8.3",
		Services:   []string{"mysql"},
		Worktrees: []siteinfo.WorktreeInfo{
			{
				Branch: "feat-x", Path: "/srv/alpha/.worktrees/feat-x",
				FrameworkWorkers: []siteinfo.WorkerInfo{
					{Name: "vite", Label: "Vite"},
				},
			},
		},
	}
	rows := detailRows(s)
	kinds := rowKinds(rows)
	assertKindCount(t, kinds, kindWorktreeHeader, 1)
	assertKindCount(t, kinds, kindWorktreeWorker, 1)
	assertKindCount(t, kinds, kindWorktreeDB, 1)
	for _, r := range rows {
		if r.kind == kindWorktreeWorker && (r.branch != "feat-x" || r.workerName != "vite") {
			t.Errorf("worktree worker row missing branch/name, got %+v", r)
		}
	}
}

// TestDetailRows_WorktreesSkipDBWhenNoManagedService verifies that a site
// without a lerd-managed DB service doesn't render the per-worktree
// isolation toggle (it would mislead — the CLI command would error).
func TestDetailRows_WorktreesSkipDBWhenNoManagedService(t *testing.T) {
	s := &siteinfo.EnrichedSite{
		Name:       "alpha",
		Domains:    []string{"alpha.test"},
		PHPVersion: "8.3",
		Worktrees:  []siteinfo.WorktreeInfo{{Branch: "feat-x", Path: "/p"}},
	}
	rows := detailRows(s)
	assertKindCount(t, rowKinds(rows), kindWorktreeDB, 0)
}

// TestSiteHasManagedDB pins the gate used to decide whether the per-worktree
// DB toggle row appears: only mysql / mariadb / postgres count.
func TestSiteHasManagedDB(t *testing.T) {
	cases := []struct {
		services []string
		want     bool
	}{
		{[]string{"mysql"}, true},
		{[]string{"mariadb", "redis"}, true},
		{[]string{"postgres"}, true},
		{[]string{"redis", "meilisearch"}, false},
		{nil, false},
	}
	for _, tc := range cases {
		got := siteHasManagedDB(&siteinfo.EnrichedSite{Services: tc.services})
		if got != tc.want {
			t.Errorf("services=%v: got %v, want %v", tc.services, got, tc.want)
		}
	}
}

func TestSiteHasManagedDB_ExternalService(t *testing.T) {
	if !siteHasManagedDB(&siteinfo.EnrichedSite{ExternalDB: "dbngin", Services: []string{"dbngin"}}) {
		t.Error("a site on an external service can isolate its worktrees")
	}
}

// TestDetailRows_WorktreesEmitLANAndVersionRows pins the LAN row + per-
// worktree PHP/Node picker rows that Phase 4 added on top of the worker +
// DB rows from Phase 2. PHP appears only on PHP sites (ContainerPort==0,
// PHPVersion set); Node appears only when NodeVersion is set.
func TestDetailRows_WorktreesEmitLANAndVersionRows(t *testing.T) {
	s := &siteinfo.EnrichedSite{
		Name:        "alpha",
		Domains:     []string{"alpha.test"},
		PHPVersion:  "8.3",
		NodeVersion: "20",
		Services:    []string{"mysql"},
		Worktrees: []siteinfo.WorktreeInfo{
			{Branch: "feat-x", Path: "/p", PHPVersion: "8.4", NodeVersion: "22"},
		},
	}
	rows := detailRows(s)
	kinds := rowKinds(rows)
	assertKindCount(t, kinds, kindWorktreeLAN, 1)
	assertKindCount(t, kinds, kindWorktreePHP, 1)
	assertKindCount(t, kinds, kindWorktreeNode, 1)
}

// TestDetailRows_WorktreesSkipPHPForCustomContainer verifies a non-PHP
// site (ContainerPort != 0) doesn't render a PHP picker row.
func TestDetailRows_WorktreesSkipPHPForCustomContainer(t *testing.T) {
	s := &siteinfo.EnrichedSite{
		Name:          "nodeapp",
		ContainerPort: 3000,
		Worktrees: []siteinfo.WorktreeInfo{
			{Branch: "feat-x", Path: "/p", PHPVersion: "8.3"},
		},
	}
	rows := detailRows(s)
	assertKindCount(t, rowKinds(rows), kindWorktreePHP, 0)
}

// TestWorktreeVersionText_OverrideVsInherited pins the visual cue: explicit
// overrides render in accent colour, inherited versions show "(inherited)"
// so users see at a glance whether the value lives in the worktree's yaml.
func TestWorktreeVersionText_OverrideVsInherited(t *testing.T) {
	if got := worktreeVersionText("8.4", true); !strings.Contains(got, "8.4") || strings.Contains(got, "inherited") {
		t.Errorf("override should not say inherited, got %q", got)
	}
	if got := worktreeVersionText("8.4", false); !strings.Contains(got, "inherited") {
		t.Errorf("inherited version should mark itself, got %q", got)
	}
	if got := worktreeVersionText("", false); !strings.Contains(got, "not set") {
		t.Errorf("empty version should say 'not set', got %q", got)
	}
}

// TestFindWorktree_ByBranch pins the lookup used by toggle handlers.
func TestFindWorktree_ByBranch(t *testing.T) {
	s := &siteinfo.EnrichedSite{
		Worktrees: []siteinfo.WorktreeInfo{
			{Branch: "feat-x", Path: "/p/x"},
			{Branch: "feat-y", Path: "/p/y"},
		},
	}
	if wt := findWorktree(s, "feat-y"); wt == nil || wt.Path != "/p/y" {
		t.Errorf("expected /p/y, got %+v", wt)
	}
	if wt := findWorktree(s, "missing"); wt != nil {
		t.Errorf("missing branch should return nil, got %+v", wt)
	}
}

func rowKinds(rows []detailRow) []detailKind {
	out := make([]detailKind, len(rows))
	for i, r := range rows {
		out[i] = r.kind
	}
	return out
}

func assertKindCount(t *testing.T, kinds []detailKind, want detailKind, count int) {
	t.Helper()
	n := 0
	for _, k := range kinds {
		if k == want {
			n++
		}
	}
	if n != count {
		t.Errorf("kind %d: got %d occurrences, want %d (kinds=%v)", want, n, count, kinds)
	}
}

// One target per worker, as the dashboard keeps one Queue tab: its unit is the
// picked instance's copy, and a worker run once stays the site's.
func TestLogTargetsForSite_FollowThePickedInstance(t *testing.T) {
	s := &siteinfo.EnrichedSite{
		Name: "alpha", Path: "/tmp/missing-so-no-app-logs", PHPVersion: "8.3", HasQueueWorker: true,
		FrameworkWorkers: []siteinfo.WorkerInfo{{Name: "vite", Label: "Vite"}},
		Instances: []siteinfo.InstanceInfo{
			{Name: "eu", Workers: []siteinfo.WorkerInfo{{Name: "queue"}}},
			{Name: "us", Workers: []siteinfo.WorkerInfo{{Name: "queue"}}},
		},
	}
	journals := func(inst *siteinfo.InstanceInfo) []string {
		var ids []string
		for _, tg := range logTargetsForSite(s, nil, inst) {
			if tg.Kind == kindJournal {
				ids = append(ids, tg.ID)
			}
		}
		return ids
	}
	if got, want := journals(&s.Instances[1]), []string{"lerd-queue-alpha-us", "lerd-vite-alpha"}; !slices.Equal(got, want) {
		t.Errorf("targets for us = %v, want %v", got, want)
	}
	if got, want := journals(&s.Instances[0]), []string{"lerd-queue-alpha-eu", "lerd-vite-alpha"}; !slices.Equal(got, want) {
		t.Errorf("targets for eu = %v, want %v", got, want)
	}
}

// A worker the picked instance runs names its unit, and one run once the site's own.
func TestSiteWorkerUnit_NamesThePickedInstancesUnit(t *testing.T) {
	s := &siteinfo.EnrichedSite{Name: "alpha", Instances: []siteinfo.InstanceInfo{
		{Name: "eu", Workers: []siteinfo.WorkerInfo{{Name: "queue"}}},
		{Name: "us", Workers: []siteinfo.WorkerInfo{{Name: "queue"}, {Name: "reverb"}}},
	}}
	for _, c := range []struct{ worker, inst, want string }{
		{"queue", "eu", "lerd-queue-alpha-eu"},
		{"reverb", "us", "lerd-reverb-alpha-us"},
		{"vite", "eu", "lerd-vite-alpha"},
	} {
		inst := &s.Instances[slices.IndexFunc(s.Instances, func(i siteinfo.InstanceInfo) bool { return i.Name == c.inst })]
		if got := siteWorkerUnit(s, c.worker, inst); got != c.want {
			t.Errorf("%s on %s = %q, want %q", c.worker, c.inst, got, c.want)
		}
	}
}
