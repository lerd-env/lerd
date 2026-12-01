package cli

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/geodro/lerd/internal/config"
)

// Linking a worktree of a registered site stops at the worktree notice, before
// the linker's project writes, so the local file has to be excluded there too.
func TestRunLink_worktreeOfASiteExcludesItsLocalFile(t *testing.T) {
	isolateUnitDir(t)
	repo := filepath.Join(t.TempDir(), "shop")
	wt := filepath.Join(filepath.Dir(repo), "shop-feature")
	git := func(dir string, args ...string) string {
		t.Helper()
		out, err := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@t"}, args...)...).CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return string(out)
	}
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	git(repo, "init", "-q")
	git(repo, "config", "core.excludesFile", os.DevNull)
	git(repo, "commit", "-q", "--allow-empty", "-m", "init")
	git(repo, "worktree", "add", "-q", "-b", "feature", wt)
	if err := config.AddSite(config.Site{Name: "shop", Path: repo, Domains: []string{"shop.test"}}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wt, config.LocalOverrideFile), []byte("db_isolated: false\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(git(wt, "status", "--porcelain"), config.LocalOverrideFile) {
		t.Fatal("precondition: git status should list the local file before the link")
	}

	t.Chdir(wt)
	out := captureStdout(t, func() {
		if err := runLink(nil); err != nil {
			t.Fatalf("runLink: %v", err)
		}
	})
	if !strings.Contains(out, "worktree of site") {
		t.Fatalf("the link did not take the worktree path:\n%s", out)
	}
	if strings.Contains(git(wt, "status", "--porcelain"), config.LocalOverrideFile) {
		t.Error("git status in the worktree still lists the local file after lerd link")
	}
}
