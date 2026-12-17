package cli

import (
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
	if _, err := AddAppToProject(site, "edge", "apps/api"); err == nil || !strings.Contains(err.Error(), "the name the entry") {
		t.Errorf("err = %v, want the entry's name refused", err)
	}
	got, err := AddAppToProject(site, "api", "apps/api")
	if err != nil {
		t.Fatal(err)
	}
	root, _ := config.LoadProjectRoot(dir)
	if got != dir || root == nil || root.Project != "shop" || root.Domain != "store" || root.Entry() != "edge" || root.Apps["edge"].Path != "apps/edge" || root.Apps["api"].Path != "apps/api" {
		t.Errorf("root at %s = %+v, want project shop on store with edge the entry and api", got, root)
	}
}
