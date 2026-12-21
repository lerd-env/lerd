package siteops

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/geodro/lerd/internal/certs"
	"github.com/geodro/lerd/internal/config"
	"github.com/geodro/lerd/internal/plugins"
)

type secureStubs struct {
	secureCallCount   int
	unsecureCallCount int
	reissueCallCount  int
	reloadCallCount   int
	secureErr         error
	unsecureErr       error
	reissueErr        error
	reloadErr         error
	notifications     []string // "domain:action" entries in call order
}

// stubSecureDeps replaces every external dependency SetSecured touches so
// tests run without mkcert, podman, nginx, or the daemon HTTP API.
func stubSecureDeps(t *testing.T) *secureStubs {
	t.Helper()
	s := &secureStubs{}
	origSecure := secureCertFn
	origUnsecure := unsecureCertFn
	origReissue := reissueCertFn
	origReload := nginxReloadFn
	origNotify := notifyDaemonFn
	secureCertFn = func(_ config.Site) error {
		s.secureCallCount++
		return s.secureErr
	}
	unsecureCertFn = func(_ config.Site) error {
		s.unsecureCallCount++
		return s.unsecureErr
	}
	reissueCertFn = func(_ config.Site) error {
		s.reissueCallCount++
		return s.reissueErr
	}
	nginxReloadFn = func() error {
		s.reloadCallCount++
		return s.reloadErr
	}
	notifyDaemonFn = func(domain, action string) error {
		s.notifications = append(s.notifications, domain+":"+action)
		return nil
	}
	t.Cleanup(func() {
		secureCertFn = origSecure
		unsecureCertFn = origUnsecure
		reissueCertFn = origReissue
		nginxReloadFn = origReload
		notifyDaemonFn = origNotify
	})
	return s
}

func withTempEnv(t *testing.T) (projectDir string) {
	t.Helper()
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	projectDir = t.TempDir()
	envPath := filepath.Join(projectDir, ".env")
	body := "APP_URL=http://myapp.test\n"
	if err := os.WriteFile(envPath, []byte(body), 0644); err != nil {
		t.Fatalf("seed .env: %v", err)
	}
	return projectDir
}

func TestSetSecured_securingCallsSecureSiteAndFlipsFlag(t *testing.T) {
	stubs := stubSecureDeps(t)
	projectDir := withTempEnv(t)

	site := &config.Site{Name: "myapp", Domains: []string{"myapp.test"}, Path: projectDir}
	if err := config.AddSite(*site); err != nil {
		t.Fatalf("seed site: %v", err)
	}

	if err := SetSecured(site, true); err != nil {
		t.Fatalf("SetSecured: %v", err)
	}

	if stubs.secureCallCount != 1 {
		t.Errorf("certs.SecureSite calls = %d, want 1", stubs.secureCallCount)
	}
	if stubs.unsecureCallCount != 0 {
		t.Errorf("certs.UnsecureSite calls = %d, want 0", stubs.unsecureCallCount)
	}
	if stubs.reloadCallCount != 1 {
		t.Errorf("webserver.Reload calls = %d, want 1", stubs.reloadCallCount)
	}
	if !site.Secured {
		t.Errorf("site.Secured = false after secure, want true")
	}
	reg, err := config.FindSite("myapp")
	if err != nil || !reg.Secured {
		t.Errorf("registry secured flag not persisted; err=%v reg=%+v", err, reg)
	}
	body, _ := os.ReadFile(filepath.Join(projectDir, ".env"))
	if !strings.Contains(string(body), "APP_URL=https://myapp.test") {
		t.Errorf(".env APP_URL not flipped to https:\n%s", body)
	}
}

// Plugins hear about the toggle with the new state, from every caller of SetSecured.
func TestSetSecured_emitsSiteSecuredToPlugins(t *testing.T) {
	stubSecureDeps(t)
	projectDir := withTempEnv(t)
	site := &config.Site{Name: "myapp", Domains: []string{"myapp.test"}, Path: projectDir}
	if err := config.AddSite(*site); err != nil {
		t.Fatalf("seed site: %v", err)
	}
	dir := filepath.Join(plugins.Dir(), "rec")
	if err := os.MkdirAll(filepath.Join(dir, "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	manifest := "api_version: 1\nname: rec\nhooks:\n  site.secured: bin/run\n"
	script := "#!/bin/sh\necho \"$LERD_EVENT $LERD_SITE $LERD_SECURED\" >> \"$LERD_PLUGIN_DATA/seen\"\n"
	if err := os.WriteFile(filepath.Join(dir, plugins.ManifestFile), []byte(manifest), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "bin", "run"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	if err := SetSecured(site, true); err != nil {
		t.Fatalf("SetSecured: %v", err)
	}

	seen, _ := os.ReadFile(filepath.Join(plugins.DataDirFor("rec"), "seen"))
	if strings.TrimSpace(string(seen)) != "site.secured myapp true" {
		t.Errorf("plugin saw %q", seen)
	}
}

func TestSetSecured_unsecuringCallsUnsecureSiteAndFlipsFlag(t *testing.T) {
	stubs := stubSecureDeps(t)
	projectDir := withTempEnv(t)

	site := &config.Site{Name: "myapp", Domains: []string{"myapp.test"}, Path: projectDir, Secured: true}
	if err := config.AddSite(*site); err != nil {
		t.Fatal(err)
	}

	if err := SetSecured(site, false); err != nil {
		t.Fatalf("SetSecured: %v", err)
	}

	if stubs.unsecureCallCount != 1 || stubs.secureCallCount != 0 {
		t.Errorf("call counts: secure=%d unsecure=%d, want secure=0 unsecure=1",
			stubs.secureCallCount, stubs.unsecureCallCount)
	}
	if site.Secured {
		t.Errorf("site.Secured = true after unsecure, want false")
	}
}

// Unsecuring while DNS is off must also drop the HTTPS remembered from before
// the disable, or dns:enable brings back the scheme the user just turned off.
func TestSetSecured_unsecuringForgetsHTTPSRememberedAcrossDNSOff(t *testing.T) {
	stubSecureDeps(t)
	projectDir := withTempEnv(t)

	site := &config.Site{Name: "myapp", Domains: []string{"myapp.localhost"}, Path: projectDir, SecuredBeforeDNSOff: true}
	if err := config.AddSite(*site); err != nil {
		t.Fatal(err)
	}

	if err := SetSecured(site, false); err != nil {
		t.Fatalf("SetSecured: %v", err)
	}

	reg, err := config.FindSite("myapp")
	if err != nil {
		t.Fatal(err)
	}
	if reg.SecuredBeforeDNSOff {
		t.Errorf("secured_before_dns_off still set after unsecure, dns:enable would restore HTTPS")
	}
}

func TestSetSecured_notifiesDaemonForStripeAndLANShare(t *testing.T) {
	// Every successful toggle must notify the daemon to refresh both
	// dependent listeners. Missing either has been the source of past bugs
	// (Stripe webhook stuck on wrong scheme, LAN share proxying to old
	// port). Pinning the call set + ordering catches future regressions.
	stubs := stubSecureDeps(t)
	projectDir := withTempEnv(t)

	site := &config.Site{Name: "myapp", Domains: []string{"myapp.test"}, Path: projectDir}
	if err := config.AddSite(*site); err != nil {
		t.Fatal(err)
	}

	if err := SetSecured(site, true); err != nil {
		t.Fatalf("SetSecured: %v", err)
	}

	want := []string{"myapp.test:stripe:refresh", "myapp.test:lan:refresh"}
	if !equalStrings(stubs.notifications, want) {
		got := append([]string(nil), stubs.notifications...)
		sort.Strings(got)
		t.Errorf("daemon notifications = %v, want %v (order matters)", stubs.notifications, want)
	}
}

func TestSetSecured_skipsNotificationsAndAbortsOnCertError(t *testing.T) {
	stubs := stubSecureDeps(t)
	stubs.secureErr = errors.New("mkcert boom")
	projectDir := withTempEnv(t)

	site := &config.Site{Name: "myapp", Domains: []string{"myapp.test"}, Path: projectDir}
	if err := config.AddSite(*site); err != nil {
		t.Fatal(err)
	}

	err := SetSecured(site, true)
	if err == nil || !strings.Contains(err.Error(), "mkcert boom") {
		t.Errorf("expected cert error, got %v", err)
	}
	if site.Secured {
		t.Errorf("site.Secured should not have flipped after cert failure")
	}
	if len(stubs.notifications) != 0 {
		t.Errorf("daemon notifications fired after cert failure: %v", stubs.notifications)
	}
	if stubs.reloadCallCount != 0 {
		t.Errorf("webserver.Reload should not run after cert failure")
	}
}

func TestSetSecured_skipsNotificationsOnNginxReloadError(t *testing.T) {
	stubs := stubSecureDeps(t)
	stubs.reloadErr = errors.New("nginx down")
	projectDir := withTempEnv(t)

	site := &config.Site{Name: "myapp", Domains: []string{"myapp.test"}, Path: projectDir}
	if err := config.AddSite(*site); err != nil {
		t.Fatal(err)
	}

	if err := SetSecured(site, true); err == nil {
		t.Fatal("expected nginx reload error, got nil")
	}
	if len(stubs.notifications) != 0 {
		t.Errorf("daemon notifications fired after nginx reload failure: %v", stubs.notifications)
	}
}

func TestSetSecured_refusesWhenDNSDisabled(t *testing.T) {
	stubs := stubSecureDeps(t)
	projectDir := withTempEnv(t)

	gcfg, err := config.LoadGlobal()
	if err != nil {
		t.Fatalf("load global: %v", err)
	}
	gcfg.DNS.Enabled = false
	if err := config.SaveGlobal(gcfg); err != nil {
		t.Fatalf("save global: %v", err)
	}

	site := &config.Site{Name: "myapp", Domains: []string{"myapp.test"}, Path: projectDir}
	if err := config.AddSite(*site); err != nil {
		t.Fatal(err)
	}

	err = SetSecured(site, true)
	if !errors.Is(err, certs.ErrDNSDisabled) {
		t.Fatalf("SetSecured err = %v, want ErrDNSDisabled", err)
	}
	if stubs.secureCallCount != 0 {
		t.Errorf("certs.SecureSite ran despite DNS disabled (calls = %d)", stubs.secureCallCount)
	}
	if site.Secured {
		t.Errorf("site.Secured flipped despite DNS disabled")
	}
}

func TestRenewCert_reissuesSecuredSiteAndReloads(t *testing.T) {
	stubs := stubSecureDeps(t)

	site := &config.Site{Name: "myapp", Domains: []string{"myapp.test"}, Secured: true}
	if err := RenewCert(site); err != nil {
		t.Fatalf("RenewCert: %v", err)
	}
	if stubs.reissueCallCount != 1 {
		t.Errorf("reissue calls = %d, want 1", stubs.reissueCallCount)
	}
	if stubs.reloadCallCount != 1 {
		t.Errorf("webserver.Reload calls = %d, want 1", stubs.reloadCallCount)
	}
}

func TestRenewCert_refusesUnsecuredSite(t *testing.T) {
	stubs := stubSecureDeps(t)

	site := &config.Site{Name: "myapp", Domains: []string{"myapp.test"}, Secured: false}
	err := RenewCert(site)
	if err == nil || !strings.Contains(err.Error(), "not secured") {
		t.Fatalf("RenewCert err = %v, want a not-secured error", err)
	}
	if stubs.reissueCallCount != 0 {
		t.Errorf("reissue ran on an unsecured site (calls = %d)", stubs.reissueCallCount)
	}
	if stubs.reloadCallCount != 0 {
		t.Errorf("webserver.Reload ran on an unsecured site (calls = %d)", stubs.reloadCallCount)
	}
}

func TestRenewCert_abortsOnReissueError(t *testing.T) {
	stubs := stubSecureDeps(t)
	stubs.reissueErr = errors.New("mkcert boom")

	site := &config.Site{Name: "myapp", Domains: []string{"myapp.test"}, Secured: true}
	if err := RenewCert(site); err == nil || !strings.Contains(err.Error(), "mkcert boom") {
		t.Fatalf("RenewCert err = %v, want mkcert boom", err)
	}
	if stubs.reloadCallCount != 0 {
		t.Errorf("webserver.Reload should not run after a reissue failure (calls = %d)", stubs.reloadCallCount)
	}
}

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// Silence unused-import warning if certs becomes irrelevant after stubbing.
var _ = certs.SecureSite

// The values env_overrides owns in the main checkout follow the new scheme,
// short of one naming a worktree and one the personal override pins.
func TestSetSecured_rewritesTheMainCheckoutsEnvOverrides(t *testing.T) {
	stubSecureDeps(t)
	projectDir := withTempEnv(t)
	for name, body := range map[string]string{
		"artisan": "",
		".env":    "APP_URL=http://app.myapp.test\nASSET_URL=http://cdn.myapp.test\nBRANCH_DB=main_db\nPERSONAL=mine\n",
		".lerd.yaml": `env_overrides:
  APP_URL: "{{scheme}}://app.{{domain}}"
  ASSET_URL: "{{scheme}}://cdn.{{domain}}"
  BRANCH_DB: "{{parent}}_{{branch}}"
  PERSONAL: "{{scheme}}://yaml"
`,
		".env.lerd_override": "PERSONAL=mine\n",
	} {
		if err := os.WriteFile(filepath.Join(projectDir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	site := &config.Site{Name: "myapp", Domains: []string{"myapp.test"}, Path: projectDir}
	if err := config.AddSite(*site); err != nil {
		t.Fatal(err)
	}

	if err := SetSecured(site, true); err != nil {
		t.Fatal(err)
	}

	body, _ := os.ReadFile(filepath.Join(projectDir, ".env"))
	for _, line := range []string{"APP_URL=https://app.myapp.test\n", "ASSET_URL=https://cdn.myapp.test\n", "BRANCH_DB=main_db\n", "PERSONAL=mine\n"} {
		if !strings.Contains(string(body), line) {
			t.Errorf(".env lacks %q:\n%s", line, body)
		}
	}
}

// The values that name the site are rewritten only once the registry and the
// .env hold the new scheme, so an app of its project reads https too.
func TestSetSecured_refreshesValuesAfterTheNewSchemeIsSaved(t *testing.T) {
	stubSecureDeps(t)
	projectDir := withTempEnv(t)
	site := &config.Site{Name: "myapp", Domains: []string{"myapp.test"}, Path: projectDir}
	if err := config.AddSite(*site); err != nil {
		t.Fatal(err)
	}
	var seen []string
	prev := config.OnInstanceURLChange
	config.OnInstanceURLChange = func(*config.Site) {
		reg, _ := config.FindSite("myapp")
		body, _ := os.ReadFile(filepath.Join(projectDir, ".env"))
		seen = append(seen, fmt.Sprintf("secured=%v env=%v", reg.Secured, strings.Contains(string(body), "APP_URL=https://myapp.test")))
	}
	t.Cleanup(func() { config.OnInstanceURLChange = prev })

	if err := SetSecured(site, true); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(seen, ","); got != "secured=true env=true" {
		t.Errorf("refreshed with %q, want once after the registry and .env hold https", got)
	}
}

// The database keys the map sets are left for lerd env, which starts and creates
// what they name; securing must not point the site at a missing server or database.
func TestSetSecured_leavesADatabaseEnvOverridesDeriveAlone(t *testing.T) {
	stubSecureDeps(t)
	projectDir := withTempEnv(t)
	for name, body := range map[string]string{
		"artisan":    "",
		".env":       "APP_URL=http://app.myapp.test\nDB_CONNECTION=mysql\nDB_HOST=lerd-mysql\nDB_PORT=3306\nDB_DATABASE=myapp_http\nDB_USERNAME=root\n",
		".lerd.yaml": "env_overrides:\n  APP_URL: \"{{scheme}}://app.{{domain}}\"\n  DB_CONNECTION: pgsql\n  DB_HOST: lerd-postgres\n  DB_PORT: \"5432\"\n  DB_USERNAME: postgres\n  DB_DATABASE: \"{{parent}}_{{scheme}}\"\n",
	} {
		if err := os.WriteFile(filepath.Join(projectDir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	site := &config.Site{Name: "myapp", Domains: []string{"myapp.test"}, Path: projectDir}
	if err := config.AddSite(*site); err != nil {
		t.Fatal(err)
	}
	if err := SetSecured(site, true); err != nil {
		t.Fatal(err)
	}
	body, _ := os.ReadFile(filepath.Join(projectDir, ".env"))
	for _, line := range []string{"APP_URL=https://app.myapp.test\n", "DB_CONNECTION=mysql\n", "DB_HOST=lerd-mysql\n", "DB_PORT=3306\n", "DB_USERNAME=root\n", "DB_DATABASE=myapp_http\n"} {
		if !strings.Contains(string(body), line) {
			t.Errorf(".env lacks %q:\n%s", line, body)
		}
	}
}

// A site lerd env writes no env file for is left alone, as lerd env leaves it.
func TestSetSecured_leavesASiteWithoutAnEnvFrameworkAlone(t *testing.T) {
	// No framework, and one naming only an example file, which lerd env refuses.
	for _, framework := range []string{"", "exampleonly"} {
		stubSecureDeps(t)
		projectDir := withTempEnv(t)
		if err := config.SaveFramework(&config.Framework{Name: "exampleonly", Label: "Example only", Env: config.FrameworkEnvConf{ExampleFile: ".env.example"}}); err != nil {
			t.Fatal(err)
		}
		for name, body := range map[string]string{
			".env":       "SESSION_DOMAIN=null\n",
			".lerd.yaml": "env_overrides:\n  SESSION_DOMAIN: \".{{domain}}\"\n",
		} {
			if err := os.WriteFile(filepath.Join(projectDir, name), []byte(body), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		site := &config.Site{Name: "myapp", Domains: []string{"myapp.test"}, Path: projectDir, Framework: framework}
		if err := config.AddSite(*site); err != nil {
			t.Fatal(err)
		}
		if err := SetSecured(site, true); err != nil {
			t.Fatal(err)
		}
		if body, _ := os.ReadFile(filepath.Join(projectDir, ".env")); !strings.Contains(string(body), "SESSION_DOMAIN=null\n") {
			t.Errorf("framework %q: the map reached a site lerd env does not write:\n%s", framework, body)
		}
	}
}
