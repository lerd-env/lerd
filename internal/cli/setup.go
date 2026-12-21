package cli

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"charm.land/huh/v2"
	"github.com/geodro/lerd/internal/composer"
	"github.com/geodro/lerd/internal/config"
	"github.com/geodro/lerd/internal/envfile"
	"github.com/geodro/lerd/internal/feedback"
	nodeDet "github.com/geodro/lerd/internal/node"
	phpDet "github.com/geodro/lerd/internal/php"
	"github.com/geodro/lerd/internal/podman"
	"github.com/geodro/lerd/internal/sitetpl"
	lerdSystemd "github.com/geodro/lerd/internal/systemd"
	"github.com/spf13/cobra"
)

// setupStep describes one bootstrap action.
type setupStep struct {
	label   string
	enabled bool // default selection
	// optional marks a non-essential step whose failure is surfaced as a warning
	// and skipped rather than aborting setup (e.g. the in-container bun install).
	optional bool
	// service is the one a worker step needs running, resolved before steps run.
	service string
	run     func() error
}

// NewSetupCmd returns the setup command.
func NewSetupCmd() *cobra.Command {
	var allSteps bool
	var skipOpen bool
	var listSteps bool
	var namedSteps []string

	cmd := &cobra.Command{
		Use:   "setup",
		Short: "Bootstrap a PHP project (composer, npm, env, migrate, assets, open)",
		Long: `Configures the site and runs a series of standard project setup steps with
an interactive step-selector so you can toggle which steps to execute.

Before the step selector, lerd setup runs the lerd init wizard so you can
choose the PHP version, HTTPS, and required services. The answers are saved
to .lerd.yaml (commit it for portability). On subsequent runs, or when
.lerd.yaml already exists, the config is applied silently with no prompts.

Steps for all frameworks:
  1. composer install        — skipped if vendor/ already exists
  2. npm install/ci          — skipped if node_modules/ already exists (uses ci if lockfile exists)
  3. lerd env                — configure env file with lerd service settings
  4. lerd mcp:inject         — inject MCP config (off by default)
  5. npm run <build|production|prod> — build front-end assets (detected from package.json scripts)
  6. lerd secure             — enable HTTPS with lerd's local CA (off by default)

Additional steps for Laravel projects:
  7. php artisan storage:link — create storage symlink
  8. php artisan migrate     — run database migrations
  9. php artisan db:seed     — seed the database (off by default)
  10. queue:start            — start queue worker
  11. stripe:listen          — start Stripe webhook listener (off by default)
  12. schedule:start         — start task scheduler
  13. reverb:start           — start Reverb WebSocket server (if configured)

Use --all to skip all selectors and run everything (useful in CI). In --all
mode with no .lerd.yaml, site registration falls back to auto-detection.

--list-steps prints the plan for this directory as JSON without running or
configuring anything, and --step runs the named steps and nothing else, so a
caller with no terminal can show the same list and work through it.`,
		RunE: func(_ *cobra.Command, _ []string) error {
			cwd, err := os.Getwd()
			if err != nil {
				return err
			}
			if listSteps {
				return printSetupStepPlan(cwd, skipOpen)
			}
			if len(namedSteps) > 0 {
				return runNamedSetupSteps(cwd, namedSteps, skipOpen)
			}
			if root, err := projectRootAt(cwd); err != nil {
				return err
			} else if root != nil {
				return runProjectSetup(cwd, root, allSteps, skipOpen)
			}
			return runSetup(allSteps, skipOpen)
		},
	}

	cmd.Flags().BoolVarP(&allSteps, "all", "a", false, "Select all steps without prompting (for CI/automation)")
	cmd.Flags().BoolVar(&skipOpen, "skip-open", false, "Do not open the site in the browser at the end")
	cmd.Flags().BoolVar(&listSteps, "list-steps", false, "Print the steps this directory would run as JSON and exit")
	cmd.Flags().StringArrayVar(&namedSteps, "step", nil, "Run only this step, by its label; repeatable")
	return cmd
}

// SetupStepInfo is one step as a caller outside setup sees it: the label it
// selects by, and whether the selector would pre-tick it.
type SetupStepInfo struct {
	Label    string `json:"label"`
	Enabled  bool   `json:"enabled"`
	Optional bool   `json:"optional"`
}

type setupStepPlanDoc struct {
	Steps []SetupStepInfo `json:"steps"`
}

// SetupStepPlanFor lists the steps setup offers for a directory without running
// or configuring anything, so the dashboard can show what the terminal selector
// would show and then run it a step at a time.
func SetupStepPlanFor(dir string, skipOpen bool) []SetupStepInfo {
	return setupStepPlan(planSetupSteps(dir, skipOpen)).Steps
}

// setupStepPlan describes a plan without its run funcs, for printing.
func setupStepPlan(steps []setupStep) setupStepPlanDoc {
	doc := setupStepPlanDoc{Steps: make([]SetupStepInfo, 0, len(steps))}
	for _, s := range steps {
		doc.Steps = append(doc.Steps, SetupStepInfo{Label: s.label, Enabled: s.enabled, Optional: s.optional})
	}
	return doc
}

// printSetupStepPlan writes the plan for cwd as JSON. Enumerating configures
// nothing: no wizard, no .lerd.yaml applied, no step run, so it is safe to call
// on a directory the user is only looking at.
func printSetupStepPlan(cwd string, skipOpen bool) error {
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	return enc.Encode(setupStepPlan(planSetupSteps(cwd, skipOpen)))
}

// chooseSetupSteps returns the labels of the steps to run: every step with all,
// the default selection when there is no terminal to ask on, otherwise the
// user's pick from a multi-select preloaded with the defaults.
func chooseSetupSteps(steps []setupStep, all bool) ([]string, error) {
	var labels, defaults []string
	for _, s := range steps {
		labels = append(labels, s.label)
		if s.enabled {
			defaults = append(defaults, s.label)
		}
	}
	if all {
		return labels, nil
	}
	if !promptableTTY() {
		feedback.Note("no terminal to ask on, running the default steps. Pass --all for every step")
		return defaults, nil
	}
	selected := defaults
	if err := huh.NewForm(
		huh.NewGroup(
			newMultiSelect("Setup steps", "", labels, &selected),
		),
	).WithTheme(huh.ThemeFunc(huh.ThemeCatppuccin)).Run(); err != nil {
		return nil, err
	}
	return selected, nil
}

// selectSetupSteps picks the named steps out of a plan, in plan order rather
// than the order the names arrived in, since the steps depend on each other
// (the asset build needs the install that precedes it). A name the plan does
// not offer is an error naming what it does offer, so a caller working from a
// stale list is told rather than silently running less than it asked for.
func selectSetupSteps(steps []setupStep, labels []string) (selected []setupStep, skipped []string) {
	wanted := make(map[string]bool, len(labels))
	for _, l := range labels {
		wanted[strings.TrimSpace(l)] = true
	}

	for _, s := range steps {
		if wanted[s.label] {
			selected = append(selected, s)
			delete(wanted, s.label)
		}
	}
	for l := range wanted {
		skipped = append(skipped, l)
	}
	sort.Strings(skipped)
	return selected, skipped
}

// runNamedSetupSteps runs exactly the steps it is given. The configure phase is
// skipped: naming steps means the caller has already taken the project through
// the questions and the link, and re-running it would repeat that work on every
// invocation. Output is left alone rather than captured, so a caller streaming
// this sees the step's progress as it happens.
func runNamedSetupSteps(cwd string, labels []string, skipOpen bool) error {
	// The plan is re-derived per invocation and its steps are gated on live state:
	// securing the site, a worker scan, a file the previous step wrote. A label
	// the plan no longer offers is work that no longer needs doing, so it is
	// reported and passed over rather than failing the caller's whole queue.
	selected, skipped := selectSetupSteps(planSetupSteps(cwd, skipOpen), labels)
	for _, label := range skipped {
		fmt.Printf("→ %s (nothing left to do)\n", label)
	}
	// The caller already picked these steps and has no terminal to answer with.
	chosen := map[string]bool{}
	for _, s := range selected {
		chosen[s.label] = true
	}
	resolveSetupServices(selected, chosen, true, serviceRunning, nil, ensureSetupService)
	defer fillWorktreesAfterSetup(cwd)
	for _, s := range selected {
		fmt.Printf("→ %s\n", s.label)
		if err := s.run(); err != nil {
			if s.optional {
				feedback.Warn("%s: %v", s.label, err)
				continue
			}
			return fmt.Errorf("%s: %w", s.label, err)
		}
	}
	return nil
}

// siteServedByPHPFPM reports whether a site has a PHP-FPM container an
// in-container bun install can target. That covers plain PHP sites (shared FPM),
// custom-FPM sites (a per-site FPM image built from a Containerfile), and
// FrankenPHP; it excludes host-proxy and custom-(non-PHP)-container sites, whose
// runtime lives elsewhere. A nil site is a bare-linked plain PHP site, which
// qualifies. Driven off the resolved site (which setup folds a worktree back to
// its parent for) rather than cwd's .lerd.yaml, so a worktree of a proxy site is
// classified by its parent.
func siteServedByPHPFPM(site *config.Site) bool {
	if site == nil {
		return true
	}
	return !site.IsHostProxy() && !site.IsCustomContainer()
}

// pkgManagerState is what a framework definition's `composer:` / `npm:` field
// asks for. Anything outside the known set comes from a store newer than this
// binary, and must not be read as "yes" merely because it is not "false".
type pkgManagerState int

const (
	pkgManagerAuto pkgManagerState = iota
	pkgManagerOff
	pkgManagerUnknown
)

func packageManagerState(v string) pkgManagerState {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "", "auto", "true":
		return pkgManagerAuto
	case "false":
		return pkgManagerOff
	}
	return pkgManagerUnknown
}

// packageManagerEnabled reports whether a setup step should be offered. An
// unrecognised state falls back to auto-detection, which is what every
// definition wanted before the field existed, and says so rather than guessing
// in silence.
func packageManagerEnabled(declared, name string) bool {
	switch packageManagerState(declared) {
	case pkgManagerOff:
		return false
	case pkgManagerUnknown:
		feedback.Warn("framework definition sets %s: %q, which this version of lerd does not understand; falling back to auto-detection. Update lerd to honour it.", name, declared)
	}
	return true
}

// frameworkForSetup resolves the site's framework definition, falling back to
// detection. Returns a zero Framework rather than nil so callers can read its
// fields unconditionally.
func frameworkForSetup(site *config.Site, cwd string) *config.Framework {
	name := ""
	if site != nil {
		name = site.Framework
	}
	if name == "" {
		name, _ = config.DetectFrameworkForDir(cwd)
	}
	if fw, ok := config.GetFrameworkForDir(name, cwd); ok {
		return fw
	}
	return &config.Framework{}
}

func runSetup(allSteps, skipOpen bool) error {
	cwd, err := os.Getwd()
	if err != nil {
		return err
	}

	// Run init wizard (or apply saved .lerd.yaml) before any other step so
	// PHP version, HTTPS, and services are configured first. When a link already
	// ran in this process (the "Run lerd setup?" prompt), the configure phase is
	// a no-op, so skip the header and go straight to the steps.
	feedback.Begin()
	if !linkApplied {
		feedback.Line("configuring site")
	}
	// With no terminal the wizard cannot run either, so it takes the same
	// auto-detected path --all does.
	if err := runSetupInit(cwd, allSteps || !promptableTTY()); err != nil {
		feedback.Warn("%v", err)
	}

	steps := planSetupSteps(cwd, skipOpen)
	feedback.Begin()
	selected, err := chooseSetupSteps(steps, allSteps)
	if err != nil {
		return err
	}

	if len(selected) == 0 {
		fmt.Println("No steps selected. Nothing to do.")
		return nil
	}

	// Build a set for O(1) lookup.
	selectedSet := make(map[string]bool, len(selected))
	for _, s := range selected {
		selectedSet[s] = true
	}

	unattended := allSteps || !promptableTTY()
	resolveSetupServices(steps, selectedSet, unattended, serviceRunning, promptConfirm, ensureSetupService)
	defer fillWorktreesAfterSetup(cwd)
	return runSelectedSteps(steps, selectedSet, promptContinue, unattended)
}

// Seams for runProjectSetup, which links real apps and runs their steps.
var projectLinkFn, appSetupFn = runProjectLink, runSetup

// runProjectSetup links the project at dir as lerd link there does, then sets
// up each linked app as lerd setup in it would, opening only the entry.
func runProjectSetup(dir string, root *config.ProjectRoot, allSteps, skipOpen bool) error {
	prevPrompt := linkSkipSetupPrompt
	linkSkipSetupPrompt = true
	err := projectLinkFn(dir, root)
	linkSkipSetupPrompt = prevPrompt
	if err != nil {
		return err
	}
	prevDir, err := os.Getwd()
	if err != nil {
		return err
	}
	defer os.Chdir(prevDir) //nolint:errcheck
	for _, app := range root.AppNames() {
		appDir := root.AppDir(dir, app)
		// An app the link left waiting has nothing to set up yet.
		if _, err := config.FindSiteByPath(appDir); err != nil {
			continue
		}
		if err := os.Chdir(appDir); err != nil {
			return err
		}
		feedback.Begin()
		fmt.Printf("App %s (%s)\n", app, appDir)
		linkApplied, envApplied = true, false
		if err := appSetupFn(allSteps, skipOpen || app != root.Entry()); err != nil {
			return fmt.Errorf("setting up app %s: %w", app, err)
		}
	}
	return nil
}

// fillWorktreesAfterSetup hands the instances' SQLite files a setup at the
// site's own checkout just filled to the worktrees still without tables, also
// when a later step failed, such as a seeder that cannot run twice.
func fillWorktreesAfterSetup(cwd string) {
	if site, err := config.FindSiteByPath(cwd); err == nil {
		fillInstanceWorktrees(site)
	}
}

// runSelectedSteps executes the selected steps in order. An unattended run has
// nobody to ask whether to go on after a failure, so it stops with an error,
// the same outcome as the prompt's default answer.
func runSelectedSteps(steps []setupStep, selectedSet map[string]bool, askContinue func() bool, unattended bool) error {
	// Execute steps in order. Each step's own output is captured behind a single
	// feedback line and only surfaced when the step fails, matching the link
	// flow's "action … ✓" styling. The separating blank line was already printed
	// before the step selector (or the --all branch below).
	start := time.Now()
	for _, s := range steps {
		if !selectedSet[s.label] {
			continue
		}
		// Animate the spinner on the real stdout (StartOn) while runCapturingStdout
		// swaps the global os.Stdout to capture the step's own verbose output. The
		// spinner targets the fixed writer, so the swap can't leak frames into the
		// captured buffer and long steps still show live progress.
		prev := os.Stdout
		step := feedback.StartOn(prev, s.label)
		out, err := runCapturingStdout(s.run)
		if err != nil {
			if s.optional {
				step.Info("skipped")
				feedback.Warn("%s: %v", s.label, err)
				continue
			}
			step.Fail(err)
			_, _ = os.Stdout.Write(out)
			if unattended || !askContinue() {
				return fmt.Errorf("setup aborted after %q failed", s.label)
			}
			continue
		}
		step.OK("")
	}

	feedback.Success("setup complete", time.Since(start))
	feedback.Begin()
	return nil
}

// planSetupSteps builds the steps setup offers for a directory, without running
// or configuring anything. Enumeration and execution share it, so a step that
// was listed is exactly the step that runs.
func planSetupSteps(cwd string, skipOpen bool) []setupStep {
	site, _ := config.FindSiteByPath(cwd)
	// Worktrees aren't registered as sites; fall back to the parent so
	// setup steps (workers, framework cmds) still apply against cwd.
	if site == nil {
		if parent, _, ok := findOwningWorktree(cwd); ok {
			site = parent
		}
	}

	// Load saved workers from .lerd.yaml to pre-select them in the step selector.
	projCfg, _ := config.LoadProjectConfig(cwd)
	savedWorkers := make(map[string]bool)
	if projCfg != nil {
		for _, w := range projCfg.WantedWorkers() {
			savedWorkers[w] = true
		}
	}

	_, vendorMissing := os.Stat(cwd + "/vendor")
	_, composerJSONErr := os.Stat(cwd + "/composer.json")
	hasComposerJSON := composerJSONErr == nil
	_, nodeModulesMissing := os.Stat(cwd + "/node_modules")
	_, pkgJSONErr := os.Stat(cwd + "/package.json")
	hasPackageJSON := pkgJSONErr == nil
	_, lockMissing := os.Stat(cwd + "/package-lock.json")
	_, shrinkMissing := os.Stat(cwd + "/npm-shrinkwrap.json")
	hasLockFile := lockMissing == nil || shrinkMissing == nil
	buildScript := detectBuildScript(cwd + "/package.json")
	// If the user opted into a worker that replaces the build (vite et al),
	// pre-disable the build step. Still toggleable in the chooser.
	buildReplaced := false
	if site != nil {
		buildReplaced = len(OptedInBuildReplacers(site, cwd)) > 0
	}

	// runSetupInit -> applyProjectConfig already ran `lerd env`; do not
	// duplicate it here.

	// Resolve the PHP version backing this site so a bun project can have bun
	// auto-installed into its container without the user running a second
	// command.
	bunPHPVersion := ""
	if site != nil {
		bunPHPVersion = site.PHPVersion
	}
	if bunPHPVersion == "" {
		if v, err := phpDet.DetectVersion(cwd); err == nil {
			bunPHPVersion = v
		}
	}

	// A definition may opt out of a package manager (`npm: false` for Magento,
	// Drupal, WordPress). Honour it, and never offer a JS step to a project with
	// no package.json at all.
	setupFW := frameworkForSetup(site, cwd)
	wantComposer := hasComposerJSON && packageManagerEnabled(setupFW.Composer, "composer")
	wantJS := hasPackageJSON && packageManagerEnabled(setupFW.NPM, "npm")

	steps := []setupStep{}
	// composer install only makes sense for a PHP project; skip it entirely for
	// Node-only / host-proxy sites that have no composer.json.
	if wantComposer {
		steps = append(steps, setupStep{
			label:   "composer install",
			enabled: os.IsNotExist(vendorMissing),
			run: func() error {
				return composerInContainer(cwd, "install")
			},
		})
	}
	// Labels reflect the JS runtime lerd will actually drive (bun for bun
	// projects when bun is on the host, npm otherwise); the run funcs dispatch
	// the same way via runJSInstall/runJSScript.
	jsRuntime := "npm"
	if nodeDet.UsesBun(cwd) && nodeDet.BunPath() != "" {
		jsRuntime = "bun"
	} else if pm := nodeDet.PackageManager(cwd); pm == "pnpm" || pm == "yarn" {
		jsRuntime = pm
	}
	installLabel := "npm install/ci"
	buildLabel := jsRuntime + " run " + buildScript
	if jsRuntime != "npm" {
		installLabel = jsRuntime + " install"
	}
	if wantJS {
		steps = append(steps, setupStep{
			label:   installLabel,
			enabled: os.IsNotExist(nodeModulesMissing),
			run: func() error {
				return runJSInstall(cwd, hasLockFile)
			},
		})
	}
	steps = append(steps, setupStep{
		label:   "lerd mcp:inject",
		enabled: false,
		run: func() error {
			return runMCPInject("")
		},
	})
	if wantJS {
		steps = append(steps, setupStep{
			label:   buildLabel,
			enabled: buildScript != "" && !buildReplaced,
			run: func() error {
				if _, err := os.Stat(cwd + "/node_modules"); os.IsNotExist(err) {
					fmt.Println("  node_modules not found.")
					fmt.Printf("  Run %s install first? [Y/n]: ", jsRuntime)
					scanner := bufio.NewScanner(os.Stdin)
					if scanner.Scan() {
						answer := strings.TrimSpace(strings.ToLower(scanner.Text()))
						if answer == "" || answer == "y" || answer == "yes" {
							fmt.Printf("\n→ Running: %s install\n", jsRuntime)
							if err := runJSInstall(cwd, hasLockFile); err != nil {
								return fmt.Errorf("%s install failed: %w", jsRuntime, err)
							}
						} else {
							return fmt.Errorf("node_modules not found — skipping build")
						}
					}
				}
				return runJSScript(cwd, buildScript)
			},
		})
	}

	// Mirror the host's bun into the PHP-FPM container so `lerd shell` has a
	// working (musl) bun, with no extra command. lerd never installs bun on the
	// host; this only fires when the user already has it there. Only PHP-FPM
	// sites have that container — host-proxy and custom-container sites run their
	// runtime elsewhere — so the step is omitted entirely for them, not just left
	// unchecked, since `lerd setup -a` runs every listed step. Idempotent and
	// non-fatal: skips when the container bun is already present.
	// Mirror bun into the container only when it isn't already there. The volume
	// is host-backed at BunVolumeDir(), so a plain stat of its bun binary tells us
	// this without a podman exec, keeping setup planning off podman. Once bun is
	// present, updates go through `bun upgrade`, so there's nothing to offer here.
	_, bunStatErr := os.Stat(filepath.Join(podman.BunVolumeDir(), "bin", "bun"))
	if siteServedByPHPFPM(site) && nodeDet.BunPath() != "" && bunPHPVersion != "" && os.IsNotExist(bunStatErr) {
		steps = append(steps, setupStep{
			label:    "bun (container)",
			enabled:  true,
			optional: true,
			run: func() error {
				// Exec check deferred to run time as a final guard; installContainerBun
				// is the no-op fast path if bun appeared since planning.
				if bunInstalledInContainer(bunPHPVersion) {
					return nil
				}
				return installContainerBun(bunPHPVersion, "", os.Stdout)
			},
		})
	}

	// Offer in-container Pest browser testing when the project depends on the
	// Playwright-based browser plugin and isn't set up yet. Left unchecked by
	// default: selecting it triggers a multi-minute image rebuild + browser
	// download, too heavy to run on a blind Enter. Runs after the JS install step
	// so playwright is in node_modules. Non-fatal: installPestBrowser fails fast
	// (before any rebuild) when playwright is missing, surfaced here as a warning.
	if hasComposerJSON && bunPHPVersion != "" &&
		pestBrowserSupportedVersion(bunPHPVersion) == nil &&
		config.ComposerHasPackage(cwd, "pestphp/pest-plugin-browser") {
		alreadyBaked := false
		if gcfg, err := config.LoadGlobal(); err == nil {
			alreadyBaked = len(missingPestBrowserPkgs(gcfg)) == 0
		}
		if !alreadyBaked {
			steps = append(steps, setupStep{
				label:    "pest:browser (container)",
				enabled:  false,
				optional: true,
				run: func() error {
					return installPestBrowser(bunPHPVersion, os.Stdout)
				},
			})
		}
	}

	// Framework setup commands (one-off bootstrap steps like migrations, storage:link, etc.)
	if site != nil {
		fwName := site.Framework
		if fwName == "" {
			fwName, _ = config.DetectFrameworkForDir(cwd)
		}
		if fw, ok := config.GetFrameworkForDir(fwName, cwd); ok {
			if step, ok := frameworkInstallStep(cwd, fw); ok {
				steps = append(steps, step)
			}
			tplCtx := sitetpl.ForSite(site)
			for _, sc := range fw.SetupSteps(cwd, config.SetupOffered) {
				setupCmd := sc
				setupCmd.Command = sitetpl.Apply(setupCmd.Command, tplCtx)
				enabled := setupCmd.Default
				steps = append(steps, setupStep{
					label:   setupCmd.Label,
					enabled: enabled,
					run: func() error {
						return runSetupStep(site, cwd, setupCmd)
					},
				})
			}
		}
	}

	// Only offer the secure step when the site isn't already secured by lerd init,
	// and never on a .localhost install, where lerd secure can only refuse.
	gcfg, _ := config.LoadGlobal()
	if (site == nil || !site.Secured) && gcfg.DNSManaged() {
		steps = append(steps, setupStep{
			label:   "lerd secure",
			enabled: false,
			run: func() error {
				return runSecure(nil, nil)
			},
		})
	}

	// Orphaned workers — running units with no framework definition.
	// Shown before framework workers so they are stopped first.
	if site != nil {
		known := make(map[string]bool)
		if fw, ok := config.GetFrameworkForDir(site.Framework, cwd); ok {
			for wn := range fw.Workers {
				known[wn] = true
			}
		}
		orphans := lerdSystemd.FindOrphanedWorkers(site.Name, known)
		for _, oName := range orphans {
			on := oName
			steps = append(steps, setupStep{
				label:   on + ":stop (orphaned)",
				enabled: true,
				run: func() error {
					return WorkerStopForSite(site.Name, site.Path, on)
				},
			})
		}
	}

	// Framework workers — driven entirely by the framework definition.
	// Workers with ConflictsWith suppress the conflicted worker from the list
	// (e.g. horizon replaces queue when horizon's check passes).
	if site != nil {
		fwName := site.Framework
		if fwName == "" {
			fwName, _ = config.DetectFrameworkForDir(cwd)
		}
		if fw, ok := config.GetFrameworkForDir(fwName, cwd); ok && fw.Workers != nil {
			suppressed := map[string]bool{}
			for _, wDef := range fw.Workers {
				if wDef.Check != nil && !config.MatchesRule(cwd, *wDef.Check) {
					continue
				}
				for _, c := range wDef.ConflictsWith {
					suppressed[c] = true
				}
			}

			for wName, wDef := range fw.Workers {
				if wDef.Check != nil && !config.MatchesRule(cwd, *wDef.Check) {
					continue
				}
				if suppressed[wName] {
					continue
				}
				wn := wName
				wd := wDef
				ownerSite := site
				steps = append(steps, setupStep{
					label:   wn + ":start",
					enabled: savedWorkers[wn],
					service: requiredServiceFor(cwd, nil, wd),
					run: func() error {
						phpVersion := ownerSite.PHPVersion
						if phpVersion == "" {
							if detected, detErr := phpDet.DetectVersion(cwd); detErr == nil {
								phpVersion = detected
							} else {
								cfg, _ := config.LoadGlobal()
								phpVersion = cfg.PHP.DefaultVersion
							}
						}
						for _, conflict := range wd.ConflictsWith {
							WorkerStopForSite(ownerSite.Name, cwd, conflict) //nolint:errcheck
						}
						return WorkerStartForSite(ownerSite.Name, cwd, phpVersion, wn, wd, true)
					},
				})
			}
		}
	}

	// Stripe listener (not a framework worker, still special-cased).
	if site != nil && siteHasStripeSecret(cwd) {
		ownerSite := site
		steps = append(steps, setupStep{
			label:   "stripe:listen",
			enabled: true,
			run: func() error {
				base := siteURL(cwd)
				if base == "" {
					return fmt.Errorf("could not resolve site URL, run 'lerd link' first")
				}
				return StripeStartForSite(ownerSite.Name, cwd, base)
			},
		})
	}

	if !skipOpen {
		steps = append(steps, setupStep{
			label:   "lerd open",
			enabled: true,
			run: func() error {
				return runOpen(nil, nil)
			},
		})
	}

	return steps
}

// detectBuildScript reads package.json and returns the best build script name.
// Priority: build (vite/default) → production (laravel-mix) → prod → "".
func detectBuildScript(pkgJSONPath string) string {
	data, err := os.ReadFile(pkgJSONPath)
	if err != nil {
		return "build"
	}
	var pkg struct {
		Scripts map[string]string `json:"scripts"`
	}
	if err := json.Unmarshal(data, &pkg); err != nil {
		return "build"
	}
	for _, candidate := range []string{"build", "production", "prod"} {
		if _, ok := pkg.Scripts[candidate]; ok {
			return candidate
		}
	}
	return ""
}

// siteHasStripeSecret reports whether the listener can sign in, resolved the
// way StripeStartForSite reads it, with .env.example's candidate keys probed
// as a scaffold fallback.
func siteHasStripeSecret(cwd string) bool {
	if config.StripeConfigured(cwd) {
		return true
	}
	for _, key := range config.StripeSecretEnvCandidates {
		if envfile.ReadKey(filepath.Join(cwd, ".env.example"), key) != "" {
			return true
		}
	}
	return false
}

// execInContainer runs an arbitrary command string inside the site's PHP-FPM container.
// composerInContainer runs composer inside the project's PHP-FPM container,
// ensuring the correct PHP version is used for dependency resolution.
func composerInContainer(dir string, args ...string) error {
	version, err := phpDet.VersionForDir(dir)
	if err != nil {
		cfg, _ := config.LoadGlobal()
		version = cfg.PHP.DefaultVersion
	}
	composerPhar := composer.PharPath()
	env := append(composer.Env(dir), "COMPOSER_HOME="+composerHomeDir())
	if took, err := execOnHostIfNative(dir, append([]string{"php", composerPhar}, args...), env...); took {
		return err
	}
	container := fpmContainerForDir(dir, version)
	if err := awaitContainerFn(version, container); err != nil {
		return err
	}

	podman.EnsurePathMounted(dir, version)

	home := os.Getenv("HOME")

	cmdArgs := []string{"exec", "-i", "-w", dir, "--env", "HOME=" + home}
	for _, e := range env {
		cmdArgs = append(cmdArgs, "--env", e)
	}
	cmdArgs = append(cmdArgs, debugSiteEnvArgs(dir)...)
	cmdArgs = append(cmdArgs, container, "php", composerPhar)
	cmdArgs = append(cmdArgs, args...)

	cmd := podman.Cmd(cmdArgs...)
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	return cmd.Run()
}

// frameworkInstallStep offers the framework's own installer while the file it
// writes is absent, ticked, since a fresh project is not usable without it.
func frameworkInstallStep(cwd string, fw *config.Framework) (setupStep, bool) {
	inst := fw.Install
	if inst == nil {
		return setupStep{}, false
	}
	if inst.MissingFile == "" {
		feedback.Warn("framework definition declares install %q with no missing_file, so lerd cannot tell whether the project is installed; skipping it", inst.Label)
		return setupStep{}, false
	}
	if !config.MatchesRule(cwd, config.FrameworkRule{MissingFile: inst.MissingFile}) {
		return setupStep{}, false
	}
	return setupStep{
		label:   inst.Label,
		enabled: true,
		// Through lerd's shims, like `lerd run`, so php and composer reach the
		// site's container with the framework's cli_ini applied.
		run: func() error {
			c := newCommandExec(cwd, inst.Command)
			c.Stdin = os.Stdin
			c.Stdout = os.Stdout
			c.Stderr = os.Stderr
			return c.Run()
		},
	}, true
}

// runSetupStep runs a framework setup step in the checkout at cwd, or for a
// per_instance step on an app with instances once per instance, as that instance.
func runSetupStep(site *config.Site, cwd string, sc config.FrameworkSetupCmd) error {
	return site.RunSetupStep(sc, func(instance string) error {
		if instance == "" {
			return setupExecFn(cwd, sc.Command)
		}
		return runSetupStepAs(cwd, sc.Command, instance)
	})
}

// runSetupStepAs runs a setup command as the named instance, in its checkout.
func runSetupStepAs(cwd, command, instance string) error {
	env, err := phpDet.InstanceEnv(cwd, instance, "", strings.Fields(command))
	if err != nil {
		return err
	}
	feedback.Line("as " + feedback.Val(instance))
	return setupExecFn(cwd, command, env...)
}

// setupExecFn is execInContainer; a seam so tests run no container.
var setupExecFn = execInContainer

func execInContainer(dir, command string, env ...string) error {
	// A dev-server site has no PHP container: its steps run on the host, the
	// way its framework commands do.
	if site, err := config.FindSiteByPath(dir); err == nil && site != nil && site.IsHostProxy() {
		c := newCommandExec(dir, command)
		c.Env = append(c.Env, env...)
		c.Stdin, c.Stdout, c.Stderr = os.Stdin, os.Stdout, os.Stderr
		return c.Run()
	}
	version, err := phpDet.VersionForDir(dir)
	if err != nil {
		cfg, _ := config.LoadGlobal()
		version = cfg.PHP.DefaultVersion
	}
	if parts := strings.Fields(command); len(parts) > 0 {
		if took, err := execOnHostIfNative(dir, parts, env...); took {
			return err
		}
	}
	container := fpmContainerForDir(dir, version)
	if err := awaitContainerFn(version, container); err != nil {
		return err
	}
	podman.EnsurePathMounted(dir, version)
	// This execs php in the container directly, bypassing the shim, so the
	// framework's cli_ini has to be folded in here too.
	command = injectPHPIniIntoCommand(command, config.CLIIniArgsForDir(dir))
	parts := strings.Fields(command)
	if len(parts) == 0 {
		return fmt.Errorf("empty setup command")
	}
	cmdArgs := append([]string{"exec", "-i", "-w", dir}, debugSiteEnvArgs(dir)...)
	for _, e := range env {
		cmdArgs = append(cmdArgs, "--env="+e)
	}
	cmdArgs = append(cmdArgs, container)
	cmdArgs = append(cmdArgs, parts...)
	cmd := podman.Cmd(cmdArgs...)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	return cmd.Run()
}

// promptContinue asks the user whether to continue after a step failure.
// Returns true if the user wants to continue.
func promptContinue() bool {
	fmt.Print("  Continue with remaining steps? [y/N]: ")
	scanner := bufio.NewScanner(os.Stdin)
	if scanner.Scan() {
		answer := strings.TrimSpace(strings.ToLower(scanner.Text()))
		return answer == "y" || answer == "yes"
	}
	return false
}
