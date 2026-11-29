package lifecycle

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/geodro/lerd/internal/config"
	gitpkg "github.com/geodro/lerd/internal/git"
)

// FrankenPHP serves only its own site; its worktrees run on the shared FPM
// container, so their versions stay wanted even under the native runtime.
func TestFrankenPHPWorktreeVersions(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	wt := t.TempDir()
	if err := os.WriteFile(filepath.Join(wt, ".lerd.yaml"), []byte("php_version: \"8.3\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	sites := []config.Site{
		{Name: "fp", Domains: []string{"fp.test"}, Path: "/srv/fp", PHPVersion: "8.4", Runtime: "frankenphp"},
		{Name: "app", Domains: []string{"app.test"}, Path: "/srv/app", PHPVersion: "8.2"},
	}
	if err := config.SaveSites(&config.SiteRegistry{Sites: sites}); err != nil {
		t.Fatal(err)
	}
	prev := detectWorktrees
	t.Cleanup(func() { detectWorktrees = prev })
	detectWorktrees = func(path, domain string) ([]gitpkg.Worktree, error) {
		return []gitpkg.Worktree{{Path: wt, Domain: "feat." + domain}, {Path: t.TempDir(), Domain: "b." + domain}}, nil
	}
	if got := FrankenPHPWorktreeVersions(); !slices.Equal(got, []string{"8.3", "8.4"}) {
		t.Errorf("versions = %v, want [8.3 8.4] from fp's worktrees only", got)
	}
}
