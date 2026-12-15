package ui

import (
	"testing"

	"github.com/geodro/lerd/internal/siteinfo"
)

// Each instance carries its own share state, on the main checkout and in every
// worktree that serves the instances, under the key the share actions take.
func TestInstanceShares_keysEachCheckoutsInstances(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
	e := siteinfo.EnrichedSite{
		Name:             "acme",
		Instances:        []siteinfo.InstanceInfo{{Name: "eu"}, {Name: "us"}},
		Worktrees:        []siteinfo.WorktreeInfo{{Branch: "feat"}, {Branch: "out", InstancesLeftOut: true}},
		InstanceLANPorts: map[string]int{":eu": 9107},
	}
	got := instanceShares(e, "dev.example.test")
	if len(got) != 4 || got[":eu"].LANPort != 9107 || got[":us"].LANPort != 0 {
		t.Errorf("shares = %+v, want eu and us on the main and in feat, eu alone on the LAN", got)
	}
	if url := got["feat:eu"].PublicShareURL; url != "https://acme-eu--feat.dev.example.test" {
		t.Errorf("feat's eu would be served on %q", url)
	}
	if instanceShares(siteinfo.EnrichedSite{Name: "plain"}, "") != nil {
		t.Error("a site without instances has no instance shares")
	}
}
