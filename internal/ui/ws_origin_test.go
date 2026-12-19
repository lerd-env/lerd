package ui

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/geodro/lerd/internal/config"
)

func TestWSOriginAllowed(t *testing.T) {
	trustOrigins(t)
	cases := []struct {
		name   string
		host   string
		origin string
		want   bool
	}{
		{"no origin (non-browser client)", "localhost:7073", "", true},
		{"allowlisted localhost", "localhost:7073", "http://localhost:7073", true},
		{"allowlisted lerd.localhost", "lerd.localhost", "http://lerd.localhost", true},
		{"same-origin custom domain", "myapp.test", "http://myapp.test", true},
		{"same-origin LAN ip", "192.168.1.10:7073", "http://192.168.1.10:7073", true},
		{"same-origin with host casing divergence", "MyApp.test", "http://myapp.test", true},
		{"cross-site hijack attempt", "localhost:7073", "http://evil.example", false},
		{"foreign origin same path", "myapp.test", "https://attacker.test", false},
		{"malformed origin", "localhost:7073", "::::not a url", false},
		// DNS rebinding: a public domain rebound to a local address sends
		// matching Origin and Host, so a bare same-origin test would accept it.
		// The local-host requirement rejects it because the domain is neither an
		// IP literal nor under a reserved local TLD.
		{"rebinding public domain", "evil.example", "http://evil.example", false},
		{"rebinding public domain with port", "attacker.com:7073", "http://attacker.com:7073", false},
		{"mdns .local same-origin", "my-mac.local:7073", "http://my-mac.local:7073", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r, _ := http.NewRequest("GET", "http://"+tc.host+"/api/lsp/php", nil)
			r.Host = tc.host
			if tc.origin != "" {
				r.Header.Set("Origin", tc.origin)
			}
			if got := wsOriginAllowed(r); got != tc.want {
				t.Fatalf("wsOriginAllowed(host=%q, origin=%q) = %v, want %v", tc.host, tc.origin, got, tc.want)
			}
		})
	}
}

// trustOrigins writes ui.trusted_origins to a scratch config.
func trustOrigins(t *testing.T, origins ...string) {
	t.Helper()
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	cfg, err := config.LoadGlobal()
	if err != nil {
		t.Fatal(err)
	}
	cfg.UI.TrustedOrigins = origins
	if err := config.SaveGlobal(cfg); err != nil {
		t.Fatal(err)
	}
}

func wsAllowed(host, origin string) bool {
	r := httptest.NewRequest(http.MethodGet, "/api/ws", nil)
	r.Host = host
	r.Header.Set("Origin", origin)
	return wsOriginAllowed(r)
}

func TestWSOriginAllowed_TrustedOrigins(t *testing.T) {
	const proxied = "https://lerd.dev.example.com"
	trustOrigins(t, "*", "not an origin", "HTTPS://Lerd.dev.example.com:443/", "https://alt.example.com:8443")
	cases := []struct {
		name, host, origin string
		want               bool
	}{
		{"proxy passes Host through", "lerd.dev.example.com", proxied, true},
		{"proxy passes Host with the default port", "Lerd.dev.example.com:443", proxied, true},
		{"proxy passes Host with its own port", "alt.example.com:8443", "https://alt.example.com:8443", true},
		{"port dropped from Host", "alt.example.com", "https://alt.example.com:8443", false},
		// A page on the trusted address reaching lerd-ui itself, skipping the proxy.
		{"direct to loopback", "127.0.0.1:7073", proxied, false},
		{"name rebound to lerd-ui's port", "lerd.dev.example.com:7073", proxied, false},
		{"other scheme", "lerd.dev.example.com", "http://lerd.dev.example.com", false},
		{"other port", "lerd.dev.example.com:8443", proxied + ":8443", false},
		{"lookalike suffix", "lerd.dev.example.com.evil.example", proxied + ".evil.example", false},
		{"sibling host", "app.dev.example.com", "https://app.dev.example.com", false},
		{"rebinding domain", "evil.example", "http://evil.example", false},
		{"opaque origin", "127.0.0.1:7073", "null", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := wsAllowed(tc.host, tc.origin); got != tc.want {
				t.Errorf("wsOriginAllowed(host=%q, origin=%q) = %v, want %v", tc.host, tc.origin, got, tc.want)
			}
		})
	}
}

func TestWSUpgrade_RefusalNamesTheSetting(t *testing.T) {
	trustOrigins(t)
	r := httptest.NewRequest(http.MethodGet, "/api/ws", nil)
	r.Host = "lerd.dev.example.com"
	r.Header.Set("Origin", "https://lerd.dev.example.com")
	_, err := wsUpgrade(httptest.NewRecorder(), r)
	if err == nil || !strings.Contains(err.Error(), "ui.trusted_origins") {
		t.Errorf("err = %v, want it to name ui.trusted_origins", err)
	}
}

// A trusted origin opens the websocket and nothing else.
func TestTrustedOrigin_KeepsTheOtherGates(t *testing.T) {
	const proxied = "https://lerd.dev.example.com"
	trustOrigins(t, proxied)

	post := httptest.NewRequest(http.MethodPost, "/api/sites", nil)
	post.Header.Set("Origin", proxied)
	post.Header.Set("Sec-Fetch-Site", "cross-site")
	if passesCSRF(post) {
		t.Error("a cross-site POST from a trusted origin passed the CSRF check")
	}
	rec := httptest.NewRecorder()
	withCORS(func(http.ResponseWriter, *http.Request) {})(rec, post)
	if got := rec.Header().Get("Access-Control-Allow-Origin"); got != "" {
		t.Errorf("a trusted origin got a CORS answer: %q", got)
	}

	next := &nextHandler{}
	ws := httptest.NewRequest(http.MethodGet, "/api/ws", nil)
	ws.RemoteAddr = "127.0.0.1:54321"
	ws.Host = "lerd.dev.example.com"
	ws.Header.Set("Origin", proxied)
	if !wsOriginAllowed(ws) {
		t.Fatal("the proxied handshake was refused, so the gate below proves nothing")
	}
	ws.Header.Set("X-Forwarded-For", "203.0.113.7")
	rec = httptest.NewRecorder()
	withRemoteControlGate(next).ServeHTTP(rec, ws)
	if next.called || rec.Code != http.StatusForbidden {
		t.Errorf("a proxied browser without credentials got through, status=%d", rec.Code)
	}
}
