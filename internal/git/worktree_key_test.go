package git

import (
	"errors"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/geodro/lerd/internal/config"
)

const (
	paypal = "feature/jira-1234-implement-the-new-checkout-flow-for-paypal"
	stripe = "feature/jira-1234-implement-the-new-checkout-flow-for-stripe"
	cut    = "feature-jira-1234-implement-the-new-checkout-flow"
)

// addWorktreeEntry writes what git records for a worktree called name, created
// age ago, and returns its checkout.
func addWorktreeEntry(t *testing.T, site, name, head string, age time.Duration) string {
	t.Helper()
	meta, checkout := filepath.Join(site, ".git", "worktrees", name), filepath.Join(t.TempDir(), name)
	for _, d := range []string{meta, checkout} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for f, v := range map[string]string{"HEAD": head + "\n", "gitdir": checkout + "/.git\n", "commondir": "../..\n"} {
		if err := os.WriteFile(filepath.Join(meta, f), []byte(v), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	when := time.Now().Add(-age)
	if err := os.Chtimes(filepath.Join(meta, "commondir"), when, when); err != nil {
		t.Fatal(err)
	}
	return checkout
}

func headOn(b string) string { return "ref: refs/heads/" + b }

// keysByName maps git's name for each worktree to its key, failing on a repeat.
func keysByName(t *testing.T, site string) map[string]string {
	t.Helper()
	wts, err := DetectWorktrees(site, "main.test")
	if err != nil {
		t.Fatal(err)
	}
	keys, seen := map[string]string{}, map[string]bool{}
	for _, wt := range wts {
		if seen[wt.Branch] || seen[wt.Domain] {
			t.Errorf("%s shares %s on %s with another worktree", wt.Name, wt.Branch, wt.Domain)
		}
		seen[wt.Branch], seen[wt.Domain] = true, true
		if SanitizeBranch(wt.Branch) != wt.Branch {
			t.Errorf("key %q is not a slug lerd takes back unchanged", wt.Branch)
		}
		keys[wt.Name] = wt.Branch
	}
	return keys
}

func TestDetectWorktrees_branchesWithOneSlugGetTheirOwnDomain(t *testing.T) {
	const sha = "1234567890123456789012345678901234567890"
	for name, heads := range map[string][]string{
		"cut at the same place":     {headOn(paypal), headOn(stripe)},
		"different separators":      {headOn("feat/a-b"), headOn("feat-a.b"), headOn("Feat_A_B")},
		"detached on one commit":    {sha, sha, sha},
		"one branch checked out 2x": {headOn("feat"), headOn("feat")},
	} {
		t.Run(name, func(t *testing.T) {
			site := t.TempDir()
			for i, h := range heads {
				addWorktreeEntry(t, site, "wt"+string(rune('a'+i)), h, time.Hour)
			}
			if got := keysByName(t, site); len(got) != len(heads) {
				t.Errorf("got %d worktrees, want %d", len(got), len(heads))
			}
		})
	}
}

// Git lists worktrees by name, so a newcomer can sort ahead of the one whose
// database is filed under the plain key.
func TestDetectWorktrees_aNewcomerNeverMovesAKey(t *testing.T) {
	for _, seen := range []bool{true, false} {
		site := t.TempDir()
		addWorktreeEntry(t, site, "zz", headOn(paypal), time.Hour)
		if seen {
			keysByName(t, site)
		}
		addWorktreeEntry(t, site, "aa", headOn(stripe), 0)
		keys := keysByName(t, site)
		if keys["zz"] != cut {
			t.Errorf("seen before=%v: the older worktree moved to %q", seen, keys["zz"])
		}
		// Nor does the key move back once the plain one is free.
		if err := os.RemoveAll(filepath.Join(site, ".git", "worktrees", "zz")); err != nil {
			t.Fatal(err)
		}
		if got := keysByName(t, site)["aa"]; got != keys["aa"] {
			t.Errorf("seen before=%v: the key moved from %q to %q when the other went", seen, keys["aa"], got)
		}
	}
}

// Of a pair lerd served on one key before, the recorded database belongs to the
// isolated one, whichever is older.
func TestDetectWorktrees_anIsolatedWorktreeKeepsTheKeyItsDatabaseIsUnder(t *testing.T) {
	site := t.TempDir()
	addWorktreeEntry(t, site, "aa", headOn(paypal), time.Hour)
	isolated := addWorktreeEntry(t, site, "bb", headOn(stripe), 0)
	if err := os.WriteFile(filepath.Join(isolated, ".lerd.yaml"), []byte("db_isolated: true\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := keysByName(t, site)["bb"]; got != cut {
		t.Errorf("the isolated worktree is %q, want %q", got, cut)
	}
}

func TestDetectWorktrees_aBranchKeepsItsKey(t *testing.T) {
	setHead := func(t *testing.T, site, name, head string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(site, ".git", "worktrees", name, "HEAD"), []byte(head+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	t.Run("when an older worktree checks out a lookalike", func(t *testing.T) {
		site := t.TempDir()
		addWorktreeEntry(t, site, "old", headOn("other"), time.Hour)
		addWorktreeEntry(t, site, "new", headOn(paypal), 0)
		keysByName(t, site)
		setHead(t, site, "old", headOn(stripe))
		if got := keysByName(t, site)["new"]; got != cut {
			t.Errorf("key moved to %q", got)
		}
	})
	t.Run("through a rebase another worktree appears in", func(t *testing.T) {
		site := t.TempDir()
		addWorktreeEntry(t, site, "a", headOn(paypal), time.Hour)
		keysByName(t, site)
		setHead(t, site, "a", "1234567890123456789012345678901234567890")
		addWorktreeEntry(t, site, "b", headOn(stripe), 0)
		keysByName(t, site)
		setHead(t, site, "a", headOn(paypal))
		if got := keysByName(t, site)["a"]; got != cut {
			t.Errorf("key moved to %q", got)
		}
	})
}

func TestFindWorktree(t *testing.T) {
	site := t.TempDir()
	for i, b := range []string{paypal, stripe, "feat/a-b", "feat-a-b", "feature/One_Two"} {
		addWorktreeEntry(t, site, string(rune('a'+i)), headOn(b), time.Duration(10-i)*time.Hour)
	}
	keys := keysByName(t, site)
	for branch, want := range map[string]string{
		paypal:                               "a",
		stripe:                               "b",
		keys["b"]:                            "b",
		cut:                                  "a",
		"feat/a-b":                           "c",
		keys["d"]:                            "d",
		"feature-one-two":                    "e",
		strings.ReplaceAll(stripe, "/", "-"): "b",
	} {
		wt, err := FindWorktree(site, "main.test", branch)
		if err != nil || wt.Name != want {
			t.Errorf("FindWorktree(%q) = %q, %v; want %q", branch, wt.Name, err, want)
		}
	}
	// feat-a-b is one worktree's branch and the other's key.
	if _, err := FindWorktree(site, "main.test", "feat-a-b"); err == nil || errors.Is(err, ErrNoWorktree) ||
		!strings.Contains(err.Error(), "feat/a-b") || !strings.Contains(err.Error(), keys["d"]) {
		t.Errorf("an ambiguous name gave %v, want both spellings", err)
	}
	for _, branch := range []string{"nope", "", "日本", cut + "-for-klarna"} {
		if wt, err := FindWorktree(site, "main.test", branch); !errors.Is(err, ErrNoWorktree) {
			t.Errorf("FindWorktree(%q) = %q, %v; want none", branch, wt.Name, err)
		}
	}
}

func TestBranchKey_isWhatTheWorktreeThenGets(t *testing.T) {
	site := t.TempDir()
	if got := BranchKey(site, paypal); got != cut {
		t.Errorf("BranchKey with nothing in the way = %q, want %q", got, cut)
	}
	addWorktreeEntry(t, site, "zz", headOn(paypal), time.Hour)
	want := map[string]string{"zz": BranchKey(site, paypal), "aa": BranchKey(site, stripe)}
	addWorktreeEntry(t, site, "aa", headOn(stripe), 0)
	if got := keysByName(t, site); !maps.Equal(got, want) {
		t.Errorf("keys = %v, want %v", got, want)
	}
}

// keptDB registers the site at dir and files a database kept under key for
// branch, the way removing a worktree and keeping its data leaves it.
func keptDB(t *testing.T, dir, key, branch string) {
	t.Helper()
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	if err := config.AddSite(config.Site{Name: "main", Domains: []string{"main.test"}, Path: dir}); err != nil {
		t.Fatal(err)
	}
	if err := config.AddWorktreeDB(config.WorktreeDBEntry{Site: "main", Branch: key, GitBranch: branch, Service: "mysql", DBName: "main_" + key}); err != nil {
		t.Fatal(err)
	}
}

// Removed with its database kept, a lookalike's branch comes back to the key the
// database is under, even once the plain one is free, or the cleanup drops it.
func TestDetectWorktrees_aBranchComesBackToItsKeptDatabase(t *testing.T) {
	site := t.TempDir()
	addWorktreeEntry(t, site, "a", headOn(paypal), time.Hour)
	addWorktreeEntry(t, site, "b", headOn(stripe), 0)
	key := keysByName(t, site)["b"]
	keptDB(t, site, key, stripe)
	for _, name := range []string{"a", "b"} {
		if err := os.RemoveAll(filepath.Join(site, ".git", "worktrees", name)); err != nil {
			t.Fatal(err)
		}
	}
	if got := BranchKey(site, stripe); got != key {
		t.Errorf("BranchKey before the add = %q, want %q", got, key)
	}
	addWorktreeEntry(t, site, "c", headOn(stripe), 0)
	if got := keysByName(t, site)["c"]; got != key {
		t.Errorf("the branch came back on %q, want %q", got, key)
	}
}

// Nor does a lookalike pick up a database another branch left behind.
func TestDetectWorktrees_aLookalikeLeavesAnotherBranchsDatabase(t *testing.T) {
	site := t.TempDir()
	keptDB(t, site, cut, paypal)
	addWorktreeEntry(t, site, "b", headOn(stripe), 0)
	if got := keysByName(t, site)["b"]; got == cut {
		t.Errorf("the lookalike took %q, the key paypal's database is under", got)
	}
}
