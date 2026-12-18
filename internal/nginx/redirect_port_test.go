package nginx

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/geodro/lerd/internal/config"
)

// writeNginxPortConfig points the global config at a temp dir holding the given
// nginx port block, so the helper reads a configured value without the real one.
func writeNginxPortConfig(t *testing.T, body string) {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", dir)
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	if err := os.MkdirAll(filepath.Join(dir, "lerd"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "lerd", "config.yaml"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

// A host that moved nginx off 443 must be redirected to the port it moved to,
// or every plain-HTTP visit lands on a port nothing listens on.
func TestHTTPSRedirectHost_carriesAMovedPort(t *testing.T) {
	writeNginxPortConfig(t, "nginx:\n    http_port: 10080\n    https_port: 10443\n")
	if got := (VhostData{}).HTTPSRedirectHost(); got != "$host:10443" {
		t.Errorf("HTTPSRedirectHost = %q, want %q", got, "$host:10443")
	}
}

func TestHTTPSRedirectHost_staysBareOnTheDefaultPort(t *testing.T) {
	writeNginxPortConfig(t, "nginx:\n    http_port: 80\n    https_port: 443\n")
	if got := (VhostData{}).HTTPSRedirectHost(); got != "$host" {
		t.Errorf("HTTPSRedirectHost = %q, want %q", got, "$host")
	}
}

// Service domains, paused and waking pages, and paused worktrees have no
// VhostData, and their redirect has to name a moved port all the same.
func TestEveryHTTPSRedirect_carriesAMovedPort(t *testing.T) {
	cases := map[string]func() error{
		"app.test": func() error {
			return GeneratePausedVhost(config.Site{Name: "app", Domains: []string{"app.test"}, Path: "/srv/app", Secured: true})
		},
		"sleepy.test": func() error {
			return GenerateWakingVhost(config.Site{Name: "sleepy", Domains: []string{"sleepy.test"}, Path: "/srv/sleepy", Secured: true})
		},
		"feat.app.test": func() error {
			return GeneratePausedWorktreeVhost("feat.app.test", "app.test", "/srv/paused", true)
		},
		"rustfs.test": func() error {
			return GenerateServiceProxyVhost("rustfs.test", "lerd-rustfs", 9000, true, false)
		},
	}
	for domain, generate := range cases {
		t.Run(domain, func(t *testing.T) {
			writeNginxPortConfig(t, "nginx:\n    http_port: 18080\n    https_port: 18443\n")
			if err := generate(); err != nil {
				t.Fatal(err)
			}
			files, err := filepath.Glob(filepath.Join(config.NginxConfD(), domain+"*.conf"))
			if err != nil || len(files) == 0 {
				t.Fatalf("no vhost written for %s: %v", domain, err)
			}
			var all string
			for _, f := range files {
				all += readConf(t, f)
			}
			if !strings.Contains(all, "https://$host:18443$request_uri;") {
				t.Errorf("redirect does not name port 18443:\n%s", all)
			}
		})
	}
}
