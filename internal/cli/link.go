package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/geodro/lerd/internal/config"
	"github.com/geodro/lerd/internal/feedback"
	"github.com/geodro/lerd/internal/linker"
	"github.com/geodro/lerd/internal/serviceops"
	"github.com/geodro/lerd/internal/siteops"
	"github.com/spf13/cobra"
	"golang.org/x/term"
)

// linkSkipSetupPrompt suppresses the post-link "Run lerd setup?" suggestion
// when runLink is called from within lerd setup / lerd init (prevents infinite
// recursion and a redundant nag while setup is already running).
var linkSkipSetupPrompt bool

// linkSkipSummary defers runLink's success line and details block to the
// caller. Set by the init/setup flow so the ".env" step prints before the
// "linked" summary rather than after it.
var linkSkipSummary bool

// linkApplied and envApplied track whether the current process has already
// linked the site and applied its .env. When a link flows straight into setup
// (the "Run lerd setup?" prompt), this lets the setup pass skip re-printing the
// same provisioning steps and jump to the step selector.
var (
	linkApplied bool
	envApplied  bool
)

// linkAssumeYes approves a host-proxy dev command without the interactive
// confirmation prompt. Set by `lerd link --yes` and by the UI link flow, where
// the user's explicit action is the consent.
var linkAssumeYes bool

// linkSiteName names the site a link registers without choosing its domain,
// as a project link does for each of its apps.
var linkSiteName string

// presetVersionSuffix returns " (5.7)" for a non-empty version, otherwise "".
func presetVersionSuffix(version string) string {
	if version == "" {
		return ""
	}
	return " (" + version + ")"
}

// NewLinkCmd returns the link command.
func NewLinkCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "link [domain]",
		Short: "Link the current directory as a site",
		Long:  "Register the current directory as a lerd site. The optional argument is the domain name without the TLD (e.g. 'myapp' becomes myapp.test). Defaults to the directory name.",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runLinkOrInit(args)
		},
	}
	cmd.Flags().BoolVar(&linkAssumeYes, "yes", false, "Approve a host-proxy dev command without the confirmation prompt")
	return cmd
}

// runLinkOrInit routes a user-typed `lerd link` into the init wizard when the
// project has no usable .lerd.yaml and we have an interactive terminal, so a
// fresh link guides the user through configuration (the wizard then links and
// offers setup) instead of leaving a bare, unconfigured registration. Every
// other case — a configured .lerd.yaml, a non-interactive shell (park, CI,
// scripts), or an explicit domain argument — falls through to a direct link.
// Internal runLink callers bypass this routing entirely.
func runLinkOrInit(args []string) error {
	cwd, err := os.Getwd()
	if err != nil {
		return err
	}
	if root, err := projectRootAt(cwd); err != nil {
		return err
	} else if root != nil {
		if len(args) > 0 {
			return fmt.Errorf("%s is the root of project %q, whose .lerd.yaml sets its domain; link it without one", cwd, root.Project)
		}
		return runProjectLink(cwd, root)
	}
	if note := monorepoRootNote(cwd, args); note != "" {
		feedback.Note(note)
		return nil
	}
	// IsEmpty (not file existence) so a present-but-empty .lerd.yaml still routes
	// to the wizard, matching what runLink's old empty-project branch did.
	proj, _ := config.LoadProjectConfig(cwd)
	hasConfig := proj != nil && !proj.IsEmpty()
	_, _, isWorktree := findOwningWorktree(cwd)
	if linkShouldRunWizard(hasConfig, isInteractive(), len(args) > 0, isWorktree) {
		// fresh=true: linkShouldRunWizard already gated on !hasConfig (absent or
		// empty .lerd.yaml), so force the wizard. Without it runInit re-decides on
		// file existence and a present-but-empty file would skip the wizard into a
		// bare link, contradicting the IsEmpty routing above.
		return runInit(true)
	}
	return runLink(args)
}

// linkShouldRunWizard reports whether a user-invoked `lerd link` should run the
// init wizard rather than a bare link. Only true for a fresh, interactive,
// argument-free link on a real site directory: a missing .lerd.yaml means
// nothing is committed yet, the terminal can host the wizard, no explicit
// domain was requested, and the directory isn't a worktree (which inherits its
// parent's registration). Any false input keeps the fast, scriptable link.
func linkShouldRunWizard(hasConfig, interactive, hasDomainArg, isWorktree bool) bool {
	return !hasConfig && interactive && !hasDomainArg && !isWorktree
}

func runLink(args []string) error {
	cwd, err := os.Getwd()
	if err != nil {
		return err
	}

	start := time.Now()
	// A standalone link opens the feedback block with a blank line for breathing
	// room; when embedded in init/setup the caller already printed one.
	if !linkSkipSetupPrompt {
		feedback.Begin()
	}

	cfg, err := config.LoadGlobal()
	if err != nil {
		return err
	}

	// Load .lerd.yaml early so its values can influence the link.
	proj, _ := config.LoadProjectConfig(cwd)

	// Restore embedded custom framework definition before the framework is
	// resolved. The embedded def in .lerd.yaml is the project's known-good
	// configuration. Compare against whichever definition is currently active
	// (user-defined or store-installed).
	if proj != nil && proj.Framework != "" && proj.FrameworkDef != nil {
		proj.FrameworkDef.Name = proj.Framework
		// The embedded def is untrusted; sanitise the copy we'd install so a
		// .lerd.yaml can't seed host-executing doctor checks, and so the conflict
		// prompt compares like-for-like with what is (or would be) in the store.
		safe := config.SanitizeProjectFrameworkDef(proj.FrameworkDef)
		existing, exists := config.GetFrameworkForDir(proj.Framework, cwd)
		if !exists {
			// No definition anywhere — save the embedded one to the store dir.
			_ = config.SaveStoreFramework(safe)
		} else {
			action, err := confirmReplace("framework", proj.Framework, existing, safe)
			if err != nil {
				return err
			}
			switch action {
			case replaceFromProject:
				// User chose the .lerd.yaml version — save to store dir.
				_ = config.SaveStoreFramework(safe)
			case replaceFromDisk:
				// User chose the local/store version — update .lerd.yaml.
				_ = config.SetProjectFrameworkDef(cwd, existing)
			}
		}
	}

	writeNodeVersionFile(cwd, proj)

	requested := ""
	if len(args) > 0 {
		requested = args[0]
	}
	policy := linkPolicy(requested)
	policy.SiteName = linkSiteName
	// A project's app keeps the name the project gave it when linked from its
	// own directory, as any site keeps its registration on a re-link.
	if existing, err := config.FindSiteByPath(cwd); err == nil && policy.SiteName == "" && existing.Project != "" {
		policy.SiteName = existing.Name
	}
	plan, err := linker.Resolve(cwd, cfg, policy)
	if err != nil {
		return err
	}
	if plan.Skip == linker.SkipWorktree {
		linker.ExcludeLocalOverride(cwd)
		fmt.Printf("This directory is the %q worktree of site %q.\n", plan.WorktreeBranch, plan.WorktreeParent.Name)
		fmt.Printf("Worktrees inherit the parent's registration; not linking %s as a separate site.\n", cwd)
		fmt.Printf("Manage it from the parent (%s) or via `lerd worktree`.\n", plan.WorktreeParent.Path)
		return nil
	}

	servesPHP := plan.Mode != linker.ModeCustomContainer && plan.Mode != linker.ModeHostProxy
	if servesPHP {
		fwStep := feedback.Start("detecting framework")
		if plan.Site.Framework != "" {
			fwStep.OK(plan.FrameworkLabel)
		} else {
			fwStep.Info(plan.FrameworkLabel)
		}

		// Fold in the framework's required services before the runtime is applied,
		// so a custom-FPM or FrankenPHP site gets them too, not only the standard
		// PHP-FPM path.
		if fw, ok := config.GetFrameworkForDir(plan.Site.Framework, cwd); ok {
			proj = ensureRequiredServices(cwd, proj, fw, presetResolvable)
			plan.Project = proj
		}
	}

	res, err := linker.Apply(plan, policy, linkDeps(), cliReporter{})
	if err != nil {
		return err
	}
	site := res.Site
	// Starting the dev server may have moved it to another port.
	if s, err := config.FindSite(site.Name); err == nil && site.IsHostProxy() {
		site = *s
	}
	printLinkSummary(site, start, res.WroteIDEDataSource)
	warnWindowsDrive(cwd)

	if plan.Mode != linker.ModeFPM {
		return linkApplyProject(cwd, site, proj)
	}

	// Warn before the setup prompt below: an ext-* requirement the image cannot
	// satisfy fails composer install, which is the first thing setup runs.
	warnMissingExtensions(cwd, site.Name, site.PHPVersion, cfg)

	// A monorepo's root has nothing to set up; its next step is the project the
	// summary just pointed to.
	if hint, suggest := linkNextStep(linkSkipSetupPrompt || len(monorepoApps(site)) > 0); suggest {
		if isInteractive() {
			if feedback.Confirm("Run lerd setup?", true) {
				if err := runSetup(false, false); err != nil {
					feedback.Warn("setup: %v", err)
				}
			}
		} else {
			fmt.Println(hint)
		}
	}

	return linkApplyProject(cwd, site, proj)
}

// printLinkSummary prints the green success line and an aligned details block,
// deriving every field from the registered site so callers don't repeat them.
// writeNodeVersionFile writes .node-version from the project config when the
// file is missing. A pin only .lerd.local.yaml sets stays out of it: the file
// lands in the working tree, and detection reads the local pin anyway.
func writeNodeVersionFile(dir string, proj *config.ProjectConfig) {
	if proj == nil || proj.NodeVersion == "" {
		return
	}
	if local, _ := config.LocalOverrideOwns(dir, "node_version"); local {
		return
	}
	path := filepath.Join(dir, ".node-version")
	if _, err := os.Stat(path); os.IsNotExist(err) {
		_ = os.WriteFile(path, []byte(proj.NodeVersion+"\n"), 0644)
	}
}

// servingLabel says when nginx talks HTTPS to the app, so an ssl set by
// mistake shows up at link time rather than as a 502.
func servingLabel(kind string, port int, ssl bool) string {
	label := fmt.Sprintf("%s · port %d", kind, port)
	if ssl {
		label += " (app serves HTTPS)"
	}
	return label
}

func printLinkSummary(site config.Site, start time.Time, wroteDataSource bool) {
	// Reached on every successful link path, so this is where we record that the
	// site is linked for this process (even when the summary itself is deferred).
	linkApplied = true
	if linkSkipSummary {
		return
	}
	feedback.Success("linked", time.Since(start))

	sum := feedback.NewSummary().Row("Site", feedback.Val(config.SiteURL(site.PrimaryDomain(), site.Secured)))
	instances, instErr := site.Instances()
	for _, inst := range instances {
		sum.Row("Instance", inst.Name+" · "+feedback.Val(config.SiteURL(inst.PrimaryDomain(), site.Secured)))
	}
	switch {
	case site.HostPort > 0:
		sum.Row("Serving", servingLabel("host proxy", site.HostPort, site.HostSSL))
	case site.ContainerPort > 0:
		sum.Row("Serving", servingLabel("custom container", site.ContainerPort, site.ContainerSSL))
	case site.PHPVersion != "":
		sum.Row("PHP", feedback.Val(site.PHPVersion)+" · "+linkRuntimeLabel(site))
	}
	if site.NodeVersion != "" {
		sum.Row("Node", feedback.Val(site.NodeVersion))
	}
	if site.Framework != "" {
		sum.Row("Framework", site.Framework)
	}
	readEnv := summaryEnvReader(site)
	if db := strings.TrimSpace(readEnv("DB_CONNECTION")); db != "" {
		if cache := strings.TrimSpace(readEnv("CACHE_STORE")); cache != "" {
			db += " · cache " + cache
		}
		sum.Row("DB", db)
	}
	if wroteDataSource {
		sum.Row("IDE", "database connection written to .idea")
	}
	sum.Print()
	if instErr != nil {
		feedback.Warn("%v, so its instances are not served", instErr)
	}
	if apps := monorepoApps(site); len(apps) > 0 {
		feedback.Note(monorepoNote(apps))
	}
}

// monorepoRootNote stops a plain lerd link at a monorepo's root, which has
// nothing to serve, naming its apps instead; "" lets the link go ahead. A name,
// or a root already linked, still links the root itself.
func monorepoRootNote(cwd string, args []string) string {
	if len(args) > 0 {
		return ""
	}
	if _, err := config.FindSiteByPath(cwd); err == nil {
		return ""
	}
	q, err := ProjectQuestionsFor(cwd)
	if err != nil || len(q.MonorepoApps) == 0 {
		return ""
	}
	return "Nothing linked here. " + monorepoNote(q.MonorepoApps)
}

// monorepoNote tells a root's link where its apps are and how to link them as
// a project, worded for one app or several.
func monorepoNote(apps []string) string {
	if len(apps) == 1 {
		return "This folder holds an app, in " + apps[0] + ": link it there as the main app, then add others with lerd project add <app> <path>"
	}
	list := strings.Join(apps[:len(apps)-1], ", ") + " and " + apps[len(apps)-1]
	return "This folder holds apps, in " + list + ": link the main one there, then add the others to its project with lerd project add <app> <path>"
}

// monorepoApps lists the directories, up to two levels down, of a site with no
// framework and no index to serve that hold an app lerd knows: a monorepo's root.
func monorepoApps(site config.Site) []string {
	if site.Framework != "" || site.Project != "" || site.HostPort > 0 || site.ContainerPort > 0 {
		return nil
	}
	pub := filepath.Join(site.Path, config.PublicDirFor(site))
	for _, index := range []string{"index.php", "index.html"} {
		if _, err := os.Stat(filepath.Join(pub, index)); err == nil {
			return nil
		}
	}
	var apps []string
	var walk func(rel string, depth int)
	walk = func(rel string, depth int) {
		entries, _ := os.ReadDir(filepath.Join(site.Path, rel))
		for _, e := range entries {
			name := e.Name()
			if !e.IsDir() || strings.HasPrefix(name, ".") || name == "vendor" || name == "node_modules" {
				continue
			}
			sub := filepath.Join(rel, name)
			if _, ok := config.DetectFramework(filepath.Join(site.Path, sub)); ok {
				apps = append(apps, sub)
			} else if depth < 2 {
				walk(sub, depth+1)
			}
		}
	}
	walk("", 1)
	return apps
}

// summaryEnvReader reads the site's live env file, resolved through the
// framework's env config so a project in a non-dotenv format is parsed in its
// own. Deliberately not the .env.before_lerd backup the first link has just
// written, which made the summary report the database lerd had replaced rather
// than the one it configured (#1144).
func summaryEnvReader(site config.Site) func(key string) string {
	envPath := filepath.Join(site.Path, ".env")
	format := "dotenv"
	if fw, ok := config.GetFrameworkForDir(site.Framework, site.Path); ok {
		file, f := fw.Env.Resolve(site.Path)
		envPath = filepath.Join(site.Path, file)
		format = f
	}
	return makeEnvReader(envExampleFallback(envPath), format)
}

// linkRuntimeLabel names the serving runtime for the link summary's PHP row.
func linkRuntimeLabel(site config.Site) string {
	switch {
	case site.IsFrankenPHP():
		return "FrankenPHP"
	case site.IsCustomFPM():
		return "custom FPM"
	default:
		return "FPM"
	}
}

// ensureRequiredServices folds the framework's required service presets into the
// project's service list, so linkApplyServices installs and starts them like any
// other declared service and a teammate cloning the repo gets them too. A name
// the service store does not know is reported and skipped rather than written
// into the project's committed config. resolvePreset is a seam for tests; the
// real one fetches a store-only preset, since a required service is precisely
// the one that is not installed yet.
func ensureRequiredServices(cwd string, proj *config.ProjectConfig, fw *config.Framework, resolvePreset func(string) bool) *config.ProjectConfig {
	if fw == nil || len(fw.Requires) == 0 {
		return proj
	}
	if proj == nil {
		proj = &config.ProjectConfig{}
	}
	have := make(map[string]bool, len(proj.Services))
	for _, s := range proj.Services {
		have[s.Name] = true
	}
	var added []config.ProjectService
	for _, name := range fw.Requires {
		if have[name] {
			continue
		}
		if !resolvePreset(name) {
			feedback.Warn("%s requires the %q service, which the service store does not have", frameworkLabelOf(fw), name)
			continue
		}
		svc := config.ProjectService{Name: name}
		if !config.IsDefaultPreset(name) {
			svc.Preset = name
		}
		proj.Services = append(proj.Services, svc)
		have[name] = true
		added = append(added, svc)
	}
	// Append through a fresh read-modify-write: proj was loaded before this
	// command wrote the domains and the framework version, so saving it whole
	// would roll both back.
	if err := config.AddProjectServices(cwd, added); err != nil {
		feedback.Warn("could not save .lerd.yaml: %v", err)
	}
	return proj
}

// presetResolvable reports whether a preset name can be served, fetching a
// store-only preset into the local cache on the way. PresetExists alone would
// reject any preset not already installed, which is the whole point of requires.
func presetResolvable(name string) bool {
	if config.PresetExists(name) {
		return true
	}
	_, err := config.EnsurePreset(name)
	return err == nil
}

// frameworkLabelOf prefers the display label, falling back to the slug.
func frameworkLabelOf(fw *config.Framework) string {
	if fw.Label != "" {
		return fw.Label
	}
	return fw.Name
}

// linkApplyServices installs and starts services declared in .lerd.yaml, then
// ensures the per-site state each one owns for this site (its database, its
// bucket). Shared by both the standard PHP link path and the custom container path.
// approveInlineService surfaces a brand-new inline service defined in a
// project's .lerd.yaml and confirms it before lerd installs and runs it as a
// container, since the image and command come from the (possibly cloned) repo.
// A scripted or UI link (--yes) and a non-interactive run proceed; an
// interactive run prompts.
func approveInlineService(svc *config.CustomService) bool {
	if linkAssumeYes || !isInteractive() {
		return true
	}
	fmt.Printf("\nThis project defines a service lerd will run as a container:\n")
	fmt.Printf("  name:  %s\n", svc.Name)
	fmt.Printf("  image: %s\n", svc.Image)
	if svc.Exec != "" {
		fmt.Printf("  exec:  %s\n", svc.Exec)
	}
	if len(svc.Ports) > 0 {
		fmt.Printf("  ports: %s\n", strings.Join(svc.Ports, ", "))
	}
	return promptConfirm("Install and start it?")
}

// linkEnsureSiteState is the seam the link tests swap for the real per-site
// provisioning, which needs a running service behind it.
var linkEnsureSiteState = serviceops.EnsureSiteState

// linkShouldRestoreHTTPS reports whether a link has to put the site back on
// HTTPS. The project file records how the site is served, so a link that
// ignores it re-registers a secured project as plain HTTP, which is what an
// uninstall followed by a fresh install did to every site on the machine.
// External DNS has no certificate to issue, so there the record is left alone.
func linkShouldRestoreHTTPS(projSecured, siteSecured, dnsManaged bool) bool {
	return projSecured && !siteSecured && dnsManaged
}

// linkApplyProject applies what the project's .lerd.yaml declares about itself
// once the site is registered: how it is served, then the services it needs.
func linkApplyProject(cwd string, site config.Site, proj *config.ProjectConfig) error {
	if proj != nil {
		gcfg, _ := config.LoadGlobal()
		if linkShouldRestoreHTTPS(proj.Secured, site.Secured, gcfg != nil && gcfg.DNSManaged()) {
			if err := siteops.SetSecured(&site, true); err != nil {
				feedback.Warn("restoring HTTPS for %s: %v", site.Name, err)
			}
		}
	}
	return linkApplyServices(cwd, site, proj)
}

// namedPresetEntry takes the preset and version from the name of a service this
// machine does not have, when that preset produces exactly that name. A bare name
// may be somebody's own service or external server, so anything else is left be.
func namedPresetEntry(svc config.ProjectService) config.ProjectService {
	named := svc.FromName()
	if named == svc || config.CustomServiceExists(svc.Name) {
		return svc
	}
	p, err := ensurePreset(named.Preset)
	if err != nil {
		return svc
	}
	if resolved, err := p.Resolve(named.PresetVersion); err != nil || resolved.Name != svc.Name {
		return svc
	}
	return named
}

// linkInstallPreset is a seam so tests install nothing.
var linkInstallPreset = InstallPresetByName

func linkApplyServices(cwd string, site config.Site, proj *config.ProjectConfig) error {
	if proj == nil {
		return nil
	}
	for _, svc := range proj.Services {
		// SQLite is a per-project file, not a container: env setup writes its vars
		// and creates the db file. There is nothing to install or start here.
		if svc.Name == "sqlite" {
			continue
		}
		if config.ServiceIsRemoved(svc.Name) {
			fmt.Printf("  Skipped service %s (removed; install it again to use it)\n", svc.Name)
			continue
		}
		// A bare entry whose name is a bundled tool preset (e.g. phpmyadmin from a
		// detected docker-compose, or an older .lerd.yaml written before this was
		// normalised) has no Preset/Custom set; resolve it to its preset so it
		// installs instead of failing as a missing custom service.
		if svc.Preset == "" && svc.Custom == nil && config.PresetExists(svc.Name) && !config.IsDefaultPreset(svc.Name) {
			svc.Preset = svc.Name
		}
		svc = namedPresetEntry(svc)
		if svc.Preset != "" {
			if _, err := config.LoadCustomService(svc.Name); err != nil {
				fmt.Printf("  Installing preset %s%s\n", svc.Preset, presetVersionSuffix(svc.PresetVersion))
				if _, err := linkInstallPreset(svc.Preset, svc.PresetVersion); err != nil {
					feedback.Warn("installing preset %s: %v", svc.Preset, err)
					continue
				}
			}
		} else if svc.Custom != nil {
			svc.Custom.Name = svc.Name
			existing, loadErr := config.LoadCustomService(svc.Name)
			shouldSave := true
			if loadErr != nil {
				// Brand-new inline service from the project's .lerd.yaml: its
				// image and command come from the (possibly cloned) repo, so
				// show what it will run and confirm before installing it.
				if !approveInlineService(svc.Custom) {
					fmt.Printf("  Skipped service %s\n", svc.Name)
					continue
				}
			}
			if loadErr == nil {
				action, err := confirmReplace("service", svc.Name, existing, svc.Custom)
				if err != nil {
					return err
				}
				switch action {
				case replaceFromProject:
					shouldSave = true
				case replaceFromDisk:
					svc.Custom = existing
					shouldSave = false
					if p, _ := config.LoadProjectConfig(cwd); p != nil {
						for i, s := range p.Services {
							if s.Name == svc.Name {
								p.Services[i].Custom = existing
								_ = config.SaveProjectConfig(cwd, p)
								break
							}
						}
					}
				default:
					shouldSave = false
				}
			}
			if shouldSave {
				if err := config.SaveCustomService(svc.Custom); err != nil {
					feedback.Warn("registering service %s: %v", svc.Name, err)
					continue
				}
			}
		}
		if err := ensureServiceRunning(svc.Name); err != nil {
			feedback.Warn("service %s: %v", svc.Name, err)
			continue
		}
		// The site is being wired to this service now, so its database or bucket
		// has to exist before the app first reaches for it. EnsureSiteState looks
		// the entity up before creating it, so a relink costs a lookup.
		detail, err := linkEnsureSiteState(svc.Name, site)
		if err != nil {
			feedback.Warn("service %s: %v", svc.Name, err)
		} else if detail != "" {
			fmt.Printf("  %s\n", detail)
		}
	}
	return nil
}

// startWorkersForSite starts the named workers for a site.
// Workers with a Check rule that doesn't pass are skipped. Workers that conflict
// with another requested worker are resolved via ConflictsWith (e.g. horizon replaces queue).
func startWorkersForSite(site *config.Site, workers []string, phpVersion string) {
	// Stripe is not a framework worker, so the framework loop below skips it.
	// Start its listener directly when it was among the workers being restored
	// (e.g. recreated after a runtime switch), before the no-framework early
	// return so it survives even on a site lerd has no framework definition for.
	for _, w := range workers {
		if w == "stripe" {
			baseURL := config.SiteURL(site.PrimaryDomain(), site.Secured)
			if err := StripeStartForSite(site.Name, site.Path, baseURL); err != nil {
				feedback.Warn("starting stripe listener: %v", err)
			}
			break
		}
	}

	fw, hasFw := config.GetFrameworkForDir(site.Framework, site.Path)
	if !hasFw || fw.Workers == nil {
		return
	}

	// Build a set of requested workers, applying conflict resolution.
	// If a worker with ConflictsWith is requested AND its conflicts are also
	// requested, the conflicting workers are removed (e.g. horizon removes queue).
	requested := make(map[string]bool, len(workers))
	for _, w := range workers {
		requested[w] = true
	}

	// Check if any worker with conflicts should replace others.
	for _, w := range workers {
		wDef, ok := fw.Workers[w]
		if !ok {
			continue
		}
		// Skip workers whose check doesn't pass. A host worker (vite et al) the
		// user opted into but whose deps aren't installed would otherwise drop
		// silently, reading as "the worker just isn't running"; surface the
		// reason and remedy instead.
		if !workerRulesHoldOnSite(site, w, wDef) {
			delete(requested, w)
			if msg := hostWorkerNotReadyMsg(w, site.Path, wDef); msg != "" {
				feedback.Warn("%s", msg)
			}
			continue
		}
		for _, conflict := range wDef.ConflictsWith {
			if !runsOnInstances(site, conflict, fw.Workers[conflict]) {
				delete(requested, conflict)
			}
		}
	}

	for _, w := range workers {
		if !requested[w] {
			continue
		}
		worker, ok := fw.Workers[w]
		if !ok {
			continue
		}
		// Stop conflicting workers before starting, except one an instance runs,
		// whose own rules settle the conflict for its copy.
		for _, conflict := range worker.ConflictsWith {
			if !runsOnInstances(site, conflict, fw.Workers[conflict]) {
				WorkerStopForSite(site.Name, site.Path, conflict) //nolint:errcheck
			}
		}
		if err := WorkerStartForSite(site.Name, site.Path, phpVersion, w, worker, true); err != nil {
			feedback.Warn("starting worker %s: %v", w, err)
		}
	}
}

// workerRulesHoldOnSite reports whether a worker's check holds on the site: in
// .env, or on an app with instances, in the values of any instance that runs it.
func workerRulesHoldOnSite(site *config.Site, name string, w config.FrameworkWorker) bool {
	if insts, ok := site.InstancesRunningWorker(name, w); ok {
		return len(insts) > 0
	}
	return w.Check == nil || config.MatchesRule(site.Path, *w.Check)
}

// runsOnInstances reports whether some instance of the site runs the worker.
func runsOnInstances(site *config.Site, name string, w config.FrameworkWorker) bool {
	insts, _ := site.InstancesRunningWorker(name, w)
	return len(insts) > 0
}

// isInteractive returns true if stdin is a terminal.
func isInteractive() bool {
	return term.IsTerminal(int(os.Stdin.Fd()))
}

// linkNextStep returns the guidance shown after a standalone lerd link, and
// whether to show it at all. It always points at lerd setup: setup takes a
// freshly linked project the rest of the way (deps, migrations, workers, HTTPS)
// and runs the init wizard itself when there is no .lerd.yaml, so suggesting
// init separately is redundant friction. Returns suggest=false when link runs
// inside setup/init (skipPrompt), so the guidance never nags mid-setup.
func linkNextStep(skipPrompt bool) (hint string, suggest bool) {
	if skipPrompt {
		return "", false
	}
	return "\nRun 'lerd setup' to install dependencies, run migrations, and start workers.", true
}

// resolveFramework returns the framework name for the project at dir, falling
// back to the interactive store picker for a terminal command.
func resolveFramework(dir string) (string, bool) {
	return linker.ResolveFramework(dir, true)
}

// findOwningWorktree returns the parent site if cwd is one of its worktree
// checkouts. Used to short-circuit runLink so worktrees don't get registered
// as standalone sites.
func findOwningWorktree(cwd string) (*config.Site, string, bool) {
	return linker.OwningWorktree(cwd)
}
