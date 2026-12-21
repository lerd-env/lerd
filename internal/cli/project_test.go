package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/geodro/lerd/internal/config"
	"github.com/geodro/lerd/internal/envfile"
	"github.com/geodro/lerd/internal/linker"
)

// The project's domain replaces the app's own primary, as grouping a site
// does, and the app's other domains stay.
func TestWriteAppDomain_replacesThePrimaryAndKeepsTheRest(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, ".lerd.yaml"), []byte("domains: [server, server-admin]\nphp_version: \"8.5\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := writeAppDomain(dir, "server.acme.test", "test"); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.LoadProjectConfig(dir)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"server.acme", "server-admin"}; !reflect.DeepEqual(cfg.Domains, want) {
		t.Errorf("domains = %v, want %v", cfg.Domains, want)
	}
	if cfg.PHPVersion != "8.5" {
		t.Errorf("php_version = %q, want the rest of the file kept", cfg.PHPVersion)
	}
}

// An app with no .lerd.yaml gets one, so a later link finds its domain in the
// project rather than one made from its name.
func TestWriteAppDomain_createsTheFile(t *testing.T) {
	dir := t.TempDir()
	if err := writeAppDomain(dir, "acme.test", "test"); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.LoadProjectConfig(dir)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"acme"}; !reflect.DeepEqual(cfg.Domains, want) {
		t.Errorf("domains = %v, want %v", cfg.Domains, want)
	}
}

// projectFixture writes a project acme with apps edge (the entry) and web, and
// stubs grouping so a test reads only the registry.
func projectFixture(t *testing.T) (dir string, root *config.ProjectRoot) {
	t.Helper()
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range []string{"edge", "web"} {
		if err := os.MkdirAll(filepath.Join(dir, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	writeFile(t, dir, ".lerd.yaml", "project: acme\napps:\n  edge:\n    path: edge\n    entry: true\n  web:\n    path: web\n")
	prevAssign, prevUnassign, prevLabel := assignSecondaryFn, unassignSecondaryFn, setSecondaryLabelFn
	assignSecondaryFn = func(main, sec *config.Site, label string, _ bool) error {
		main.Group = main.Name
		sec.Group, sec.GroupSubdomain, sec.Domains = main.Name, label, []string{label + "." + main.PrimaryDomain()}
		if err := config.AddSite(*main); err != nil {
			return err
		}
		return config.AddSite(*sec)
	}
	unassignSecondaryFn = func(sec *config.Site) error {
		sec.Group, sec.GroupSubdomain, sec.Domains = "", "", []string{filepath.Base(sec.Path) + ".test"}
		return config.AddSite(*sec)
	}
	setSecondaryLabelFn = func(sec *config.Site, label string) error {
		main, err := config.FindSite(sec.Group)
		if err != nil {
			return err
		}
		sec.GroupSubdomain, sec.Domains = label, []string{label + "." + main.PrimaryDomain()}
		return config.AddSite(*sec)
	}
	t.Cleanup(func() {
		assignSecondaryFn, unassignSecondaryFn, setSecondaryLabelFn = prevAssign, prevUnassign, prevLabel
	})
	root, err = projectRootAt(dir)
	if err != nil {
		t.Fatal(err)
	}
	return dir, root
}

// registerApp stands in for a link: it registers the app as lerd link would,
// under name, and fails for the apps in fail.
func registerApp(t *testing.T, linked *[]string, name func(app string) string, fail ...string) func(*config.ProjectRoot, string, string, string, string) error {
	return func(_ *config.ProjectRoot, appDir, app, domain, _ string) error {
		*linked = append(*linked, app)
		if slices.Contains(fail, app) {
			return errors.New("composer install failed")
		}
		return config.AddSite(config.Site{Name: name(app), Domains: []string{domain}, Path: appDir})
	}
}

func TestApplyProject_linksAndGroupsTheApps(t *testing.T) {
	dir, root := projectFixture(t)
	var linked []string
	if err := applyProject(dir, root, registerApp(t, &linked, root.SiteName)); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(linked, ","); got != "edge,web" {
		t.Errorf("linked %s, want the entry first", got)
	}
	web, err := config.FindSite("acme-web")
	if err != nil {
		t.Fatal(err)
	}
	if web.Project != "acme" || web.GroupSubdomain != "web" || web.PrimaryDomain() != "web.acme.test" {
		t.Errorf("web = %+v, want it under acme.test in project acme", web)
	}
}

// A site elsewhere holding an app's name is refused before any app links,
// whether it is the entry's name or a later app's, and is left as it was.
func TestApplyProject_refusesANameAnotherSiteHolds(t *testing.T) {
	for _, held := range []string{"acme-edge", "acme-web"} {
		t.Run(held, func(t *testing.T) {
			dir, root := projectFixture(t)
			otherDir, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			other := config.Site{Name: held, Domains: []string{"elsewhere.test"}, Path: otherDir}
			if err := config.AddSite(other); err != nil {
				t.Fatal(err)
			}
			var linked []string
			err = applyProject(dir, root, registerApp(t, &linked, root.SiteName))
			if err == nil || !strings.Contains(err.Error(), "site "+held+" at "+other.Path) {
				t.Fatalf("err = %v, want a refusal naming %s and its path", err, held)
			}
			if len(linked) != 0 {
				t.Errorf("linked %v before refusing", linked)
			}
			if s, _ := config.FindSite(held); s.Project != "" || s.Group != "" {
				t.Errorf("%s = %+v, want it untouched", held, s)
			}
		})
	}
}

// A link that names the app otherwise, as FreeSiteName does past a collision,
// stops the project before the app joins it.
func TestApplyProject_refusesAnAppLinkedUnderAnotherName(t *testing.T) {
	dir, root := projectFixture(t)
	var linked []string
	err := applyProject(dir, root, registerApp(t, &linked, func(app string) string { return root.SiteName(app) + "-2" }))
	if err == nil || !strings.Contains(err.Error(), "registered as acme-edge-2, not acme-edge") {
		t.Fatalf("err = %v, want the misnamed entry refused", err)
	}
	if s, _ := config.FindSite("acme-edge-2"); s.Project != "" {
		t.Errorf("acme-edge-2 joined project %q", s.Project)
	}
}

func TestApplyProject_refusesADomainAnotherSiteServes(t *testing.T) {
	dir, root := projectFixture(t)
	if err := config.AddSite(config.Site{Name: "legacy", Domains: []string{"acme.test"}, Path: t.TempDir()}); err != nil {
		t.Fatal(err)
	}
	var linked []string
	err := applyProject(dir, root, registerApp(t, &linked, root.SiteName))
	if err == nil || !strings.Contains(err.Error(), "domain acme.test, which site legacy") || len(linked) != 0 {
		t.Fatalf("err = %v, linked %v, want a refusal naming legacy before any link", err, linked)
	}
}

// An app named as an instance of the entry would share that instance's domain,
// so it is refused before any app links, not once grouping reaches it.
func TestApplyProject_refusesAnAppAnInstanceOfTheEntryServes(t *testing.T) {
	dir, root := projectFixture(t)
	writeFile(t, filepath.Join(dir, "edge"), ".lerd.yaml", "instances:\n  web: {}\n")
	var linked []string
	err := applyProject(dir, root, registerApp(t, &linked, root.SiteName))
	if err == nil || !strings.Contains(err.Error(), "app web takes the domain web.acme.test, which an instance of the entry app edge serves") || len(linked) != 0 {
		t.Fatalf("err = %v, linked %v, want the clash refused before any link", err, linked)
	}
}

// A root linked as a plain site before its root file was written is no app, so
// the link unlinks it and the entry takes the domain it held.
func TestApplyProject_takesOverARootLinkedAsAPlainSite(t *testing.T) {
	dir, root := projectFixture(t)
	if err := config.AddSite(config.Site{Name: "acme", Domains: []string{"acme.test"}, Path: dir}); err != nil {
		t.Fatal(err)
	}
	prev := unlinkProjectAppFn
	t.Cleanup(func() { unlinkProjectAppFn = prev })
	var unlinked []string
	unlinkProjectAppFn = func(name string) error { unlinked = append(unlinked, name); return config.RemoveSite(name) }
	var linked []string
	if err := applyProject(dir, root, registerApp(t, &linked, root.SiteName)); err != nil {
		t.Fatal(err)
	}
	edge, _ := config.FindSite("acme-edge")
	if strings.Join(unlinked, ",") != "acme" || edge == nil || edge.PrimaryDomain() != "acme.test" {
		t.Errorf("unlinked %v, edge = %+v; want the root's site unlinked and edge on acme.test", unlinked, edge)
	}
	if _, err := config.FindSiteByPath(dir); err == nil {
		t.Error("the root is still registered")
	}
}

// A root site in a group is left to it, refused before anything links.
func TestApplyProject_refusesARootInAGroup(t *testing.T) {
	dir, root := projectFixture(t)
	if err := config.AddSite(config.Site{Name: "acme", Domains: []string{"acme-root.test"}, Path: dir, Group: "acme"}); err != nil {
		t.Fatal(err)
	}
	var linked []string
	err := applyProject(dir, root, registerApp(t, &linked, root.SiteName))
	if err == nil || !strings.Contains(err.Error(), "is site acme, which is in a project or site group") || len(linked) != 0 {
		t.Fatalf("err = %v, linked %v, want the grouped root refused before any link", err, linked)
	}
}

// An app that fails leaves the apps before it in the project, so lerd unlink
// at the root still finds them, and not an app of another clone of the project.
func TestApplyProject_keepsTheAppsLinkedBeforeAFailure(t *testing.T) {
	dir, root := projectFixture(t)
	var linked []string
	if err := applyProject(dir, root, registerApp(t, &linked, root.SiteName, "web")); err == nil {
		t.Fatal("want the failed app reported")
	}
	clone, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := config.AddSite(config.Site{Name: "acme-web", Domains: []string{"web.acme.test"}, Path: filepath.Join(clone, "web"), Project: "acme"}); err != nil {
		t.Fatal(err)
	}
	var unlinked []string
	if err := eachProjectSite(dir, root, func(name string) error { unlinked = append(unlinked, name); return nil }); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(unlinked, ","); got != "acme-edge" {
		t.Errorf("the root reaches %s, want acme-edge", got)
	}
}

func TestGroupProjectApps_releasesAnAppNoLongerListed(t *testing.T) {
	dir, root := projectFixture(t)
	var linked []string
	if err := applyProject(dir, root, registerApp(t, &linked, root.SiteName)); err != nil {
		t.Fatal(err)
	}
	writeFile(t, dir, ".lerd.yaml", "project: acme\napps:\n  edge:\n    path: edge\n    entry: true\n")
	root, _ = projectRootAt(dir)
	if err := groupProjectApps(dir, root, []string{"edge"}); err != nil {
		t.Fatal(err)
	}
	web, _ := config.FindSite("acme-web")
	if web.Project != "" || web.Group != "" || web.PrimaryDomain() != "web.test" {
		t.Errorf("web = %+v, want it on its own domain outside the project", web)
	}
}

// Renaming an app in the root relabels its subdomain in the group it is
// already in, as lerd group label does, instead of assigning it again.
func TestApplyProject_relabelsARenamedApp(t *testing.T) {
	dir, root := projectFixture(t)
	var linked []string
	if err := applyProject(dir, root, registerApp(t, &linked, root.SiteName)); err != nil {
		t.Fatal(err)
	}
	writeFile(t, dir, ".lerd.yaml", "project: acme\napps:\n  edge:\n    path: edge\n    entry: true\n  www:\n    path: web\n    site: acme-web\n")
	root, _ = projectRootAt(dir)
	assigned := 0
	prevAssign := assignSecondaryFn
	assignSecondaryFn = func(*config.Site, *config.Site, string, bool) error { assigned++; return nil }
	t.Cleanup(func() { assignSecondaryFn = prevAssign })
	keep := func(_ *config.ProjectRoot, appDir, _, _, _ string) error {
		_, err := config.FindSiteByPath(appDir)
		return err
	}
	if err := applyProject(dir, root, keep); err != nil {
		t.Fatal(err)
	}
	web, err := config.FindSiteByPath(filepath.Join(dir, "web"))
	if err != nil {
		t.Fatal(err)
	}
	if assigned != 0 || web.GroupSubdomain != "www" || web.PrimaryDomain() != "www.acme.test" {
		t.Errorf("web = %+v after %d assignments, want it relabelled www in place", web, assigned)
	}
}

func TestApplyProject_refusesAnEntryThatMovedWhileLinked(t *testing.T) {
	dir, root := projectFixture(t)
	var linked []string
	if err := applyProject(dir, root, registerApp(t, &linked, root.SiteName)); err != nil {
		t.Fatal(err)
	}
	writeFile(t, dir, ".lerd.yaml", "project: acme\napps:\n  edge:\n    path: edge\n  web:\n    path: web\n    entry: true\n")
	root, _ = projectRootAt(dir)
	linked = nil
	err := applyProject(dir, root, registerApp(t, &linked, root.SiteName))
	if err == nil || !strings.Contains(err.Error(), "moved off acme-edge") || len(linked) != 0 {
		t.Fatalf("err = %v, linked %v, want the move refused", err, linked)
	}
}

// The watcher applies an edit to apps: it did not make, and only once.
func TestProjectWatch_appliesAnEditToTheApps(t *testing.T) {
	dir, root := projectFixture(t)
	var linked []string
	if err := applyProject(dir, root, registerApp(t, &linked, root.SiteName)); err != nil {
		t.Fatal(err)
	}
	var w ProjectWatch
	if roots := w.Roots(); len(roots) != 1 || !config.SamePath(roots[0], dir) {
		t.Fatalf("roots = %v, want %s", roots, dir)
	}
	if changed, err := w.Apply(dir); err != nil || changed {
		t.Fatalf("unchanged apps: changed = %v, err = %v", changed, err)
	}
	writeFile(t, dir, ".lerd.yaml", "project: acme\napps:\n  edge:\n    path: edge\n    entry: true\n")
	if changed, err := w.Apply(dir); err != nil || !changed {
		t.Fatalf("edited apps: changed = %v, err = %v", changed, err)
	}
	if web, _ := config.FindSite("acme-web"); web.Project != "" {
		t.Errorf("web stayed in project %q", web.Project)
	}
	if changed, _ := w.Apply(dir); changed {
		t.Error("applied the same edit twice")
	}
}

// lerd init at a root, fresh or not, neither registers it nor rewrites its file.
func TestRunInit_refusesAProjectRoot(t *testing.T) {
	dir, _ := projectFixture(t)
	before, _ := os.ReadFile(filepath.Join(dir, ".lerd.yaml"))
	t.Chdir(dir)
	for _, fresh := range []bool{false, true} {
		if err := runInit(fresh); err == nil || !strings.Contains(err.Error(), `root of project "acme"`) {
			t.Errorf("runInit(%v) = %v, want the root refused", fresh, err)
		}
	}
	if after, _ := os.ReadFile(filepath.Join(dir, ".lerd.yaml")); string(after) != string(before) {
		t.Errorf(".lerd.yaml rewritten:\n%s", after)
	}
	if _, err := config.FindSiteByPath(dir); err == nil {
		t.Error("the root was registered")
	}
}

// The write reports a change only when a value moved, since a change restarts
// the app's dev server, and a key .env.lerd_override sets stays the user's.
func TestSyncProjectValues_writesOnlyWhatChanged(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	dir := t.TempDir()
	for _, d := range []string{"edge", "web"} {
		if err := os.MkdirAll(filepath.Join(dir, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	files := map[string]string{
		".lerd.yaml":                   "project: acme\napps:\n  edge:\n    path: edge\n    entry: true\n    env_overrides:\n      WEB: \"{{web.url}}\"\n      MINE: \"{{web.domain}}\"\n  web:\n    path: web\n",
		"edge/.env":                    "APP=edge\nWEB=http://old.test\nMINE=kept\n",
		"edge/" + envfile.OverrideFile: "MINE=kept\n",
	}
	for p, body := range files {
		if err := os.WriteFile(filepath.Join(dir, p), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	edge := config.Site{Name: "acme-edge", Domains: []string{"acme.test"}, Path: filepath.Join(dir, "edge"), Project: "acme"}
	web := config.Site{Name: "acme-web", Domains: []string{"web.acme.test"}, Path: filepath.Join(dir, "web"), Project: "acme", Secured: true}
	for _, s := range []config.Site{edge, web} {
		if err := config.AddSite(s); err != nil {
			t.Fatal(err)
		}
	}

	changed, err := syncProjectValues(edge)
	if err != nil || !changed {
		t.Fatalf("first sync = %v, %v, want a change", changed, err)
	}
	env := envfile.ReadValues(filepath.Join(dir, "edge/.env"))
	if got := envfile.Unquoted(env); got["WEB"] != "https://web.acme.test" || got["MINE"] != "kept" || got["APP"] != "edge" {
		t.Errorf(".env = %v, want WEB rewritten and the rest kept", got)
	}
	if changed, err := syncProjectValues(edge); err != nil || changed {
		t.Errorf("second sync = %v, %v, want no change", changed, err)
	}
}

// A running dev server restarts only when its values changed; a stopped one
// stays down, and a value naming an unlinked app is neither written nor a change.
func TestRefreshProjectValues_restartsARunningDevServerOnAChange(t *testing.T) {
	dir, _ := projectFixture(t)
	writeFile(t, dir, ".lerd.yaml", "project: acme\napps:\n  edge:\n    path: edge\n    entry: true\n    env_overrides:\n      WEB: \"{{web.url}}\"\n  web:\n    path: web\n")
	writeFile(t, dir, "edge/.env", "WEB=http://old.test\n")
	edge := config.Site{Name: "acme-edge", Domains: []string{"acme.test"}, Path: filepath.Join(dir, "edge"), Project: "acme", HostPort: 5173, HostCommand: "npm run dev"}
	web := config.Site{Name: "acme-web", Domains: []string{"web.acme.test"}, Path: filepath.Join(dir, "web"), Project: "acme"}
	for _, s := range []config.Site{edge, web} {
		if err := config.AddSite(s); err != nil {
			t.Fatal(err)
		}
	}
	running := true
	var restarted []string
	prevRunning, prevRestart := devServerRunningFn, restartSiteFn
	devServerRunningFn = func(string) bool { return running }
	restartSiteFn = func(name string) error { restarted = append(restarted, name); return nil }
	t.Cleanup(func() { devServerRunningFn, restartSiteFn = prevRunning, prevRestart })
	readWeb := func() string { return envfile.Unquoted(envfile.ReadValues(filepath.Join(dir, "edge/.env")))["WEB"] }

	RefreshProjectValues(&web)
	RefreshProjectValues(&web)
	if got := strings.Join(restarted, ","); got != "acme-edge" || readWeb() != "http://web.acme.test" {
		t.Fatalf("restarted %q, WEB = %q, want one restart onto http://web.acme.test", got, readWeb())
	}

	running = false
	web.Secured = true
	RefreshProjectValues(&web)
	if len(restarted) != 1 || readWeb() != "https://web.acme.test" {
		t.Errorf("stopped server: restarted %v, WEB = %q, want it rewritten and left down", restarted, readWeb())
	}

	running = true
	if err := config.RemoveSite("acme-web"); err != nil {
		t.Fatal(err)
	}
	RefreshProjectValues(&edge)
	if len(restarted) != 1 || readWeb() != "https://web.acme.test" {
		t.Errorf("unlinked web: restarted %v, WEB = %q, want the old value kept and no restart", restarted, readWeb())
	}
}

// An instance's address reaches the apps of its project that name it once the
// instance change is applied, as an app's own address does.
func TestApplyInstanceChange_rewritesTheProjectValuesNamingAnInstance(t *testing.T) {
	dir, _ := projectFixture(t)
	writeFile(t, dir, ".lerd.yaml", "project: acme\napps:\n  edge:\n    path: edge\n    entry: true\n    env_overrides:\n      EU: \"{{web.eu.url}}\"\n  web:\n    path: web\n")
	writeFile(t, dir, "edge/.env", "EU=http://old.test\n")
	writeFile(t, dir, "web/.lerd.yaml", "instances:\n  eu:\n")
	edge := config.Site{Name: "acme-edge", Domains: []string{"acme.test"}, Path: filepath.Join(dir, "edge"), Project: "acme"}
	web := config.Site{Name: "acme-web", Domains: []string{"web.acme.test"}, Path: filepath.Join(dir, "web"), Project: "acme"}
	for _, s := range []config.Site{edge, web} {
		if err := config.AddSite(s); err != nil {
			t.Fatal(err)
		}
	}
	prevChange, prevPrune := instanceDomainChangeFn, pruneInstanceSharesFn
	t.Cleanup(func() { instanceDomainChangeFn, pruneInstanceSharesFn = prevChange, prevPrune })
	instanceDomainChangeFn = func(*config.Site, string) ([]error, error) { return nil, nil }
	pruneInstanceSharesFn = func(*config.Site) {}

	if err := applyInstanceChange(&web); err != nil {
		t.Fatal(err)
	}
	if got := envfile.Unquoted(envfile.ReadValues(filepath.Join(dir, "edge/.env")))["EU"]; got != "http://eu.web.acme.test" {
		t.Errorf("EU = %q, want http://eu.web.acme.test", got)
	}
}

// The watcher links only an app new to apps:. One the user unlinked stays
// unlinked, and a project with no app linked, such as one mid-unlink, is left alone.
func TestProjectWatch_linksOnlyANewApp(t *testing.T) {
	dir, root := projectFixture(t)
	var linked []string
	if err := applyProject(dir, root, registerApp(t, &linked, root.SiteName)); err != nil {
		t.Fatal(err)
	}
	var registered []string
	prev := registerProjectAppFn
	registerProjectAppFn = func(root *config.ProjectRoot, appDir, app, domain, _ string) error {
		if _, err := config.FindSiteByPath(appDir); err == nil {
			return nil
		}
		registered = append(registered, app)
		return config.AddSite(config.Site{Name: root.SiteName(app), Domains: []string{domain}, Path: appDir})
	}
	t.Cleanup(func() { registerProjectAppFn = prev })
	var w ProjectWatch
	w.Roots()

	if err := config.RemoveSite("acme-web"); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "api"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, dir, ".lerd.yaml", "project: acme\napps:\n  edge:\n    path: edge\n    entry: true\n  web:\n    path: web\n  api:\n    path: api\n")
	if _, err := w.Apply(dir); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(registered, ","); got != "api" {
		t.Errorf("linked %q, want only the new app api", got)
	}

	registered = nil
	for _, name := range []string{"acme-api", "acme-edge"} {
		if err := config.RemoveSite(name); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.MkdirAll(filepath.Join(dir, "docs"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, dir, ".lerd.yaml", "project: acme\napps:\n  edge:\n    path: edge\n    entry: true\n  docs:\n    path: docs\n")
	if changed, err := w.Apply(dir); err != nil || changed || len(registered) != 0 {
		t.Errorf("unlinked project: changed = %v, err = %v, linked %v, want it left alone", changed, err, registered)
	}
}

// The watcher registers an app under the site name the root commits for it,
// as lerd link at the root does, so claiming it afterwards does not refuse it.
func TestRegisterProjectApp_usesTheCommittedSiteName(t *testing.T) {
	dir, _ := projectFixture(t)
	writeFile(t, dir, ".lerd.yaml", "project: acme\napps:\n  edge:\n    path: edge\n    entry: true\n  web:\n    path: web\n    site: web\n")
	root, _ := projectRootAt(dir)
	writeFile(t, dir, "web/index.php", "<?php\n")
	var name string
	prev := applyProjectAppFn
	applyProjectAppFn = func(plan *linker.Plan, _ linker.Policy, _ linker.Deps, _ linker.Reporter) (*linker.Result, error) {
		name = plan.Site.Name
		return nil, nil
	}
	t.Cleanup(func() { applyProjectAppFn = prev })
	if err := registerProjectApp(root, filepath.Join(dir, "web"), "web", "web.acme.test", "test"); err != nil {
		t.Fatal(err)
	}
	if name != "web" {
		t.Errorf("registered as %q, want the committed site name web", name)
	}
}

// An app that must wait for lerd link at the root, such as one running a dev
// server, keeps its committed .lerd.yaml untouched.
func TestRegisterProjectApp_leavesAWaitingAppsFileAlone(t *testing.T) {
	dir, root := projectFixture(t)
	body := "proxy:\n  command: npm run dev\n  port: 8788\n"
	writeFile(t, dir, "web/.lerd.yaml", body)
	writeFile(t, dir, "web/package.json", `{"scripts":{"dev":"node server.js"}}`)
	if err := registerProjectApp(root, filepath.Join(dir, "web"), "web", "web.acme.test", "test"); !errors.Is(err, errProjectAppWaits) {
		t.Fatalf("err = %v, want the app left waiting", err)
	}
	if got, _ := os.ReadFile(filepath.Join(dir, "web/.lerd.yaml")); string(got) != body {
		t.Errorf(".lerd.yaml rewritten:\n%s", got)
	}
}

// An app already linked under a name of its own is taken over as it is, so its
// database and workers keep that name, as lerd group add regroups a site.
func TestApplyProject_takesOverAnAppLinkedUnderItsOwnName(t *testing.T) {
	dir, root := projectFixture(t)
	if err := config.AddSite(config.Site{Name: "web", Domains: []string{"web.test"}, Path: filepath.Join(dir, "web")}); err != nil {
		t.Fatal(err)
	}
	var linked []string
	if err := applyProject(dir, root, registerApp(t, &linked, func(app string) string { return root.AppSiteName(root.AppDir(dir, app), app) })); err != nil {
		t.Fatal(err)
	}
	web, err := config.FindSiteByPath(filepath.Join(dir, "web"))
	if err != nil {
		t.Fatal(err)
	}
	if web.Name != "web" || web.Project != "acme" || web.PrimaryDomain() != "web.acme.test" {
		t.Errorf("web = %+v, want site web kept by name under acme.test in project acme", web)
	}
	if _, err := config.FindSite("acme-web"); err == nil {
		t.Error("a second site acme-web was registered")
	}
	// The root records the name, so a link after an unlink registers it again.
	if r, _ := projectRootAt(dir); r.Apps["web"].Site != "web" {
		t.Errorf("apps.web.site = %q, want web recorded", r.Apps["web"].Site)
	}
	if err := config.RemoveSite("web"); err != nil {
		t.Fatal(err)
	}
	root, _ = projectRootAt(dir)
	if err := applyProject(dir, root, registerApp(t, &linked, func(app string) string { return root.AppSiteName(root.AppDir(dir, app), app) })); err != nil {
		t.Fatal(err)
	}
	if again, err := config.FindSiteByPath(filepath.Join(dir, "web")); err != nil || again.Name != "web" {
		t.Errorf("relinked as %+v, %v, want site web again", again, err)
	}
}

// A taken-over name is recorded as the app is taken, so a later app that
// fails to link does not lose it.
func TestApplyProject_recordsATakenNameBeforeALaterFailure(t *testing.T) {
	dir, root := projectFixture(t)
	if err := os.MkdirAll(filepath.Join(dir, "zed"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, dir, ".lerd.yaml", "project: acme\napps:\n  edge:\n    path: edge\n    entry: true\n  web:\n    path: web\n  zed:\n    path: zed\n")
	root, _ = projectRootAt(dir)
	if err := config.AddSite(config.Site{Name: "web", Domains: []string{"web.test"}, Path: filepath.Join(dir, "web")}); err != nil {
		t.Fatal(err)
	}
	var linked []string
	if err := applyProject(dir, root, registerApp(t, &linked, func(app string) string { return root.AppSiteName(root.AppDir(dir, app), app) }, "zed")); err == nil {
		t.Fatal("want the failed app reported")
	}
	if r, _ := projectRootAt(dir); r.Apps["web"].Site != "web" {
		t.Errorf("apps.web.site = %q, want web recorded before zed failed", r.Apps["web"].Site)
	}
}

// A site another project or a site group holds is left to them, refused before
// anything links.
func TestApplyProject_refusesAnAppAnotherProjectOrGroupHolds(t *testing.T) {
	for name, held := range map[string]config.Site{
		"another project": {Name: "web", Project: "shop"},
		"a group":         {Name: "web", Group: "portal", GroupSubdomain: "web"},
	} {
		t.Run(name, func(t *testing.T) {
			dir, root := projectFixture(t)
			held.Domains, held.Path = []string{"web.test"}, filepath.Join(dir, "web")
			if err := config.AddSite(held); err != nil {
				t.Fatal(err)
			}
			var linked []string
			err := applyProject(dir, root, registerApp(t, &linked, root.SiteName))
			if err == nil || !strings.Contains(err.Error(), "app web is site web") || len(linked) != 0 {
				t.Fatalf("err = %v, linked %v, want a refusal naming site web before any link", err, linked)
			}
		})
	}
}

// The root can be the entry app: its own site stays registered at the root and
// answers the project's domain, with the other apps under it.
func TestApplyProject_linksARootThatIsTheEntry(t *testing.T) {
	dir, _ := projectFixture(t)
	writeFile(t, dir, ".lerd.yaml", "project: acme\nphp_version: \"8.4\"\napps:\n  acme:\n    path: .\n    entry: true\n  web:\n    path: web\n")
	root, err := projectRootAt(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := config.AddSite(config.Site{Name: "acme", Domains: []string{"acme.test"}, Path: dir}); err != nil {
		t.Fatal(err)
	}
	var linked []string
	if err := applyProject(dir, root, registerApp(t, &linked, func(app string) string { return root.AppSiteName(root.AppDir(dir, app), app) })); err != nil {
		t.Fatal(err)
	}
	main, _ := config.FindSiteByPath(dir)
	web, _ := config.FindSite("acme-web")
	if main == nil || main.Name != "acme" || main.Project != "acme" || web == nil || web.PrimaryDomain() != "web.acme.test" {
		t.Errorf("main = %+v, web = %+v, want acme at the root with web under it", main, web)
	}
	var reached []string
	if err := eachProjectSite(dir, root, func(name string) error { reached = append(reached, name); return nil }); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(reached, ","); got != "acme-web,acme" {
		t.Errorf("the root reaches %s, want acme-web then the entry at the root itself", got)
	}
}

// With its entry unlinked by name the watcher leaves the project quietly, and
// keeps the edit recorded so the root's next lerd link is not applied twice.
func TestProjectWatch_waitsWhileTheEntryIsUnlinked(t *testing.T) {
	dir, root := projectFixture(t)
	var linked []string
	if err := applyProject(dir, root, registerApp(t, &linked, root.SiteName)); err != nil {
		t.Fatal(err)
	}
	var registered []string
	prev := registerProjectAppFn
	registerProjectAppFn = func(_ *config.ProjectRoot, _, app, _, _ string) error {
		registered = append(registered, app)
		return nil
	}
	t.Cleanup(func() { registerProjectAppFn = prev })
	var w ProjectWatch
	w.Roots()
	if err := config.RemoveSite("acme-edge"); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "api"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, dir, ".lerd.yaml", "project: acme\napps:\n  edge:\n    path: edge\n    entry: true\n  web:\n    path: web\n  api:\n    path: api\n")
	if changed, err := w.Apply(dir); err != nil || changed || len(registered) != 0 {
		t.Fatalf("entry unlinked: changed = %v, err = %v, linked %v, want the project left alone", changed, err, registered)
	}
	if err := config.AddSite(config.Site{Name: "acme-edge", Domains: []string{"acme.test"}, Path: filepath.Join(dir, "edge"), Project: "acme"}); err != nil {
		t.Fatal(err)
	}
	if changed, err := w.Apply(dir); err != nil || changed || len(registered) != 0 {
		t.Errorf("after the root's link: changed = %v, err = %v, linked %v, want the edit already recorded", changed, err, registered)
	}
}

// The watcher's pass over an edit lerd link at the root already applied, as
// lerd instance add's edit reaches InstanceWatch, links and groups nothing again.
func TestProjectWatch_leavesAnEditTheRootLinkAppliedAlone(t *testing.T) {
	dir, root := projectFixture(t)
	var linked []string
	if err := applyProject(dir, root, registerApp(t, &linked, root.SiteName)); err != nil {
		t.Fatal(err)
	}
	var w ProjectWatch
	w.Roots()
	if err := os.MkdirAll(filepath.Join(dir, "api"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, dir, ".lerd.yaml", "project: acme\napps:\n  edge:\n    path: edge\n    entry: true\n  web:\n    path: web\n  api:\n    path: api\n")
	root, _ = projectRootAt(dir)
	if err := applyProject(dir, root, registerApp(t, &linked, root.SiteName)); err != nil {
		t.Fatal(err)
	}
	assigned := 0
	prevAssign := assignSecondaryFn
	assignSecondaryFn = func(*config.Site, *config.Site, string, bool) error { assigned++; return nil }
	t.Cleanup(func() { assignSecondaryFn = prevAssign })
	sites, _ := config.LoadSites()
	before, _ := json.Marshal(sites)
	if _, err := w.Apply(dir); err != nil {
		t.Fatal(err)
	}
	after, _ := config.LoadSites()
	if got, _ := json.Marshal(after); string(got) != string(before) || assigned != 0 {
		t.Errorf("the watcher's pass changed the registry (%d regroupings)", assigned)
	}
}

// lerd setup at a project's root links the project as lerd link there does,
// then sets each linked app up in its own directory, the entry first and the
// only one to open, and leaves an app the link left waiting.
func TestRunProjectSetup_linksTheProjectThenSetsUpEachApp(t *testing.T) {
	dir, root := projectFixture(t)
	if err := os.MkdirAll(filepath.Join(dir, "api"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, dir, ".lerd.yaml", "project: acme\napps:\n  edge:\n    path: edge\n    entry: true\n  web:\n    path: web\n  api:\n    path: api\n")
	root, _ = projectRootAt(dir)
	prevLink, prevSetup := projectLinkFn, appSetupFn
	t.Cleanup(func() { projectLinkFn, appSetupFn = prevLink, prevSetup })
	linkedAt := ""
	projectLinkFn = func(d string, r *config.ProjectRoot) error {
		linkedAt = d
		for _, app := range []string{"edge", "web"} {
			if err := config.AddSite(config.Site{Name: r.SiteName(app), Domains: []string{app + ".acme.test"}, Path: r.AppDir(d, app), Project: "acme"}); err != nil {
				return err
			}
		}
		return nil
	}
	var ran []string
	appSetupFn = func(_, skipOpen bool) error {
		cwd, _ := os.Getwd()
		ran = append(ran, fmt.Sprintf("%s open=%v", filepath.Base(cwd), !skipOpen))
		return nil
	}
	if err := runProjectSetup(dir, root, true, false); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(ran, ", "); linkedAt != dir || got != "edge open=true, web open=false" {
		t.Errorf("linked at %q, set up %s; want the root linked, then edge opened and web not, api left waiting", linkedAt, got)
	}
}
