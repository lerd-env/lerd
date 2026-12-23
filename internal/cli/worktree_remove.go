package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"charm.land/huh/v2"
	"github.com/geodro/lerd/internal/config"
	"github.com/geodro/lerd/internal/feedback"
	gitpkg "github.com/geodro/lerd/internal/git"
	"github.com/spf13/cobra"
)

// newWorktreeRemoveCmd is the `lerd worktree remove` subcommand. Runs
// `git worktree remove`, then waits briefly for the watcher's cleanup hook
// to drop the vhost, isolated DB, and LAN share entry. Surfaces a confirm
// prompt when the worktree has lerd-managed state attached so the user
// understands what's about to be torn down.
func newWorktreeRemoveCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:                "remove [git-worktree-remove args...]",
		Short:              "Remove a git worktree (any git flags) and its lerd-managed state",
		DisableFlagParsing: true,
		SilenceUsage:       true,
		Args:               cobra.MinimumNArgs(1),
		RunE: func(c *cobra.Command, args []string) error {
			if hasHelpFlag(args) {
				return c.Help()
			}
			cwd, err := os.Getwd()
			if err != nil {
				return err
			}
			site, err := config.FindSiteByPath(cwd)
			if err != nil {
				return fmt.Errorf("not inside a registered lerd site (cwd=%s)", cwd)
			}

			// `worktree add -b feat-x` checks out at <project>-feat-x, so accept
			// that branch name here and hand git the path it understands.
			if args, err = resolveWorktreeArgs(cwd, args); err != nil {
				return err
			}

			// Best-effort: identify the branch about to be removed so we can
			// warn about lerd-managed state. We pick the last positional arg
			// (git's <worktree> argument) and resolve its current HEAD.
			branch := guessBranchFromArgs(cwd, args)
			if branch != "" {
				if err := confirmRemovalIfManaged(site, branch); err != nil {
					return err
				}
			}

			// Snapshot the worktree dir basename before git removes the
			// worktree — once the directory is gone we can't derive it
			// reliably from the user's positional arg.
			var wtBase string
			if last := lastNonFlag(args); last != "" {
				wtBase = filepath.Base(last)
			}

			// A worker still running writes into the tree git is deleting and
			// makes the removal fail, so stop them first. Their units are
			// removed below, once git has succeeded.
			stopWorktreeUnitsFn(site.Name, wtBase)
			if err := runGitWorktreeRemove(args); err != nil {
				return err
			}

			// Remove the per-worktree worker units so they cannot restart-loop
			// against the now-deleted WorkingDirectory. Best-effort, a failure
			// here is a warning, not a hard error.
			if wtBase != "" {
				if err := StopAllWorkersForWorktree(site.Name, wtBase); err != nil {
					feedback.Warn("stopping worktree workers: %v", err)
				}
				if err := config.ReleaseWorktreeHostPort(site.Name, wtBase); err != nil {
					feedback.Warn("releasing worktree port: %v", err)
				}
			}

			if branch != "" {
				if err := promptDeleteIsolatedDB(site, branch); err != nil {
					feedback.Warn("DB cleanup skipped: %v", err)
				}
			}

			if branch != "" {
				if err := waitForWorktreeCleanup(site.Name, branch, 30*time.Second); err != nil {
					feedback.Warn("%v", err)
				} else {
					feedback.Done("worktree removed and lerd state cleaned up")
				}
			}
			return nil
		},
	}
	return cmd
}

// promptDeleteIsolatedDB asks whether to drop the worktree's isolated
// database now that the worktree itself is gone. Default is to keep the
// database — the safer choice if the user hasn't backed it up. Skipping
// here preserves the registry entry too, so re-adding the worktree later
// reconnects to the existing data.
// promptableTTY is the seam interactiveTTY is read through, so the fallback can
// be driven in a test without a terminal.
var promptableTTY = interactiveTTY

// worktreeDBPromptPlan decides whether a worktree's database question can be put
// to a human, and what to say when it cannot. Without a terminal the answer is
// the one that destroys nothing, said plainly: the alternative was handing the
// reader the prompt library's own failure to open /dev/tty.
func worktreeDBPromptPlan(interactive bool, dbName, service string) (string, bool) {
	if interactive {
		return "", true
	}
	return fmt.Sprintf("no terminal to ask on, keeping the isolated database %q in %q. Drop it with DROP DATABASE %s in 'lerd db:shell' when you no longer need it", dbName, service, dbName), false
}

func promptDeleteIsolatedDB(site *config.Site, branch string) error {
	entry, ok, err := config.FindWorktreeDB(site.Name, branch)
	if err != nil || !ok {
		return nil
	}

	if msg, ask := worktreeDBPromptPlan(promptableTTY(), entry.DBName, entry.Service); !ask {
		feedback.Note(msg)
		return nil
	}
	drop, err := askDropDatabase(fmt.Sprintf("Delete isolated database %q in service %q?", entry.DBName, entry.Service),
		"Skipping keeps the database and the registry entry, so a future `lerd worktree add` of this branch reuses the same data.", entry.DBName)
	if err != nil || !drop {
		return err
	}
	if err := dropWorktreeDB(entry); err != nil {
		return fmt.Errorf("dropping %q: %w", entry.DBName, err)
	}
	if _, _, err := config.RemoveWorktreeDB(site.Name, branch); err != nil {
		return fmt.Errorf("removing registry entry: %w", err)
	}
	feedback.Note("dropped database " + entry.DBName)
	return nil
}

// askDropDatabase asks whether to drop a database whose owner is gone, keeping
// it by default, the choice that destroys nothing.
func askDropDatabase(title, description, dbName string) (bool, error) {
	var picked string
	form := huh.NewForm(huh.NewGroup(
		huh.NewSelect[string]().
			Title(title).
			Description(description).
			Options(
				huh.NewOption("Keep the database", ""),
				huh.NewOption(fmt.Sprintf("Drop %q (data is gone)", dbName), "drop"),
			).
			Value(&picked),
	))
	if err := form.Run(); err != nil {
		return false, err
	}
	return picked == "drop", nil
}

// runGitWorktreeRemove invokes git, capturing stderr so it can detect git's
// "use --force" hint when the worktree has modifications. On that specific
// error it prompts the user to retry with --force prepended; any other
// failure is returned verbatim. stderr is mirrored to the user's terminal
// so progress and warnings are still visible during the first attempt.
func runGitWorktreeRemove(args []string) error {
	if hasForceFlag(args) {
		return runGit(append([]string{"worktree", "remove"}, args...), true)
	}

	gitArgs := append([]string{"worktree", "remove"}, args...)
	feedback.Line("git " + strings.Join(gitArgs, " "))
	stderr, err := gitpkg.RunCaptureStderr("", gitArgs...)
	if err == nil {
		return nil
	}

	if !strings.Contains(stderr, "--force") {
		// git's own message is the only thing that says what went wrong, so it
		// travels with the error rather than being replaced by a fixed string.
		if detail := strings.TrimSpace(stderr); detail != "" {
			return fmt.Errorf("git worktree remove: %w\n%s", err, detail)
		}
		return fmt.Errorf("git worktree remove: %w", err)
	}

	if !isInteractive() {
		return fmt.Errorf("the worktree has modified or untracked files; rerun with --force to discard them")
	}
	var picked string
	form := huh.NewForm(huh.NewGroup(
		huh.NewSelect[string]().
			Title("Worktree has modified or untracked files. Force-remove and discard them?").
			Options(
				huh.NewOption("Cancel — keep the worktree as-is", ""),
				huh.NewOption("Force remove (discards modifications)", "force"),
			).
			Value(&picked),
	))
	if err := form.Run(); err != nil {
		return err
	}
	if picked != "force" {
		return fmt.Errorf("aborted")
	}
	return runGit(append([]string{"worktree", "remove", "--force"}, args...), true)
}

// lastNonFlag returns the trailing positional argument from a git command,
// which is the worktree path or basename. Returns "" if every arg is a flag.
func lastNonFlag(args []string) string {
	for i := len(args) - 1; i >= 0; i-- {
		if !strings.HasPrefix(args[i], "-") {
			return args[i]
		}
	}
	return ""
}

func hasForceFlag(args []string) bool {
	for _, a := range args {
		if a == "-f" || a == "--force" {
			return true
		}
	}
	return false
}

// runGit runs `git <args>` in the caller's cwd. mirrorOutput=true keeps the
// behaviour callers depend on (stream stdout/stderr to the terminal so the
// user sees git's progress live). The silent branch is kept for future
// callers; nothing uses it today.
func runGit(args []string, mirrorOutput bool) error {
	feedback.Line("git " + strings.Join(args, " "))
	if !mirrorOutput {
		return gitpkg.Run("", nil, args...)
	}
	return gitpkg.RunTTY("", args...)
}

// guessBranchFromArgs walks the user's git args looking for the last
// non-flag token, treats it as the worktree path or branch name, and reads
// HEAD from the matching .git/worktrees/<name>/HEAD file. Returns "" when
// nothing usable is found — the wrapper still runs git, just without the
// confirm-prompt + cleanup-poll niceties.
func guessBranchFromArgs(sitePath string, args []string) string {
	candidate := ""
	for _, a := range args {
		if strings.HasPrefix(a, "-") {
			continue
		}
		candidate = a
	}
	if candidate == "" {
		return ""
	}
	// git accepts the worktree's path or its basename, which is usually, not
	// always, the name it keeps the worktree under.
	wts, _ := gitpkg.DetectWorktrees(sitePath, "")
	for _, wt := range wts {
		if config.SamePath(wt.Path, absFrom(sitePath, candidate)) {
			return wt.Branch
		}
	}
	for _, wt := range wts {
		if wt.Name == filepath.Base(candidate) {
			return wt.Branch
		}
	}
	return ""
}

// absFrom is path, taken from dir when relative.
func absFrom(dir, path string) string {
	if filepath.IsAbs(path) {
		return path
	}
	return filepath.Join(dir, path)
}

// confirmRemovalIfManaged shows the user what lerd-managed state is about
// to be torn down (LAN share) so they can cancel before git runs. Isolated
// databases are NOT mentioned here — the wrapper asks about them explicitly
// at the end, after git has succeeded. No prompt when nothing's attached.
func confirmRemovalIfManaged(site *config.Site, branch string) error {
	var bullets []string
	if e, ok, _ := config.FindWorktreeLAN(site.Name, branch); ok {
		bullets = append(bullets, fmt.Sprintf("LAN share on port %d (will be released)", e.Port))
	}
	if len(bullets) == 0 {
		return nil
	}

	prompt := "Remove worktree " + branch + "?\n\nThis will also tear down:\n  - " + strings.Join(bullets, "\n  - ")
	var picked string
	form := huh.NewForm(huh.NewGroup(
		huh.NewSelect[string]().
			Title(prompt).
			Options(
				huh.NewOption("Cancel — keep the worktree and its lerd state", ""),
				huh.NewOption("Remove the worktree", "remove"),
			).
			Value(&picked),
	))
	if err := form.Run(); err != nil {
		return err
	}
	if picked != "remove" {
		return fmt.Errorf("aborted by user")
	}
	return nil
}

// waitForWorktreeCleanup blocks until the watcher has dropped the LAN-share
// entry (the only async cleanup left after the DB-prompt change). Returns
// nil if there's nothing to wait for.
func waitForWorktreeCleanup(siteName, branch string, deadline time.Duration) error {
	if _, ok, _ := config.FindWorktreeLAN(siteName, branch); !ok {
		return nil
	}
	end := time.Now().Add(deadline)
	for time.Now().Before(end) {
		if _, ok, _ := config.FindWorktreeLAN(siteName, branch); !ok {
			return nil
		}
		time.Sleep(time.Second)
	}
	return fmt.Errorf("LAN-share cleanup did not complete within %s — daemon will sweep the entry on next start", deadline)
}
