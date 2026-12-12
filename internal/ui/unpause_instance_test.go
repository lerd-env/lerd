package ui

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/geodro/lerd/internal/config"
)

// The paused page's Resume posts the host it is shown on, which for an app with
// instances is an instance's domain, its own or one under the app's.
func TestHandleSiteAction_unpauseFromAnInstanceDomain(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, ".lerd.yaml"), []byte("instances:\n  us: {}\n  eu:\n    domains: [europe]\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := config.AddSite(config.Site{Name: "acme", Path: dir, Domains: []string{"acme.test"}, Paused: true}); err != nil {
		t.Fatal(err)
	}
	var resumed []string
	prev := unpauseSite
	unpauseSite = func(name string) error { resumed = append(resumed, name); return nil }
	t.Cleanup(func() { unpauseSite = prev })

	for _, host := range []string{"us.acme.test", "europe.test"} {
		rec := httptest.NewRecorder()
		handleSiteAction(rec, httptest.NewRequest(http.MethodPost, "/api/sites/"+host+"/unpause", nil))
		var resp SiteActionResponse
		_ = json.Unmarshal(rec.Body.Bytes(), &resp)
		if !resp.OK {
			t.Errorf("unpause from %s: %s", host, rec.Body.String())
		}
	}
	if len(resumed) != 2 || resumed[0] != "acme" || resumed[1] != "acme" {
		t.Errorf("resumed %v, want acme twice", resumed)
	}
}
