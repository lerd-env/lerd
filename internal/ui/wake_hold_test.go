package ui

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/geodro/lerd/internal/config"
	"github.com/geodro/lerd/internal/webserver"
)

func stubWakeHold(t *testing.T, asleepPolls int) (pinged *[]string) {
	t.Helper()
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	if err := config.AddSite(config.Site{Name: "shop", Path: "/srv/shop", Domains: []string{"shop.test"}}); err != nil {
		t.Fatal(err)
	}
	prevPing, prevAsleep, prevPoll, prevMax, prevSettle, prevRePing, prevPause := wakeHoldPing, wakeHoldAsleep, wakeHoldPoll, wakeHoldMax, wakeHoldSettle, wakeHoldRePing, wakeHoldRetryPause
	t.Cleanup(func() {
		wakeHoldPing, wakeHoldAsleep, wakeHoldPoll, wakeHoldMax, wakeHoldSettle, wakeHoldRePing, wakeHoldRetryPause = prevPing, prevAsleep, prevPoll, prevMax, prevSettle, prevRePing, prevPause
	})
	pinged = &[]string{}
	wakeHoldPing = func(s string) { *pinged = append(*pinged, s) }
	wakeHoldAsleep = func(domain string) bool {
		if domain != "shop.test" {
			t.Errorf("waited on %q", domain)
		}
		asleepPolls--
		return asleepPolls >= 0
	}
	wakeHoldPoll, wakeHoldSettle = time.Millisecond, 0
	return pinged
}

func wakeRequest(host, uri string) *httptest.ResponseRecorder {
	return wakeRequestWith(httptest.NewRequest(http.MethodGet, webserver.WakeHoldPath, nil), host, uri)
}

func wakeRequestWith(r *http.Request, host, uri string) *httptest.ResponseRecorder {
	if r.RemoteAddr == "192.0.2.1:1234" { // httptest's default peer, not a host address
		r.RemoteAddr = "127.0.0.1:40000"
	}
	r.Header.Set("X-Lerd-Wake-Host", host)
	r.Header.Set("X-Lerd-Wake-Uri", uri)
	r.Header.Set("X-Lerd-Wake-Scheme", "http")
	w := httptest.NewRecorder()
	withWakeHold(http.NotFoundHandler()).ServeHTTP(w, r)
	return w
}

// fakeNginx stands in for nginx serving the restored site and records what the
// hold replayed to it.
func fakeNginx(t *testing.T, status int, body string) *http.Request {
	t.Helper()
	var got http.Request
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		got = *r
		got.Body = io.NopCloser(strings.NewReader(string(b)))
		w.Header().Set("X-App", "yes")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	prev := wakeHoldAddr
	t.Cleanup(func() { wakeHoldAddr = prev })
	wakeHoldAddr = func(string) string { return strings.TrimPrefix(srv.URL, "http://") }
	return &got
}

// A webhook or API client gets the app's own response to its own request, not
// a redirect it may not follow: method, path, body and host all reach the app.
func TestWakeHold_replaysTheRequestToTheWokenSite(t *testing.T) {
	pinged := stubWakeHold(t, 3)
	got := fakeNginx(t, http.StatusCreated, `{"ok":true}`)

	r := httptest.NewRequest(http.MethodPost, webserver.WakeHoldPath, strings.NewReader(`{"event":"paid"}`))
	r.Header.Set("Content-Type", "application/json")
	w := wakeRequestWith(r, "shop.test", "/webhooks/stripe?x=1")

	if w.Code != http.StatusCreated || w.Body.String() != `{"ok":true}` || w.Header().Get("X-App") != "yes" {
		t.Fatalf("got %d %q, want the app's own 201 and body", w.Code, w.Body.String())
	}
	body, _ := io.ReadAll(got.Body)
	if got.Method != http.MethodPost || got.URL.Path != "/webhooks/stripe" || got.URL.RawQuery != "x=1" || got.Host != "shop.test" || string(body) != `{"event":"paid"}` {
		t.Fatalf("app saw %s %s?%s host=%s body=%q", got.Method, got.URL.Path, got.URL.RawQuery, got.Host, body)
	}
	if got.Header.Get("X-Lerd-Wake-Uri") != "" || got.Header.Get(wakeHoldReplayed) == "" {
		t.Fatal("wake headers leaked to the app, or the replay was not marked")
	}
	if len(*pinged) != 1 || (*pinged)[0] != "shop" {
		t.Fatalf("pinged %v", *pinged)
	}
}

// The app's own errors are its answer; only the hold's failures (599) become
// the waking page.
func TestWakeHold_passesTheAppsErrorsThrough(t *testing.T) {
	stubWakeHold(t, 0)
	fakeNginx(t, http.StatusNotFound, "no such page")
	if w := wakeRequest("shop.test", "/missing"); w.Code != http.StatusNotFound || w.Body.String() != "no such page" {
		t.Fatalf("got %d %q", w.Code, w.Body.String())
	}
}

func TestWakeHold_redirectsAWebsocketUpgrade(t *testing.T) {
	stubWakeHold(t, 0)
	r := httptest.NewRequest(http.MethodGet, webserver.WakeHoldPath, nil)
	r.Header.Set("Upgrade", "websocket")
	w := wakeRequestWith(r, "shop.test", "/ws")
	if w.Code != http.StatusTemporaryRedirect || w.Header().Get("Location") != "/ws" {
		t.Fatalf("got %d Location=%q", w.Code, w.Header().Get("Location"))
	}
}

func TestWakeHold_givesUpToTheWakingPage(t *testing.T) {
	stubWakeHold(t, 1<<30)
	wakeHoldMax = 5 * time.Millisecond
	if w := wakeRequest("shop.test", "/"); w.Code != wakeHoldFailed {
		t.Fatalf("got %d, want %d so nginx serves the waking page", w.Code, wakeHoldFailed)
	}
}

func TestWakeHold_refusesAnythingButARelativePathOnAKnownSite(t *testing.T) {
	pinged := stubWakeHold(t, 0)
	for _, tc := range []struct{ host, uri string }{
		{"shop.test", "//evil.example/"},
		// Browsers read a backslash after the first slash as a second slash.
		{"shop.test", "/\\evil.example/"},
		{"shop.test", "https://evil.example/"},
		{"other.test", "/"},
		{"", "/"},
	} {
		if w := wakeRequest(tc.host, tc.uri); w.Code != wakeHoldFailed {
			t.Errorf("%s %s: got %d, want %d", tc.host, tc.uri, w.Code, wakeHoldFailed)
		}
	}
	if len(*pinged) != 0 {
		t.Fatalf("woke %v for a refused request", *pinged)
	}
}

// lerd-ui listens on every interface, so a LAN client calling the hold directly
// must not reach a site that LAN access keeps private; only nginx may hand over.
func TestWakeHold_refusesAPeerThatIsNotTheHost(t *testing.T) {
	pinged := stubWakeHold(t, 0)
	r := httptest.NewRequest(http.MethodGet, webserver.WakeHoldPath, nil)
	r.RemoteAddr = "203.0.113.7:51000"
	if w := wakeRequestWith(r, "shop.test", "/"); w.Code != http.StatusForbidden {
		t.Fatalf("got %d, want %d", w.Code, http.StatusForbidden)
	}
	if len(*pinged) != 0 {
		t.Fatalf("woke %v for a LAN peer", *pinged)
	}
}

// A replay back in the hold means nginx's new workers were not serving yet; it
// says so with its own code, which nginx passes through, instead of replaying.
func TestWakeHold_neverReplaysAReplay(t *testing.T) {
	stubWakeHold(t, 0)
	r := httptest.NewRequest(http.MethodGet, webserver.WakeHoldPath, nil)
	r.Header.Set(wakeHoldReplayed, "1")
	if w := wakeRequestWith(r, "shop.test", "/"); w.Code != wakeHoldReplayLanded {
		t.Fatalf("got %d, want %d", w.Code, wakeHoldReplayLanded)
	}
}

// fakeReloadingNginx answers like nginx still on its old workers for the first
// stale replays, then like the restored site, and counts the requests.
func fakeReloadingNginx(t *testing.T, stale int) *[]string {
	t.Helper()
	bodies := &[]string{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		*bodies = append(*bodies, string(b))
		if len(*bodies) <= stale {
			w.WriteHeader(wakeHoldReplayLanded)
			return
		}
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = w.Write([]byte("Rebuilding"))
	}))
	t.Cleanup(srv.Close)
	prev := wakeHoldAddr
	t.Cleanup(func() { wakeHoldAddr = prev })
	wakeHoldAddr = func(string) string { return strings.TrimPrefix(srv.URL, "http://") }
	return bodies
}

// The reload signal returns before nginx's new workers take over, so a replay
// can reach the old ones and land back in the hold. It is sent again, body and
// all, and the client gets the site's answer, not the waking page.
func TestWakeHold_replaysAgainWhileNginxStillServesTheHold(t *testing.T) {
	stubWakeHold(t, 0)
	wakeHoldRetryPause = time.Millisecond
	bodies := fakeReloadingNginx(t, 2)
	r := httptest.NewRequest(http.MethodPost, webserver.WakeHoldPath, strings.NewReader("payload"))
	w := wakeRequestWith(r, "shop.test", "/")
	if w.Code != http.StatusServiceUnavailable || w.Body.String() != "Rebuilding" {
		t.Fatalf("got %d %q, want the site's own 503", w.Code, w.Body.String())
	}
	if len(*bodies) != 3 || (*bodies)[2] != "payload" {
		t.Fatalf("replays saw %q, want three carrying the body", *bodies)
	}
}

func TestWakeHold_givesUpWhenNginxNeverServesTheSite(t *testing.T) {
	stubWakeHold(t, 0)
	wakeHoldRetryPause = time.Millisecond
	fakeReloadingNginx(t, 1<<30)
	if w := wakeRequest("shop.test", "/"); w.Code != wakeHoldFailed {
		t.Fatalf("got %d, want %d so nginx serves the waking page", w.Code, wakeHoldFailed)
	}
}

// A restored vhost nginx has not reloaded yet still serves the hold, so a
// redirect then would bounce straight back; only a reload after it ends the wait.
func TestSiteVhostWaking_waitsForTheReloadAfterTheRestore(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	confD := config.NginxConfD()
	if err := os.MkdirAll(confD, 0755); err != nil {
		t.Fatal(err)
	}
	conf := filepath.Join(confD, "shop.test.conf")
	write := func(body string, at time.Time) {
		if err := os.WriteFile(conf, []byte(body), 0644); err != nil {
			t.Fatal(err)
		}
		_ = os.Chtimes(conf, at, at)
	}
	marker := filepath.Join(config.RunDir(), "nginx-reloaded")
	reloadAt := func(at time.Time) {
		_ = os.MkdirAll(config.RunDir(), 0755)
		_ = os.WriteFile(marker, nil, 0644)
		_ = os.Chtimes(marker, at, at)
	}
	now := time.Now()

	write("location / { proxy_pass http://unix:x:"+webserver.WakeHoldPath+"; }", now)
	reloadAt(now)
	if !siteVhostWaking("shop.test") {
		t.Fatal("a waking vhost must hold")
	}
	write("server { root /srv/shop/public; }", now.Add(time.Second))
	if !siteVhostWaking("shop.test") {
		t.Fatal("restored but not reloaded yet must still hold")
	}
	reloadAt(now.Add(2 * time.Second))
	if siteVhostWaking("shop.test") {
		t.Fatal("restored and reloaded must release")
	}
}

// A ping sent while the watcher restarts, as lerd start and lerd install make
// it, is lost, so the hold keeps pinging rather than waiting for a wake that
// only the next watcher tick, a minute later, would bring.
func TestWakeHold_pingsAgainWhileTheSiteSleeps(t *testing.T) {
	pinged := stubWakeHold(t, 40)
	wakeHoldRePing = 5 * time.Millisecond
	fakeNginx(t, http.StatusOK, "ok")
	wakeRequest("shop.test", "/")
	if len(*pinged) < 2 {
		t.Fatalf("pinged %d times over a long hold, want it repeated", len(*pinged))
	}
	for _, s := range *pinged {
		if s != "shop" {
			t.Errorf("pinged %q, want shop", s)
		}
	}
}

// A request to a worker's subdomain lands on the site's waking wildcard while a
// service sleeps, so it wakes that site and is replayed to the worker's host.
func TestWakeHold_wakesTheSiteBehindAWorkerSubdomain(t *testing.T) {
	pinged := stubWakeHold(t, 1)
	dir := t.TempDir()
	proj := &config.ProjectConfig{Framework: "laravel", CustomWorkers: map[string]config.FrameworkWorker{
		"docs": {Command: "npx vitepress dev", Proxy: &config.WorkerProxy{Subdomain: "docs"}},
	}}
	if err := config.SaveProjectConfig(dir, proj); err != nil {
		t.Fatal(err)
	}
	if err := config.AddSite(config.Site{Name: "shop", Path: dir, Domains: []string{"shop.test"}, Framework: "laravel"}); err != nil {
		t.Fatal(err)
	}
	got := fakeNginx(t, http.StatusOK, "docs")
	if w := wakeRequest("docs.shop.test", "/guide"); w.Code != http.StatusOK || got.Host != "docs.shop.test" {
		t.Fatalf("got %d, replayed to %q", w.Code, got.Host)
	}
	if len(*pinged) == 0 || (*pinged)[0] != "shop" {
		t.Fatalf("pinged %v, want shop", *pinged)
	}
}

// A body too large to keep goes through once, whole, and is not sent again.
func TestWakeHold_streamsALargeBodyOnceWithoutRetrying(t *testing.T) {
	stubWakeHold(t, 0)
	wakeHoldRetryPause = time.Millisecond
	prev := wakeHoldMaxRetryBody
	t.Cleanup(func() { wakeHoldMaxRetryBody = prev })
	wakeHoldMaxRetryBody = 4
	bodies := fakeReloadingNginx(t, 1)
	r := httptest.NewRequest(http.MethodPost, webserver.WakeHoldPath, strings.NewReader("0123456789"))
	if w := wakeRequestWith(r, "shop.test", "/upload"); w.Code != wakeHoldFailed {
		t.Fatalf("got %d, want %d", w.Code, wakeHoldFailed)
	}
	if len(*bodies) != 1 || (*bodies)[0] != "0123456789" {
		t.Fatalf("replays saw %q, want one carrying the whole body", *bodies)
	}
}

// A subdomain only nginx's *.<domain> wildcard serves wakes the site too, rather
// than answering the waking page for ever.
func TestWakeHold_wakesTheSiteBehindAWildcardSubdomain(t *testing.T) {
	pinged := stubWakeHold(t, 1)
	if err := config.AddSite(config.Site{Name: "shop", Path: t.TempDir(), Domains: []string{"shop.test"}}); err != nil {
		t.Fatal(err)
	}
	got := fakeNginx(t, http.StatusOK, "tenant")
	if w := wakeRequest("tenant.shop.test", "/login"); w.Code != http.StatusOK || got.Host != "tenant.shop.test" {
		t.Fatalf("got %d, replayed to %q", w.Code, got.Host)
	}
	if len(*pinged) == 0 || (*pinged)[0] != "shop" {
		t.Fatalf("pinged %v, want shop", *pinged)
	}
}

// The paused page answers on the wildcard too, and its Resume button names the
// host it was opened on.
func TestSiteForAction_unpauseResolvesAWildcardSubdomain(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	if err := config.AddSite(config.Site{Name: "shop", Path: t.TempDir(), Domains: []string{"shop.test"}}); err != nil {
		t.Fatal(err)
	}
	if s, err := siteForAction("unpause", "tenant.shop.test"); err != nil || s.Name != "shop" {
		t.Errorf("unpause = %v, %v, want shop", s, err)
	}
	if s, err := siteForAction("unlink", "tenant.shop.test"); err == nil {
		t.Errorf("unlink resolved to %s, want only unpause to follow the wildcard", s.Name)
	}
}
