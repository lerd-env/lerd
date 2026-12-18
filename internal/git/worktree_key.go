package git

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/geodro/lerd/internal/config"
)

// branchKeyFile holds a worktree's branch and key in git's own directory for it,
// so the key goes when git removes the worktree.
const branchKeyFile = "lerd-branch"

// assignKeys gives every worktree a Branch of its own. The plain slug goes to
// whoever had it first: lerd files databases, shares and vhosts under the key,
// so a newcomer must never move the key of a worktree already there.
func assignKeys(worktreesDir string, wts []Worktree) {
	used := map[string]bool{}
	var pending []int
	for i := range wts {
		branch, key := readBranchKey(filepath.Join(worktreesDir, wts[i].Name))
		switch {
		case key == "" || used[key]:
		case branch == wts[i].GitBranch:
			used[key] = true
			wts[i].Branch = key
			continue
		case onHold(branch, wts[i].GitBranch):
			used[key] = true
		}
		pending = append(pending, i)
	}
	if len(pending) == 0 {
		return
	}
	sortByClaim(worktreesDir, wts, pending)
	kept := keptKeys(filepath.Dir(filepath.Dir(worktreesDir)))
	for _, i := range pending {
		wt := &wts[i]
		wt.Branch = freeKey(*wt, used, kept)
		used[wt.Branch] = true
		wtDir := filepath.Join(worktreesDir, wt.Name)
		if branch, _ := readBranchKey(wtDir); !onHold(branch, wt.GitBranch) {
			writeBranchKey(wtDir, wt.GitBranch, wt.Branch)
		}
	}
}

// sortByClaim puts the worktrees with no key yet in the order they may pick one.
// Of a pair that shared a key before lerd kept them apart, the isolated one goes
// first because the recorded database is its own, then the older.
func sortByClaim(worktreesDir string, wts []Worktree, pending []int) {
	isolated, created := map[int]bool{}, map[int]time.Time{}
	for _, i := range pending {
		isolated[i] = config.WorktreeDBIsolated(wts[i].Path)
		// Git writes commondir once, when it makes the worktree.
		if info, err := os.Stat(filepath.Join(worktreesDir, wts[i].Name, "commondir")); err == nil {
			created[i] = info.ModTime()
		}
	}
	sort.SliceStable(pending, func(a, b int) bool {
		x, y := pending[a], pending[b]
		if isolated[x] != isolated[y] {
			return isolated[x]
		}
		return created[x].Before(created[y])
	})
}

// keptKeys maps the key of each database the site's worktrees were given to the
// branch it was made for, "" when an older lerd did not record it.
func keptKeys(sitePath string) map[string]string {
	kept := map[string]string{}
	site, err := config.FindSiteByPath(sitePath)
	if err != nil {
		return kept
	}
	entries, _ := config.WorktreeDBsForSite(site.Name)
	for _, e := range entries {
		kept[e.Branch] = e.GitBranch
	}
	return kept
}

// freeKey is the worktree's plain slug, or one ending in a hash when another
// worktree has that or a database kept for another branch is filed under it.
// A branch coming back takes the hashed key its kept database is under.
func freeKey(wt Worktree, used map[string]bool, kept map[string]string) string {
	hashed := hashedKey(wt.GitBranch, wt.GitBranch)
	if g, ok := kept[hashed]; ok && !used[hashed] && (g == "" || g == wt.GitBranch) {
		return hashed
	}
	key := SanitizeBranch(wt.GitBranch)
	if g := kept[key]; used[key] || g != "" && g != wt.GitBranch {
		key = hashed
	}
	// Two checkouts of one branch or commit differ by nothing but git's name.
	for seed := wt.GitBranch; used[key]; {
		seed += "\n" + wt.Name
		key = hashedKey(wt.GitBranch, seed)
	}
	return key
}

// hashedKey is the branch's slug cut to leave room for a hash of seed.
func hashedKey(branch, seed string) string {
	sum := sha256.Sum256([]byte(seed))
	suffix := "-" + hex.EncodeToString(sum[:3])
	slug := SanitizeBranch(branch)
	if len(slug) > maxSlug-len(suffix) {
		slug = strings.TrimRight(slug[:maxSlug-len(suffix)], "-")
	}
	return slug + suffix
}

// onHold reports a worktree off the branch its key is for with HEAD detached, as
// a rebase leaves it until it is done, so the key has to wait for it.
func onHold(branch, now string) bool {
	return branch != "" && !isDetached(branch) && isDetached(now)
}

func isDetached(branch string) bool {
	return branch == "detached" || strings.HasPrefix(branch, "detached-")
}

func readBranchKey(wtDir string) (branch, key string) {
	data, err := os.ReadFile(filepath.Join(wtDir, branchKeyFile))
	if err != nil {
		return "", ""
	}
	branch, key, _ = strings.Cut(strings.TrimSpace(string(data)), "\n")
	if SanitizeBranch(key) != key {
		return "", ""
	}
	return branch, key
}

// writeBranchKey renames into place, since another lerd process may be reading.
// A failed write is no error: the same order gives the same key next time.
func writeBranchKey(wtDir, branch, key string) {
	tmp, err := os.CreateTemp(wtDir, branchKeyFile+"-*")
	if err != nil {
		return
	}
	_, werr := tmp.WriteString(branch + "\n" + key + "\n")
	if err := errors.Join(werr, tmp.Close()); err == nil {
		err = os.Rename(tmp.Name(), filepath.Join(wtDir, branchKeyFile))
		if err == nil {
			return
		}
	}
	_ = os.Remove(tmp.Name())
}

// ErrNoWorktree is FindWorktree's answer for a branch no worktree has.
var ErrNoWorktree = errors.New("no worktree for branch")

// FindWorktree returns the site's worktree a person or an assistant names by
// branch, either as git spells it or by lerd's key for it. A name that fits two
// worktrees is refused, since the caller may be about to remove one.
func FindWorktree(sitePath, siteDomain, branch string) (Worktree, error) {
	wts, err := DetectWorktrees(sitePath, siteDomain)
	if err != nil {
		return Worktree{}, fmt.Errorf("detecting worktrees: %w", err)
	}
	slug := slugify(branch)
	for _, match := range []func(Worktree) bool{
		func(wt Worktree) bool { return wt.GitBranch == branch || wt.Branch == branch },
		// Uncut, so a long name never lands on another branch sharing its start.
		func(wt Worktree) bool { return slug != "" && slugify(wt.GitBranch) == slug },
	} {
		var found []Worktree
		for _, wt := range wts {
			if match(wt) {
				found = append(found, wt)
			}
		}
		switch len(found) {
		case 0:
			continue
		case 1:
			return found[0], nil
		}
		names := make([]string, len(found))
		for i, wt := range found {
			names[i] = fmt.Sprintf("%s (%s)", unambiguousName(wt, branch), wt.Path)
		}
		return Worktree{}, fmt.Errorf("%q fits more than one worktree, name one of %s", branch, strings.Join(names, ", "))
	}
	return Worktree{}, fmt.Errorf("%w %q", ErrNoWorktree, branch)
}

// unambiguousName is the spelling of wt other than the one that fit two.
func unambiguousName(wt Worktree, tried string) string {
	if wt.Branch == tried {
		return wt.GitBranch
	}
	return wt.Branch
}

// WorktreeAt returns the site's worktree checked out at path.
func WorktreeAt(sitePath, siteDomain, path string) (Worktree, bool) {
	wts, _ := DetectWorktrees(sitePath, siteDomain)
	for _, wt := range wts {
		if config.SamePath(wt.Path, path) {
			return wt, true
		}
	}
	return Worktree{}, false
}

// BranchKey is the key a worktree on branch has, or would get if added now.
func BranchKey(sitePath, branch string) string {
	wts, _ := readWorktrees(sitePath)
	used := map[string]bool{}
	for _, wt := range wts {
		if wt.GitBranch == branch {
			return wt.Branch
		}
		used[wt.Branch] = true
	}
	return freeKey(Worktree{GitBranch: branch}, used, keptKeys(sitePath))
}
