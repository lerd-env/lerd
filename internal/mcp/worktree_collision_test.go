package mcp

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/geodro/lerd/internal/config"
)

// An assistant names a branch in full, and two can be cut to one slug. Removing
// the second must not take the first one's checkout or database.
func TestWorktreeRemove_takesOnlyTheBranchNamed(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	// Resolved, as git records it: /var is a link to /private/var on macOS, and
	// a removed checkout can no longer be resolved to compare.
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	site, first, second := filepath.Join(dir, "acme"), filepath.Join(dir, "wt-a"), filepath.Join(dir, "wt-b")
	const branch = "feature/jira-1234-implement-the-new-checkout-flow-for-"
	for _, args := range [][]string{
		{"init", "-q", site},
		{"-C", site, "-c", "user.name=t", "-c", "user.email=t@example.test", "commit", "-q", "--allow-empty", "-m", "x"},
		{"-C", site, "worktree", "add", "-q", "-b", branch + "paypal", first},
		{"-C", site, "worktree", "add", "-q", "-b", branch + "stripe", second},
	} {
		if out, err := exec.Command("git", args...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	if err := config.AddSite(config.Site{Name: "acme", Path: site, Domains: []string{"acme.test"}}); err != nil {
		t.Fatal(err)
	}
	var dropped []string
	orig := worktreeDBShareFn
	worktreeDBShareFn = func(path string) (string, error) { dropped = append(dropped, path); return "", nil }
	t.Cleanup(func() { worktreeDBShareFn = orig })

	// A branch with no worktree is refused, however much of a name it shares.
	execWorktreeRemove(map[string]any{"site": "acme", "branch": branch + "klarna", "keep_db": false})
	execWorktreeRemove(map[string]any{"site": "acme", "branch": branch + "stripe", "keep_db": false})

	if _, err := os.Stat(first); err != nil {
		t.Errorf("the other branch's checkout went: %v", err)
	}
	if _, err := os.Stat(second); !os.IsNotExist(err) {
		t.Errorf("the named checkout is still there (%v)", err)
	}
	if len(dropped) != 1 || !config.SamePath(dropped[0], second) {
		t.Errorf("dropped the database of %v, want only %s", dropped, second)
	}
}
