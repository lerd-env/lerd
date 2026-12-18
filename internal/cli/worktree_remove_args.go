package cli

import (
	"errors"
	"slices"
	"strings"

	gitpkg "github.com/geodro/lerd/internal/git"
)

// resolveWorktreeArgs turns a branch name into the checkout path git accepts,
// passes flags, paths and unknown names through for git to judge, and refuses
// a name that fits two worktrees.
func resolveWorktreeArgs(sitePath string, args []string) ([]string, error) {
	worktrees, err := gitpkg.DetectWorktrees(sitePath, "")
	if err != nil || len(worktrees) == 0 {
		return args, nil
	}

	out := slices.Clone(args)
	for i, a := range out {
		if strings.HasPrefix(a, "-") || strings.Contains(a, "/") {
			continue
		}
		// The basename is what git already accepts, so only a name that is
		// purely the branch needs rewriting.
		if slices.ContainsFunc(worktrees, func(wt gitpkg.Worktree) bool { return wt.Name == a }) {
			continue
		}
		wt, err := gitpkg.FindWorktree(sitePath, "", a)
		if errors.Is(err, gitpkg.ErrNoWorktree) {
			continue
		}
		if err != nil {
			return nil, err
		}
		out[i] = wt.Path
	}
	return out, nil
}
