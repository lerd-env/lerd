package git

import (
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/geodro/lerd/internal/config"
)

// devServerFile marks a worktree whose dev server lerd has started once. It sits
// in git's own directory for the worktree, so it goes however the worktree does.
const devServerFile = "lerd-dev-server-started"

// MarkDevServerStarted records that lerd has started the worktree's dev server.
func MarkDevServerStarted(sitePath, wtPath string) error {
	dir, ok := worktreeGitDir(sitePath, wtPath)
	if !ok {
		return fmt.Errorf("no worktree of %s at %s", sitePath, wtPath)
	}
	return os.WriteFile(filepath.Join(dir, devServerFile), nil, 0o644)
}

// DevServerStarted reports whether lerd has started the worktree's dev server.
func DevServerStarted(sitePath, wtPath string) bool {
	dir, ok := worktreeGitDir(sitePath, wtPath)
	if !ok {
		return false
	}
	_, err := os.Stat(filepath.Join(dir, devServerFile))
	return err == nil
}

// ForgetDevServersStarted clears the mark on every worktree of the site. The
// mark outlives lerd's own state, so whatever drops the site's units calls it.
func ForgetDevServersStarted(sitePath string) {
	wts, _ := DetectWorktrees(sitePath, "")
	for _, wt := range wts {
		_ = os.Remove(filepath.Join(sitePath, ".git", "worktrees", wt.Name, devServerFile))
	}
}

// WorktreeCreatedAt is when git made the worktree, zero when it is unknown.
func WorktreeCreatedAt(sitePath, wtPath string) time.Time {
	dir, ok := worktreeGitDir(sitePath, wtPath)
	if !ok {
		return time.Time{}
	}
	return createdAt(dir)
}

// createdAt reads commondir, which git writes once, when it makes the worktree.
func createdAt(wtDir string) time.Time {
	info, err := os.Stat(filepath.Join(wtDir, "commondir"))
	if err != nil {
		return time.Time{}
	}
	return info.ModTime()
}

// worktreeGitDir is git's directory for the site's worktree checked out at wtPath.
func worktreeGitDir(sitePath, wtPath string) (string, bool) {
	wts, _ := DetectWorktrees(sitePath, "")
	for _, wt := range wts {
		if config.SamePath(wt.Path, wtPath) {
			return filepath.Join(sitePath, ".git", "worktrees", wt.Name), true
		}
	}
	return "", false
}
