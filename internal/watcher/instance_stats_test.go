package watcher

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/geodro/lerd/internal/config"
	"github.com/geodro/lerd/internal/reqstats"
)

// A request on an instance's domain is timed under the instance, not the main.
func TestResolveHost_InstanceHasItsOwnStatsKey(t *testing.T) {
	seedSiteWithWorktree(t, nil, nil)
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, ".lerd.yaml"), []byte("instances:\n  eu: {domains: [eu.acme, europe]}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := config.AddSite(config.Site{Name: "acme", Path: dir, PHPVersion: "8.4", Domains: []string{"acme.test"}}); err != nil {
		t.Fatal(err)
	}
	for _, host := range []string{"eu.acme.test", "europe.test"} {
		if got, ok := resolveHostToStatsKey(host); !ok || got != reqstats.InstanceKey("acme", "", "eu") {
			t.Errorf("%s = %q (ok=%v), want %q", host, got, ok, reqstats.InstanceKey("acme", "", "eu"))
		}
	}
	if got, ok := resolveHostToStatsKey("acme.test"); !ok || got != "acme" {
		t.Errorf("acme.test = %q (ok=%v), want the main's acme", got, ok)
	}
}

// A slow-route notification for an instance links to the instance's domain.
func TestSiteDomainResolver_InstanceKey(t *testing.T) {
	seedSiteWithWorktree(t, nil, nil)
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, ".lerd.yaml"), []byte("instances:\n  eu:\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := config.AddSite(config.Site{Name: "acme", Path: dir, PHPVersion: "8.4", Domains: []string{"acme.test"}}); err != nil {
		t.Fatal(err)
	}
	if got := siteDomainResolver()(reqstats.InstanceKey("acme", "", "eu")); got != "eu.acme.test" {
		t.Errorf("domain = %q, want eu.acme.test", got)
	}
}
