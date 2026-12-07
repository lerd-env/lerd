package tui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/geodro/lerd/internal/config"
	"github.com/geodro/lerd/internal/siteinfo"
)

func sidebarModel() *Model {
	m := NewModel("test")
	m.width, m.height = 160, 45
	m.snap = Snapshot{
		Sites: []siteinfo.EnrichedSite{
			{Name: "shop", Domains: []string{"shop.test"}, FPMRunning: true, FrameworkLabel: "Laravel 12"},
			{Name: "api", Domains: []string{"api.test"}, FPMRunning: true, HasQueueWorker: true, QueueFailing: true},
			{Name: "blog", Domains: []string{"blog.test"}, Paused: true},
			{Name: "loose", Domains: []string{"loose.test"}, FPMRunning: true},
		},
		Services: []ServiceRow{
			{Name: "mysql", Version: "8.4", State: stateRunning},
			{Name: "queue-api", State: stateRunning, WorkerKind: "queue", WorkerSite: "api"},
			{Name: "redis", Version: "7", State: stateStopped},
		},
		Workspaces: []config.Workspace{
			{Name: "studio", Sites: []string{"blog"}},
			{Name: "acme", Sites: []string{"shop", "api"}},
		},
		Status: StatusRow{TLD: "test", DNSOk: true, NginxRunning: true, WatcherRunning: true},
	}
	m.activeTab = tabDashboard
	m.sideFocus = true
	return m
}

func sideKeys(items []sideItem) []string {
	var out []string
	for _, it := range items {
		if it.selectable() {
			out = append(out, it.key)
		}
	}
	return out
}

func TestSideItemsGroupSitesByWorkspaceInConfigOrder(t *testing.T) {
	m := sidebarModel()
	got := strings.Join(sideKeys(m.sideItems()), " ")
	want := "dash dbs rt settings ws:studio site:blog ws:acme site:api site:shop site:loose svc:mysql svc:redis core:dns core:nginx core:watcher"
	if got != want {
		t.Fatalf("sidebar order\n got %s\nwant %s", got, want)
	}
}

func TestSideItemsHideSitesOfCollapsedWorkspace(t *testing.T) {
	m := sidebarModel()
	m.collapsedWS = map[string]bool{"acme": true}
	got := strings.Join(sideKeys(m.sideItems()), " ")
	if strings.Contains(got, "site:api") || strings.Contains(got, "site:shop") || !strings.Contains(got, "ws:acme") {
		t.Fatalf("collapsed workspace still lists its sites: %s", got)
	}
}

// A crashed worker has to be visible from the collapsed workspace row, or the
// failure hides behind a fold the user has no reason to open.
func TestWorkspaceRollupCountsFailingSites(t *testing.T) {
	m := sidebarModel()
	failing, paused := m.workspaceRollup("acme")
	if failing != 1 || paused != 0 {
		t.Fatalf("acme rollup = %d failing, %d paused; want 1, 0", failing, paused)
	}
	failing, paused = m.workspaceRollup("studio")
	if failing != 0 || paused != 1 {
		t.Fatalf("studio rollup = %d failing, %d paused; want 0, 1", failing, paused)
	}
}

func TestSideMoveSelectsSiteAndSwitchesTab(t *testing.T) {
	m := sidebarModel()
	moveTo(t, m, "site:blog")
	if m.activeTab != tabSites {
		t.Fatalf("activeTab = %v, want sites", m.activeTab)
	}
	if s := m.currentSite(); s == nil || s.Name != "blog" {
		t.Fatalf("current site = %+v, want blog", s)
	}
	m.sideMove(6) // blog -> acme, api, shop, loose, mysql, redis
	if m.activeTab != tabServices || m.currentService().Name != "redis" {
		t.Fatalf("moving past the sites should land on the last service, got tab %v", m.activeTab)
	}
}

func TestSideMoveStopsOnWorkspaceWithoutChangingTab(t *testing.T) {
	m := sidebarModel()
	moveTo(t, m, "settings")
	before := m.activeTab
	m.sideMove(1)
	if m.sideKey != "ws:studio" || m.activeTab != before {
		t.Fatalf("landing on a workspace should leave the tab alone, got key %q tab %v (was %v)", m.sideKey, m.activeTab, before)
	}
}

func TestSideActivateTogglesWorkspaceAndOpensSite(t *testing.T) {
	m := sidebarModel()
	moveTo(t, m, "ws:studio")
	m.sideActivate()
	if !m.collapsedWS["studio"] {
		t.Fatal("enter on a workspace should collapse it")
	}
	m.sideActivate()
	if m.collapsedWS["studio"] {
		t.Fatal("enter again should expand it")
	}
	m.sideMove(1)
	m.sideActivate()
	if m.sideFocus || m.focus != paneDetail {
		t.Fatalf("enter on a site should hand focus to the detail, got sideFocus=%v focus=%v", m.sideFocus, m.focus)
	}
}

// Selection made elsewhere (ctrl+arrows, a dashboard jump, the palette) must
// show in the sidebar, so the key follows the model state.
func TestSideKeyFollowsExternalSelection(t *testing.T) {
	m := sidebarModel()
	m.switchTab(tabServices)
	m.svcCursor = 0
	m.syncSideKey()
	if m.sideKey != "svc:mysql" {
		t.Fatalf("sideKey = %q, want svc:mysql", m.sideKey)
	}
}

func TestRenderSidebarFitsItsBox(t *testing.T) {
	m := sidebarModel()
	lines := m.renderSidebar(34, 30)
	if len(lines) != 30 {
		t.Fatalf("sidebar has %d lines, want 30", len(lines))
	}
	joined := ""
	for i, l := range lines {
		if w := ansi.StringWidth(l); w != 34 {
			t.Fatalf("line %d width %d, want 34: %q", i, w, ansi.Strip(l))
		}
		joined += ansi.Strip(l) + "\n"
	}
	for _, want := range []string{"Dashboard", "SITES", "studio", "shop.test", "SERVICES", "mysql", "dns"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("sidebar missing %q:\n%s", want, joined)
		}
	}
	if strings.Contains(joined, "queue-api") {
		t.Fatal("workers belong to their site, not the services list")
	}
}

func TestRenderFullScreenFitsTerminal(t *testing.T) {
	for _, size := range [][2]int{{160, 45}, {110, 34}, {80, 24}} {
		m := sidebarModel()
		m.width, m.height = size[0], size[1]
		lines := strings.Split(m.render(), "\n")
		if len(lines) != size[1] {
			t.Fatalf("%dx%d: %d lines", size[0], size[1], len(lines))
		}
		for i, l := range lines {
			if w := ansi.StringWidth(l); w > size[0] {
				t.Fatalf("%dx%d: line %d is %d wide", size[0], size[1], i, w)
			}
		}
	}
}

// moveTo walks the sidebar down to key, so a test names the row it wants
// instead of counting rows that shift whenever an entry is added.
func moveTo(t *testing.T, m *Model, key string) {
	t.Helper()
	for i := 0; i < 100 && m.sideKey != key; i++ {
		m.sideMove(1)
	}
	if m.sideKey != key {
		t.Fatalf("sidebar never reached %q", key)
	}
}

// On a terminal too narrow for the sidebar, it has focus only while its
// overlay is drawn, so tab and j/k never drive a selection nobody can see.
func narrowSidebarModel() *Model {
	m := sidebarModel()
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 40})
	return m
}

func TestNarrowTerminalStartsWithTheMainAreaFocused(t *testing.T) {
	m := narrowSidebarModel()
	if m.sideFocus || m.sideOverlay {
		t.Fatalf("sideFocus=%v sideOverlay=%v, want the hidden sidebar out of focus", m.sideFocus, m.sideOverlay)
	}
}

func TestTabOnANarrowTerminalShowsTheSidebar(t *testing.T) {
	m := narrowSidebarModel()
	m.Update(tea.KeyPressMsg{Code: tea.KeyTab})
	if !m.sideFocus || !m.sideOverlay {
		t.Fatalf("after tab: sideFocus=%v sideOverlay=%v, want the overlay shown and focused", m.sideFocus, m.sideOverlay)
	}
	if !strings.Contains(ansi.Strip(m.View().Content), "PHP & Node") {
		t.Fatal("the sidebar is not drawn after tab")
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyTab})
	if m.sideFocus || m.sideOverlay {
		t.Fatalf("second tab: sideFocus=%v sideOverlay=%v, want it hidden again", m.sideFocus, m.sideOverlay)
	}
}

func TestEscClosesTheNarrowSidebarIntoTheMainArea(t *testing.T) {
	m := narrowSidebarModel()
	m.Update(tea.KeyPressMsg{Code: tea.KeyTab})
	m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	if m.sideFocus || m.sideOverlay {
		t.Fatalf("after esc: sideFocus=%v sideOverlay=%v, want focus back in the main area", m.sideFocus, m.sideOverlay)
	}
}

func TestTooSmallNamesTheCurrentSize(t *testing.T) {
	m := sidebarModel()
	m.width, m.height = 52, 10
	if got := m.render(); got != "terminal too small: 52×10, need at least 60×12\n" {
		t.Fatalf("render = %q", got)
	}
}

// A pinned site or service carries the coffee cup in its status slot, but
// only while idle-suspend could put it to sleep, and its name stays aligned.
func TestSidebarMarksPinnedRowsWithCoffeeWhileIdleSuspendIsOn(t *testing.T) {
	m := sidebarModel()
	m.snap.Pinned = map[string]bool{"loose": true}
	m.snap.Services[0].Pinned = true
	line := func(name string) string {
		for _, l := range m.renderSidebar(40, 40) {
			if s := ansi.Strip(l); strings.Contains(s, name) {
				return s
			}
		}
		t.Fatalf("no sidebar row for %q", name)
		return ""
	}
	if strings.Contains(line("loose.test"), glyphAwake) || strings.Contains(line("mysql"), glyphAwake) {
		t.Fatal("coffee shown while idle-suspend is off")
	}
	m.snap.IdleSuspend = true
	if !strings.Contains(line("loose.test"), glyphAwake) {
		t.Fatal("pinned site has no coffee")
	}
	if strings.Contains(line("mysql"), glyphAwake) {
		t.Fatal("pinned service shows coffee while services never sleep")
	}
	m.snap.IdleServices = true
	if !strings.Contains(line("mysql"), glyphAwake) {
		t.Fatal("pinned service has no coffee")
	}
	m.snap.Services[2].KeptAwakeBy = []string{"loose"}
	if !strings.Contains(line("redis"), glyphAwake) {
		t.Fatal("service kept awake by a pinned site has no coffee")
	}
	m.snap.Services[2].KeptAwakeBy = nil
	col := func(l, name string) int { return ansi.StringWidth(l[:strings.Index(l, name)]) }
	if col(line("mysql"), "mysql") != col(line("redis"), "redis") {
		t.Fatalf("pinned name shifted:\n%s\n%s", line("mysql"), line("redis"))
	}
}

func TestPinnedSiteCupIsDimWhileStopped(t *testing.T) {
	if g := siteGlyph(siteinfo.EnrichedSite{FPMRunning: true}, true); g.fg != colRunning {
		t.Fatal("running pinned site cup is not green")
	}
	if g := siteGlyph(siteinfo.EnrichedSite{}, true); g.t != glyphAwake || g.fg != colDim {
		t.Fatalf("stopped pinned site glyph = %+v, want a dim cup", g)
	}
}

func TestDropHiddenKeepsPrivateSitesOutOfKeptAwakeBy(t *testing.T) {
	rows := []ServiceRow{{Name: "redis", KeptAwakeBy: []string{"open", "secret"}}}
	dropHiddenKeptAwake(rows, map[string]bool{"secret": true})
	if got := rows[0].KeptAwakeBy; len(got) != 1 || got[0] != "open" {
		t.Fatalf("kept awake by = %v, want only open", got)
	}
}

// A site's instances follow its row, each on its own domain, within the box.
func TestRenderSidebarListsASitesInstances(t *testing.T) {
	m := sidebarModel()
	m.snap.Sites[0].Instances = []siteinfo.InstanceInfo{{Name: "eu", Domain: "eu.shop.test"}, {Name: "us", Domain: "us.shop.test"}}
	joined := ""
	for _, l := range m.renderSidebar(34, 30) {
		if w := ansi.StringWidth(l); w != 34 {
			t.Fatalf("line width %d, want 34: %q", w, ansi.Strip(l))
		}
		joined += ansi.Strip(l) + "\n"
	}
	shop, eu, us := strings.Index(joined, "shop.test"), strings.Index(joined, "◆ eu.shop.test"), strings.Index(joined, "◆ us.shop.test")
	if shop < 0 || eu < shop || us < eu || strings.Contains(joined[eu:us], "loose.test") {
		t.Fatalf("instances should follow their site in order:\n%s", joined)
	}
}

// The Overview lists each instance with its domain, database and workers.
func TestOverviewInstances(t *testing.T) {
	site := &siteinfo.EnrichedSite{Instances: []siteinfo.InstanceInfo{
		{Name: "eu", Domain: "eu.shop.test", Database: "shop_eu", Workers: []siteinfo.WorkerInfo{{Name: "queue", Label: "Queue Worker", Running: true}}},
	}}
	var joined string
	for _, sec := range overviewInstances(site, "https", 120) {
		for _, l := range sec.lines {
			joined += ansi.Strip(l) + "\n"
		}
	}
	for _, want := range []string{"Instances", "eu", "https://eu.shop.test", "shop_eu", "● queue"} {
		if !strings.Contains(joined, want) {
			t.Errorf("missing %q in:\n%s", want, joined)
		}
	}
	if overviewInstances(&siteinfo.EnrichedSite{}, "https", 120) != nil {
		t.Error("a site without instances gets no section")
	}
}

// An instance's worker renders through workerVisual like every other worker row.
func TestOverviewInstancesUsesWorkerVisual(t *testing.T) {
	site := &siteinfo.EnrichedSite{Instances: []siteinfo.InstanceInfo{
		{Name: "eu", Domain: "eu.shop.test", Workers: []siteinfo.WorkerInfo{{Name: "queue", Unreachable: true}, {Name: "horizon"}}},
	}}
	var joined string
	for _, sec := range overviewInstances(site, "https", 120) {
		for _, l := range sec.lines {
			joined += l + "\n"
		}
	}
	unreachable, _, _ := workerVisual(false, true, false, false)
	stopped, _, _ := workerVisual(false, false, false, false)
	for _, want := range []string{unreachable.Render(glyphUnreachable) + " queue", stopped.Render(glyphStopped) + " horizon"} {
		if !strings.Contains(joined, want) {
			t.Errorf("missing %q in:\n%s", want, joined)
		}
	}
}
