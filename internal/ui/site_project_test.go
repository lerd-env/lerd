package ui

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/geodro/lerd/internal/config"
)

// The project dialog reads the apps the root lists, the root's full path among
// them, and each change writes the root and streams lerd link there, while a
// change the link would refuse writes nothing and links nothing.
func TestSiteProjectActions(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range []string{"edge", "web", "api"} {
		if err := os.MkdirAll(filepath.Join(dir, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	rootFile := filepath.Join(dir, ".lerd.yaml")
	if err := os.WriteFile(rootFile, []byte("project: acme\napps:\n  edge:\n    path: edge\n    entry: true\n    env_overrides:\n      WEB: \"{{web.url}}\"\n  web:\n    path: web\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := config.AddSite(config.Site{Name: "acme-web", Path: filepath.Join(dir, "web"), Domains: []string{"web.acme.test"}, Project: "acme"}); err != nil {
		t.Fatal(err)
	}
	var linkedAt []string
	prev := applyProjectRootFn
	applyProjectRootFn = func(d string, out io.Writer) error {
		io.WriteString(out, "App edge\n") //nolint:errcheck
		linkedAt = append(linkedAt, d)
		return nil
	}
	t.Cleanup(func() { applyProjectRootFn = prev })

	req := httptest.NewRequest(http.MethodGet, "/api/sites/web.acme.test/project", nil)
	req.RemoteAddr = "127.0.0.1:54321"
	rec := httptest.NewRecorder()
	handleSiteAction(rec, req)
	var got ProjectResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("%v (%s)", err, rec.Body.String())
	}
	if got.Root != rootFile || len(got.Apps) != 2 || got.Apps[0].Name != "edge" || !got.Apps[0].Entry || got.Apps[0].Values["WEB"] != "{{web.url}}" || got.Apps[1].Site != "acme-web" {
		t.Errorf("project = %+v, want the root's path and its apps, the entry first with its values", got)
	}

	if body := postRaw(t, "/api/sites/web.acme.test/project:app-add?name=api&path=api"); !strings.Contains(body, "App edge") || !strings.Contains(body, `"ok":true`) {
		t.Errorf("add streamed %q, want the link's output and done", body)
	}
	data, _ := os.ReadFile(rootFile)
	if !strings.Contains(string(data), "  api:\n    path: api\n") || len(linkedAt) != 1 || linkedAt[0] != dir {
		t.Errorf("root = %s, linked at %v, want api listed and the link run at the root", data, linkedAt)
	}

	before, _ := os.ReadFile(rootFile)
	for _, url := range []string{
		"/api/sites/web.acme.test/project:app-remove?name=edge",
		"/api/sites/web.acme.test/project:app-remove?name=web",
		"/api/sites/web.acme.test/project:app-add?name=..%2Fx&path=api",
	} {
		if res := postSiteAction(t, url); res.Error == "" {
			t.Errorf("%s: want it refused", url)
		}
	}
	if after, _ := os.ReadFile(rootFile); string(after) != string(before) || len(linkedAt) != 1 {
		t.Errorf("a refused change wrote the root or linked: %s", after)
	}

	// A new entry is lerd project entry's to apply at the root, which may relink.
	var switched []string
	prevSwitch := switchProjectEntryFn
	switchProjectEntryFn = func(d, name string, _ io.Writer) error { switched = append(switched, d, name); return nil }
	t.Cleanup(func() { switchProjectEntryFn = prevSwitch })
	if body := postRaw(t, "/api/sites/web.acme.test/project:entry?name=web"); !strings.Contains(body, `"ok":true`) || strings.Join(switched, " ") != dir+" web" {
		t.Errorf("entry streamed %q, switched %v, want lerd project entry web run at the root", body, switched)
	}
}

// An app added to a site in no project starts one, the site its entry on the
// domain it has, and links it at the root.
func TestSiteProjectAppAdd_startsAProject(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "api"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := config.AddSite(config.Site{Name: "shop", Path: dir, Domains: []string{"shop.test"}}); err != nil {
		t.Fatal(err)
	}
	var linkedAt []string
	prev := applyProjectRootFn
	applyProjectRootFn = func(d string, _ io.Writer) error { linkedAt = append(linkedAt, d); return nil }
	t.Cleanup(func() { applyProjectRootFn = prev })

	if body := postRaw(t, "/api/sites/shop.test/project:app-add?name=api&path=api"); !strings.Contains(body, `"ok":true`) {
		t.Fatalf("add streamed %q, want done", body)
	}
	root, err := config.LoadProjectRoot(dir)
	if err != nil || root == nil || root.Project != "shop" || root.Entry() != filepath.Base(dir) || !root.RootIsEntry() || root.Apps["api"].Path != "api" {
		t.Errorf("root = %+v, %v, want project shop with the site at the root as its entry and api", root, err)
	}
	if len(linkedAt) != 1 || linkedAt[0] != dir {
		t.Errorf("linked at %v, want the root", linkedAt)
	}
}

// A site in no project is told where one would start, the repository's root,
// so the dashboard can browse for its apps there.
func TestSiteProject_namesWhereAProjectWouldStart(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	parent, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(parent, "storefront")
	for _, d := range []string{"apps/api", "apps/admin"} {
		if err := os.MkdirAll(filepath.Join(dir, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if out, err := exec.Command("git", "init", "-q", dir).CombinedOutput(); err != nil {
		t.Fatalf("git init: %v %s", err, out)
	}
	if err := config.AddSite(config.Site{Name: "api", Path: filepath.Join(dir, "apps/api"), Domains: []string{"api.test"}}); err != nil {
		t.Fatal(err)
	}
	prev := applyProjectRootFn
	applyProjectRootFn = func(string, io.Writer) error { return nil }
	t.Cleanup(func() { applyProjectRootFn = prev })

	rec := httptest.NewRecorder()
	handleSiteProject(rec, httptest.NewRequest(http.MethodGet, "/api/sites/api.test/project", nil), "api.test")
	var got ProjectResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || got.Dir != dir || got.Project != "" {
		t.Errorf("GET = %s, want the repository as dir and no project", rec.Body.String())
	}
}
