package ui

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/geodro/lerd/internal/config"
)

func handOnRequest(path string) *http.Request {
	r := httptest.NewRequest(http.MethodGet, "http://lerd.localhost"+path, nil)
	r.RemoteAddr = "127.0.0.1:5050"
	r.Header.Set("Sec-Fetch-Dest", "iframe")
	return r
}

func installDashboard(t *testing.T, svc *config.CustomService) {
	t.Helper()
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	if err := config.SaveCustomService(svc); err != nil {
		t.Fatal(err)
	}
}

// A dashboard on its own port has no proxy in front of it to wake it, so a
// frame pointed straight at the port of a sleeping one never loads.
func TestHandOnDashboard_wakesBeforeSendingTheFrameOn(t *testing.T) {
	installDashboard(t, &config.CustomService{
		Name: "search-ui", Image: "example/ui", Ports: []string{"8084:80"}, Dashboard: "http://localhost:8084",
	})
	s := stubDashWake(t, true)
	w := httptest.NewRecorder()
	handleDashProxy(w, handOnRequest("/_svc/search-ui/"))
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "Waking up") {
		t.Fatalf("asleep: status %d, want the waking page:\n%s", w.Code, w.Body.String())
	}
	s.ready.Store(true)
	waitFor(t, func() bool { return s.wakes.Load() == 1 && !wakeInProgress("search-ui") })

	dashAsleep = func(string) bool { return false }
	w = httptest.NewRecorder()
	handleDashProxy(w, handOnRequest("/_svc/search-ui/"))
	if got := w.Header().Get("Location"); w.Code != http.StatusFound || got != "http://localhost:8084" {
		t.Fatalf("awake: status %d to %q, want a redirect to the dashboard", w.Code, got)
	}
	if got := w.Header().Get("Cache-Control"); got != "no-store" {
		t.Errorf("Cache-Control = %q, a remembered redirect would skip the next wake", got)
	}
}

func TestHandOnDashboard_keepsWhereItWasHeaded(t *testing.T) {
	cases := []struct{ dashboard, path, want string }{
		{"http://localhost:8084", "/_svc/search-ui/", "http://localhost:8084"},
		{"http://localhost:8084", "/_svc/search-ui/a/b?q=1", "http://localhost:8084/a/b?q=1"},
		{"http://localhost:8084/play?user=lerd", "/_svc/search-ui/", "http://localhost:8084/play?user=lerd"},
		{"http://localhost:8084/play?user=lerd", "/_svc/search-ui/?db=x", "http://localhost:8084/play?db=x"},
		// Whatever the path says, the frame only ever goes to the dashboard's host.
		{"http://localhost:8084", "/_svc/search-ui/@evil.example/", "http://localhost:8084/@evil.example/"},
		{"http://localhost:8084", "/_svc/search-ui//evil.example/", "http://localhost:8084//evil.example/"},
	}
	for _, c := range cases {
		target, err := url.Parse(c.dashboard)
		if err != nil {
			t.Fatal(err)
		}
		r := handOnRequest(c.path)
		if got := handOnURL(r, "search-ui", target); got != c.want {
			t.Errorf("%s on %s = %q, want %q", c.path, c.dashboard, got, c.want)
		}
	}
}

func TestDashboardHandedOn(t *testing.T) {
	cases := map[string]struct {
		svc  config.CustomService
		want bool
	}{
		"own loopback port":  {config.CustomService{Dashboard: "http://localhost:8084"}, true},
		"opens in a new tab": {config.CustomService{Dashboard: "http://localhost:8084", DashboardExternal: true}, false},
		"somewhere else":     {config.CustomService{Dashboard: "https://search.example.com"}, false},
		"none":               {config.CustomService{}, false},
	}
	for name, c := range cases {
		c.svc.Name = "search-ui"
		if got := dashboardHandedOn(&c.svc); got != c.want {
			t.Errorf("%s: %v, want %v", name, got, c.want)
		}
	}
	dashLastPing = map[string]time.Time{}
}
