package cli

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"sync"

	"github.com/geodro/lerd/internal/config"
	"github.com/geodro/lerd/internal/envfile"
	"github.com/geodro/lerd/internal/feedback"
	"github.com/geodro/lerd/internal/grouping"
	"github.com/geodro/lerd/internal/linker"
)

// projectRootAt returns the project dir's .lerd.yaml declares, or nil when it
// declares none, refusing one lerd cannot link.
func projectRootAt(dir string) (*config.ProjectRoot, error) {
	root, err := config.LoadProjectRoot(dir)
	if err != nil || root == nil {
		return nil, err
	}
	if err := root.Validate(dir); err != nil {
		return nil, fmt.Errorf("%s/.lerd.yaml: %w", dir, err)
	}
	return root, nil
}

// projectRootAtCwd is projectRootAt for a command run with no site named, at
// the current directory; naming a site always acts on that site alone.
func projectRootAtCwd(args []string) (string, *config.ProjectRoot, error) {
	if len(args) > 0 {
		return "", nil, nil
	}
	cwd, err := os.Getwd()
	if err != nil {
		return "", nil, err
	}
	root, err := projectRootAt(cwd)
	return cwd, root, err
}

// projectSites lists the registered sites that belong to project, its group's
// secondaries ahead of the main, the order an unlink takes them in.
func projectSites(project string) []config.Site {
	reg, err := config.LoadSites()
	if err != nil {
		return nil
	}
	var out []config.Site
	for _, s := range reg.Sites {
		if s.Project == project {
			out = append(out, s)
		}
	}
	slices.SortStableFunc(out, func(a, b config.Site) int {
		switch {
		case a.IsGroupMain() == b.IsGroupMain():
			return 0
		case a.IsGroupMain():
			return 1
		}
		return -1
	})
	return out
}

// writeAppDomain makes domain the app's primary in its .lerd.yaml, dropping the
// old primary as grouping a site does, so a later link serves it there.
func writeAppDomain(dir, domain, tld string) error {
	cfg, err := config.LoadProjectConfig(dir)
	if err != nil {
		return err
	}
	key := config.ProjectDomainKey(domain, tld)
	if len(cfg.Domains) > 0 && config.ProjectDomainKey(cfg.Domains[0], tld) == key {
		return nil
	}
	domains := []string{key}
	for i, d := range cfg.Domains {
		if i > 0 && config.ProjectDomainKey(d, tld) != key {
			domains = append(domains, d)
		}
	}
	cfg.Domains = domains
	return config.SaveProjectConfig(dir, cfg)
}

// runProjectLink links every app of the project at dir and groups them: the
// entry app answers the project's domain and each other app sits under it on
// its own name, as `lerd group add` would put it.
func runProjectLink(dir string, root *config.ProjectRoot) error {
	return applyProject(dir, root, linkProjectApp)
}

// errProjectAppWaits marks an app the watcher leaves for lerd link at the root;
// errProjectAppLeft one the user unlinked, which the watcher leaves unlinked.
var (
	errProjectAppWaits = errors.New("needs lerd link at the project's root")
	errProjectAppLeft  = errors.New("was unlinked")
)

// applyProject links the project's apps with link, refusing up front what
// would land an app on another site's name or domain.
func applyProject(dir string, root *config.ProjectRoot, link func(root *config.ProjectRoot, appDir, app, domain, tld string) error) error {
	cfg, err := config.LoadGlobal()
	if err != nil {
		return err
	}
	tld := cfg.DNS.TLD
	if err := checkProject(dir, root, tld); err != nil {
		return err
	}
	if err := releaseStrayRootSite(dir, root); err != nil {
		return err
	}
	domains := projectAppDomains(root, tld)
	var linked []string
	for _, app := range root.AppNames() {
		appDir := root.AppDir(dir, app)
		name := root.AppSiteName(appDir, app)
		err := link(root, appDir, app, domains[app], tld)
		if errors.Is(err, errProjectAppLeft) && app != root.Entry() {
			continue
		}
		if errors.Is(err, errProjectAppWaits) && app != root.Entry() {
			feedback.Warn("app %s of project %s %v", app, root.Project, err)
			continue
		}
		if err != nil {
			return fmt.Errorf("linking app %s: %w", app, err)
		}
		if err := claimProjectApp(root, app, appDir, name, domains[app]); err != nil {
			return err
		}
		if err := recordTakenSites(dir, root, map[string]string{app: name}); err != nil {
			return err
		}
		linked = append(linked, app)
	}
	if err := groupProjectApps(dir, root, linked); err != nil {
		return err
	}
	main, err := config.FindSiteByPath(root.AppDir(dir, root.Entry()))
	if err != nil {
		return err
	}
	RefreshProjectValues(main)
	return nil
}

// checkProject refuses up front what would land an app of root on another
// site's name or domain, or move its entry while its apps are linked. An app
// already linked on its own is taken over under its name, as group add does.
func checkProject(dir string, root *config.ProjectRoot, tld string) error {
	return checkProjectLayout(dir, root, tld, false)
}

// checkProjectLayout is checkProject; moving checks the layout a new entry
// gives the linked apps, whose current names and domains it lets them trade.
func checkProjectLayout(dir string, root *config.ProjectRoot, tld string, moving bool) error {
	stray, err := strayRootSite(dir, root)
	if err != nil {
		return err
	}
	// The root's own plain site gives its name and domain up to the link.
	own := func(s *config.Site) bool {
		return stray != nil && s.Name == stray.Name ||
			moving && s.Project == root.Project && (config.SamePath(dir, s.Path) || config.InsideDir(dir, s.Path))
	}
	entry := root.AppSiteName(root.AppDir(dir, root.Entry()), root.Entry())
	for _, s := range projectSites(root.Project) {
		if s.IsGroupMain() && s.Name != entry && !moving {
			return fmt.Errorf("the entry app of project %q moved off %s; run lerd unlink here, then lerd link", root.Project, s.Name)
		}
	}
	domains := projectAppDomains(root, tld)
	for _, app := range root.AppNames() {
		appDir := root.AppDir(dir, app)
		if s, err := config.FindSite(root.AppSiteName(appDir, app)); err == nil && !config.SamePath(s.Path, appDir) && !own(s) {
			return fmt.Errorf("app %s takes the name %s, which site %s at %s already has; unlink it first", app, s.Name, s.Name, s.Path)
		}
		if s, err := config.FindSiteByPath(appDir); err == nil && s.Project != root.Project {
			if s.Project != "" {
				return fmt.Errorf("app %s is site %s of project %q; take it out of that project first", app, s.Name, s.Project)
			}
			if s.Group != "" {
				return fmt.Errorf("app %s is site %s, which is in a site group; take it out with lerd group remove or dissolve first", app, s.Name)
			}
		}
		if s, _ := config.IsDomainUsed(domains[app]); s != nil && !config.SamePath(s.Path, appDir) && !own(s) {
			return fmt.Errorf("app %s takes the domain %s, which site %s at %s already serves; unlink it first", app, domains[app], s.Name, s.Path)
		}
	}
	// Checked here too, as grouping refuses it only once every app is linked.
	entrySite := config.Site{Name: entry, Domains: []string{domains[root.Entry()]}, Path: root.AppDir(dir, root.Entry())}
	for _, app := range root.AppNames()[1:] {
		if slices.Contains(entrySite.DeclaredInstanceDomains(), domains[app]) {
			return fmt.Errorf("app %s takes the domain %s, which an instance of the entry app %s serves; rename one", app, domains[app], root.Entry())
		}
	}
	return nil
}

// recordTakenSites writes into the root's apps: the name of each site the
// project took over, so a link after lerd unlink registers it under it again.
func recordTakenSites(dir string, root *config.ProjectRoot, names map[string]string) error {
	apps, err := config.CommittedProjectApps(dir)
	if err != nil {
		return err
	}
	changed := false
	for app, name := range names {
		committed, listed := apps[app]
		if !listed || name == root.SiteName(app) || committed.Site == name || config.LocalProjectApp(dir, app) {
			continue
		}
		committed.Site = name
		apps[app] = committed
		changed = true
	}
	if !changed {
		return nil
	}
	return config.SaveProjectApps(dir, apps)
}

// strayRootSite is the plain site registered at a root that is no app of its
// project, such as one linked before the root file was written, or nil. One in
// a group or another project is refused, as an app in one is.
func strayRootSite(dir string, root *config.ProjectRoot) (*config.Site, error) {
	if root.RootIsEntry() {
		return nil, nil
	}
	s, err := config.FindSiteByPath(dir)
	if err != nil {
		return nil, nil
	}
	if s.Project != "" || s.Group != "" {
		return nil, fmt.Errorf("the root of project %q is site %s, which is in a project or site group; take it out first", root.Project, s.Name)
	}
	return s, nil
}

// releaseStrayRootSite unlinks the root's plain site, as a root that is no app
// is never served, so the link takes over the address it held.
func releaseStrayRootSite(dir string, root *config.ProjectRoot) error {
	s, err := strayRootSite(dir, root)
	if err != nil || s == nil {
		return err
	}
	feedback.Line(fmt.Sprintf("the root of project %s was linked as site %s; unlinking it, as its apps serve it now", root.Project, s.Name))
	if !s.Ignored {
		if err := unlinkProjectAppFn(s.Name); err != nil {
			return fmt.Errorf("unlinking the root's site %s: %w", s.Name, err)
		}
	}
	// A parked root's unlink keeps an ignored entry, which would still hold the domain.
	if _, err := config.FindSite(s.Name); err == nil {
		return config.RemoveSite(s.Name)
	}
	return nil
}

// projectAppDomains is the domain each app takes within the project.
func projectAppDomains(root *config.ProjectRoot, tld string) map[string]string {
	projectDomain := root.PrimaryDomain(tld)
	out := map[string]string{}
	for _, app := range root.AppNames() {
		out[app] = projectDomain
		if app != root.Entry() {
			out[app] = grouping.ComputeSecondaryDomain(projectDomain, app)
		}
	}
	return out
}

// claimProjectApp checks the link registered the app under name, the name it
// had in the project before the link, and the entry on the project's domain,
// then records its project.
func claimProjectApp(root *config.ProjectRoot, app, appDir, name, domain string) error {
	s, err := config.FindSiteByPath(appDir)
	if err != nil {
		return fmt.Errorf("app %s is not registered after its link: %w", app, err)
	}
	if s.Name != name {
		return fmt.Errorf("app %s was registered as %s, not %s", app, s.Name, name)
	}
	if app == root.Entry() && s.PrimaryDomain() != domain {
		owner := "another site"
		if o, _ := config.IsDomainUsed(domain); o != nil {
			owner = "site " + o.Name
		}
		return fmt.Errorf("entry app %s was linked on %s, since %s holds %s", app, s.PrimaryDomain(), owner, domain)
	}
	if s.Project == root.Project {
		return nil
	}
	s.Project = root.Project
	return config.AddSite(*s)
}

// linkProjectApp links one app the way lerd link in its directory would, under
// the project's name for it and on its domain within the project.
func linkProjectApp(root *config.ProjectRoot, appDir, app, domain, tld string) error {
	if err := writeAppDomain(appDir, domain, tld); err != nil {
		return fmt.Errorf("writing its domain: %w", err)
	}
	prevDir, err := os.Getwd()
	if err != nil {
		return err
	}
	if err := os.Chdir(appDir); err != nil {
		return err
	}
	defer os.Chdir(prevDir) //nolint:errcheck
	prevName := linkSiteName
	linkSiteName = root.AppSiteName(appDir, app)
	defer func() { linkSiteName = prevName }()
	fmt.Printf("App %s (%s)\n", app, appDir)
	return runLink(nil)
}

// registerProjectAppFn is registerProjectApp; a seam so tests link nothing.
var registerProjectAppFn = registerProjectApp

// registerProjectApp links an app unattended, as lerd park registers a
// directory: an app already registered stays as it is, and one that needs a
// dev server or a container waits for lerd link at the root.
func registerProjectApp(root *config.ProjectRoot, appDir, app, domain, tld string) error {
	if _, err := config.FindSiteByPath(appDir); err == nil {
		return nil
	}
	cfg, err := config.LoadGlobal()
	if err != nil {
		return err
	}
	policy := linker.WatcherPolicy()
	policy.SiteName = root.AppSiteName(appDir, app)
	// An app that waits keeps its committed .lerd.yaml as it is.
	if plan, err := linker.Resolve(appDir, cfg, policy); err != nil {
		return err
	} else if !plan.Registered() || plan.Mode != linker.ModeFPM {
		return errProjectAppWaits
	}
	if err := writeAppDomain(appDir, domain, tld); err != nil {
		return fmt.Errorf("writing its domain: %w", err)
	}
	plan, err := linker.Resolve(appDir, cfg, policy)
	if err != nil {
		return err
	}
	_, err = applyProjectAppFn(plan, policy, parkDeps(), linker.NopReporter{})
	return err
}

// applyProjectAppFn is linker.Apply; a seam so tests register no containers.
var applyProjectAppFn = linker.Apply

// Seams for grouping, which rewrites vhosts and reloads nginx.
var (
	assignSecondaryFn, unassignSecondaryFn = grouping.AssignSecondary, grouping.UnassignSecondary
	setSecondaryLabelFn                    = grouping.SetSecondaryLabel
)

// groupProjectApps puts every linked app but the entry under the entry's
// domain, then lets an app the project no longer lists go, as lerd group
// remove does.
func groupProjectApps(dir string, root *config.ProjectRoot, linked []string) error {
	names := map[string]bool{}
	for _, app := range root.AppNames() {
		names[root.AppSiteName(root.AppDir(dir, app), app)] = true
	}
	for _, app := range linked {
		if app == root.Entry() {
			continue
		}
		main, err := config.FindSiteByPath(root.AppDir(dir, root.Entry()))
		if err != nil {
			return err
		}
		sec, err := config.FindSiteByPath(root.AppDir(dir, app))
		if err != nil {
			return err
		}
		if main.Group != "" && sec.Group == main.Group {
			if sec.GroupSubdomain == app {
				continue
			}
			if err := setSecondaryLabelFn(sec, app); err != nil {
				return fmt.Errorf("renaming app %s: %w", app, err)
			}
			continue
		}
		if err := assignSecondaryFn(main, sec, app, false); err != nil {
			return fmt.Errorf("grouping app %s: %w", app, err)
		}
	}
	for _, s := range projectSites(root.Project) {
		if names[s.Name] {
			continue
		}
		if s.IsGroupSecondary() {
			if err := unassignSecondaryFn(&s); err != nil {
				return fmt.Errorf("taking %s out of the project: %w", s.Name, err)
			}
		}
		if cur, err := config.FindSite(s.Name); err == nil {
			cur.Project = ""
			if err := config.AddSite(*cur); err != nil {
				return err
			}
		}
		feedback.Line(s.Name + " is no longer an app of " + root.Project)
	}
	return nil
}

// eachProjectSite runs fn on every registered app of the project at dir, so a
// clone of the project elsewhere is left alone.
func eachProjectSite(dir string, root *config.ProjectRoot, fn func(name string) error) error {
	var names []string
	for _, s := range projectSites(root.Project) {
		if config.SamePath(dir, s.Path) || config.InsideDir(dir, s.Path) {
			names = append(names, s.Name)
		}
	}
	if len(names) == 0 {
		return fmt.Errorf("project %q has no linked apps here; run lerd link here first", root.Project)
	}
	for _, name := range names {
		if err := fn(name); err != nil {
			return err
		}
	}
	return nil
}

// ProjectWatch remembers each project root's apps as lerd last applied them, so
// the watcher applies an edit to apps: lerd did not make, as InstanceWatch does
// for instances:.
type ProjectWatch struct {
	mu   sync.Mutex
	seen map[string]map[string]config.ProjectApp
}

// Roots lists the directories of the projects whose apps are linked, recording
// each one's apps on first sight without applying them.
func (w *ProjectWatch) Roots() []string {
	reg, err := config.LoadSites()
	if err != nil {
		return nil
	}
	var dirs []string
	for _, s := range reg.Sites {
		if s.Project == "" {
			continue
		}
		dir, root := config.FindProjectRoot(s.Path, s.Project)
		if root == nil || slices.Contains(dirs, dir) {
			continue
		}
		dirs = append(dirs, dir)
		w.swap(dir, root, false)
	}
	return dirs
}

// Apply links the project at dir again when its apps changed since they were
// recorded, and reports whether they had. A refused root keeps what lerd serves.
func (w *ProjectWatch) Apply(dir string) (bool, error) {
	root, err := projectRootAt(dir)
	if err != nil || root == nil {
		return false, err
	}
	was, changed := w.swap(dir, root, true)
	if !changed {
		return false, nil
	}
	// With its entry unlinked the project waits for lerd link at its root.
	if _, err := config.FindSiteByPath(root.AppDir(dir, root.Entry())); err != nil {
		return false, nil
	}
	// Only an app new to apps: is linked; one listed before and gone was unlinked.
	link := func(root *config.ProjectRoot, appDir, app, domain, tld string) error {
		if _, listed := was[app]; listed {
			if _, err := config.FindSiteByPath(appDir); err != nil {
				return errProjectAppLeft
			}
		}
		return registerProjectAppFn(root, appDir, app, domain, tld)
	}
	if err := applyProject(dir, root, link); err != nil {
		// The old apps stay recorded, so the next pass applies the change again.
		w.mu.Lock()
		w.seen[dir] = was
		w.mu.Unlock()
		return true, err
	}
	return true, nil
}

// swap records the root's apps and returns the ones held before; changed is
// false for a first sight.
func (w *ProjectWatch) swap(dir string, root *config.ProjectRoot, replace bool) (was map[string]config.ProjectApp, changed bool) {
	now := map[string]config.ProjectApp{}
	for name, app := range root.Apps {
		app.Path = filepath.Clean(app.Path)
		now[name] = app
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	was, seen := w.seen[dir]
	if seen && !replace {
		return nil, false
	}
	if w.seen == nil {
		w.seen = map[string]map[string]config.ProjectApp{}
	}
	w.seen[dir] = now
	return was, seen && !reflect.DeepEqual(was, now)
}

// projectEnvFile is where an app's project values go: the file lerd env writes
// for it, or .env when no framework describes the app.
func projectEnvFile(site config.Site) (path, format string) {
	if fw, err := envFramework(&site, site.Path); err == nil {
		rel, format := fw.Env.ResolveWrite(site.Path)
		return filepath.Join(site.Path, rel), format
	}
	return filepath.Join(site.Path, ".env"), envfile.FormatDotenv
}

// syncProjectValues writes the values the project declares for site into its
// env file, leaving the keys .env.lerd_override sets to the user, and reports
// whether any of them changed. An app without its env file gets none.
func syncProjectValues(site config.Site, known ...config.Site) (bool, error) {
	values, err := config.ProjectAppValues(site, known...)
	if len(values) == 0 {
		return false, err
	}
	path, format := projectEnvFile(site)
	if _, statErr := os.Stat(path); statErr != nil {
		return false, fmt.Errorf("%s has no %s for its project values", site.Name, filepath.Base(path))
	}
	personal, _ := envfile.ReadOverride(site.Path)
	read := envfile.Reader(path, format)
	updates := map[string]string{}
	for k, v := range values {
		current := envfile.Unquoted(map[string]string{k: read(k)})[k]
		if _, mine := personal[k]; mine || current == envfile.Unquoted(map[string]string{k: v})[k] {
			continue
		}
		updates[k] = v
	}
	if len(updates) == 0 {
		return false, err
	}
	if werr := envfile.ApplyUpdatesIn(path, format, updates); werr != nil {
		return false, werr
	}
	return true, err
}

// Seams for the restart RefreshProjectValues decides on.
var devServerRunningFn, restartSiteFn = unitIsActiveOrActivating, RestartSite

// RefreshProjectValues rewrites the values of every app of site's project, as
// one app's URL can appear in another's, and restarts a running dev server
// whose values changed, as lerd does a Vite one whose addresses moved.
func RefreshProjectValues(site *config.Site) {
	if site == nil || site.Project == "" {
		return
	}
	for _, app := range projectSites(site.Project) {
		if app.Name == site.Name {
			app = *site
		}
		changed, err := syncProjectValues(app, *site)
		if err != nil {
			feedback.Warn("project values of %s: %v", app.Name, err)
		}
		// Each instance takes the app's project values on top of its own URL.
		RefreshInstanceValues(&app)
		if !changed || !app.IsHostProxy() || app.HostCommand == "" || app.Paused {
			continue
		}
		if !devServerRunningFn(hostProxyWorkerUnit(app.Name)) {
			continue
		}
		if err := restartSiteFn(app.Name); err != nil {
			feedback.Warn("restarting %s for its new project values: %v", app.Name, err)
		}
	}
}
