package config

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func writeProjectRoot(t *testing.T, yaml string, appDirs ...string) string {
	t.Helper()
	dir := t.TempDir()
	for _, d := range appDirs {
		if err := os.MkdirAll(filepath.Join(dir, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, ".lerd.yaml"), []byte(yaml), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

// An app's own .lerd.yaml declares no project, so lerd keeps linking it as one site.
func TestLoadProjectRoot_nilForAnApp(t *testing.T) {
	dir := writeProjectRoot(t, "php_version: \"8.5\"\nproxy: {command: pnpm dev, port: 8788}\n")
	root, err := LoadProjectRoot(dir)
	if err != nil || root != nil {
		t.Fatalf("LoadProjectRoot = %v, %v, want nil", root, err)
	}
}

func TestProjectRoot_entryFirstThenByName(t *testing.T) {
	dir := writeProjectRoot(t, "project: acme\napps:\n  web: {path: apps/web}\n  server: {path: apps/server}\n  edge: {path: apps/edge, entry: true}\n",
		"apps/web", "apps/server", "apps/edge")
	root, err := LoadProjectRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := root.Validate(dir); err != nil {
		t.Fatal(err)
	}
	if got := root.AppNames(); !reflect.DeepEqual(got, []string{"edge", "server", "web"}) {
		t.Errorf("AppNames = %v, want the entry edge first", got)
	}
	if got := root.SiteName("server"); got != "acme-server" {
		t.Errorf("SiteName(server) = %q, want acme-server", got)
	}
	if got := root.AppDir(dir, "server"); got != filepath.Join(dir, "apps", "server") {
		t.Errorf("AppDir(server) = %q", got)
	}
	if got := root.PrimaryDomain("test"); got != "acme.test" {
		t.Errorf("PrimaryDomain = %q, want the project name under the TLD", got)
	}
	root.Domain = "Shop.test"
	if got := root.PrimaryDomain("test"); got != "shop.test" {
		t.Errorf("PrimaryDomain with domain Shop.test = %q, want shop.test", got)
	}
}

func TestProjectRoot_validateRefusesWhatItCannotLink(t *testing.T) {
	cases := map[string]struct{ yaml, want string }{
		"no entry":       {"project: acme\napps:\n  web: {path: web}\n  api: {path: api}\n", "exactly one app with entry: true, found 0"},
		"two entries":    {"project: acme\napps:\n  web: {path: web, entry: true}\n  api: {path: api, entry: true}\n", "found 2"},
		"outside":        {"project: acme\napps:\n  web: {path: ../web, entry: true}\n", "apps.web: path \"../web\""},
		"the root":       {"project: acme\napps:\n  web: {path: web, entry: true}\n  api: {path: .}\n", "apps.api: path \".\" is the project's root, which only the entry app can be"},
		"missing dir":    {"project: acme\napps:\n  web: {path: web, entry: true}\n  ui: {path: ui}\n", "apps.ui: ui is not a directory"},
		"shared path":    {"project: acme\napps:\n  web: {path: web, entry: true}\n  www: {path: ./web}\n", "both name web"},
		"bad app name":   {"project: acme\napps:\n  Web: {path: web, entry: true}\n", "apps.Web"},
		"bad project":    {"project: Acme Co\napps:\n  web: {path: web, entry: true}\n", "project \"Acme Co\""},
		"no apps":        {"project: acme\n", "lists no apps"},
		"slashed domain": {"project: acme\ndomain: a/b\napps:\n  web: {path: web, entry: true}\n", "domain \"a/b\""},
		"bad site":       {"project: acme\napps:\n  web: {path: web, entry: true, site: \"a/b\"}\n", "apps.web: site \"a/b\""},
		"shared site":    {"project: acme\napps:\n  web: {path: web, entry: true, site: shop}\n  api: {path: api, site: shop}\n", "both name site shop"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			dir := writeProjectRoot(t, c.yaml, "web", "api")
			root, err := LoadProjectRoot(dir)
			if err != nil {
				t.Fatal(err)
			}
			err = root.Validate(dir)
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Errorf("Validate = %v, want an error containing %q", err, c.want)
			}
		})
	}
}

// The checks on an app's path follow symlinks, so one cannot lead outside the
// project or onto another app's directory.
func TestProjectRoot_validateFollowsSymlinks(t *testing.T) {
	dir := writeProjectRoot(t, "project: acme\napps:\n  web: {path: web, entry: true}\n  api: {path: apps/api}\n", "web", "apps")
	if err := os.Symlink(t.TempDir(), filepath.Join(dir, "apps", "api")); err != nil {
		t.Fatal(err)
	}
	root, err := LoadProjectRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := root.Validate(dir); err == nil || !strings.Contains(err.Error(), `apps.api: path "apps/api" must name a directory inside the project`) {
		t.Errorf("Validate = %v, want apps/api refused", err)
	}
	if err := os.Remove(filepath.Join(dir, "apps", "api")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(dir, "web"), filepath.Join(dir, "apps", "api")); err != nil {
		t.Fatal(err)
	}
	if err := root.Validate(dir); err == nil || !strings.Contains(err.Error(), "apps.api and apps.web both name web") {
		t.Errorf("Validate = %v, want two apps on one directory refused", err)
	}
	if err := os.Remove(filepath.Join(dir, "apps", "api")); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "src", "api"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(dir, "src", "api"), filepath.Join(dir, "apps", "api")); err != nil {
		t.Fatal(err)
	}
	if err := root.Validate(dir); err != nil {
		t.Errorf("Validate = %v, want a symlink inside the project accepted", err)
	}
}

// .lerd.local.yaml changes only the values of an app it names, as it does an instance's.
func TestLoadProjectRoot_localFileSetsOneValueOfAnApp(t *testing.T) {
	dir := writeProjectRoot(t, "project: acme\napps:\n  web:\n    path: apps/web\n    entry: true\n    env_overrides: {A: one, B: two}\n", "apps/web")
	if err := os.WriteFile(LocalOverridePath(dir), []byte("apps:\n  web:\n    env_overrides: {B: mine}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	root, err := LoadProjectRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	want := ProjectApp{Path: "apps/web", Entry: true, EnvOverrides: map[string]string{"A": "one", "B": "mine"}}
	if got := root.Apps["web"]; !reflect.DeepEqual(got, want) {
		t.Errorf("web = %+v, want %+v", got, want)
	}
}

func TestFindProjectRoot_walksUpToTheProjectThatNamesIt(t *testing.T) {
	dir := writeProjectRoot(t, "project: acme\napps:\n  server: {path: apps/server, entry: true}\n", "apps/server")
	got, root := FindProjectRoot(filepath.Join(dir, "apps", "server"), "acme")
	if got != dir || root == nil || root.Project != "acme" {
		t.Errorf("FindProjectRoot = %q, %v, want %q", got, root, dir)
	}
	if got, _ := FindProjectRoot(filepath.Join(dir, "apps", "server"), "other"); got != "" {
		t.Errorf("FindProjectRoot for another project = %q, want none", got)
	}
}

// A root that is its entry app's directory keeps the project's keys, ahead of
// the app's own, through every save of the app's config, and is found as the
// project's root from the entry itself.
func TestSaveProjectConfig_keepsTheKeysOfARootThatIsTheEntry(t *testing.T) {
	dir := writeProjectRoot(t, "php_version: \"8.4\"\nproject: acme\napps:\n  acme: {path: ., entry: true}\n  web: {path: web}\n", "web")
	cfg, err := LoadProjectConfig(dir)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Domains = []string{"acme"}
	if err := SaveProjectConfig(dir, cfg); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(filepath.Join(dir, ".lerd.yaml"))
	if !strings.HasPrefix(string(data), "project: acme\napps:\n") || !strings.Contains(string(data), "domains:\n  - acme\n") {
		t.Errorf(".lerd.yaml =\n%s\nwant the project's keys first and the domain saved", data)
	}
	got, root := FindProjectRoot(dir, "acme")
	if got != dir || root == nil || root.Validate(dir) != nil {
		t.Errorf("FindProjectRoot from the entry = %q, %v, want the root itself, valid", got, root)
	}
}

// A taken-over site keeps a name any linked site may have, such as one with an
// underscore or longer than an app's label.
func TestProjectRoot_validateAcceptsAnyLinkedSiteName(t *testing.T) {
	long := "my_app_" + strings.Repeat("x", 60)
	dir := writeProjectRoot(t, "project: acme\napps:\n  web: {path: web, entry: true, site: "+long+"}\n", "web")
	root, err := LoadProjectRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := root.Validate(dir); err != nil {
		t.Errorf("Validate = %v, want the site name accepted", err)
	}
}
