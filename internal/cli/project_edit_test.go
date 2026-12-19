package cli

import (
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/geodro/lerd/internal/config"
)

// A change from the dashboard writes the committed root .lerd.yaml, keeping its
// other keys, and refuses what lerd link at the root would before writing.
func TestEditProject(t *testing.T) {
	dir, root := projectFixture(t)
	writeFile(t, dir, ".lerd.yaml", "project: acme\ndomain: shop\napps:\n  edge:\n    path: edge\n    entry: true\n  web:\n    path: web\n")
	if err := os.MkdirAll(filepath.Join(dir, "api"), 0o755); err != nil {
		t.Fatal(err)
	}
	web := &config.Site{Name: "acme-web", Path: filepath.Join(dir, "web"), Project: "acme"}
	read := func() string {
		data, err := os.ReadFile(filepath.Join(dir, ".lerd.yaml"))
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}

	if _, err := EditProject(web, AddProjectApp("api", "api")); err != nil {
		t.Fatal(err)
	}
	if _, err := EditProject(web, SetProjectAppValues("web", map[string]string{"API": "{{api.url}}"})); err != nil {
		t.Fatal(err)
	}
	got := read()
	for _, want := range []string{"domain: shop", "  api:\n    path: api\n", "API: '{{api.url}}'"} {
		if !strings.Contains(got, want) {
			t.Errorf(".lerd.yaml lacks %q:\n%s", want, got)
		}
	}

	before := read()
	for name, tc := range map[string]struct {
		edit ProjectEdit
		want string
	}{
		"an unknown app named": {SetProjectAppValues("web", map[string]string{"X": "{{nope.url}}"}), "names no app"},
		"the entry removed":    {RemoveProjectApp("edge"), "is the entry of project"},
		"an app taken twice":   {AddProjectApp("web", "api"), "already has an app web"},
		"a path outside":       {AddProjectApp("out", "../elsewhere"), "must name a directory inside the project"},
	} {
		if _, err := EditProject(web, tc.edit); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err = %v, want %q", name, err, tc.want)
		}
	}
	if read() != before {
		t.Errorf("a refused change wrote .lerd.yaml:\n%s", read())
	}

	// With the apps linked and grouped, moving the entry is refused as lerd link does.
	var linked []string
	root, _ = projectRootAt(dir)
	if err := applyProject(dir, root, registerApp(t, &linked, root.SiteName)); err != nil {
		t.Fatal(err)
	}
	if _, err := EditProject(web, SetProjectEntry("web")); err == nil || !strings.Contains(err.Error(), "the entry app of project \"acme\" moved off acme-edge") {
		t.Errorf("err = %v, want the move refused", err)
	}
	if _, err := EditProject(web, RemoveProjectApp("api")); err == nil || !strings.Contains(err.Error(), "names no app") {
		t.Errorf("err = %v, want web's value naming api refused", err)
	}
	writeFile(t, dir, config.LocalOverrideFile, "apps:\n  web:\n    env_overrides:\n      API: http://local.test\n")
	if _, err := EditProject(web, SetProjectAppValues("web", nil)); err == nil || !strings.Contains(err.Error(), "change it there") {
		t.Errorf("err = %v, want the local file named", err)
	}
}

// The dashboard's link wizard asks nothing of a project's root and never saves
// answers over its .lerd.yaml, so linking the root links its apps.
func TestProjectQuestions_aRootAsksNothing(t *testing.T) {
	dir, _ := projectFixture(t)
	q, err := ProjectQuestionsFor(dir)
	if err != nil || q.Project != "acme" || q.Kind != "" {
		t.Fatalf("questions = %+v, err = %v, want the root named and nothing asked", q, err)
	}
	before, _ := os.ReadFile(filepath.Join(dir, ".lerd.yaml"))
	if err := SaveProjectAnswers(dir, ProjectAnswers{Kind: ProjectKindPHP}); err == nil || !strings.Contains(err.Error(), `root of project "acme"`) {
		t.Errorf("err = %v, want the root refused", err)
	}
	if after, _ := os.ReadFile(filepath.Join(dir, ".lerd.yaml")); string(after) != string(before) {
		t.Errorf(".lerd.yaml rewritten:\n%s", after)
	}
}

// lerd project add on a site in no project starts one at the top of the site's
// repository, named after the site, with it as the entry on the domain it has.
func TestAddAppToProject_startsOneAtTheRepository(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range []string{"apps/edge", "apps/api"} {
		if err := os.MkdirAll(filepath.Join(dir, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if out, err := exec.Command("git", "init", "-q", dir).CombinedOutput(); err != nil {
		t.Fatalf("git init: %v %s", err, out)
	}
	site := &config.Site{Name: "shop", Path: filepath.Join(dir, "apps/edge"), Domains: []string{"store.test"}}
	if err := config.AddSite(*site); err != nil {
		t.Fatal(err)
	}
	if _, err := AddAppToProject(site, "edge", "apps/api", ""); err == nil || !strings.Contains(err.Error(), "the name the entry") {
		t.Errorf("err = %v, want the entry's name refused", err)
	}
	got, err := AddAppToProject(site, "api", "apps/api", "")
	if err != nil {
		t.Fatal(err)
	}
	root, _ := config.LoadProjectRoot(dir)
	if got != dir || root == nil || root.Project != "shop" || root.Domain != "store" || root.Entry() != "edge" || root.Apps["edge"].Path != "apps/edge" || root.Apps["api"].Path != "apps/api" {
		t.Errorf("root at %s = %+v, want project shop on store with edge the entry and api", got, root)
	}
}

// A project started under a name of its own takes that name's domain, and the
// name suggested for it is the repository's folder, not the entry site's.
func TestAddAppToProject_startsOneUnderTheNamePicked(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	parent, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(parent, "Store Front")
	for _, d := range []string{"apps/api", "apps/admin"} {
		if err := os.MkdirAll(filepath.Join(dir, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if out, err := exec.Command("git", "init", "-q", dir).CombinedOutput(); err != nil {
		t.Fatalf("git init: %v %s", err, out)
	}
	site := &config.Site{Name: "api", Path: filepath.Join(dir, "apps/api"), Domains: []string{"api.test"}}
	if err := config.AddSite(*site); err != nil {
		t.Fatal(err)
	}
	if got := ProjectNameSuggestion(site.Path); got != "storefront" {
		t.Errorf("suggestion = %q, want the repository's folder, storefront", got)
	}
	if _, err := AddAppToProject(site, "admin", "apps/admin", "Store Front"); err == nil || !strings.Contains(err.Error(), "not a valid host label") {
		t.Errorf("err = %v, want a name that is no host label refused", err)
	}
	if _, err := AddAppToProject(site, "admin", "apps/admin", "storefront"); err != nil {
		t.Fatal(err)
	}
	root, _ := config.LoadProjectRoot(dir)
	if root == nil || root.Project != "storefront" || root.Domain != "" || root.Entry() != "api" || root.PrimaryDomain("test") != "storefront.test" {
		t.Errorf("root = %+v, want project storefront on storefront.test with api the entry", root)
	}
}

// Making another app the entry of a linked project unlinks its apps, once
// confirmed, writes the entry and links them again; declined or refused, it
// changes nothing, and a root that is the entry cannot hand it on.
func TestSwitchProjectEntry(t *testing.T) {
	dir, root := projectFixture(t)
	var linked []string
	if err := applyProject(dir, root, registerApp(t, &linked, root.SiteName)); err != nil {
		t.Fatal(err)
	}
	prevUnlink, prevLink := unlinkProjectAppFn, projectLinkFn
	t.Cleanup(func() { unlinkProjectAppFn, projectLinkFn = prevUnlink, prevLink })
	var unlinked []string
	unlinkProjectAppFn = func(name string) error { unlinked = append(unlinked, name); return config.RemoveSite(name) }
	var relinkedEntry string
	var relinkApproved map[string]string
	projectLinkFn = func(_ string, r *config.ProjectRoot) error {
		relinkedEntry, relinkApproved = r.Entry(), linkPolicy("").ApprovedCommands
		return nil
	}
	read := func() string { data, _ := os.ReadFile(filepath.Join(dir, ".lerd.yaml")); return string(data) }
	before := read()
	// A proxy app's approved dev command carries over its unlink, so the relink
	// can start it without a terminal to ask on.
	web, err := config.FindSite("acme-web")
	if err != nil {
		t.Fatal(err)
	}
	web.HostCommand = "npm run dev"
	if err := config.AddSite(*web); err != nil {
		t.Fatal(err)
	}

	if err := SwitchProjectEntry(dir, "web", func(string) bool { return false }); err == nil || unlinked != nil || read() != before {
		t.Fatalf("declined: err = %v, unlinked %v, want nothing changed", err, unlinked)
	}
	var asked string
	if err := SwitchProjectEntry(dir, "web", func(msg string) bool { asked = msg; return true }); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(asked, "web takes acme.test") || strings.Join(unlinked, ",") != "acme-web,acme-edge" || relinkedEntry != "web" {
		t.Errorf("asked %q, unlinked %v, relinked with entry %q; want the address change named, both apps unlinked and web the entry", asked, unlinked, relinkedEntry)
	}
	if r, _ := projectRootAt(dir); r.Entry() != "web" {
		t.Errorf("entry = %s, want web written", r.Entry())
	}
	if relinkApproved[web.Path] != "npm run dev" || relinkApprovedCommands != nil {
		t.Errorf("relink approvals = %v, left set %v; want web's command approved for the relink only", relinkApproved, relinkApprovedCommands)
	}

	// web taking the domain back is no clash, but an instance of the new entry
	// on the old entry's name would be, so it is refused before any unlink.
	writeFile(t, dir, ".lerd.yaml", "project: acme\napps:\n  edge:\n    path: edge\n    entry: true\n  web:\n    path: web\n")
	root, _ = projectRootAt(dir)
	linked = nil
	if err := applyProject(dir, root, registerApp(t, &linked, root.SiteName)); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(dir, "web"), ".lerd.yaml", "instances:\n  edge: {}\n")
	unlinked, before = nil, read()
	if err := SwitchProjectEntry(dir, "web", func(string) bool { return true }); err == nil || !strings.Contains(err.Error(), "an instance of the entry app web serves") || unlinked != nil || read() != before {
		t.Errorf("instance clash: err = %v, unlinked %v, want it refused before anything changed", err, unlinked)
	}

	writeFile(t, dir, ".lerd.yaml", "project: acme\napps:\n  acme:\n    path: .\n    entry: true\n  web:\n    path: web\n")
	unlinked, before = nil, read()
	if err := SwitchProjectEntry(dir, "web", func(string) bool { return true }); err == nil || !strings.Contains(err.Error(), "only the entry app can be") || unlinked != nil || read() != before {
		t.Errorf("root entry: err = %v, unlinked %v, want it refused before anything changed", err, unlinked)
	}
}

// lerd project list names each app, the entry first and marked, with its path
// and the domain lerd serves it on, which for an entry whose primary moved is
// the registered one, and says which app is not linked.
func TestProjectAppList(t *testing.T) {
	dir, root := projectFixture(t)
	if err := config.AddSite(config.Site{Name: "acme-edge", Domains: []string{"shop.test"}, Path: filepath.Join(dir, "edge"), Project: "acme"}); err != nil {
		t.Fatal(err)
	}
	want := "  edge  edge  shop.test  entry\n  web  web  web.acme.test (not linked)\n"
	if got := projectAppList(dir, root, "test"); got != want {
		t.Errorf("list =\n%s\nwant\n%s", got, want)
	}
}

// The questions of a monorepo root name the apps under it, linked or not yet,
// so the dashboard's wizard can point to them before the root is linked.
func TestProjectQuestions_nameAMonorepoRootsApps(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "apps", "edge"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(dir, "apps", "edge"), "artisan", "#!/usr/bin/env php\n")
	if q, err := ProjectQuestionsFor(dir); err != nil || strings.Join(q.MonorepoApps, ",") != "apps/edge" {
		t.Fatalf("not linked: monorepo apps = %v, %v, want apps/edge", q, err)
	}
	if err := config.AddSite(config.Site{Name: "acme", Domains: []string{"acme.test"}, Path: dir}); err != nil {
		t.Fatal(err)
	}
	q, err := ProjectQuestionsFor(dir)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(q.MonorepoApps, ",") != "apps/edge" {
		t.Errorf("monorepo apps = %v, want apps/edge", q.MonorepoApps)
	}
	if err := config.RemoveSite("acme"); err != nil {
		t.Fatal(err)
	}
	// An index in a document root linking would pick, such as web/, makes the
	// root a plain PHP site with an app below it, not a monorepo's root.
	if err := os.MkdirAll(filepath.Join(dir, "web"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(dir, "web"), "index.php", "<?php\n")
	if q, _ := ProjectQuestionsFor(dir); len(q.MonorepoApps) != 0 {
		t.Errorf("a root serving web/index.php names %v, want none", q.MonorepoApps)
	}
	if err := os.RemoveAll(filepath.Join(dir, "web")); err != nil {
		t.Fatal(err)
	}
	// A dev server saved for the root makes it an app itself.
	writeFile(t, dir, ".lerd.yaml", "proxy:\n  port: 3000\n")
	if q, _ := ProjectQuestionsFor(dir); len(q.MonorepoApps) != 0 {
		t.Errorf("a root saved as a dev server names %v, want none", q.MonorepoApps)
	}
}

// lerd link at a monorepo's root links nothing: the root has nothing to serve,
// so it names the apps to link instead, as the dashboard's wizard does.
func TestMonorepoRootNote_stopsALinkAtTheRoot(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "apps", "api"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(dir, "apps", "api"), "artisan", "#!/usr/bin/env php\n")
	if got := monorepoRootNote(dir, nil); !strings.Contains(got, "apps/api") {
		t.Errorf("note = %q, want it to name apps/api", got)
	}
	// A name asks for the root itself to be linked, as before.
	if got := monorepoRootNote(dir, []string{"docs"}); got != "" {
		t.Errorf("with a name the note = %q, want the link to go ahead", got)
	}
	// A root already linked keeps re-linking as it did.
	if err := config.AddSite(config.Site{Name: "acme", Domains: []string{"acme.test"}, Path: dir}); err != nil {
		t.Fatal(err)
	}
	if got := monorepoRootNote(dir, nil); got != "" {
		t.Errorf("for a linked root the note = %q, want the link to go ahead", got)
	}
	if err := config.RemoveSite("acme"); err != nil {
		t.Fatal(err)
	}
	// A folder with nothing lerd knows below it links as before.
	if err := os.RemoveAll(filepath.Join(dir, "apps")); err != nil {
		t.Fatal(err)
	}
	if got := monorepoRootNote(dir, nil); got != "" {
		t.Errorf("for a plain folder the note = %q, want the link to go ahead", got)
	}
}

// project add --yes approves an app's host-proxy dev command as lerd link --yes
// does, so a script or the dashboard can add one without a terminal.
func TestProjectAdd_yesApprovesTheDevCommand(t *testing.T) {
	t.Chdir(t.TempDir())
	prev := linkAssumeYes
	t.Cleanup(func() { linkAssumeYes = prev })
	linkAssumeYes = false
	cmd := NewProjectCmd()
	cmd.SetArgs([]string{"add", "--yes", "--", "orders", "apps/orders"})
	cmd.SetOut(io.Discard)
	cmd.SetErr(io.Discard)
	_ = cmd.Execute()
	if !linkAssumeYes {
		t.Error("project add --yes left host-proxy approval off, want it on as lerd link --yes")
	}
}

// lerd project values merges KEY=VALUE pairs into an app's values; KEY= drops one.
func TestMergeProjectValues(t *testing.T) {
	got, err := mergeProjectValues(map[string]string{"API_URL": "{{api.url}}", "OLD": "x"}, []string{"SHOP_URL={{shop.url}}", "OLD=", "Q=a=b"})
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"API_URL": "{{api.url}}", "SHOP_URL": "{{shop.url}}", "Q": "a=b"}
	if !maps.Equal(got, want) {
		t.Errorf("merged = %v, want %v", got, want)
	}
	for _, bad := range []string{"NOEQUALS", "BAD KEY=1", "=1"} {
		if _, err := mergeProjectValues(nil, []string{bad}); err == nil || !strings.Contains(err.Error(), bad) {
			t.Errorf("%q: err = %v, want it refused and named", bad, err)
		}
	}
}
