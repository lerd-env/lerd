package cli

import (
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/geodro/lerd/internal/config"
	gitpkg "github.com/geodro/lerd/internal/git"
	"github.com/geodro/lerd/internal/siteops"
)

// Unlinking and uninstalling remove the dev server's unit without the user
// stopping it, so a site linked again must get its worktrees' servers back.
func TestDevServerStartedMark_goesWithTheSite(t *testing.T) {
	for name, drop := range map[string]func(*config.Site){
		"unlink":    func(s *config.Site) { siteops.StopSiteWorkers(s) },
		"uninstall": func(*config.Site) { forgetWorktreeDevServers() },
	} {
		t.Run(name, func(t *testing.T) {
			_, site := installUnitTimeline(t)
			repo := gitRepo(t, "")
			if out, err := exec.Command("git", "-C", repo, "commit", "-q", "--allow-empty", "-m", "init").CombinedOutput(); err != nil {
				t.Fatalf("git commit: %v\n%s", err, out)
			}
			wt := filepath.Join(t.TempDir(), "myapp-feat")
			addGitWorktree(t, repo, wt)
			site.Path = repo
			if err := config.AddSite(*site); err != nil {
				t.Fatal(err)
			}
			if err := gitpkg.MarkDevServerStarted(repo, wt); err != nil {
				t.Fatal(err)
			}

			drop(site)
			if gitpkg.DevServerStarted(repo, wt) {
				t.Error("the worktree still counts as started, so its server never comes back")
			}
		})
	}
}
