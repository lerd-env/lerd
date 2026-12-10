package ui

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/geodro/lerd/internal/config"
)

// The dashboard's settings window saves thin events typed as free text, keeps
// them when a request does not mention them, and clears them when it sends
// them empty.
func TestStripeConfigAction_ThinEvents(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, ".env"), []byte("STRIPE_SECRET=sk_test_x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := config.AddSite(config.Site{Name: "thinshop", Path: dir, Domains: []string{"thinshop.test"}}); err != nil {
		t.Fatal(err)
	}
	save := func(q url.Values) SiteActionResponse {
		t.Helper()
		rec := httptest.NewRecorder()
		handleSiteAction(rec, httptest.NewRequest(http.MethodPost, "/api/sites/thinshop.test/stripe:config?"+q.Encode(), nil))
		var resp SiteActionResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatalf("decoding %q: %v", rec.Body.String(), err)
		}
		return resp
	}
	want := func(step string, forward config.StripeForward) {
		t.Helper()
		got, err := config.ResolveStripeForward(dir, "", "")
		if err != nil || !reflect.DeepEqual(got, forward) {
			t.Errorf("%s: got %+v, %v, want %+v", step, got, err, forward)
		}
	}
	both := config.StripeForward{URL: "/webhook", ThinURL: "/thin", ThinEvents: []string{"v2.core.account.created", "v2.core.account.updated"}}

	if r := save(url.Values{"path": {"/webhook"}, "thin_events": {" v2.core.account.created,\n v2.core.account.updated, "}, "thin_path": {"/thin"}}); !r.OK {
		t.Fatalf("save: %s", r.Error)
	}
	want("saved", both)
	if r := save(url.Values{"path": {"/webhook"}}); !r.OK {
		t.Fatalf("path only: %s", r.Error)
	}
	want("path only", both)
	if r := save(url.Values{"path": {"/webhook"}, "thin_path": {"/webhook"}, "project_name": {"acme"}}); r.OK || r.Error == "" {
		t.Error("accepted one route for both kinds of event")
	}
	if got := config.StripeProjectName(dir); got != "" {
		t.Errorf("a refused save still set the project to %q", got)
	}
	if r := save(url.Values{"path": {"/webhook"}, "thin_events": {""}, "thin_path": {""}}); !r.OK {
		t.Fatalf("clear: %s", r.Error)
	}
	want("cleared", config.StripeForward{URL: "/webhook"})
}
