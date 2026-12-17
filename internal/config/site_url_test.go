package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func useNginxPorts(t *testing.T, http, https int) {
	t.Helper()
	cfg, err := LoadGlobal()
	if err != nil {
		t.Fatal(err)
	}
	cfg.Nginx.HTTPPort, cfg.Nginx.HTTPSPort = http, https
	if err := SaveGlobal(cfg); err != nil {
		t.Fatal(err)
	}
}

func isolateConfig(t *testing.T) {
	t.Helper()
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())
}

func writeEnv(t *testing.T, dir, body string) string {
	t.Helper()
	path := filepath.Join(dir, ".env")
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func wantEnvLines(t *testing.T, path string, lines ...string) {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	have := strings.Split(strings.TrimSpace(string(b)), "\n")
	for _, want := range lines {
		found := false
		for _, h := range have {
			found = found || h == want
		}
		if !found {
			t.Errorf("env is missing %q:\n%s", want, b)
		}
	}
}

func TestSiteURL(t *testing.T) {
	isolateConfig(t)
	if got := SiteURL("a.test", true); got != "https://a.test" {
		t.Errorf("default https = %q", got)
	}
	if got := SiteURL("a.test", false); got != "http://a.test" {
		t.Errorf("default http = %q", got)
	}
	useNginxPorts(t, 18080, 18443)
	if got := SiteURL("a.test", true); got != "https://a.test:18443" {
		t.Errorf("moved https = %q", got)
	}
	if got := SiteURL("a.test", false); got != "http://a.test:18080" {
		t.Errorf("moved http = %q", got)
	}
}

// Securing or renaming a site on moved ports has to write the address it answers on.
func TestSyncSiteURL_NamesAMovedPort(t *testing.T) {
	isolateConfig(t)
	useNginxPorts(t, 18080, 18443)
	dir := t.TempDir()
	env := writeEnv(t, dir, "APP_URL=http://old.test\nVITE_REVERB_HOST=old.test\nVITE_REVERB_PORT=80\nVITE_REVERB_SCHEME=http\n")
	if err := SyncSiteURL(dir, "a.test", true); err != nil {
		t.Fatal(err)
	}
	wantEnvLines(t, env, "APP_URL=https://a.test:18443", "VITE_REVERB_HOST=a.test", "VITE_REVERB_PORT=18443", "VITE_REVERB_SCHEME=https")
}

func TestMoveSiteURL_FollowsThePort(t *testing.T) {
	isolateConfig(t)
	useNginxPorts(t, 18080, 18443)
	dir := t.TempDir()
	env := writeEnv(t, dir, "APP_URL=https://a.test\nVITE_REVERB_HOST=a.test\nVITE_REVERB_PORT=443\nOTHER=https://a.test\n")
	if err := MoveSiteURL(dir, "a.test", true, 443); err != nil {
		t.Fatal(err)
	}
	wantEnvLines(t, env, "APP_URL=https://a.test:18443", "VITE_REVERB_PORT=18443", "OTHER=https://a.test")

	useNginxPorts(t, 80, 443)
	if err := MoveSiteURL(dir, "a.test", true, 18443); err != nil {
		t.Fatal(err)
	}
	wantEnvLines(t, env, "APP_URL=https://a.test", "VITE_REVERB_PORT=443")
}

// An address the user chose, such as a tunnel's, is not lerd's to move.
func TestMoveSiteURL_LeavesAnotherAddressAlone(t *testing.T) {
	isolateConfig(t)
	useNginxPorts(t, 18080, 18443)
	dir := t.TempDir()
	body := "APP_URL=https://demo.example.com\nVITE_REVERB_HOST=ws.example.com\nVITE_REVERB_PORT=443\n"
	env := writeEnv(t, dir, body)
	if err := MoveSiteURL(dir, "a.test", true, 443); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(env); string(b) != body {
		t.Errorf("env changed:\n%s", b)
	}
	if err := MoveSiteURL(t.TempDir(), "a.test", true, 443); err != nil {
		t.Errorf("a checkout without an env file: %v", err)
	}
}

// A whole site address spelt with placeholders carries the port, while a bare
// {{domain}}, as in SESSION_DOMAIN, stays a host name.
func TestEnvTemplate_AddressCarriesTheMovedPort(t *testing.T) {
	isolateConfig(t)
	useNginxPorts(t, 18080, 18443)
	tmpl := EnvTemplate("/srv/none", "a.test", "https")
	if got := tmpl.Replace("{{scheme}}://{{domain}}/api"); got != "https://a.test:18443/api" {
		t.Errorf("address = %q", got)
	}
	if got := tmpl.Replace("{{scheme}}://app.{{domain}}"); got != "https://app.a.test:18443" {
		t.Errorf("subdomain address = %q", got)
	}
	if got := tmpl.Replace("{{scheme}}://{{domain}}:5173"); got != "https://a.test:5173" {
		t.Errorf("an address naming its own port = %q", got)
	}
	if got := tmpl.Replace(".{{domain}}"); got != ".a.test" {
		t.Errorf("domain = %q", got)
	}
}

// WordPress keeps its address in wp-config.php rather than a dotenv file.
func TestMoveSiteURL_FollowsInTheFrameworksOwnFile(t *testing.T) {
	isolateConfig(t)
	useNginxPorts(t, 18080, 18443)
	fw := &Framework{Name: "pressly", Detect: []FrameworkRule{{File: "pressly.php"}}, Env: FrameworkEnvConf{
		FallbackFile: "wp-config.php", FallbackFormat: "php-const", AppFile: "wp-config.php", AppFormat: "php-const", URLKey: "WP_HOME",
	}}
	if err := SaveFramework(fw); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	conf := filepath.Join(dir, "wp-config.php")
	for path, body := range map[string]string{
		filepath.Join(dir, "pressly.php"): "<?php\n",
		conf:                              "<?php\ndefine( 'WP_HOME', 'https://a.test' );\n",
	} {
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := MoveSiteURL(dir, "a.test", true, 443); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(conf); !strings.Contains(string(b), "'https://a.test:18443'") {
		t.Errorf("WP_HOME kept the old port:\n%s", b)
	}
}

// A bucket's URLs live in the site's env, under whatever keys the framework uses.
func TestMoveServiceURLs_FollowTheHTTPSPort(t *testing.T) {
	isolateConfig(t)
	cfg, err := LoadGlobal()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Services == nil {
		cfg.Services = map[string]ServiceConfig{}
	}
	cfg.Services["rustfs"] = ServiceConfig{Domain: "s3.test"}
	if err := SaveGlobal(cfg); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	home := "AWS_ENDPOINT=https://s3.test\nAWS_URL=https://s3.test/shop\nCDN=https://s3.test.example.com/x\nCONSOLE=https://s3.test:9443\nAWS_BUCKET=shop\n"
	env := writeEnv(t, dir, home)
	useNginxPorts(t, 18080, 18443)
	if err := MoveServiceURLs(dir, 443); err != nil {
		t.Fatal(err)
	}
	wantEnvLines(t, env, "AWS_ENDPOINT=https://s3.test:18443", "AWS_URL=https://s3.test:18443/shop",
		"CDN=https://s3.test.example.com/x", "CONSOLE=https://s3.test:9443", "AWS_BUCKET=shop")

	useNginxPorts(t, 80, 443)
	if err := MoveServiceURLs(dir, 18443); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(env); string(b) != home {
		t.Errorf("env did not come back:\n%s", b)
	}
	if err := MoveServiceURLs(t.TempDir(), 18443); err != nil {
		t.Errorf("a checkout without an env file: %v", err)
	}
}
