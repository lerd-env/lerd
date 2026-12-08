package nginx

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/geodro/lerd/internal/config"
)

// A containerised site keeps talking to the shared FPM container on 9000; a
// native site talks to the host listener for its PHP version instead.
func nativeMode(t *testing.T) {
	t.Helper()
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	cfg := &config.GlobalConfig{}
	cfg.PHP.Runtime = config.PHPRuntimeNative
	if err := config.SaveGlobal(cfg); err != nil {
		t.Fatalf("SaveGlobal: %v", err)
	}
}

func TestFPMUpstream(t *testing.T) {
	nativeMode(t)
	cases := []struct {
		name     string
		site     *config.Site
		version  string
		wantHost string
		wantPort int
	}{
		{"frankenphp is never moved to the host", &config.Site{Name: "shop", Runtime: "frankenphp"}, "8.4", "lerd-php84-fpm", 9000},
		{"native", &config.Site{Name: "shop"}, "8.4", "host.containers.internal", 9484},
		{"native other version", &config.Site{Name: "shop"}, "8.1", "host.containers.internal", 9481},
	}
	for _, c := range cases {
		host, port := fpmUpstream(c.site, c.version)
		if host != c.wantHost || port != c.wantPort {
			t.Errorf("%s: fpmUpstream = (%q,%d), want (%q,%d)", c.name, host, port, c.wantHost, c.wantPort)
		}
	}
}

// An unparseable version must not silently produce port 0 and a dead vhost.
func TestFPMUpstreamFallsBackOnBadVersion(t *testing.T) {
	nativeMode(t)
	_, port := fpmUpstream(&config.Site{Name: "shop"}, "nonsense")
	if port != 9000 {
		t.Errorf("bad version should fall back to the container port, got %d", port)
	}
}

func TestGenerateVhost_nativeSiteFastcgisToLoopback(t *testing.T) {
	confD := setupConfD(t)
	nativeMode(t)
	site := config.Site{
		Name:    "nativeapp",
		Domains: []string{"nativeapp.test"},
		Path:    "/srv/nativeapp",
	}
	if err := GenerateVhost(site, "8.4"); err != nil {
		t.Fatalf("GenerateVhost: %v", err)
	}
	content := readConf(t, filepath.Join(confD, "nativeapp.test.conf"))
	for _, want := range []string{"fastcgi_pass lerd_native_php84;", "fastcgi_keep_conn on;"} {
		if !strings.Contains(content, want) {
			t.Errorf("native vhost should reuse its PHP connections (%q), got:\n%s", want, content)
		}
	}
	upstreams := readConf(t, filepath.Join(confD, nativeUpstreamsFile))
	for _, want := range []string{"upstream lerd_native_php84 {", "server host.containers.internal:9484;", "keepalive 8;", "keepalive_timeout 10s;"} {
		if !strings.Contains(upstreams, want) {
			t.Errorf("native upstreams missing %q:\n%s", want, upstreams)
		}
	}
	if strings.Contains(content, "lerd-php84-fpm") {
		t.Errorf("native vhost must not reference the FPM container:\n%s", content)
	}
}

// The container path must keep emitting exactly what it always did.
func TestGenerateVhost_containerSiteKeepsPort9000(t *testing.T) {
	confD := setupConfD(t)
	site := config.Site{Name: "plainapp", Domains: []string{"plainapp.test"}, Path: "/srv/plainapp"}
	if err := GenerateVhost(site, "8.4"); err != nil {
		t.Fatalf("GenerateVhost: %v", err)
	}
	content := readConf(t, filepath.Join(confD, "plainapp.test.conf"))
	if !strings.Contains(content, "fastcgi_pass $fpm:9000;") {
		t.Errorf("container vhost must still use 9000, got:\n%s", content)
	}
}

// nginx refuses the whole config over one vhost naming an upstream nobody
// defined, so a version the upstreams file does not list keeps the old form.
func TestGenerateVhost_nativeSiteOnAnUnlistedVersionKeepsAPlainPass(t *testing.T) {
	confD := setupConfD(t)
	nativeMode(t)
	site := config.Site{Name: "oddapp", Domains: []string{"oddapp.test"}, Path: "/srv/oddapp"}
	if err := GenerateVhost(site, "9.9"); err != nil {
		t.Fatalf("GenerateVhost: %v", err)
	}
	content := readConf(t, filepath.Join(confD, "oddapp.test.conf"))
	if strings.Contains(content, "lerd_native_php") || !strings.Contains(content, "fastcgi_pass $fpm:9499;") {
		t.Errorf("an unlisted version should pass to its port directly, got:\n%s", content)
	}
}

// Every version a site can run has its upstream, so the file never has to be
// rewritten when a site switches PHP version.
func TestNativeUpstreamsCoverEverySupportedVersion(t *testing.T) {
	got := renderNativeUpstreams()
	for _, v := range config.SupportedPHPVersions {
		if !strings.Contains(got, "upstream "+nativeUpstreamName(v)+" {") {
			t.Errorf("no upstream for PHP %s:\n%s", v, got)
		}
	}
}

// A worktree's vhost can be the first native one written, after an upgrade or
// when only its dev server starts, so it writes the upstreams it names too.
func TestGenerateWorktreeVhost_nativeWritesTheUpstreamsItNames(t *testing.T) {
	confD := setupConfD(t)
	nativeMode(t)
	if err := GenerateWorktreeVhost("feat.nativeapp.test", "/srv/nativeapp-feat", "8.4", "nativeapp", "feat"); err != nil {
		t.Fatalf("GenerateWorktreeVhost: %v", err)
	}
	content := readConf(t, filepath.Join(confD, "feat.nativeapp.test.conf"))
	if !strings.Contains(content, "fastcgi_pass lerd_native_php84;") {
		t.Fatalf("native worktree vhost should pass to the 8.4 upstream, got:\n%s", content)
	}
	if !strings.Contains(readConf(t, filepath.Join(confD, nativeUpstreamsFile)), "upstream lerd_native_php84 {") {
		t.Error("the upstream the worktree vhost names was not written")
	}
}

// Host nginx runs 4 workers with keepalive 32 on loopback, while container
// nginx keeps 8 per worker via host.containers.internal. Switching runtime
// modes rewrites an existing file in either direction, whether triggered by a
// vhost write or RewriteNativeUpstreams.
func TestNativeUpstreams_runtimeModeKeepaliveAndRewrites(t *testing.T) {
	confD := setupConfD(t)
	nativeMode(t)
	upstreamsPath := filepath.Join(confD, nativeUpstreamsFile)
	site := config.Site{
		Name:    "nativeapp",
		Domains: []string{"nativeapp.test"},
		Path:    "/srv/nativeapp",
	}

	assertUpstreams := func(label, wantServer, wantKeepalive, unwantedServer, unwantedKeepalive string) {
		t.Helper()
		got := readConf(t, upstreamsPath)
		for _, want := range []string{
			"upstream lerd_native_php84 {",
			wantServer,
			wantKeepalive,
			"keepalive_timeout 10s;",
		} {
			if !strings.Contains(got, want) {
				t.Errorf("%s: native upstreams missing %q:\n%s", label, want, got)
			}
		}
		for _, gone := range []string{unwantedServer, unwantedKeepalive} {
			if strings.Contains(got, gone) {
				t.Errorf("%s: native upstreams still contains %q:\n%s", label, gone, got)
			}
		}
	}

	// Container mode generates host.containers.internal with keepalive 8.
	if err := GenerateVhost(site, "8.4"); err != nil {
		t.Fatalf("GenerateVhost (container): %v", err)
	}
	assertUpstreams("container mode",
		"server host.containers.internal:9484;", "keepalive 8;",
		"server 127.0.0.1:9484;", "keepalive 32;")

	// Switching to host mode rewrites the existing 8-connection container file.
	if err := config.SetNginxOnHost(true); err != nil {
		t.Fatalf("SetNginxOnHost(true): %v", err)
	}
	if err := RewriteNativeUpstreams(); err != nil {
		t.Fatalf("RewriteNativeUpstreams (to host): %v", err)
	}
	assertUpstreams("RewriteNativeUpstreams to host",
		"server 127.0.0.1:9484;", "keepalive 32;",
		"server host.containers.internal:9484;", "keepalive 8;")

	// A stale host-form file left at keepalive 8 is also rewritten by the
	// stale-file check on the next vhost generation.
	staleHost := strings.ReplaceAll(readConf(t, upstreamsPath), "keepalive 32;", "keepalive 8;")
	if err := os.WriteFile(upstreamsPath, []byte(staleHost), 0o644); err != nil {
		t.Fatalf("writing stale host upstreams: %v", err)
	}
	if err := GenerateVhost(site, "8.4"); err != nil {
		t.Fatalf("GenerateVhost (host stale check): %v", err)
	}
	assertUpstreams("stale host file rewrite",
		"server 127.0.0.1:9484;", "keepalive 32;",
		"server host.containers.internal:9484;", "keepalive 8;")

	// Watcher boot can encounter an old worker count even with current upstreams.
	mainPath := filepath.Join(config.NginxDir(), "nginx.conf")
	oldMain := strings.ReplaceAll(readConf(t, mainPath), "worker_processes 4;", "worker_processes auto;")
	for _, rewrite := range []func() error{
		RewriteNativeUpstreams,
		func() error { return GenerateVhost(site, "8.4") },
	} {
		if err := os.WriteFile(mainPath, []byte(oldMain), 0644); err != nil {
			t.Fatal(err)
		}
		if err := rewrite(); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(readConf(t, mainPath), "worker_processes 4;") {
			t.Fatal("native upstream rewrite left stale worker count")
		}
	}

	if err := os.WriteFile(upstreamsPath, []byte(staleHost), 0644); err != nil {
		t.Fatal(err)
	}
	if err := EnsureNginxConfig(); err != nil {
		t.Fatal(err)
	}
	assertUpstreams("start with stale host upstreams",
		"server 127.0.0.1:9484;", "keepalive 32;",
		"server host.containers.internal:9484;", "keepalive 8;")

	// Switching back to container mode restores host.containers.internal and keepalive 8.
	if err := config.SetNginxOnHost(false); err != nil {
		t.Fatalf("SetNginxOnHost(false): %v", err)
	}
	if err := RewriteNativeUpstreams(); err != nil {
		t.Fatalf("RewriteNativeUpstreams (back to container): %v", err)
	}
	assertUpstreams("RewriteNativeUpstreams back to container",
		"server host.containers.internal:9484;", "keepalive 8;",
		"server 127.0.0.1:9484;", "keepalive 32;")

	// Generating a vhost on a fresh host-mode setup directly writes keepalive 32.
	if err := os.Remove(upstreamsPath); err != nil {
		t.Fatalf("removing upstreams file: %v", err)
	}
	if err := config.SetNginxOnHost(true); err != nil {
		t.Fatalf("SetNginxOnHost(true) fresh: %v", err)
	}
	if err := GenerateVhost(site, "8.4"); err != nil {
		t.Fatalf("GenerateVhost (host fresh): %v", err)
	}
	assertUpstreams("fresh host mode",
		"server 127.0.0.1:9484;", "keepalive 32;",
		"server host.containers.internal:9484;", "keepalive 8;")

	// Switching back and regenerating a vhost also restores keepalive 8 via the stale-file check.
	if err := config.SetNginxOnHost(false); err != nil {
		t.Fatalf("SetNginxOnHost(false) stale check: %v", err)
	}
	if err := GenerateVhost(site, "8.4"); err != nil {
		t.Fatalf("GenerateVhost (container stale check): %v", err)
	}
	assertUpstreams("stale check back to container",
		"server host.containers.internal:9484;", "keepalive 8;",
		"server 127.0.0.1:9484;", "keepalive 32;")
}
