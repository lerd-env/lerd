package cli

import (
	"testing"

	"github.com/geodro/lerd/internal/config"
)

// Pool and ini switches rewrite only the custom-FPM quadlets of running sites,
// so a site paused meanwhile resumes on a stale unit unless unpause rewrites it.
func TestUnpauseSiteRewritesACustomFPMQuadlet(t *testing.T) {
	xdg := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", xdg)
	t.Setenv("XDG_DATA_HOME", xdg)
	savedRefresh, savedReload, savedWrite := hostProxyEnvRefresh, pauseNginxReload, unpauseWriteCustomFPM
	t.Cleanup(func() {
		hostProxyEnvRefresh, pauseNginxReload, unpauseWriteCustomFPM = savedRefresh, savedReload, savedWrite
	})
	hostProxyEnvRefresh = func(string) error { return nil }
	pauseNginxReload = func(string) {}
	var wrote []string
	unpauseWriteCustomFPM = func(site, version string) error { wrote = append(wrote, site+"@"+version); return nil }
	if err := config.AddSite(config.Site{Name: "shop", Path: t.TempDir(), Domains: []string{"shop.test"}, PHPVersion: "8.4", Runtime: "fpm-custom", Paused: true}); err != nil {
		t.Fatal(err)
	}

	if err := UnpauseSite("shop"); err != nil {
		t.Fatalf("UnpauseSite: %v", err)
	}
	if len(wrote) != 1 || wrote[0] != "shop@8.4" {
		t.Errorf("custom FPM quadlet writes = %v, want [shop@8.4]", wrote)
	}
}
