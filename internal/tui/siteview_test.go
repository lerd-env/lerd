package tui

import (
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/geodro/lerd/internal/siteinfo"
)

func siteViewModel() *Model {
	m := NewModel("test")
	m.width, m.height = 160, 45
	m.snap = Snapshot{
		Sites: []siteinfo.EnrichedSite{{
			Name: "shop", Domains: []string{"shop.test"}, Path: "/home/dev/Code/shop", Secured: true,
			FPMRunning: true, PHPVersion: "8.4", NodeVersion: "22", FrameworkLabel: "Laravel 12", Branch: "main",
		}},
		Status: StatusRow{TLD: "test", DNSOk: true, NginxRunning: true, WatcherRunning: true},
	}
	m.switchTab(tabSites)
	m.focusMain()
	return m
}

func TestSiteViewFitsItsBox(t *testing.T) {
	m := siteViewModel()
	lines := strings.Split(m.renderSiteView(120, 40), "\n")
	if len(lines) != 40 {
		t.Fatalf("site view has %d lines, want 40", len(lines))
	}
	for i, l := range lines {
		if w := ansi.StringWidth(l); w != 120 {
			t.Fatalf("line %d is %d wide, want 120: %q", i, w, ansi.Strip(l))
		}
	}
}

func TestSiteViewHeaderCarriesTheSiteFacts(t *testing.T) {
	m := siteViewModel()
	out := ansi.Strip(m.renderSiteView(140, 40))
	for _, want := range []string{"Sites  ›  shop.test", "https://shop.test", "Laravel 12", "php 8.4", "node 22", "Code/shop", "main"} {
		if !strings.Contains(out, want) {
			t.Errorf("header missing %q:\n%s", want, out)
		}
	}
	for _, tab := range []string{"Overview", "Logs", "Env", "Debug", "Doctor"} {
		if !strings.Contains(out, tab) {
			t.Errorf("tab bar missing %q", tab)
		}
	}
}

// The header now owns the identity and the tab strip, so the Overview body
// must not repeat either.
func TestSiteOverviewDoesNotRepeatTheHeader(t *testing.T) {
	m := siteViewModel()
	out := ansi.Strip(m.renderSiteView(140, 40))
	if strings.Contains(out, "[1] Overview") {
		t.Errorf("old bracketed tab strip still rendered:\n%s", out)
	}
	if strings.Count(out, "/home/dev/Code/shop")+strings.Count(out, "~/Code/shop") != 1 {
		t.Errorf("the path should appear once, in the header:\n%s", out)
	}
}

func TestSiteViewSettingsModeShowsItsOwnTitle(t *testing.T) {
	m := siteViewModel()
	m.detailMode = detailSettings
	out := ansi.Strip(m.renderBody(120, 40))
	if !strings.Contains(out, "Settings") || strings.Contains(out, "Overview") {
		t.Fatalf("settings should replace the site view:\n%s", out)
	}
}

func TestSitesWithoutSelectionShowAnEmptyState(t *testing.T) {
	m := NewModel("test")
	m.width, m.height = 120, 40
	m.switchTab(tabSites)
	out := ansi.Strip(m.renderBody(100, 30))
	if !strings.Contains(out, "No sites linked yet") {
		t.Fatalf("expected an empty state:\n%s", out)
	}
}

func TestShortHomePath(t *testing.T) {
	if got := shortHome("/home/dev/Code/shop", "/home/dev"); got != "~/Code/shop" {
		t.Fatalf("shortHome = %q", got)
	}
	if got := shortHome("/srv/shop", "/home/dev"); got != "/srv/shop" {
		t.Fatalf("paths outside home stay absolute, got %q", got)
	}
}

// The URL names the site; the bare domain above it said the same thing twice.
func TestSiteHeaderNamesTheSiteOnce(t *testing.T) {
	m := siteViewModel()
	head := m.siteHeader(m.currentSite(), 140)
	identity := ansi.Strip(strings.Join(head[3:], "\n")) // below the breadcrumb
	if n := strings.Count(identity, "shop.test"); n != 1 {
		t.Fatalf("the domain should appear once under the breadcrumb, got %d:\n%s", n, identity)
	}
}

func TestSiteOverviewNamesEachWorkersUnit(t *testing.T) {
	m := siteViewModel()
	m.snap.Sites[0].HasQueueWorker = true
	m.snap.Sites[0].QueueRunning = true
	if out := ansi.Strip(m.renderSiteView(160, 45)); !strings.Contains(out, "lerd-queue-shop") {
		t.Fatalf("the Overview's queue row leaves out its unit:\n%s", out)
	}
}

func TestSiteOverviewShowsLongWorkerUnitsWhole(t *testing.T) {
	m := siteViewModel()
	s := &m.snap.Sites[0]
	s.Name, s.Domains = "customer-portal-backend", []string{"customer-portal-backend.test"}
	s.HasQueueWorker, s.HasScheduleWorker = true, true
	out := ansi.Strip(m.renderSiteView(140, 60))
	for _, unit := range []string{"lerd-queue-customer-portal-backend", "lerd-schedule-customer-portal-backend"} {
		if !strings.Contains(out, unit) {
			t.Errorf("the Overview cuts %s short:\n%s", unit, out)
		}
	}
}

func TestSiteHeaderNamesASiteWhoseNameIsNotItsDomain(t *testing.T) {
	m := siteViewModel()
	if out := ansi.Strip(strings.Join(m.siteHeader(m.currentSite(), 140), "\n")); strings.Contains(out, "site shop") {
		t.Fatalf("a site named after its domain should not repeat the name:\n%s", out)
	}
	m.snap.Sites[0].Name = "crm"
	if out := ansi.Strip(strings.Join(m.siteHeader(m.currentSite(), 140), "\n")); !strings.Contains(out, "site crm") {
		t.Fatalf("the header should name a site registered as crm on shop.test:\n%s", out)
	}
}

func TestSiteViewHeaderNamesAFailedImageBuild(t *testing.T) {
	m := siteViewModel()
	if out := ansi.Strip(m.renderSiteView(140, 40)); strings.Contains(out, "build failed") {
		t.Fatal("a site whose build did not fail must not say so")
	}
	m.snap.Sites[0].ContainerBuildFailed = true
	if out := ansi.Strip(m.renderSiteView(140, 40)); !strings.Contains(out, "image build failed") {
		t.Errorf("header does not name the failed build:\n%s", out)
	}
}

func instanceSiteModel() *Model {
	m := siteViewModel()
	s := &m.snap.Sites[0]
	s.HasQueueWorker, s.QueueRunning = true, true
	s.FrameworkWorkers = []siteinfo.WorkerInfo{{Name: "vite", Label: "Vite"}}
	s.Worktrees = []siteinfo.WorktreeInfo{{Branch: "feat", Domain: "feat.shop.test", Path: "/home/dev/Code/shop-feat"}}
	s.Instances = []siteinfo.InstanceInfo{
		{Name: "eu", Domain: "eu.shop.test", Workers: []siteinfo.WorkerInfo{{Name: "queue", Running: true}}},
		{Name: "us", Domain: "us.shop.test", Workers: []siteinfo.WorkerInfo{{Name: "queue"}}},
	}
	return m
}

// The view follows the main until i picks an instance: the URL, the worker
// rows and their units then read as that instance's.
func TestSiteViewFollowsThePickedInstance(t *testing.T) {
	m := instanceSiteModel()
	out := ansi.Strip(m.renderSiteView(160, 45))
	for _, want := range []string{"https://shop.test", "instances   ◆ main   ◆ eu   ◆ us"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q before picking:\n%s", want, out)
		}
	}

	m.cycleSiteInstance(1)
	out = ansi.Strip(m.renderSiteView(160, 45))
	if !strings.Contains(out, "https://eu.shop.test") || !strings.Contains(out, "lerd-queue-shop-eu") {
		t.Fatalf("after i the view should follow eu:\n%s", out)
	}
	m.cycleSiteInstance(1)
	out = ansi.Strip(m.renderSiteView(160, 45))
	if !strings.Contains(out, "https://us.shop.test") || !strings.Contains(out, "lerd-queue-shop-us") {
		t.Fatalf("after i the view should follow us:\n%s", out)
	}
	if !strings.Contains(out, "queue              stopped  lerd-queue-shop-us") {
		t.Errorf("us's queue is stopped, the row should not read the site's running state:\n%s", out)
	}

	m.timingScope = 1
	if got := m.siteURLDomain(m.currentSite()); got != "feat.us.shop.test" {
		t.Errorf("a worktree serves the picked instance under its label, got %q", got)
	}
}

// Picking another instance with the queue log open moves the tail to that
// instance's queue, rather than streaming the old one or leaving the queue.
func TestPickingAnInstanceMovesTheOpenWorkerLog(t *testing.T) {
	m := instanceSiteModel()
	m.instancePick = "eu"
	m.showLogs = true
	defer m.logTail.Stop()
	targets := m.currentLogTargets()
	i := slices.IndexFunc(targets, func(t LogTarget) bool { return t.ID == "lerd-queue-shop-eu" })
	if i < 0 {
		t.Fatalf("no eu queue target in %+v", targets)
	}
	m.logCursor = i
	m.logTail.Start(targets[i])

	if cmd := m.cycleSiteInstance(1); cmd == nil {
		t.Fatal("picking us should start a new tail")
	}
	if got := m.logTail.Source(); got != "lerd-queue-shop-us" {
		t.Fatalf("after i the log should tail us's queue, got %q", got)
	}
	if m.currentLogTargets()[m.logCursor].ID != "lerd-queue-shop-us" {
		t.Errorf("the cursor should stay on the queue log, at %d", m.logCursor)
	}
}

// Toggling a worker the picked instance runs starts that instance's copy only.
func TestToggleWorkerTargetsThePickedInstance(t *testing.T) {
	m := instanceSiteModel()
	m.instancePick = "us"
	if cmd := m.toggleWorker(m.currentSite(), "queue"); cmd == nil || !strings.Contains(m.status, "starting queue worker for shop (us)") {
		t.Fatalf("status %q", m.status)
	}
	if cmd := m.toggleWorker(m.currentSite(), "vite"); cmd == nil || !strings.Contains(m.status, "starting vite worker for shop…") {
		t.Fatalf("a worker run once stays the site's, status %q", m.status)
	}
}

// A worktree tab follows the picked instance's worktree copy of a worker, and
// drops a worker the picked instance does not run there.
func TestWorktreeTabFollowsThePickedInstancesCopy(t *testing.T) {
	m := instanceSiteModel()
	s := &m.snap.Sites[0]
	s.Worktrees[0].FrameworkWorkers = []siteinfo.WorkerInfo{{Name: "queue"}, {Name: "schedule"}}
	s.Worktrees[0].InstanceWorkers = map[string][]siteinfo.WorkerInfo{
		"eu": {{Name: "queue"}, {Name: "schedule"}},
		"us": {{Name: "queue", Running: true}},
	}
	m.timingScope, m.instancePick = 1, "us"

	out := ansi.Strip(m.renderSiteView(160, 45))
	if !strings.Contains(out, "running  lerd-queue-shop-us-shop-feat") || strings.Contains(out, "schedule") {
		t.Errorf("the worktree tab should show us's running queue copy and no schedule:\n%s", out)
	}
	var journals []string
	for _, tg := range logTargetsForSite(s, m.siteWorktree(s), m.siteInstance(s)) {
		if tg.Kind == kindJournal {
			journals = append(journals, tg.ID)
		}
	}
	if want := []string{"lerd-queue-shop-us-shop-feat"}; !slices.Equal(journals, want) {
		t.Errorf("worktree log targets = %v, want %v", journals, want)
	}

	rows := m.siteRows(s)
	row := rows[slices.IndexFunc(rows, func(r detailRow) bool { return r.kind == kindWorktreeWorker })]
	if cmd := m.toggleWorktreeWorker(s, row); cmd == nil || !strings.Contains(m.status, "queue on feat (us)") {
		t.Errorf("status %q", m.status)
	}
}

// One instance is still a pick beside the main, the branch's pill, so the row draws both and the
// view follows the main until i picks the instance.
func TestSiteViewWithOneInstanceDrawsTheMainAndIt(t *testing.T) {
	m := instanceSiteModel()
	m.snap.Sites[0].Instances = m.snap.Sites[0].Instances[:1]
	out := ansi.Strip(m.renderSiteView(160, 45))
	if !strings.Contains(out, "instances   ◆ main   ◆ eu") || !strings.Contains(out, "https://shop.test") {
		t.Errorf("one instance should draw the main's pill and eu's, following the main:\n%s", out)
	}
}

// A worker only another instance runs has no row in the picked one's view.
func TestSiteRowsHideAWorkerThePickedInstanceDoesNotRun(t *testing.T) {
	m := instanceSiteModel()
	s := &m.snap.Sites[0]
	s.HasReverb = true
	s.Instances[0].Workers = append(s.Instances[0].Workers, siteinfo.WorkerInfo{Name: "reverb"})
	has := func() bool {
		return slices.ContainsFunc(m.siteRows(s), func(r detailRow) bool { return r.workerName == "reverb" })
	}
	if !has() {
		t.Error("eu runs reverb, its view should list it")
	}
	m.instancePick = "us"
	if has() {
		t.Error("us runs no reverb, its view should not list it")
	}
}

// A worktree left out of the instances serves none of them: no pills, no i,
// and its URL is its own.
func TestLeftOutWorktreeShowsNoInstances(t *testing.T) {
	m := instanceSiteModel()
	m.snap.Sites[0].Worktrees[0].InstancesLeftOut = true
	m.timingScope = 1
	if got := m.siteURLDomain(m.currentSite()); got != "feat.shop.test" {
		t.Errorf("URL = %q, want the worktree's own feat.shop.test", got)
	}
	out := ansi.Strip(m.renderSiteView(160, 45))
	if strings.Contains(out, "instances   ◆") {
		t.Errorf("a left-out worktree should draw no instance pills:\n%s", out)
	}
	if slices.ContainsFunc(m.footChips(), func(c footChip) bool { return c.label == "instance" }) {
		t.Error("a left-out worktree should offer no i")
	}
	m.timingScope = 0
	if !slices.ContainsFunc(m.footChips(), func(c footChip) bool { return c.label == "instance" }) {
		t.Error("the main checkout still offers i")
	}
}

// With none picked the view follows the main, as no instance, on the site's own
// URL; i steps from the main through the instances and back, and the main's
// toggle reaches its own unit alone.
func TestSiteViewStartsOnTheMain(t *testing.T) {
	m := instanceSiteModel()
	s := m.currentSite()
	if got := m.siteURLDomain(s); got != "shop.test" {
		t.Errorf("URL = %q, want the main's shop.test", got)
	}
	var picks []string
	for range 3 {
		m.cycleSiteInstance(1)
		picks = append(picks, m.instancePick)
	}
	if want := []string{"eu", "us", ""}; !slices.Equal(picks, want) {
		t.Errorf("i picked %q, want %q", picks, want)
	}
	if cmd := m.toggleWorker(s, "queue"); cmd == nil || !strings.Contains(m.status, "queue worker for shop (main)") {
		t.Errorf("status %q, want the main's own queue", m.status)
	}
}

// A worker run once, Vite, and the Stripe listener are the main's: a picked
// instance lists only its own copies, in its rows and its log targets.
func TestPickedInstanceListsOnlyItsOwnWorkers(t *testing.T) {
	m := instanceSiteModel()
	s := &m.snap.Sites[0]
	s.StripeSecretSet = true
	names := func() (rows, logs []string) {
		for _, r := range m.siteRows(s) {
			if r.kind == kindStripe {
				rows = append(rows, "stripe")
			} else if r.workerName != "" {
				rows = append(rows, r.workerName)
			}
		}
		for _, t := range logTargetsForSite(s, nil, m.siteInstance(s)) {
			logs = append(logs, t.ID)
		}
		return rows, logs
	}
	rows, logs := names()
	if !slices.Contains(rows, "vite") || !slices.Contains(rows, "stripe") || !slices.Contains(logs, "lerd-vite-shop") {
		t.Errorf("the main should list vite and stripe: rows %v, logs %v", rows, logs)
	}
	m.instancePick = "eu"
	rows, logs = names()
	if slices.Contains(rows, "vite") || slices.Contains(rows, "stripe") || slices.Contains(logs, "lerd-vite-shop") {
		t.Errorf("eu should list only its own copies: rows %v, logs %v", rows, logs)
	}
	if !slices.Contains(logs, "lerd-queue-shop-eu") {
		t.Errorf("eu's queue log missing: %v", logs)
	}
}

// The LAN row reads the picked instance's share, not the main's, which is
// shared apart from it.
func TestLANRowFollowsThePickedInstance(t *testing.T) {
	m := instanceSiteModel()
	s := &m.snap.Sites[0]
	s.LANPort = 9100
	s.InstanceLANPorts = map[string]int{":eu": 9107, "feat:eu": 9108}
	for _, c := range []struct {
		branch, instance string
		port             int
		args             []string
	}{
		{"", "", 9100, []string{"lan", "unshare"}},
		{"", "eu", 9107, []string{"lan", "unshare", "-i", "eu"}},
		{"", "us", 0, []string{"lan", "share", "-i", "us"}},
		{"feat", "eu", 9108, []string{"lan", "unshare", "-i", "eu"}},
		{"feat", "", 0, []string{"lan", "share"}},
	} {
		m.instancePick = c.instance
		var wt *siteinfo.WorktreeInfo
		if c.branch != "" {
			wt = &s.Worktrees[0]
		}
		inst := m.siteInstance(s)
		if got := lanPort(s, wt, inst); got != c.port {
			t.Errorf("%s:%s port = %d, want %d", c.branch, c.instance, got, c.port)
		}
		if got := lanToggleArgs(s, wt, inst); !slices.Equal(got, c.args) {
			t.Errorf("%s:%s toggles with %v, want %v", c.branch, c.instance, got, c.args)
		}
	}
}

// Requests on an instance's domain are timed apart, so the panel reads the
// picked instance's rows, in the site's checkout and in a worktree.
func TestTimingFollowsThePickedInstance(t *testing.T) {
	m := instanceSiteModel()
	m.instancePick = "eu"
	scope, _ := m.currentTimingScope()
	if scope.key != "shop/@eu" || !strings.Contains(scope.label, "eu") {
		t.Errorf("scope = %+v, want eu's own key and label", scope)
	}
	if got := m.timingHosts(m.currentSite()); !slices.Equal(got, []string{"eu.shop.test"}) {
		t.Errorf("hosts = %v, want eu's domain", got)
	}
	m.timingScope = 1
	if scope, _ = m.currentTimingScope(); scope.key != "shop/feat@eu" {
		t.Errorf("worktree key = %q", scope.key)
	}
	if got := m.timingHosts(m.currentSite()); !slices.Equal(got, []string{"feat.eu.shop.test"}) {
		t.Errorf("worktree hosts = %v", got)
	}
}

// Picking an instance with the Doctor open runs the checks as it, and the
// main's result that lands late is dropped.
func TestDoctorFollowsThePickedInstance(t *testing.T) {
	m := instanceSiteModel()
	m.openDoctorTab()
	if m.doctorSite != "shop" {
		t.Fatalf("doctor ran for %q, want the main", m.doctorSite)
	}
	if m.pickSiteInstance("eu") == nil || m.doctorSite != "shop/@eu" || !m.doctorLoading {
		t.Fatalf("picking eu should run the doctor as it, key %q loading %v", m.doctorSite, m.doctorLoading)
	}
	m.Update(doctorResultMsg{site: "shop"})
	if !m.doctorLoading {
		t.Error("the main's late result was taken for eu's")
	}
	out := ansi.Strip(strings.Join(siteDoctorContentLines(m, m.currentSite(), 100), "\n"))
	if !strings.Contains(out, "eu.shop.test") {
		t.Errorf("the panel should name eu's domain:\n%s", out)
	}
}

// One instance beside the main is already two to step between.
func TestInstanceKeyWorksWithASingleInstance(t *testing.T) {
	m := instanceSiteModel()
	m.snap.Sites[0].Instances = m.snap.Sites[0].Instances[:1]
	m.activeTab, m.detailMode = tabSites, detailSite
	m.Update(tea.KeyPressMsg{Code: 'i', Text: "i"})
	if m.instancePick != "eu" {
		t.Errorf("i picked %q, want eu", m.instancePick)
	}
}

// Every instance action is reachable from ctrl+p, as every other is.
func TestQuickMenuOffersTheInstances(t *testing.T) {
	m := instanceSiteModel()
	var labels []string
	for _, a := range m.siteActions(m.currentSite()) {
		labels = append(labels, a.label)
	}
	for _, want := range []string{"Add an instance", "Pick instance eu", "Pick the main instance"} {
		if !slices.Contains(labels, want) {
			t.Errorf("quick menu lacks %q: %v", want, labels)
		}
	}
}
