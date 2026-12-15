package tui

import (
	"strings"
	"testing"

	"github.com/geodro/lerd/internal/sitedoctor"
	"github.com/geodro/lerd/internal/siteinfo"
)

func TestSiteDoctorContent_PromptsToRunWhenNoResult(t *testing.T) {
	m := NewModel("test")
	site := &siteinfo.EnrichedSite{Name: "acme", Domains: []string{"acme.test"}, FrameworkName: "laravel"}
	joined := stripANSI(strings.Join(siteDoctorContentLines(m, site, 120), "\n"))
	if !strings.Contains(joined, "press 5 to run") {
		t.Errorf("expected a run prompt before any result:\n%s", joined)
	}
}

func TestSiteDoctorContent_ShowsLoading(t *testing.T) {
	m := NewModel("test")
	m.doctorSite = "acme"
	m.doctorLoading = true
	site := &siteinfo.EnrichedSite{Name: "acme", FrameworkName: "laravel"}
	joined := stripANSI(strings.Join(siteDoctorContentLines(m, site, 120), "\n"))
	if !strings.Contains(joined, "running checks") {
		t.Errorf("expected loading placeholder:\n%s", joined)
	}
}

func TestSiteDoctorContent_RendersChecks(t *testing.T) {
	m := NewModel("test")
	m.doctorSite = "acme"
	m.doctorChecks = []sitedoctor.Check{
		{Name: "app_key", Status: sitedoctor.StatusFail, Detail: "APP_KEY is empty", Fix: "key:generate"},
		{Name: "app_debug", Status: sitedoctor.StatusOK},
	}
	site := &siteinfo.EnrichedSite{Name: "acme", FrameworkName: "laravel"}
	joined := stripANSI(strings.Join(siteDoctorContentLines(m, site, 120), "\n"))
	for _, want := range []string{"app key", "fail", "APP_KEY is empty", "key:generate", "1 failing"} {
		if !strings.Contains(joined, want) {
			t.Errorf("expected %q in doctor panel:\n%s", want, joined)
		}
	}
}

// The doctor is framework-agnostic now, so it opens for any site, not just
// Laravel — a non-Laravel site switches to the tab and kicks off a run.
func TestOpenDoctorTab_OpensForAnyFramework(t *testing.T) {
	m := NewModel("test")
	m.snap.Sites = []siteinfo.EnrichedSite{{Name: "static", Domains: []string{"static.test"}, FrameworkName: "wordpress"}}
	m.focus = paneSites
	m.siteCursor = 0
	if cmd := m.openDoctorTab(); cmd == nil {
		t.Error("openDoctorTab should run for a non-Laravel site")
	}
	if m.siteTab != tabSiteDoctor {
		t.Error("siteTab should switch to Doctor for any framework")
	}
}

// In a worktree the doctor checks that worktree's folder, and its result never
// shows under the main checkout.
func TestRunDoctor_checksTheSelectedWorktree(t *testing.T) {
	m := NewModel("test")
	m.activeTab = tabSites
	m.snap.Sites = []siteinfo.EnrichedSite{{
		Name: "acme", Path: "/srv/acme", Domains: []string{"acme.test"},
		Instances: []siteinfo.InstanceInfo{{Name: "eu", Domain: "eu.acme.test"}},
		Worktrees: []siteinfo.WorktreeInfo{{Branch: "feat", Path: "/srv/acme-feat", Domain: "feat.acme.test"}},
	}}
	m.focus = paneSites
	m.siteCursor = 0
	s := m.currentSite()
	main := m.doctorScope(s)
	m.timingScope = 1
	worktree := m.doctorScope(s)
	if main.path != "/srv/acme" || worktree.path != "/srv/acme-feat" || main.key == worktree.key {
		t.Errorf("main %+v, worktree %+v; want each its own folder and key", main, worktree)
	}
	m.instancePick = "eu"
	if inst := m.doctorScope(s); inst.path != "/srv/acme-feat" || inst.instance != "eu" || inst.key == worktree.key {
		t.Errorf("eu in the worktree = %+v", inst)
	}
	m.instancePick = ""
	m.siteTab = tabSiteDoctor
	m.doctorSite = main.key
	m.timingScope = 0
	if cmd := m.cycleTimingScope(1); cmd == nil || m.doctorSite != worktree.key {
		t.Errorf("stepping to the worktree left the doctor on %q", m.doctorSite)
	}
}
