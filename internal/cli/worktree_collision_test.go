package cli

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/geodro/lerd/internal/config"
	gitpkg "github.com/geodro/lerd/internal/git"
)

const (
	paypalBranch = "feature/jira-1234-implement-the-new-checkout-flow-for-paypal"
	stripeBranch = "feature/jira-1234-implement-the-new-checkout-flow-for-stripe"
)

// collidingWorktrees registers a site with a real worktree for paypal, recorded
// with its own database, and one for stripe, whose slug is cut to the same name
// and whose folder git lists first.
func collidingWorktrees(t *testing.T) (site *config.Site, paypal, stripe string) {
	t.Helper()
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	dir := t.TempDir()
	path := filepath.Join(dir, "acme")
	paypal, stripe = filepath.Join(dir, "wt-z"), filepath.Join(dir, "wt-a")
	run := func(args ...string) {
		if out, err := exec.Command("git", args...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	run("init", "-q", path)
	run("-C", path, "-c", "user.name=t", "-c", "user.email=t@example.test", "commit", "-q", "--allow-empty", "-m", "x")
	if err := config.AddSite(config.Site{Name: "acme", Path: path, Domains: []string{"acme.test"}}); err != nil {
		t.Fatal(err)
	}
	site, err := config.FindSite("acme")
	if err != nil {
		t.Fatal(err)
	}
	run("-C", path, "worktree", "add", "-q", "-b", paypalBranch, paypal)
	_, key, _ := FindParentSiteForWorktree(paypal)
	if err := config.AddWorktreeDB(config.WorktreeDBEntry{Site: "acme", Branch: key, Service: "mysql", DBName: "acme_paypal"}); err != nil {
		t.Fatal(err)
	}
	run("-C", path, "worktree", "add", "-q", "-b", stripeBranch, stripe)
	for _, d := range []string{path, paypal, stripe} {
		if err := os.WriteFile(filepath.Join(d, ".env"), []byte("DB_HOST=lerd-mysql\nDB_DATABASE=acme\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return site, paypal, stripe
}

func paypalDB(t *testing.T, paypal string) string {
	t.Helper()
	_, key, _ := FindParentSiteForWorktree(paypal)
	e, _, err := config.FindWorktreeDB("acme", key)
	if err != nil {
		t.Fatal(err)
	}
	return e.DBName
}

func TestCollidingWorktree_togglesItsOwnDatabase(t *testing.T) {
	site, paypal, stripe := collidingWorktrees(t)
	var acted []string
	orig := restartWorktreeWorkersFn
	restartWorktreeWorkersFn = func(_ *config.Site, wt string) error { acted = append(acted, wt); return nil }
	t.Cleanup(func() { restartWorktreeWorkersFn = orig })

	_, key, _ := FindParentSiteForWorktree(stripe)
	if err := SetWorktreeDBIsolated(site, key, false, ""); err != nil {
		t.Fatal(err)
	}
	if len(acted) != 1 || !config.SamePath(acted[0], stripe) {
		t.Errorf("acted on %v, want %s", acted, stripe)
	}
	if got := paypalDB(t, paypal); got != "acme_paypal" {
		t.Errorf("the other worktree's database record is %q, want acme_paypal", got)
	}
}

// The cleanup drops the database of every key no worktree has any more, so a
// lookalike appearing or going must leave the first one's record alone.
func TestCollidingWorktree_cleanupKeepsTheOthersDatabase(t *testing.T) {
	site, paypal, stripe := collidingWorktrees(t)
	DropOrphanedWorktreeDBs(site)
	if got := paypalDB(t, paypal); got != "acme_paypal" {
		t.Fatalf("after a lookalike was added the record is %q, want acme_paypal", got)
	}
	if out, err := exec.Command("git", "-C", site.Path, "worktree", "remove", "--force", stripe).CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	DropOrphanedWorktreeDBs(site)
	if got := paypalDB(t, paypal); got != "acme_paypal" {
		t.Errorf("after the lookalike went the record is %q, want acme_paypal", got)
	}
}

// Removing one asks about the database under the key this returns.
func TestCollidingWorktree_removeAsksAboutItsOwnDatabase(t *testing.T) {
	site, _, stripe := collidingWorktrees(t)
	_, key, _ := FindParentSiteForWorktree(stripe)
	for _, arg := range []string{stripe, "../wt-a", "wt-a"} {
		got := guessBranchFromArgs(site.Path, []string{"--force", arg})
		if got != key {
			t.Errorf("guessBranchFromArgs(%s) = %q, want %q", arg, got, key)
		}
		if e, ok, _ := config.FindWorktreeDB("acme", got); ok {
			t.Errorf("removing %s would ask to delete %s", arg, e.DBName)
		}
	}
}

func TestCollidingWorktree_removeByNameFindsItsOwnCheckout(t *testing.T) {
	site, _, stripe := collidingWorktrees(t)
	args, err := resolveWorktreeArgs(site.Path, []string{strings.ReplaceAll(stripeBranch, "/", "-")})
	if err != nil || len(args) != 1 || !config.SamePath(args[0], stripe) {
		t.Errorf("resolveWorktreeArgs = %v, %v; want %s", args, err, stripe)
	}
}

func TestResolveWorktreeArgs_refusesANameThatFitsTwo(t *testing.T) {
	site, _, _ := collidingWorktrees(t)
	for i, b := range []string{"feat/a-b", "feat-a-b"} {
		if out, err := exec.Command("git", "-C", site.Path, "worktree", "add", "-q", "-b", b, filepath.Join(t.TempDir(), "two"+string(rune('0'+i)))).CombinedOutput(); err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
	}
	if args, err := resolveWorktreeArgs(site.Path, []string{"feat-a-b"}); err == nil {
		t.Errorf("resolveWorktreeArgs = %v, want a refusal", args)
	}
}

func TestYieldedDomainNote_namesTheAddressAnotherBranchHas(t *testing.T) {
	site, paypal, stripe := collidingWorktrees(t)
	for path, want := range map[string]bool{paypal: false, stripe: true} {
		wt, ok := gitpkg.WorktreeAt(site.Path, "acme.test", path)
		if !ok {
			t.Fatalf("no worktree at %s", path)
		}
		if got := yieldedDomainNote(site, wt.Branch, wt.Domain); (got != "") != want {
			t.Errorf("note for %s = %q, want one: %v", wt.Domain, got, want)
		}
	}
}

func TestAddedWorktree_isTheOneThatAppeared(t *testing.T) {
	site, paypal, stripe := collidingWorktrees(t)
	// The caller lists them as git spells them, /private/var on macOS.
	all := gitpkg.WorktreePaths(site.Path)
	before := slices.DeleteFunc(slices.Clone(all), func(p string) bool { return !config.SamePath(p, paypal) })
	wt, err := addedWorktree(site, before)
	if err != nil || !config.SamePath(wt.Path, stripe) {
		t.Errorf("addedWorktree = %s, %v; want %s", wt.Path, err, stripe)
	}
	if _, err := addedWorktree(site, all); err == nil {
		t.Error("addedWorktree found one when nothing was added")
	}
}
