package config

import (
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

const valuesRoot = "project: acme\napps:\n" +
	"  edge:\n    path: apps/edge\n    entry: true\n    env_overrides:\n" +
	"      WEB: \"{{web.url}}\"\n      EU: \"{{server.eu.url}}\"\n      EU_HOST: \"{{server.eu.domain}}\"\n      SELF: \"{{scheme}}://{{domain}}/x\"\n" +
	"  web:\n    path: apps/web\n" +
	"  server:\n    path: apps/server\n"

// Each value names the app it points at by that app's own scheme and domain,
// so a secured app reads https beside a plain one's http.
func TestProjectAppValues_namesEachAppByItsOwnURL(t *testing.T) {
	setConfigDir(t)
	dir := writeProjectRoot(t, valuesRoot, "apps/edge", "apps/web", "apps/server")
	writeProjectFile(t, filepath.Join(dir, "apps/server"), ".lerd.yaml", "instances:\n  eu: {}\n")
	edge := Site{Name: "acme-edge", Domains: []string{"acme.test"}, Path: filepath.Join(dir, "apps/edge"), Project: "acme"}
	for _, s := range []Site{
		edge,
		{Name: "acme-web", Domains: []string{"web.acme.test"}, Path: filepath.Join(dir, "apps/web"), Project: "acme"},
		{Name: "acme-server", Domains: []string{"server.acme.test"}, Path: filepath.Join(dir, "apps/server"), Project: "acme", Secured: true},
	} {
		if err := AddSite(s); err != nil {
			t.Fatal(err)
		}
	}

	got, err := ProjectAppValues(edge)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		"WEB":     "http://web.acme.test",
		"EU":      "https://eu.server.acme.test",
		"EU_HOST": "eu.server.acme.test",
		"SELF":    "http://acme.test/x",
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("values = %v, want %v", got, want)
	}

	// A change the registry does not hold yet, such as an unsecure in flight,
	// is read from the site handed in.
	server, _ := FindSite("acme-server")
	server.Secured = false
	got, _ = ProjectAppValues(edge, *server)
	if got["EU"] != "http://eu.server.acme.test" {
		t.Errorf("EU with server unsecured = %q, want http", got["EU"])
	}

	// nginx off the default ports puts its port in each URL, as SiteURL does.
	useNginxPorts(t, 18080, 18443)
	got, _ = ProjectAppValues(edge)
	if got["WEB"] != "http://web.acme.test:18080" || got["EU"] != "https://eu.server.acme.test:18443" {
		t.Errorf("values on ports 18080/18443 = %v, want each URL with its port", got)
	}
}

// The root cannot pick an app's database: its connection keys are dropped, as
// an app's own env_overrides and an instance's values drop them.
func TestProjectAppValues_leavesTheDatabaseToTheApp(t *testing.T) {
	setConfigDir(t)
	root := "project: acme\napps:\n  edge:\n    path: apps/edge\n    entry: true\n    env_overrides:\n      DB_DATABASE: other_db\n      APP_NAME: Edge\n"
	dir := writeProjectRoot(t, root, "apps/edge")
	edge := Site{Name: "acme-edge", Domains: []string{"acme.test"}, Path: filepath.Join(dir, "apps/edge"), Project: "acme"}
	if err := AddSite(edge); err != nil {
		t.Fatal(err)
	}
	got, err := ProjectAppValues(edge)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, map[string]string{"APP_NAME": "Edge"}) {
		t.Errorf("values = %v, want APP_NAME alone", got)
	}
}

func TestProjectAppValues_noneOutsideAProject(t *testing.T) {
	setConfigDir(t)
	got, err := ProjectAppValues(Site{Name: "blog", Path: t.TempDir()})
	if got != nil || err != nil {
		t.Errorf("ProjectAppValues = %v, %v, want none", got, err)
	}
}

func TestProjectRoot_validateRefusesAValueItCannotResolve(t *testing.T) {
	cases := map[string]struct{ value, want string }{
		"unknown app":      {"{{api.url}}", "{{api.url}} names no app of project"},
		"unknown instance": {"{{server.ap.url}}", "{{server.ap.url}} names no instance of app server"},
		"a worktree's":     {"{{branch}}", "{{branch}} is not a placeholder"},
		"a typo":           {"{{web.uri}}", "{{web.uri}} is not a placeholder"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			yaml := strings.Replace(valuesRoot, "\"{{web.url}}\"", "\""+c.value+"\"", 1)
			dir := writeProjectRoot(t, yaml, "apps/edge", "apps/web", "apps/server")
			writeProjectFile(t, filepath.Join(dir, "apps/server"), ".lerd.yaml", "instances:\n  eu: {}\n")
			root, err := LoadProjectRoot(dir)
			if err != nil {
				t.Fatal(err)
			}
			if err := root.Validate(dir); err == nil || !strings.Contains(err.Error(), c.want) {
				t.Errorf("Validate = %v, want an error containing %q", err, c.want)
			}
		})
	}
}

// A value naming an app that is not linked is left out rather than written as
// its placeholder, the others still resolve, and the first key's error is kept.
func TestProjectAppValues_leavesOutAValueItCannotResolve(t *testing.T) {
	setConfigDir(t)
	dir := writeProjectRoot(t, valuesRoot, "apps/edge", "apps/web", "apps/server")
	edge := Site{Name: "acme-edge", Domains: []string{"acme.test"}, Path: filepath.Join(dir, "apps/edge"), Project: "acme"}
	if err := AddSite(edge); err != nil {
		t.Fatal(err)
	}
	got, err := ProjectAppValues(edge)
	if want := map[string]string{"SELF": "http://acme.test/x"}; !reflect.DeepEqual(got, want) {
		t.Errorf("values = %v, want %v", got, want)
	}
	if err == nil || !strings.HasPrefix(err.Error(), "EU: {{server.eu.url}}: app server is not linked") {
		t.Errorf("err = %v, want the first key's", err)
	}
}

// An instance takes its app's project values in the slot of the app's own
// env_overrides, the root winning as in the env file, so a value naming another
// app is not replaced by the instance's own URL.
func TestSiteInstanceValues_takeTheProjectValues(t *testing.T) {
	setConfigDir(t)
	root := "project: acme\napps:\n" +
		"  edge:\n    path: apps/edge\n    entry: true\n" +
		"  web:\n    path: apps/web\n    env_overrides:\n      API: \"{{server.url}}\"\n" +
		"  server:\n    path: apps/server\n    env_overrides:\n      APP_URL: \"{{web.url}}\"\n      SELF: \"{{domain}}\"\n"
	dir := writeProjectRoot(t, root, "apps/edge", "apps/web", "apps/server")
	writeProjectFile(t, filepath.Join(dir, "apps/server"), ".lerd.yaml", "env_overrides:\n  APP_URL: http://own.test\n  OWN: mine\ninstances:\n  eu: {}\n")
	writeProjectFile(t, filepath.Join(dir, "apps/web"), ".lerd.yaml", "instances:\n  us: {}\n")
	server := Site{Name: "acme-server", Domains: []string{"server.acme.test"}, Path: filepath.Join(dir, "apps/server"), Project: "acme"}
	web := Site{Name: "acme-web", Domains: []string{"web.acme.test"}, Path: filepath.Join(dir, "apps/web"), Project: "acme"}
	for _, s := range []Site{server, web} {
		if err := AddSite(s); err != nil {
			t.Fatal(err)
		}
	}
	inst, err := server.Instance("eu")
	if err != nil {
		t.Fatal(err)
	}
	got := server.InstanceValues(inst)
	if got["APP_URL"] != "http://web.acme.test" || got["SELF"] != "eu.server.acme.test" || got["OWN"] != "mine" {
		t.Errorf("APP_URL = %q, SELF = %q, OWN = %q, want web's URL, the instance's domain and the app's own value", got["APP_URL"], got["SELF"], got["OWN"])
	}
	// An app with no env_overrides of its own takes them too.
	us, err := web.Instance("us")
	if err != nil {
		t.Fatal(err)
	}
	if got := web.InstanceValues(us)["API"]; got != "http://server.acme.test" {
		t.Errorf("web's instance API = %q, want server's URL", got)
	}
}

// A SQLite app checks each instance's file through its values, which may name
// one of its own instances or, through another SQLite app, come back to it, so
// naming an instance's address must not run those checks again.
func TestProjectAppValues_nameASQLiteInstanceWithoutRecursing(t *testing.T) {
	for name, values := range map[string][2]string{
		"its own instance":       {"      EU: \"{{server.eu.url}}\"\n", ""},
		"each other's instances": {"      WEB_US: \"{{web.us.url}}\"\n", "      EU: \"{{server.eu.url}}\"\n"},
	} {
		t.Run(name, func(t *testing.T) {
			setConfigDir(t)
			installStoreFramework(t, acmeWithSQLite())
			root := "project: acme\napps:\n" +
				"  server:\n    path: apps/server\n    entry: true\n    env_overrides:\n      KEEP: x\n" + values[0] +
				"  web:\n    path: apps/web\n    env_overrides:\n      KEEP: x\n" + values[1]
			dir := writeProjectRoot(t, root, "apps/server", "apps/web")
			var sites []Site
			for _, app := range []string{"server", "web"} {
				appDir := filepath.Join(dir, "apps", app)
				writeProjectFile(t, appDir, "acme.lock", "")
				writeProjectFile(t, appDir, ".env", "DB_CONNECTION=sqlite\n")
				writeProjectFile(t, appDir, ".lerd.yaml", "instances:\n  eu:\n    env_overrides: {DB_DATABASE: \"database/{{instance}}.sqlite\"}\n  us:\n    env_overrides: {DB_DATABASE: \"database/{{instance}}.sqlite\"}\n")
				s := Site{Name: "acme-" + app, Domains: []string{app + ".acme.test"}, Path: appDir, Project: "acme"}
				if err := AddSite(s); err != nil {
					t.Fatal(err)
				}
				sites = append(sites, s)
			}
			for _, s := range sites {
				all, err := s.Instances()
				if err != nil || len(all) != 2 {
					t.Fatalf("%s: instances = %v, err = %v", s.Name, InstanceNames(all), err)
				}
				got := s.InstanceValues(all[0])
				if got["EU"] != "" && got["EU"] != "http://eu.server.acme.test" || got["WEB_US"] != "" && got["WEB_US"] != "http://us.web.acme.test" {
					t.Errorf("%s's eu: EU = %q, WEB_US = %q", s.Name, got["EU"], got["WEB_US"])
				}
			}
		})
	}
}
