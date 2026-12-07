package siteops

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/geodro/lerd/internal/config"
)

func writeConf(t *testing.T, name string) string {
	t.Helper()
	if err := os.MkdirAll(config.NginxConfD(), 0o755); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(config.NginxConfD(), name)
	if err := os.WriteFile(p, []byte("server {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

// A site's worktree subdomains are served by their own vhosts, so tearing the
// site down has to take them with it; otherwise nginx keeps routing every
// branch of a project that no longer exists.
func TestRemoveWorktreeVhosts_dropsBranchVhostsButNotTheSiteOrOtherSites(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())

	site := writeConf(t, "acme.test.conf")
	feature := writeConf(t, "feat-login.acme.test.conf")
	release := writeConf(t, "release-2.acme.test.conf")
	other := writeConf(t, "shop.test.conf")
	// A worktree of an app with instances serves each under its own vhost.
	featureEU := writeConf(t, "feat-login.acme.test.instance-eu.conf")
	siteEU := writeConf(t, "acme.test.instance-eu.conf")

	removed := RemoveWorktreeVhosts("acme.test")

	if len(removed) != 2 {
		t.Errorf("removed = %v, want both branch domains", removed)
	}
	for _, p := range []string{feature, release, featureEU} {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Errorf("%s survived", filepath.Base(p))
		}
	}
	for _, p := range []string{site, other, siteEU} {
		if _, err := os.Stat(p); err != nil {
			t.Errorf("%s must not be touched: %v", filepath.Base(p), err)
		}
	}
}

// A separately registered site can live at a subdomain of another one (a group
// secondary at admin.acme.test). Its vhost matches the same suffix scan, and
// deleting it would stop serving a site that is still linked.
func TestRemoveWorktreeVhosts_keepsARegisteredSubdomainSite(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())

	if err := config.SaveSites(&config.SiteRegistry{Sites: []config.Site{
		{Name: "admin", Domains: []string{"admin.acme.test"}, Path: t.TempDir()},
	}}); err != nil {
		t.Fatal(err)
	}
	admin := writeConf(t, "admin.acme.test.conf")
	branch := writeConf(t, "feat-login.acme.test.conf")

	RemoveWorktreeVhosts("acme.test")

	if _, err := os.Stat(admin); err != nil {
		t.Errorf("a registered subdomain site lost its vhost: %v", err)
	}
	if _, err := os.Stat(branch); !os.IsNotExist(err) {
		t.Error("the worktree vhost survived")
	}
}

// A site linked at admin.acme.test has worktrees whose vhosts also end in
// .acme.test.conf. Pruning acme.test must leave them, or their hosts fall
// through to the other site's wildcard vhost and serve its main checkout.
func TestRemoveWorktreeVhosts_keepsTheWorktreesOfASiteAtASubdomain(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())

	if err := config.SaveSites(&config.SiteRegistry{Sites: []config.Site{
		{Name: "website", Domains: []string{"acme.test"}, Path: t.TempDir()},
		{Name: "shop", Domains: []string{"admin.acme.test"}, Path: t.TempDir()},
	}}); err != nil {
		t.Fatal(err)
	}
	shopBranch := writeConf(t, "feat-cart.admin.acme.test.conf")
	staleWebsiteBranch := writeConf(t, "feat-old.acme.test.conf")
	liveWebsiteBranch := writeConf(t, "feat-new.acme.test.conf")

	removed := RemoveWorktreeVhosts("acme.test", "feat-new.acme.test")

	if _, err := os.Stat(shopBranch); err != nil {
		t.Errorf("the shop's worktree lost its vhost: %v (removed %v)", err, removed)
	}
	if _, err := os.Stat(staleWebsiteBranch); !os.IsNotExist(err) {
		t.Error("the website's stale worktree vhost survived")
	}
	if _, err := os.Stat(liveWebsiteBranch); err != nil {
		t.Errorf("the website's live worktree lost its vhost: %v", err)
	}
}
