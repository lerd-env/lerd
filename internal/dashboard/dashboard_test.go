package dashboard

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/geodro/lerd/internal/config"
)

// Serving is what "is lerd up?" resolves to for the callers that start it when
// the answer is no, so it has to follow the vhost and nothing else.
func TestServingFollowsTheVhostProbe(t *testing.T) {
	orig := probe
	t.Cleanup(func() { probe = orig })

	var asked string
	probe = func(base string) bool { asked = base; return true }
	if !Serving() {
		t.Error("Serving() = false when the vhost answers")
	}
	if asked != VhostURL() {
		t.Errorf("probed %q, want %q", asked, VhostURL())
	}

	probe = func(string) bool { return false }
	if Serving() {
		t.Error("Serving() = true when the vhost is down")
	}
}

func TestURLPrefersVhostWhenItServes(t *testing.T) {
	orig := probe
	t.Cleanup(func() { probe = orig })
	probe = func(string) bool { return true }

	if got := URL(); got != VhostURL() {
		t.Errorf("URL() = %q, want %q", got, VhostURL())
	}
}

// A stopped stack has no nginx, so the vhost is refused and the only page the
// user can still reach is lerd-ui's own port.
func TestURLFallsBackToDirectPortWhenVhostIsDown(t *testing.T) {
	orig := probe
	t.Cleanup(func() { probe = orig })
	probe = func(string) bool { return false }

	if got := URL(); got != DirectURL {
		t.Errorf("URL() = %q, want %q", got, DirectURL)
	}
}

func TestServingAsksForTheDashboardPage(t *testing.T) {
	var path string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path = r.URL.Path
	}))
	defer srv.Close()

	if !serving(srv.URL) {
		t.Fatal("serving() = false for a responding server")
	}
	if path != "/" {
		t.Errorf("probed %q, want /", path)
	}
}

func TestServingIsFalseForAnUnreachableHost(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	url := srv.URL
	srv.Close()

	if serving(url) {
		t.Error("serving() = true for a closed server")
	}
}

func TestServingIsFalseWhenTheProxyErrors(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer srv.Close()

	if serving(srv.URL) {
		t.Error("serving() = true for a 502")
	}
}

// Off port 80 http://lerd.localhost is whatever else the machine serves there.
func TestVhostURL_NamesAMovedPort(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	if got := VhostURL(); got != "http://lerd.localhost" {
		t.Errorf("on 80 = %q", got)
	}
	cfg, err := config.LoadGlobal()
	if err != nil {
		t.Fatal(err)
	}
	cfg.Nginx.HTTPPort, cfg.Nginx.HTTPSPort = 18080, 18443
	if err := config.SaveGlobal(cfg); err != nil {
		t.Fatal(err)
	}
	if got := VhostURL(); got != "http://lerd.localhost:18080" {
		t.Errorf("on 18080 = %q", got)
	}
}
