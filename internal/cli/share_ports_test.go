package cli

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/geodro/lerd/internal/config"
)

// The app's own links name the port nginx moved to, which a visitor of a share
// cannot reach, so it goes along with the domain.
func TestShareRewrites_DropTheMovedPort(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	if err := saveNginxPorts(18080, 18443); err != nil {
		t.Fatal(err)
	}
	body := `<a href="https://a.test:18443/x">{"u":"https:\/\/a.test:18443\/y"}`
	if got := string(rewriteLANShareBody([]byte(body), "a.test", "192.168.1.5:9100", reachLAN)); strings.Contains(got, "18443") || strings.Count(got, "192.168.1.5:9100") != 2 {
		t.Errorf("LAN body = %s", got)
	}
	if got := string(rewriteTunnelBody([]byte(body), "a.test", "x.ngrok.app")); strings.Contains(got, "18443") || strings.Count(got, "x.ngrok.app") != 2 {
		t.Errorf("tunnel body = %s", got)
	}
	if got := rewriteTunnelURL("https://a.test:18443/login", "a.test", "x.ngrok.app"); got != "https://x.ngrok.app/login" {
		t.Errorf("tunnel URL = %s", got)
	}
}

func TestDevServerAddr_NamesTheMovedPort(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	if err := saveNginxPorts(18080, 18443); err != nil {
		t.Fatal(err)
	}
	addr := devServerAddrFor(true, "a.test", []string{"a.test"})
	if addr.Origin != "https://a.test:18443" {
		t.Errorf("Origin = %s", addr.Origin)
	}
	if want := `^https://([a-z0-9-]+\.)*a\.test:18443$`; addr.OriginPatterns[0] != want {
		t.Errorf("OriginPatterns = %v, want %s", addr.OriginPatterns, want)
	}
}

func TestReverbEnvUpdates_NamesTheMovedPort(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	if err := saveNginxPorts(18080, 18443); err != nil {
		t.Fatal(err)
	}
	got := reverbEnvUpdates(map[string]string{}, "a.test", true, t.TempDir())
	if got["VITE_REVERB_PORT"] != "18443" {
		t.Errorf("VITE_REVERB_PORT = %q, want 18443", got["VITE_REVERB_PORT"])
	}
}

func TestSiteAddress_NamesTheMovedPort(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	if err := saveNginxPorts(18080, 18443); err != nil {
		t.Fatal(err)
	}
	if got := siteAddress(config.Site{Domains: []string{"a.test"}, Secured: true}); got != "https://a.test:18443" {
		t.Errorf("siteAddress = %s", got)
	}
}

// lerd env writes a service's address for the app and the browser alike, so on
// moved ports it names nginx's, never the container's own.
func TestApplyServiceDomainEnv_NamesAMovedPort(t *testing.T) {
	moveShareNginxPorts(t)
	updates := map[string]string{
		"AWS_ENDPOINT": "http://lerd-rustfs:9000",
		"AWS_URL":      "http://localhost:9000/shop",
		"ALREADY":      "https://rustfs.test:18443/shop",
	}
	applyServiceDomainEnv(updates, map[string]string{"rustfs": "rustfs.test"}, map[string]int{"rustfs": 9000}, map[string]int{"rustfs": 9000})
	want := map[string]string{
		"AWS_ENDPOINT": "https://rustfs.test:18443",
		"AWS_URL":      "https://rustfs.test:18443/shop",
		"ALREADY":      "https://rustfs.test:18443/shop",
	}
	if !reflect.DeepEqual(updates, want) {
		t.Errorf("got %v, want %v", updates, want)
	}
}

// A shared page's file URLs carry the moved port too, and have to be rewritten
// all the same.
func TestServiceDomainURLRe_MatchesAMovedPort(t *testing.T) {
	moveShareNginxPorts(t)
	s := &shareStorage{bucket: "shop", host: "rustfs.test:18443", port: "9000", domain: serviceDomainURLRe("rustfs.test")}
	got := string(s.rewrite([]byte(`<img src="https://rustfs.test:18443/shop/a.png">`), "demo.example.com"))
	if strings.Contains(got, "rustfs.test") {
		t.Errorf("the file URL stayed local: %s", got)
	}
}

func moveShareNginxPorts(t *testing.T) {
	t.Helper()
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	if err := saveNginxPorts(18080, 18443); err != nil {
		t.Fatal(err)
	}
}

// A share in a terminal is its own process, so nothing restarts it when nginx moves.
func TestStartHostProxy_FollowsNginxToAnotherPort(t *testing.T) {
	serve := func(name string) int {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, name) }))
		t.Cleanup(srv.Close)
		return proxyPort(t, srv.URL)
	}
	before, after := serve("old"), serve("new")
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	if err := saveNginxPorts(before, 1); err != nil {
		t.Fatal(err)
	}
	port, stop, err := startHostProxy("mysite.test", config.NginxPorts, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	get := func() string {
		resp, err := http.Get(fmt.Sprintf("http://127.0.0.1:%d/", port))
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return string(b)
	}
	if got := get(); got != "old" {
		t.Fatalf("before the move = %q", got)
	}
	if err := saveNginxPorts(after, 1); err != nil {
		t.Fatal(err)
	}
	if got := get(); got != "new" {
		t.Errorf("after the move = %q", got)
	}
}

// A port is only taken off the named domain, however often it appears, and the
// rest of the text comes back as it was.
func TestCutAfter(t *testing.T) {
	for in, want := range map[string]string{
		"":                        "",
		"https://app.test:8443/a": "https://app.test/a",
		"https://app.test:8443/?next=https://app.test:8443/b": "https://app.test/?next=https://app.test/b",
		"app.test:8443app.test:8443":                          "app.testapp.test",
		"https://app.test/a":                                  "https://app.test/a",
		"https://other.test:8443/a":                           "https://other.test:8443/a",
		"https://app.test:9443/a":                             "https://app.test:9443/a",
	} {
		if got := cutAfter(in, "app.test", ":8443"); got != want {
			t.Errorf("cutAfter(%q) = %q, want %q", in, got, want)
		}
	}
}
