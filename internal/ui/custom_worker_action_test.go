package ui

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/geodro/lerd/internal/cli"
	"github.com/geodro/lerd/internal/config"
)

func postWorkerAction(t *testing.T, action, body string) SiteActionResponse {
	t.Helper()
	rec := postWorkerActionFrom(t, "127.0.0.1:54321", action, body)
	var resp SiteActionResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("%s: %v (%s)", action, err, rec.Body.String())
	}
	return resp
}

func postWorkerActionFrom(t *testing.T, addr, action, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/api/sites/shop.test/"+action, strings.NewReader(body))
	req.RemoteAddr = addr
	rec := httptest.NewRecorder()
	handleSiteAction(rec, req)
	return rec
}

func linkShop(t *testing.T) string {
	t.Helper()
	prev := cli.StopWorkerEverywhereFn
	cli.StopWorkerEverywhereFn = func(*config.Site, string) {}
	t.Cleanup(func() { cli.StopWorkerEverywhereFn = prev })
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	dir := t.TempDir()
	if err := config.AddSite(config.Site{Name: "shop", Path: dir, Domains: []string{"shop.test"}}); err != nil {
		t.Fatal(err)
	}
	return dir
}

// The command a project worker runs is set from the dashboard, so a remote
// session without full access may not add, edit or remove one.
func TestRemoteSessionCannotWriteProjectWorkers(t *testing.T) {
	dir := linkShop(t)
	if err := config.SetProjectCustomWorker(dir, "long", config.FrameworkWorker{Command: "php artisan queue:work"}); err != nil {
		t.Fatal(err)
	}
	for _, a := range []string{"worker:add", "worker:long:edit", "worker:long:remove"} {
		rec := postWorkerActionFrom(t, "192.168.1.50:40000", a, `{"name":"x","command":"php evil"}`)
		if rec.Code != http.StatusForbidden {
			t.Errorf("%s from a remote address: status %d, want 403", a, rec.Code)
		}
	}
	if got := customWorkerDefs(dir)["long"].Command; got != "php artisan queue:work" {
		t.Errorf("worker changed to %q", got)
	}
}

// queue, schedule, reverb and horizon get their own controls, which carry no
// gear to edit or remove a project worker with.
func TestDashboardRefusesANameWithItsOwnControl(t *testing.T) {
	dir := linkShop(t)
	if r := postWorkerAction(t, "worker:add", `{"name":"schedule","command":"php artisan schedule:work"}`); r.OK {
		t.Fatal("want schedule refused")
	}
	if _, ok := customWorkerDefs(dir)["schedule"]; ok {
		t.Error("schedule was saved")
	}
}

// A worker .lerd.local.yaml defines is changed there, so it gets no gear.
func TestCustomWorkerDefsLeaveOutTheLocalFile(t *testing.T) {
	dir := t.TempDir()
	if err := config.SetProjectCustomWorker(dir, "team", config.FrameworkWorker{Command: "php a"}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".lerd.local.yaml"), []byte("custom_workers:\n  mine:\n    command: php b\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	got := customWorkerDefs(dir)
	if _, ok := got["team"]; !ok {
		t.Errorf("team worker missing: %v", got)
	}
	if _, ok := got["mine"]; ok {
		t.Errorf("local worker offered for editing: %v", got)
	}
}

// A project worker with a tune_command keeps the options gear, so it is not
// offered to the command editor, which would take that gear over.
func TestCustomWorkerDefsLeaveOutTunableWorkers(t *testing.T) {
	dir := t.TempDir()
	tunable := config.FrameworkWorker{Command: "php artisan queue:work --queue=x", TuneCommand: "php artisan queue:work --queue={queue}"}
	if err := config.SetProjectCustomWorker(dir, "tuned", tunable); err != nil {
		t.Fatal(err)
	}
	if _, ok := customWorkerDefs(dir)["tuned"]; ok {
		t.Error("tunable worker offered to the command editor")
	}
}

// A custom container site has no framework; its toggle starts the project's own worker.
func TestSiteWorkerDefFallsBackToTheProject(t *testing.T) {
	dir := t.TempDir()
	if err := config.SetProjectCustomWorker(dir, "jobs", config.FrameworkWorker{Command: "node jobs.js"}); err != nil {
		t.Fatal(err)
	}
	w, ok := siteWorkerDef("", dir, "jobs")
	if !ok || w.Command != "node jobs.js" {
		t.Errorf("got %+v %v, want the project's jobs worker", w, ok)
	}
	// It comes from the project, so a host: true worker still needs approval.
	if !w.ProjectOrigin {
		t.Error("worker read from .lerd.yaml is not marked as project origin")
	}
	if _, ok := siteWorkerDef("", dir, "missing"); ok {
		t.Error("an unknown worker was found")
	}
}

// A worker added from the dashboard lands in .lerd.yaml, comes back in the
// site's custom_workers, and the dashboard can edit and remove it.
func TestDashboardAddsEditsAndRemovesAProjectWorker(t *testing.T) {
	dir := linkShop(t)

	if r := postWorkerAction(t, "worker:add", `{"name":"long","label":"Long","command":"php artisan queue:work --queue=long"}`); !r.OK {
		t.Fatalf("add: %s", r.Error)
	}
	if got := customWorkerDefs(dir)["long"]; got.Command != "php artisan queue:work --queue=long" || got.Label != "Long" {
		t.Fatalf("after add: %+v", got)
	}
	if r := postWorkerAction(t, "worker:add", `{"name":"long","command":"php other"}`); r.OK {
		t.Error("a second add of the same name should be refused")
	}

	if r := postWorkerAction(t, "worker:long:edit", `{"label":"Long","command":"php artisan queue:work --queue=long --timeout=600"}`); !r.OK {
		t.Fatalf("edit: %s", r.Error)
	}
	if got := customWorkerDefs(dir)["long"].Command; got != "php artisan queue:work --queue=long --timeout=600" {
		t.Errorf("after edit: %q", got)
	}

	if r := postWorkerAction(t, "worker:long:remove", ""); !r.OK {
		t.Fatalf("remove: %s", r.Error)
	}
	if _, ok := customWorkerDefs(dir)["long"]; ok {
		t.Error("worker still listed after remove")
	}
}
