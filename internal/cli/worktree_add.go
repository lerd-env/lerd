package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"charm.land/huh/v2"
	"github.com/geodro/lerd/internal/config"
	"github.com/geodro/lerd/internal/feedback"
	gitpkg "github.com/geodro/lerd/internal/git"
	"github.com/geodro/lerd/internal/siteops"
	"github.com/geodro/lerd/internal/webserver"
	"github.com/spf13/cobra"
)

// NewWorktreeCmd returns the `lerd worktree` parent command, mirroring
// `git worktree`'s subcommand layout. Today only `add` is implemented; we
// can grow `list` / `remove` later if there's demand.
func NewWorktreeCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "worktree",
		Short: "Manage git worktrees with lerd's setup pipeline",
	}
	cmd.AddCommand(newWorktreeAddCmd())
	cmd.AddCommand(newWorktreeRemoveCmd())
	cmd.AddCommand(newWorktreeWaitCmd())
	cmd.AddCommand(newWorktreeSetupCmd())
	return cmd
}

// newWorktreeAddCmd is the `lerd worktree add` subcommand. All arguments are
// forwarded verbatim to `git worktree add`, so every git flag works (-b,
// --detach, --track, --lock, etc.). After git completes, the wrapper waits
// for lerd's watcher-driven install pipeline, presents a unified asset-worker
// / npm-build prompt (eligible per_worktree+replaces_build workers + npm
// production-build scripts + Skip), and prompts for DB isolation. LAN share
// is intentionally not prompted.
func newWorktreeAddCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:                "add [git-worktree-add args...]",
		Short:              "Create a git worktree (any git flags) and run lerd's interactive setup (asset-worker / build prompt + DB isolation)",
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
			if err := webserver.RefuseWorktree(*site); err != nil {
				return err
			}

			args, err = gitpkg.DeriveWorktreeAddArgs(cwd, args)
			if err != nil {
				return err
			}
			if path := gitpkg.WorktreeAddPath(args); path != "" {
				if err := site.WorktreeUnitsFree(path); err != nil {
					return fmt.Errorf("not adding worktree %s: %w", filepath.Base(path), err)
				}
			}
			gitArgs := append([]string{"worktree", "add"}, args...)
			feedback.Begin()
			feedback.Line("git " + strings.Join(gitArgs, " "))
			if err := gitpkg.RunTTY("", gitArgs...); err != nil {
				return fmt.Errorf("git worktree add: %w", err)
			}
			if err := gitpkg.EnsureNestedWorktreeExclude(site.Path); err != nil {
				feedback.Warn("writing .git/info/exclude: %v", err)
			}

			worktreePath, branch, err := newestWorktree(cwd)
			if err != nil {
				feedback.Warn("could not locate the new worktree on disk: %v", err)
				return nil
			}

			deps := feedback.Start("installing dependencies (composer + JS)")
			if err := WaitForWorktreeReady(worktreePath, 5*time.Minute); err != nil {
				deps.Fail(err)
				feedback.Note("you can rerun setup later by editing the worktree")
			} else {
				deps.OK("")
			}

			if optedIn := OptedInHostWorkers(site, worktreePath); len(optedIn) > 0 {
				feedback.Note("auto-starting opted-in workers: " + strings.Join(optedIn, ", "))
			}
			// Without a terminal the prompts cannot be answered, and skipping them
			// left a tree with no asset build that failed its first request.
			if !promptableTTY() {
				if err := RunWorktreeSetup(site, worktreePath, branch, "auto", "", os.Stdout); err != nil {
					feedback.Warn("%v", err)
				}
			} else {
				promptWorktreeSetup(site, worktreePath, branch)
			}

			scheme := "http"
			if site.Secured {
				scheme = "https"
			}
			domain := siteops.WorktreeDomainOr(site, branch)
			if note := yieldedDomainNote(site, branch, domain); note != "" {
				feedback.Note(note)
			}
			feedback.Done("worktree ready: " + feedback.Val(scheme+"://"+domain))
			return nil
		},
	}
	return cmd
}

// promptWorktreeSetup asks for the asset build and database choices, then runs
// the framework's setup commands.
func promptWorktreeSetup(site *config.Site, worktreePath, branch string) {
	ApplyWorktreeBuildChoice(site, worktreePath, promptWorktreeBuild(site, worktreePath), os.Stdout)

	fw, hasFramework := config.GetFrameworkForDir(site.Framework, site.Path)

	// A framework whose deployment state lives in the database cannot share
	// the parent's, so its definition picks the choice instead of prompting.
	if forced := requiredWorktreeDBChoice(fw); hasFramework && forced != "" {
		feedback.Note(site.Framework + " worktrees need their own database; using " + forced)
		if err := ApplyWorktreeDBChoice(site, branch, forced, os.Stdout); err != nil {
			feedback.Warn("DB setup failed: %v", err)
		}
	} else if err := promptDBIsolation(site, branch); err != nil {
		feedback.Warn("DB setup skipped: %v", err)
	}

	if hasFramework {
		runWorktreeSetupCommands(fw, worktreePath, os.Stdout)
	}
}

// worktreeBuildChoice tags the user's pick from promptWorktreeBuild so the
// caller can branch without parsing strings. kind is "worker" (asset worker
// will serve assets, skip build), "script" (run `npm run <value>`), or
// "skip" (do nothing). When kind == "worker" the worker field carries the
// FrameworkWorker so the caller can start it without re-resolving.
type worktreeBuildChoice struct {
	kind   string
	value  string
	worker config.FrameworkWorker
}

// ApplyWorktreeBuildChoice acts on a worktreeBuildChoice: starts the asset
// worker (kind "worker"), runs `npm run <value>` (kind "script"), or does
// nothing (kind "skip"). Progress is written to log (may be nil).
func ApplyWorktreeBuildChoice(site *config.Site, worktreePath string, choice worktreeBuildChoice, log io.Writer) {
	switch choice.kind {
	case "worker":
		if err := WorkerStartForSite(site.Name, worktreePath, site.PHPVersion, choice.value, choice.worker, false); err != nil {
			logf(log, "[WARN] failed to start %s: %v, run `lerd worker start %s` or `npm run build` manually.", choice.value, err, choice.value)
		} else {
			logf(log, "Started %s, skipping build, it will provide assets.", choice.value)
		}
	case "script":
		logf(log, "Running npm run %s...", choice.value)
		if err := gitpkg.RunNpmScript(worktreePath, choice.value, log); err != nil {
			logf(log, "[WARN] npm run %s failed: %v, first request will throw ViteManifestNotFoundException; rerun manually after fixing.", choice.value, err)
		} else {
			logf(log, "Frontend built.")
		}
	case "skip":
		logf(log, "Skipping frontend asset build. Run `npm run dev` or `npm run build` in the worktree before the first request.")
	}
}

// promptWorktreeBuild merges the asset-worker decision and the npm-build
// decision into one select. Options include every framework worker eligible
// to replace the build for this worktree (per_worktree + replaces_build +
// check passes) — even ones the user hasn't opted into via .lerd.yaml — plus
// each available package.json build script. The default is the first
// opted-in asset worker, then the first build script, then skip. Workers
// that aren't opted in still appear so the user can start them ad-hoc for
// this worktree without editing parent yaml.
func promptWorktreeBuild(site *config.Site, worktreePath string) worktreeBuildChoice {
	eligible := EligibleBuildReplacers(site, worktreePath)
	scripts := AvailableBuildScripts(worktreePath)
	if len(eligible) == 0 && len(scripts) == 0 {
		return worktreeBuildChoice{kind: "skip"}
	}

	var workers map[string]config.FrameworkWorker
	if fw, ok := config.GetFrameworkForDir(site.Framework, site.Path); ok {
		workers = fw.Workers
	}
	optedSet := make(map[string]bool)
	for _, n := range OptedInBuildReplacers(site, worktreePath) {
		optedSet[n] = true
	}

	options := make([]huh.Option[string], 0, len(eligible)+len(scripts)+1)
	var defaultVal string
	for _, name := range eligible {
		label := name
		if w, ok := workers[name]; ok && w.Label != "" {
			label = w.Label
		}
		val := "worker:" + name
		options = append(options, huh.NewOption(fmt.Sprintf("Use %s (asset worker)", label), val))
		if optedSet[name] && defaultVal == "" {
			defaultVal = val
		}
	}
	for _, s := range scripts {
		val := "script:" + s
		options = append(options, huh.NewOption("npm run "+s, val))
		if defaultVal == "" {
			defaultVal = val
		}
	}
	options = append(options, huh.NewOption("Skip — I'll run npm run dev (or build) myself", "skip"))

	picked := defaultVal
	form := huh.NewForm(huh.NewGroup(
		huh.NewSelect[string]().
			Title("Build the worktree's frontend assets?").
			Description("Skipping means the first request will throw ViteManifestNotFoundException until you run a build or `npm run dev`.").
			Options(options...).
			Value(&picked),
	))
	if err := form.Run(); err != nil {
		return worktreeBuildChoice{kind: "skip"}
	}
	switch {
	case picked == "skip":
		return worktreeBuildChoice{kind: "skip"}
	case strings.HasPrefix(picked, "worker:"):
		name := strings.TrimPrefix(picked, "worker:")
		return worktreeBuildChoice{kind: "worker", value: name, worker: workers[name]}
	default:
		return worktreeBuildChoice{kind: "script", value: strings.TrimPrefix(picked, "script:")}
	}
}

// AvailableBuildScripts returns the production-build-style scripts declared
// in package.json, in preference order. `dev` is intentionally excluded —
// it's a long-running watcher, not a one-shot the wrapper should spawn.
func AvailableBuildScripts(worktreePath string) []string {
	pkgScripts := readPackageScripts(worktreePath)
	if pkgScripts == nil {
		return nil
	}
	candidates := []string{"build", "prod", "build:prod", "build-prod", "production"}
	var out []string
	for _, c := range candidates {
		if _, ok := pkgScripts[c]; ok {
			out = append(out, c)
		}
	}
	return out
}

func readPackageScripts(worktreePath string) map[string]string {
	data, err := os.ReadFile(filepath.Join(worktreePath, "package.json"))
	if err != nil {
		return nil
	}
	var pkg struct {
		Scripts map[string]string `json:"scripts"`
	}
	if err := json.Unmarshal(data, &pkg); err != nil {
		return nil
	}
	return pkg.Scripts
}

// hasHelpFlag returns true if any arg is `-h` or `--help`. Used by the
// passthrough commands which disable cobra's own flag parsing.
func hasHelpFlag(args []string) bool {
	for _, a := range args {
		if a == "-h" || a == "--help" {
			return true
		}
	}
	return false
}

// newestWorktree finds the most recently created worktree under sitePath and
// returns its checkout path and sanitized branch. Used after `git worktree
// add` returns so the wrapper doesn't need to know which positional arg was
// the path or the branch.
func newestWorktree(sitePath string) (string, string, error) {
	worktreesDir := filepath.Join(sitePath, ".git", "worktrees")
	entries, err := os.ReadDir(worktreesDir)
	if err != nil {
		return "", "", err
	}
	var newest os.DirEntry
	var newestMtime time.Time
	for _, e := range entries {
		info, err := e.Info()
		if err != nil {
			continue
		}
		if newest == nil || info.ModTime().After(newestMtime) {
			newest = e
			newestMtime = info.ModTime()
		}
	}
	if newest == nil {
		return "", "", fmt.Errorf("no worktrees found")
	}
	wtMeta := filepath.Join(worktreesDir, newest.Name())
	gitdirData, err := os.ReadFile(filepath.Join(wtMeta, "gitdir"))
	if err != nil {
		return "", "", err
	}
	checkout := filepath.Dir(filepath.Clean(strings.TrimSpace(string(gitdirData))))
	headData, _ := os.ReadFile(filepath.Join(wtMeta, "HEAD"))
	line := strings.TrimSpace(string(headData))
	branch := "detached"
	if strings.HasPrefix(line, "ref: refs/heads/") {
		branch = gitpkg.SanitizeBranch(strings.TrimPrefix(line, "ref: refs/heads/"))
	} else if len(line) >= 7 {
		branch = "detached-" + line[:7]
	}
	return checkout, branch, nil
}

// WaitForWorktreeReady polls until the worktree's vendor + node_modules +
// .env are in place, signalling that lerd's watcher-driven install pipeline
// has finished. The frontend build is no longer part of this wait — `lerd
// worktree add` invokes RunFrontendBuild explicitly after installs succeed.
func WaitForWorktreeReady(worktreePath string, deadline time.Duration) error {
	end := time.Now().Add(deadline)
	envFile := worktreeEnvFile(worktreePath)
	if parentLacksEnvFile(worktreePath, envFile) {
		envFile = ""
	}
	hasComposer := fileExistsAt(filepath.Join(worktreePath, "composer.json"))
	hasJS := gitpkg.HasJSPackages(worktreePath)
	for time.Now().Before(end) {
		if worktreeArtifactsPresent(worktreePath, envFile, hasComposer, hasJS) && worktreeServed(worktreePath) && !installInFlight(worktreePath) {
			return nil
		}
		time.Sleep(2 * time.Second)
	}
	return fmt.Errorf("timed out after %s waiting for worktree setup", deadline)
}

// worktreeEnvFile returns the env file the setup pipeline seeds into this
// worktree, resolved through the parent's framework definition exactly as the
// seeding side resolves it. Waiting on a hardcoded .env would never be
// satisfied for a framework whose env lives anywhere else.
func worktreeEnvFile(worktreePath string) string {
	const fallback = ".env"
	site, ok := config.ParentSiteForWorktreeDir(worktreePath)
	if !ok {
		return fallback
	}
	fwName, ok := config.DetectFrameworkForDir(site.Path)
	if !ok {
		return fallback
	}
	fw, ok := config.GetFrameworkForDir(fwName, site.Path)
	if !ok {
		return fallback
	}
	file, _ := fw.Env.ResolveWrite(site.Path)
	if file == "" || !filepath.IsLocal(file) {
		return fallback
	}
	return file
}

// worktreeServed reports whether the watcher has written the worktree's vhost.
// Before it has, the domain falls through to the parent's wildcard and answers
// with the parent's code. A path lerd cannot place or serve is not held up.
func worktreeServed(worktreePath string) bool {
	site, ok := config.ParentSiteForWorktreeDir(worktreePath)
	if !ok || site.PrimaryDomain() == "" {
		return true
	}
	abs, _ := filepath.Abs(worktreePath)
	wts, _ := gitpkg.DetectWorktrees(site.Path, site.PrimaryDomain())
	for _, wt := range wts {
		if config.SamePath(wt.Path, abs) {
			return fileExistsAt(filepath.Join(config.NginxConfD(), wt.Domain+".conf"))
		}
	}
	return true
}

// parentLacksEnvFile reports a parent with no env file to seed from: the seed is
// a copy of the parent's, so on a plain PHP site none is ever coming.
func parentLacksEnvFile(worktreePath, envFile string) bool {
	site, ok := config.ParentSiteForWorktreeDir(worktreePath)
	return ok && !fileExistsAt(filepath.Join(site.Path, envFile))
}

// worktreeArtifactsPresent reports whether the pipeline's outputs are on disk.
// Necessary but not sufficient on its own: node_modules exists as soon as the
// first package is extracted, so a live npm ci already satisfies it.
func worktreeArtifactsPresent(worktreePath, envFile string, hasComposer, hasJS bool) bool {
	if envFile != "" && !fileExistsAt(filepath.Join(worktreePath, envFile)) {
		return false
	}
	if hasComposer && !fileExistsAt(filepath.Join(worktreePath, "vendor", "autoload.php")) {
		return false
	}
	if hasJS && !fileExistsAt(filepath.Join(worktreePath, "node_modules")) {
		return false
	}
	return true
}

// installInFlight reports whether an installer holds the worktree's install
// lock. A probe that fails outright counts as idle so an unreadable lock dir
// degrades to the old artifact-only behaviour instead of waiting forever.
func installInFlight(worktreePath string) bool {
	held, err := gitpkg.InstallInFlight(worktreePath)
	return err == nil && held
}

func fileExistsAt(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// promptDBIsolation asks the user how the worktree's database should be
// configured. Default: share the parent's database (no isolation). The other
// options call into the same helpers the dashboard toggle uses.
func promptDBIsolation(site *config.Site, branch string) error {
	if WorktreeUsesSQLite(site) {
		feedback.Note("SQLite project, the worktree has its own copy of main's database")
		return nil
	}
	// The documented default is sharing the parent's database, so that is what a
	// run with no terminal gets. Failing instead left the worktree with no
	// database wiring at all and a prompt-library error in place of a reason.
	if !promptableTTY() {
		feedback.Note("no terminal to ask on, sharing the parent's database. Change it with 'lerd db:isolate' in the worktree")
		return nil
	}
	type choice string
	const (
		share     choice = "share"
		empty     choice = "empty"
		cloneMain choice = "clone-main"
	)

	preserved, hasPreserved, _ := config.FindWorktreeDB(site.Name, branch)
	const (
		reuse choice = "reuse"
		reset choice = "reset"
	)

	var options []huh.Option[choice]
	if hasPreserved {
		options = append(options,
			huh.NewOption(
				fmt.Sprintf("Reuse preserved isolated DB %q", preserved.DBName),
				reuse,
			),
			huh.NewOption(
				fmt.Sprintf("Reset preserved DB %q to a fresh empty schema (drops existing data)", preserved.DBName),
				reset,
			),
		)
	}
	options = append(options,
		huh.NewOption("Share parent's database", share),
	)
	if !hasPreserved {
		options = append(options, huh.NewOption("Isolated DB, empty schema", empty))
	}
	options = append(options,
		huh.NewOption("Isolated DB, cloned from main (mysqldump | mysql or pg_dump | psql)", cloneMain),
	)
	for _, e := range branchesWithIsolatedDB(site) {
		if e == branch {
			continue
		}
		options = append(options, huh.NewOption("Isolated DB, cloned from "+e, choice("clone-"+e)))
	}

	var picked choice
	form := huh.NewForm(huh.NewGroup(
		huh.NewSelect[choice]().
			Title("Database for this worktree").
			Options(options...).
			Value(&picked),
	))
	if err := form.Run(); err != nil {
		return err
	}

	if err := ApplyWorktreeDBChoice(site, branch, string(picked), os.Stdout); err != nil {
		return err
	}
	if dbChoiceYieldsEmptySchema(string(picked)) {
		// An empty schema is rarely useful on its own: Laravel apps need
		// at least the migrations table populated. Offer to run them now.
		return promptRunMigrations(site, branch)
	}
	return nil
}

// ApplyWorktreeDBChoice configures the worktree's database for branch per
// choice: "share"/"" (no isolation), "empty" (isolated empty schema), "reset"
// (drop any preserved isolated DB first, then empty schema), "reuse"
// (reconnect to a preserved isolated DB without touching its data),
// "clone-main", or "clone-<branch>". Progress is written to log (may be nil).
func ApplyWorktreeDBChoice(site *config.Site, branch, choice string, log io.Writer) error {
	switch {
	case choice == "" || choice == "share":
		return nil
	case choice == "reuse":
		// CreateDatabase inside SetWorktreeDBIsolated is a no-op when the
		// schema already exists, so source="empty" simply reconnects the
		// worktree to its preserved data without touching any tables.
		logf(log, "Reconnecting worktree to its preserved isolated database.")
		return SetWorktreeDBIsolated(site, branch, true, "empty")
	case choice == "reset":
		if preserved, ok, _ := config.FindWorktreeDB(site.Name, branch); ok {
			if err := dropWorktreeDB(preserved); err != nil {
				return fmt.Errorf("dropping preserved DB %q: %w", preserved.DBName, err)
			}
			_, _, _ = config.RemoveWorktreeDB(site.Name, branch)
		}
		logf(log, "Creating a fresh isolated database (empty schema).")
		return SetWorktreeDBIsolated(site, branch, true, "empty")
	case choice == "empty":
		logf(log, "Creating an isolated database (empty schema).")
		return SetWorktreeDBIsolated(site, branch, true, "empty")
	case choice == "clone-main":
		logf(log, "Creating an isolated database cloned from main.")
		return SetWorktreeDBIsolated(site, branch, true, "main")
	case strings.HasPrefix(choice, "clone-"):
		src := strings.TrimPrefix(choice, "clone-")
		logf(log, "Creating an isolated database cloned from %s.", src)
		return SetWorktreeDBIsolated(site, branch, true, src)
	default:
		return fmt.Errorf("unknown database choice %q", choice)
	}
}

// promptRunMigrations asks whether to run the framework's migration command
// against the freshly-created empty database. Yes runs `php artisan migrate
// --force` inside the worktree's checkout via the FPM container.
func promptRunMigrations(site *config.Site, branch string) error {
	wtPath, err := worktreePathForBranch(site, branch)
	if err != nil || !fileExistsAt(filepath.Join(wtPath, "artisan")) {
		// Not a Laravel project (or the worktree disappeared); silently
		// skip the prompt — non-Laravel apps have their own migration
		// tooling that we don't try to second-guess.
		return nil
	}

	var picked string
	form := huh.NewForm(huh.NewGroup(
		huh.NewSelect[string]().
			Title("Run database migrations on the new isolated database?").
			Options(
				huh.NewOption("Skip, I'll run migrations myself", ""),
				huh.NewOption("Run `php artisan migrate --force` now", "migrate"),
			).
			Value(&picked),
	))
	if err := form.Run(); err != nil {
		return err
	}
	if picked != "migrate" {
		return nil
	}
	return RunWorktreeMigrations(site, branch, os.Stdout)
}

// RunWorktreeMigrations runs `php artisan migrate --force` inside the
// worktree's checkout (via the FPM container's php shim). It's a no-op when
// the worktree isn't a Laravel project or has disappeared. Output is written
// to log (may be nil).
func RunWorktreeMigrations(site *config.Site, branch string, log io.Writer) error {
	wtPath, err := worktreePathForBranch(site, branch)
	if err != nil || !fileExistsAt(filepath.Join(wtPath, "artisan")) {
		return nil
	}
	logf(log, "Running php artisan migrate --force...")
	cmd := exec.Command(filepath.Join(config.BinDir(), "php"), "artisan", "migrate", "--force")
	cmd.Dir = wtPath
	cmd.Stdout = log
	cmd.Stderr = log
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("artisan migrate: %w", err)
	}
	return nil
}

// worktreePathForBranch resolves the on-disk checkout path for a branch by
// walking the parent's worktree metadata. Returns "" / error when the branch
// has no worktree (e.g., the user removed it before the prompt finished).
func worktreePathForBranch(site *config.Site, branch string) (string, error) {
	worktrees, err := gitpkg.DetectWorktrees(site.Path, site.PrimaryDomain())
	if err != nil {
		return "", err
	}
	for _, wt := range worktrees {
		if wt.Branch == branch {
			return wt.Path, nil
		}
	}
	return "", fmt.Errorf("worktree %q not found", branch)
}

// EligibleBuildReplacers returns every framework worker eligible to provide
// assets at the given path: replaces_build:true, per_worktree:true (when
// path is a worktree), and Check rule matches. Unlike OptedInBuildReplacers
// it does NOT require the worker to be in the parent's .lerd.yaml workers:
// list, so the worktree-add prompt can offer asset workers the user hasn't
// explicitly opted into yet.
func EligibleBuildReplacers(site *config.Site, path string) []string {
	return buildReplacersAt(site, path, nil)
}

// buildReplacersAt filters the site's framework workers down to those that can
// provide assets at path: replaces_build, per_worktree for a worktree, a
// matching Check rule and a supported platform. wanted, when set, narrows the
// pick to those names.
func buildReplacersAt(site *config.Site, path string, wanted map[string]bool) []string {
	if site.Framework == "" {
		return nil
	}
	fw, ok := config.GetFrameworkForDir(site.Framework, site.Path)
	if !ok {
		return nil
	}
	isWorktree := path != site.Path
	var out []string
	for name, w := range fw.Workers {
		if !w.ReplacesBuild || (wanted != nil && !wanted[name]) {
			continue
		}
		if isWorktree && !w.IsPerWorktree() {
			continue
		}
		if w.Check != nil && !config.MatchesRule(path, *w.Check) {
			continue
		}
		if ok, _ := workerSupportedOnPlatform(w); !ok {
			continue
		}
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}

// optedInWorkerNames returns the worker names the site's .lerd.yaml opts into,
// or nil when it opts into none.
func optedInWorkerNames(site *config.Site) map[string]bool {
	proj, _ := config.LoadProjectConfig(site.Path)
	if proj == nil || len(proj.WantedWorkers()) == 0 {
		return nil
	}
	wanted := make(map[string]bool)
	for _, n := range proj.WantedWorkers() {
		wanted[n] = true
	}
	return wanted
}

// OptedInBuildReplacers returns names of workers (a) opted into via
// .lerd.yaml workers:, (b) declared replaces_build:true in the framework
// yaml, and (c) able to run at the given path. When path != site.Path the
// per_worktree:true gate applies; for the parent it doesn't.
func OptedInBuildReplacers(site *config.Site, path string) []string {
	wanted := optedInWorkerNames(site)
	if wanted == nil {
		return nil
	}
	return buildReplacersAt(site, path, wanted)
}

// AutoStartOptedInWorktreeWorkers writes (and starts, on Linux) every
// host worker the user opted into via the parent's .lerd.yaml workers
// list, scoped to the given worktree path. Idempotent — used by the
// watcher's onAdded hook AND by the daemon's boot-time scanWorktrees pass
// so per-worktree units survive a daemon restart cleanly. Errors are
// surfaced as warnings so a single broken unit doesn't block siblings.
func AutoStartOptedInWorktreeWorkers(site *config.Site, worktreePath, phpVersion string) {
	if site == nil || worktreePath == "" {
		return
	}
	// Workers the idle engine has suspended for this worktree must stay down. The
	// boot scan and the watcher's onAdded both land here, so without this filter a
	// daemon restart resurrects a sleeping worktree's worker (e.g. Vite) while the
	// engine still believes it is suspended, drifting the two apart forever. The
	// next request resumes it through the engine instead.
	wtBase := config.WorktreeUnitSlug(filepath.Base(worktreePath))
	for _, name := range worktreeWorkersToStart(site, wtBase, OptedInHostWorkers(site, worktreePath)) {
		fw, ok := config.GetFrameworkForDir(site.Framework, site.Path)
		if !ok {
			return
		}
		w, ok := fw.Workers[name]
		if !ok {
			continue
		}
		if err := WorkerStartForSite(site.Name, worktreePath, phpVersion, name, w, false); err != nil {
			feedback.Warn("auto-start %s for worktree %s: %v", name, filepath.Base(worktreePath), err)
		}
	}
}

// worktreeWorkerIdleSuspended reports whether the idle engine has suspended the
// named worker for the worktree at wtPath (keyed by its unit-slug base), so the
// restore/autostart paths can leave it down rather than re-enabling a unit a
// later boot's default.target would then resurrect.
func worktreeWorkerIdleSuspended(site *config.Site, wtPath, worker string) bool {
	wtBase := config.WorktreeUnitSlug(filepath.Base(wtPath))
	return containsString(site.WorktreeIdleSuspended[wtBase], worker)
}

// worktreeWorkersToStart drops any worker the idle engine has suspended for the
// worktree (keyed by its unit-slug base) from names, so an autostart pass never
// resurrects a deliberately-sleeping worker. Returns names unchanged when the
// worktree has no suspended workers.
func worktreeWorkersToStart(site *config.Site, wtBase string, names []string) []string {
	suspended := site.WorktreeIdleSuspended[wtBase]
	if len(suspended) == 0 {
		return names
	}
	skip := make(map[string]bool, len(suspended))
	for _, w := range suspended {
		skip[w] = true
	}
	out := make([]string, 0, len(names))
	for _, n := range names {
		if !skip[n] {
			out = append(out, n)
		}
	}
	return out
}

// OptedInHostWorkers returns the names of host-mode workers the user has
// opted into for this project (.lerd.yaml workers:) and whose check rule
// matches the worktree path. Worker auto-start now follows project intent
// instead of treating every host:true worker as implicitly desired.
//
// Platform support is consulted before adding a name to the list — a
// host worker that workerSupportedOnPlatform rejects (macOS today) is
// excluded so the caller doesn't go on to print "Started …, skipping
// build" for a worker that will silently no-op in WorkerStartForSite.
func OptedInHostWorkers(site *config.Site, worktreePath string) []string {
	if site.Framework == "" {
		return nil
	}
	fw, ok := config.GetFrameworkForDir(site.Framework, site.Path)
	if !ok {
		return nil
	}
	wanted := optedInWorkerNames(site)
	if wanted == nil {
		return nil
	}
	var out []string
	for name, w := range fw.Workers {
		if !w.Host || !wanted[name] || !w.IsPerWorktree() {
			continue
		}
		if w.Check != nil && !config.MatchesRule(worktreePath, *w.Check) {
			continue
		}
		if ok, _ := workerSupportedOnPlatform(w); !ok {
			continue
		}
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}

func branchesWithIsolatedDB(site *config.Site) []string {
	entries, err := config.WorktreeDBsForSite(site.Name)
	if err != nil {
		return nil
	}
	out := make([]string, 0, len(entries))
	for _, e := range entries {
		out = append(out, e.Branch)
	}
	return out
}
