package ui

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/geodro/lerd/internal/config"
)

func postWorkerAction(t *testing.T, action, body string) SiteActionResponse {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/api/sites/shop.test/"+action, strings.NewReader(body))
	req.RemoteAddr = "127.0.0.1:54321"
	rec := httptest.NewRecorder()
	handleSiteAction(rec, req)
	var resp SiteActionResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("%s: %v (%s)", action, err, rec.Body.String())
	}
	return resp
}

// A worker added from the dashboard lands in .lerd.yaml, comes back in the
// site's custom_workers, and the dashboard can edit and remove it.
func TestDashboardAddsEditsAndRemovesAProjectWorker(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	dir := t.TempDir()
	if err := config.AddSite(config.Site{Name: "shop", Path: dir, Domains: []string{"shop.test"}}); err != nil {
		t.Fatal(err)
	}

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
