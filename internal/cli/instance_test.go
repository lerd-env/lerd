package cli

import (
	"slices"
	"testing"

	"github.com/geodro/lerd/internal/config"
	gitpkg "github.com/geodro/lerd/internal/git"
)

// An instance change on a paused site keeps it and its worktrees on the paused
// page, which now lists the instances, instead of serving the app again.
func TestApplyInstanceChange_keepsAPausedSitePaused(t *testing.T) {
	var steps []string
	prevChange, prevSite, prevWts, prevWt, prevHosts, prevReload := instanceDomainChangeFn, applyPausedSiteFn, unmovedWorktreesFn, unmovedPausedWorktreeFn, instanceHostsFn, instanceReloadFn
	t.Cleanup(func() {
		instanceDomainChangeFn, applyPausedSiteFn, unmovedWorktreesFn, unmovedPausedWorktreeFn, instanceHostsFn, instanceReloadFn = prevChange, prevSite, prevWts, prevWt, prevHosts, prevReload
	})
	instanceDomainChangeFn = func(*config.Site, string) ([]error, error) { steps = append(steps, "live"); return nil, nil }
	applyPausedSiteFn = func(config.Site) error { steps = append(steps, "paused site"); return nil }
	unmovedWorktreesFn = func(string, string) ([]gitpkg.Worktree, error) {
		return []gitpkg.Worktree{{Branch: "feat", Domain: "feat.acme.test"}}, nil
	}
	unmovedPausedWorktreeFn = func(domain, _, _ string, _ bool) error { steps = append(steps, "paused "+domain); return nil }
	instanceHostsFn = func() error { steps = append(steps, "hosts"); return nil }
	instanceReloadFn = func() error { steps = append(steps, "reload"); return nil }

	site := config.Site{Name: "acme", Path: t.TempDir(), Domains: []string{"acme.test"}, Paused: true}
	if err := applyInstanceChange(&site); err != nil {
		t.Fatal(err)
	}
	if want := []string{"paused site", "paused feat.acme.test", "hosts", "reload"}; !slices.Equal(steps, want) {
		t.Errorf("steps = %v, want %v", steps, want)
	}
}
