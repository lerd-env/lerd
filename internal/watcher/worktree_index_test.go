package watcher

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/geodro/lerd/internal/config"
	gitpkg "github.com/geodro/lerd/internal/git"
	"github.com/geodro/lerd/internal/reqstats"
)

// seedSiteWithWorktree registers one site and stands in a single worktree for it,
// swapping in a private index so a test never leans on the daemon's.
func seedSiteWithWorktree(t *testing.T, wts []gitpkg.Worktree, detectErr error) *worktreeIndex {
	t.Helper()
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	if err := config.AddSite(config.Site{
		Name: "myapp", Path: "/srv/myapp", PHPVersion: "8.4", Domains: []string{"myapp.test"},
	}); err != nil {
		t.Fatalf("seed site: %v", err)
	}
	prevDetect, prevIndex := detectWorktrees, wtIndex
	detectWorktrees = func(string, string) ([]gitpkg.Worktree, error) { return wts, detectErr }
	wtIndex = newWorktreeIndex()
	t.Cleanup(func() { detectWorktrees, wtIndex = prevDetect, prevIndex })
	return wtIndex
}

// A worktree's requests must be attributed with idle-suspend off, which is the
// default. The stats key is the sanitized branch, the identity the HTTP API and
// the store share, while the idle key is the checkout dir's unit slug, which the
// worker units use. Resolution used to run through the idle engine's map, built
// only while it ticked, so with the feature disabled a worktree request resolved
// to nothing and its record was dropped.
func TestResolveHost_WorktreeWithIdleSuspendOff(t *testing.T) {
	idx := seedSiteWithWorktree(t, []gitpkg.Worktree{{
		Branch: "feature-auth",
		Path:   "/srv/myapp/myapp-feature-auth",
		Domain: "feature-auth.myapp.test",
	}}, nil)
	idx.refresh() // no engine, no tick: the index stands alone

	got, ok := resolveHostToStatsKey("feature-auth.myapp.test")
	if !ok || got != reqstats.Key("myapp", "feature-auth") {
		t.Errorf("stats key = %q (ok=%v), want %q", got, ok, reqstats.Key("myapp", "feature-auth"))
	}
	idleKey, ok := resolveHostToSite("feature-auth.myapp.test")
	if !ok || idleKey != wtKey("myapp", "myapp-feature-auth") {
		t.Errorf("idle key = %q (ok=%v), want %q", idleKey, ok, wtKey("myapp", "myapp-feature-auth"))
	}

	// The parent still resolves to its own name under both schemes.
	if got, ok := resolveHostToStatsKey("myapp.test"); !ok || got != "myapp" {
		t.Errorf("parent stats key = %q (ok=%v), want %q", got, ok, "myapp")
	}
	// An unregistered host belongs to no site and must stay unresolved.
	if _, ok := resolveHostToStatsKey("nope.test"); ok {
		t.Error("unregistered host resolved to a site")
	}
}

// A transient git error must not unresolve a live worktree: dropping it from the
// index would silently discard every request it serves until detection recovers.
func TestWorktreeIndex_KeepsLastGoodViewOnDetectError(t *testing.T) {
	idx := seedSiteWithWorktree(t, []gitpkg.Worktree{{
		Branch: "feature-auth",
		Path:   "/srv/myapp/myapp-feature-auth",
		Domain: "feature-auth.myapp.test",
	}}, nil)
	idx.refresh()

	detectWorktrees = func(string, string) ([]gitpkg.Worktree, error) {
		return nil, errors.New("git exploded")
	}
	idx.refresh()

	ref, ok := idx.lookup("feature-auth.myapp.test")
	if !ok {
		t.Fatal("worktree dropped from the index on a transient detect error")
	}
	if ref.Branch != "feature-auth" || ref.Path != "/srv/myapp/myapp-feature-auth" {
		t.Errorf("retained ref = %+v, want the last good view", ref)
	}
}

// A worktree whose branch a group secondary serves as its subdomain answers on
// another, so that host resolves to the secondary and the worktree's to itself.
func TestWorktreeIndex_ReservedSubdomainResolvesToTheSecondary(t *testing.T) {
	idx := seedSiteWithWorktree(t, []gitpkg.Worktree{{
		Branch: "admin",
		Path:   "/srv/myapp/myapp-admin",
		Domain: "admin-wt.myapp.test",
	}}, nil)
	if err := config.AddSite(config.Site{
		Name: "myapp-admin", Path: "/srv/admin", PHPVersion: "8.4",
		Domains: []string{"admin.myapp.test"}, Group: "myapp", GroupSubdomain: "admin",
	}); err != nil {
		t.Fatalf("seed secondary: %v", err)
	}
	idx.refresh()

	if _, ok := idx.lookup("admin.myapp.test"); ok {
		t.Error("reserved subdomain resolved to the worktree, stealing the secondary's traffic")
	}
	if ref, ok := idx.lookup("admin-wt.myapp.test"); !ok || ref.Branch != "admin" {
		t.Errorf("the worktree's own host resolved to %+v (ok=%v)", ref, ok)
	}
	if got, ok := resolveHostToStatsKey("admin.myapp.test"); !ok || got != "myapp-admin" {
		t.Errorf("stats key = %q (ok=%v), want the secondary site %q", got, ok, "myapp-admin")
	}
	if len(idx.forSite("myapp")) != 1 {
		t.Error("reserved worktree dropped from the per-site view, so idle-suspend would stop tracking it")
	}
}

// A worktree of an app with instances serves each instance under its label, so
// timed as that instance's there, and it keeps the worktree awake.
func TestWorktreeIndex_ResolvesAWorktreeInstanceHost(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, ".lerd.yaml"), []byte("instances:\n  eu: {}\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := config.AddSite(config.Site{Name: "myapp", Path: dir, PHPVersion: "8.4", Domains: []string{"myapp.test"}}); err != nil {
		t.Fatal(err)
	}
	prevDetect, prevIndex := detectWorktrees, wtIndex
	detectWorktrees = func(string, string) ([]gitpkg.Worktree, error) {
		return []gitpkg.Worktree{{Branch: "feat", Path: "/srv/myapp-feat", Domain: "feat.myapp.test"}}, nil
	}
	wtIndex = newWorktreeIndex()
	t.Cleanup(func() { detectWorktrees, wtIndex = prevDetect, prevIndex })
	wtIndex.refresh()

	if got, ok := resolveHostToStatsKey("feat.eu.myapp.test"); !ok || got != reqstats.InstanceKey("myapp", "feat", "eu") {
		t.Errorf("stats key = %q (ok=%v), want %q", got, ok, reqstats.InstanceKey("myapp", "feat", "eu"))
	}
	if got := siteDomainResolver()(reqstats.InstanceKey("myapp", "feat", "eu")); got != "feat.eu.myapp.test" {
		t.Errorf("a slow route there links to %q, want feat.eu.myapp.test", got)
	}
	if got, ok := resolveHostToSite("feat.eu.myapp.test"); !ok || got != wtKey("myapp", "myapp-feat") {
		t.Errorf("idle key = %q (ok=%v), want %q", got, ok, wtKey("myapp", "myapp-feat"))
	}
}

// Traffic to a subdomain only nginx's wildcard serves counts as its site's, or
// its worktree's under a worktree's domain, so it keeps that one awake and timed.
func TestResolveHost_wildcardSubdomains(t *testing.T) {
	seedSiteWithWorktree(t, []gitpkg.Worktree{{
		Branch: "feat", Path: "/srv/myapp-feat", Domain: "feat.myapp.test",
	}}, nil).refresh()

	for host, want := range map[string][2]string{
		"tenant.myapp.test":      {"myapp", "myapp"},
		"tenant.feat.myapp.test": {wtKey("myapp", "myapp-feat"), reqstats.Key("myapp", "feat")},
	} {
		if got, ok := resolveHostToSite(host); !ok || got != want[0] {
			t.Errorf("idle key of %s = %q (ok=%v), want %q", host, got, ok, want[0])
		}
		if got, ok := resolveHostToStatsKey(host); !ok || got != want[1] {
			t.Errorf("stats key of %s = %q (ok=%v), want %q", host, got, ok, want[1])
		}
	}
}

// A service's own domain may sit under a site's, and nginx serves its exact name
// ahead of the site's wildcard, so it stays the service's traffic.
func TestResolveHostToSite_serviceDomainUnderASite(t *testing.T) {
	seedSiteWithWorktree(t, nil, nil).refresh()
	cfg, err := config.LoadGlobal()
	if err != nil {
		t.Fatal(err)
	}
	cfg.Services = map[string]config.ServiceConfig{"mailpit": {Domain: "mail.myapp.test"}}
	if err := config.SaveGlobal(cfg); err != nil {
		t.Fatal(err)
	}
	if got, ok := resolveHostToSite("mail.myapp.test"); !ok || got != svcKey("mailpit") {
		t.Errorf("idle key = %q (ok=%v), want %q", got, ok, svcKey("mailpit"))
	}
	if got, ok := resolveHostToStatsKey("mail.myapp.test"); ok {
		t.Errorf("stats key = %q, want the service's traffic left out of the site's timing", got)
	}
}

// A worker's host is an exact name with no wildcard of its own, so what is under
// it, and the host itself, belong to the instance whose domain it sits on.
func TestResolveHostToStatsKey_underAnInstancesWorkerHost(t *testing.T) {
	seedSiteWithWorktree(t, nil, nil).refresh()
	dir := t.TempDir()
	proj := &config.ProjectConfig{
		Framework: "laravel",
		Instances: map[string]config.InstanceConfig{"eu": {Workers: &[]string{"docs"}}},
		CustomWorkers: map[string]config.FrameworkWorker{
			"docs": {Command: "npx vitepress dev", Proxy: &config.WorkerProxy{Subdomain: "docs"}},
		},
	}
	if err := config.SaveProjectConfig(dir, proj); err != nil {
		t.Fatal(err)
	}
	if err := config.AddSite(config.Site{Name: "shop", Path: dir, Domains: []string{"shop.test"}, Framework: "laravel"}); err != nil {
		t.Fatal(err)
	}
	site, err := config.FindSiteByDomain("shop.test")
	if err != nil {
		t.Fatal(err)
	}
	if hosts := config.WorkerSubdomainHosts(*site); !slices.Contains(hosts, "docs.eu.shop.test") {
		t.Fatalf("worker hosts = %v, want docs.eu.shop.test among them", hosts)
	}
	for _, host := range []string{"docs.eu.shop.test", "tenant.docs.eu.shop.test"} {
		if got, ok := resolveHostToStatsKey(host); !ok || got != reqstats.InstanceKey("shop", "", "eu") {
			t.Errorf("stats key of %s = %q (ok=%v), want %q", host, got, ok, reqstats.InstanceKey("shop", "", "eu"))
		}
	}
	if got, ok := resolveHostToStatsKey("tenant.docs.shop.test"); !ok || got != "shop" {
		t.Errorf("stats key of tenant.docs.shop.test = %q (ok=%v), want shop", got, ok)
	}
}
