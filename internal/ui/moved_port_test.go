package ui

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/geodro/lerd/internal/config"
)

func moveUIPorts(t *testing.T) {
	t.Helper()
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	cfg, err := config.LoadGlobal()
	if err != nil {
		t.Fatal(err)
	}
	cfg.Nginx.HTTPPort, cfg.Nginx.HTTPSPort = 18080, 18443
	if err := config.SaveGlobal(cfg); err != nil {
		t.Fatal(err)
	}
}

// The dashboard on the vhost calls :7073 across origins, so its origin has to be
// let in with the port nginx moved to, and no other port on the same name.
func TestDashboardOrigin_FollowsAMovedPort(t *testing.T) {
	moveUIPorts(t)
	for origin, want := range map[string]bool{
		"http://lerd.localhost:18080":              true,
		"https://lerd.localhost:18443":             true,
		"http://127.0.0.1:7073":                    true,
		"http://lerd.localhost:3000":               false,
		"http://lerd.localhost":                    false,
		"https://demo.test:18443":                  false,
		"http://evil.example:18080":                false,
		"null":                                     false,
		"http://lerd.localhost.evil.example:18080": false,
		"": false,
	} {
		req := httptest.NewRequest(http.MethodPost, "/api/sites", nil)
		req.Header.Set("Origin", origin)
		req.Header.Set("Sec-Fetch-Site", "cross-site")
		if got := passesCSRF(req); got != want {
			t.Errorf("a request from %q passes = %v, want %v", origin, got, want)
		}
		rec := httptest.NewRecorder()
		withCORS(func(http.ResponseWriter, *http.Request) {})(rec, req)
		if got := rec.Header().Get("Access-Control-Allow-Origin") != ""; got != want {
			t.Errorf("%q gets a CORS answer = %v, want %v", origin, got, want)
		}
	}
}

// The page opened on :7073 asks here where to move to.
func TestAccessMode_NamesTheDashboardAddress(t *testing.T) {
	moveUIPorts(t)
	rec := httptest.NewRecorder()
	handleAccessMode(rec, httptest.NewRequest(http.MethodGet, "/api/access-mode", nil))
	var got map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got["dashboard_url"] != "http://lerd.localhost:18080" {
		t.Errorf("dashboard_url = %v", got["dashboard_url"])
	}
}

func TestSiteURLPort_IsOnlyNamedOffTheDefault(t *testing.T) {
	t.Run("default", func(t *testing.T) {
		t.Setenv("XDG_CONFIG_HOME", t.TempDir())
		if a, b := siteURLPort(true), siteURLPort(false); a != 0 || b != 0 {
			t.Errorf("got %d and %d", a, b)
		}
	})
	t.Run("moved", func(t *testing.T) {
		moveUIPorts(t)
		if a, b := siteURLPort(true), siteURLPort(false); a != 18443 || b != 18080 {
			t.Errorf("got %d and %d", a, b)
		}
	})
}
