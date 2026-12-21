package ui

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/geodro/lerd/internal/config"
)

// moveUIPorts puts nginx on 18080 and 18443 for the test.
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

// The paused page runs on the site's own address, so it can only tell that the
// resume worked when the answer lets that address read it, and no other may.
func TestUnpause_AnswersTheSitesOwnPausedPage(t *testing.T) {
	const unpause = "/api/sites/shop.test/unpause"
	for _, tc := range []struct {
		name, method, path, origin string
		moved, want                bool
	}{
		{"the secured page", http.MethodPost, unpause, "https://shop.test", false, true},
		{"the plain page", http.MethodPost, unpause, "http://shop.test", false, true},
		{"a worktree's page", http.MethodPost, "/api/sites/eu.shop.test/unpause", "https://eu.shop.test", false, true},
		{"the page on a moved port", http.MethodPost, unpause, "https://shop.test:18443", true, true},
		{"another port on the site's name", http.MethodPost, unpause, "https://shop.test:3000", false, false},
		{"another site", http.MethodPost, unpause, "https://blog.test", false, false},
		{"a lookalike name", http.MethodPost, unpause, "https://shop.test.evil.example", false, false},
		{"a sandboxed page", http.MethodPost, unpause, "null", false, false},
		{"no origin", http.MethodPost, unpause, "", false, false},
		{"another action of the same site", http.MethodPost, "/api/sites/shop.test/env", "https://shop.test", false, false},
		{"a deeper path", http.MethodPost, "/api/sites/shop.test/env/unpause", "https://shop.test", false, false},
		{"a preflight", http.MethodOptions, unpause, "https://shop.test", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("XDG_CONFIG_HOME", t.TempDir())
			if tc.moved {
				moveUIPorts(t)
			}
			req := httptest.NewRequest(tc.method, tc.path, nil)
			req.Header.Set("Origin", tc.origin)
			rec := httptest.NewRecorder()
			withCORS(func(http.ResponseWriter, *http.Request) {})(rec, req)
			got := rec.Header().Get("Access-Control-Allow-Origin")
			if want := map[bool]string{true: tc.origin}[tc.want]; got != want {
				t.Errorf("allowed origin = %q, want %q", got, want)
			}
			if got != "" && rec.Header().Get("Access-Control-Allow-Headers") != "" {
				t.Error("a site was given the dashboard's own headers")
			}
		})
	}
}
