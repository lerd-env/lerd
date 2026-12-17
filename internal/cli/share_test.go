package cli

import (
	"bytes"
	"compress/gzip"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"

	"github.com/geodro/lerd/internal/config"
	"strings"
	"testing"
)

// ── isTextContent ─────────────────────────────────────────────────────────────

func TestIsTextContent(t *testing.T) {
	cases := []struct {
		ct   string
		want bool
	}{
		{"text/html; charset=utf-8", true},
		{"text/html", true},
		{"text/css", true},
		{"application/javascript", true},
		{"text/javascript", true},
		{"application/json", true},
		{"image/png", false},
		{"image/jpeg", false},
		{"application/octet-stream", false},
		{"application/pdf", false},
		{"", false},
	}
	for _, c := range cases {
		got := isTextContent(c.ct)
		if got != c.want {
			t.Errorf("isTextContent(%q) = %v, want %v", c.ct, got, c.want)
		}
	}
}

// ── pickShareTool ─────────────────────────────────────────────────────────────

// fakeBin creates a fake executable named binName in a temp dir and returns
// a PATH that contains only that directory (plus an optional extra dir).
func fakeBin(t *testing.T, binNames ...string) string {
	t.Helper()
	dir := t.TempDir()
	for _, name := range binNames {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte("#!/bin/sh\n"), 0755); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func TestPickShareTool_mutualExclusion(t *testing.T) {
	pairs := [][6]bool{
		{true, true, false, false, false, false}, // ngrok + cloudflare
		{true, false, true, false, false, false}, // ngrok + expose
		{false, true, true, false, false, false}, // cloudflare + expose
		{false, false, true, true, false, false}, // expose + serveo
		{true, false, false, false, true, false}, // ngrok + localhost-run
		{false, false, false, true, false, true}, // serveo + pinggy
	}
	for _, p := range pairs {
		_, err := pickShareTool(p[0], p[1], p[2], p[3], p[4], p[5], "", "", "", "")
		if err == nil {
			t.Errorf("pickShareTool%v: expected mutual-exclusion error, got nil", p)
			continue
		}
		if !strings.Contains(err.Error(), "only one of") {
			t.Errorf("pickShareTool%v: error %q does not contain 'only one of'", p, err)
		}
	}
}

func TestPickShareTool_explicitNgrok_present(t *testing.T) {
	t.Setenv("PATH", fakeBin(t, "ngrok"))
	tool, err := pickShareTool(true, false, false, false, false, false, "", "", "", "")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if tool.mode != shareModeNgrok {
		t.Errorf("mode = %v, want shareModeNgrok", tool.mode)
	}
}

func TestPickShareTool_explicitNgrok_absent(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	_, err := pickShareTool(true, false, false, false, false, false, "", "", "", "")
	if err == nil {
		t.Fatal("expected error, got nil")
	}
	if !strings.Contains(err.Error(), "ngrok not found") {
		t.Errorf("error %q does not mention ngrok", err)
	}
}

func TestPickShareTool_explicitCloudflare_present(t *testing.T) {
	t.Setenv("PATH", fakeBin(t, "cloudflared"))
	tool, err := pickShareTool(false, true, false, false, false, false, "", "", "", "")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if tool.mode != shareModeCloudflare {
		t.Errorf("mode = %v, want shareModeCloudflare", tool.mode)
	}
}

func TestPickShareTool_explicitCloudflare_absent(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	_, err := pickShareTool(false, true, false, false, false, false, "", "", "", "")
	if err == nil {
		t.Fatal("expected error, got nil")
	}
	if !strings.Contains(err.Error(), "cloudflared not found") {
		t.Errorf("error %q does not mention cloudflared", err)
	}
}

func TestPickShareTool_explicitExpose_present(t *testing.T) {
	t.Setenv("PATH", fakeBin(t, "expose"))
	tool, err := pickShareTool(false, false, true, false, false, false, "", "", "", "")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if tool.mode != shareModeExpose {
		t.Errorf("mode = %v, want shareModeExpose", tool.mode)
	}
}

func TestPickShareTool_explicitExpose_absent(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	_, err := pickShareTool(false, false, true, false, false, false, "", "", "", "")
	if err == nil {
		t.Fatal("expected error, got nil")
	}
	if !strings.Contains(err.Error(), "expose not found") {
		t.Errorf("error %q does not mention expose", err)
	}
}

func TestPickShareTool_explicitServeo(t *testing.T) {
	tool, err := pickShareTool(false, false, false, true, false, false, "", "", "", "")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if tool.mode != shareModeSSH {
		t.Errorf("mode = %v, want shareModeSSH", tool.mode)
	}
	want := sshProvider{name: "serveo", host: "serveo.net", user: "nokey", remotePort: "80"}
	if tool.ssh != want {
		t.Errorf("ssh = %+v, want %+v", tool.ssh, want)
	}
}

func TestPickShareTool_explicitLocalhostRun(t *testing.T) {
	tool, err := pickShareTool(false, false, false, false, true, false, "", "", "", "")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if tool.mode != shareModeSSH {
		t.Errorf("mode = %v, want shareModeSSH", tool.mode)
	}
	want := sshProvider{name: "localhost-run", host: "localhost.run", user: "nokey", remotePort: "80"}
	if tool.ssh != want {
		t.Errorf("ssh = %+v, want %+v", tool.ssh, want)
	}
}

func TestPickShareTool_explicitPinggy(t *testing.T) {
	tool, err := pickShareTool(false, false, false, false, false, true, "", "", "", "")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if tool.mode != shareModeSSH {
		t.Errorf("mode = %v, want shareModeSSH", tool.mode)
	}
	want := sshProvider{name: "pinggy", host: "free.pinggy.io", port: 443, remotePort: "0"}
	if tool.ssh != want {
		t.Errorf("ssh = %+v, want %+v", tool.ssh, want)
	}
}

// A Pinggy token is the SSH user, and a tokened connection goes to the pro
// endpoint rather than the free one.
func TestPickShareTool_pinggyTokenPicksTheProEndpoint(t *testing.T) {
	tool, err := pickShareTool(false, false, false, false, false, true, "", "", "", "tok123")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	want := sshProvider{name: "pinggy", host: "pro.pinggy.io", port: 443, user: "tok123", remotePort: "0"}
	if tool.ssh != want {
		t.Errorf("ssh = %+v, want %+v", tool.ssh, want)
	}
}

func TestPickShareTool_autoDetect_ngrokFirst(t *testing.T) {
	t.Setenv("PATH", fakeBin(t, "ngrok", "cloudflared", "expose", "ssh"))
	tool, err := pickShareTool(false, false, false, false, false, false, "", "", "", "")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if tool.mode != shareModeNgrok {
		t.Errorf("mode = %v, want shareModeNgrok (ngrok takes priority)", tool.mode)
	}
}

func TestPickShareTool_autoDetect_cloudflareBeforeExpose(t *testing.T) {
	t.Setenv("PATH", fakeBin(t, "cloudflared", "expose", "ssh"))
	tool, err := pickShareTool(false, false, false, false, false, false, "", "", "", "")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if tool.mode != shareModeCloudflare {
		t.Errorf("mode = %v, want shareModeCloudflare", tool.mode)
	}
}

func TestPickShareTool_autoDetect_expose(t *testing.T) {
	t.Setenv("PATH", fakeBin(t, "expose", "ssh"))
	tool, err := pickShareTool(false, false, false, false, false, false, "", "", "", "")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if tool.mode != shareModeExpose {
		t.Errorf("mode = %v, want shareModeExpose", tool.mode)
	}
}

func TestPickShareTool_autoDetect_sshFallback(t *testing.T) {
	t.Setenv("PATH", fakeBin(t, "ssh"))
	tool, err := pickShareTool(false, false, false, false, false, false, "", "", "", "")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if tool.mode != shareModeSSH {
		t.Errorf("mode = %v, want shareModeSSH", tool.mode)
	}
	if tool.ssh.host != "localhost.run" {
		t.Errorf("ssh.host = %q, want localhost.run", tool.ssh.host)
	}
}

func TestPickShareTool_autoDetect_noTools(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	_, err := pickShareTool(false, false, false, false, false, false, "", "", "", "")
	if err == nil {
		t.Fatal("expected error, got nil")
	}
	if !strings.Contains(err.Error(), "no tunnel tool found") {
		t.Errorf("error %q does not mention 'no tunnel tool found'", err)
	}
}

func TestPickShareTool_domain_withExplicitCloudflare(t *testing.T) {
	t.Setenv("PATH", fakeBin(t, "ngrok", "cloudflared"))
	tool, err := pickShareTool(false, true, false, false, false, false, "dev.example.com", "", "", "")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if tool.mode != shareModeCloudflare {
		t.Errorf("mode = %v, want shareModeCloudflare", tool.mode)
	}
	if tool.domain != "dev.example.com" {
		t.Errorf("domain = %q, want dev.example.com", tool.domain)
	}
}

func TestPickShareTool_domain_withCloudflareDefault(t *testing.T) {
	t.Setenv("PATH", fakeBin(t, "ngrok", "cloudflared"))
	tool, err := pickShareTool(false, false, false, false, false, false, "dev.example.com", "cloudflare", "", "")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if tool.mode != shareModeCloudflare {
		t.Errorf("mode = %v, want shareModeCloudflare", tool.mode)
	}
	if tool.domain != "dev.example.com" {
		t.Errorf("domain = %q, want dev.example.com", tool.domain)
	}
}

func TestPickShareTool_domain_impliesCloudflare(t *testing.T) {
	t.Setenv("PATH", fakeBin(t, "ngrok", "cloudflared"))
	// --domain is Cloudflare-only, so it selects the tool with no flag at all and
	// outranks a configured default pointing somewhere else.
	for _, defaultTool := range []string{"", "ngrok"} {
		tool, err := pickShareTool(false, false, false, false, false, false, "dev.example.com", defaultTool, "", "")
		if err != nil {
			t.Errorf("default %q: unexpected error: %v", defaultTool, err)
			continue
		}
		if tool.mode != shareModeCloudflare {
			t.Errorf("default %q: mode = %v, want shareModeCloudflare", defaultTool, tool.mode)
		}
		if tool.domain != "dev.example.com" {
			t.Errorf("default %q: domain = %q, want dev.example.com", defaultTool, tool.domain)
		}
	}
}

func TestPickShareTool_domain_withOtherTool(t *testing.T) {
	t.Setenv("PATH", fakeBin(t, "ngrok", "cloudflared"))
	for _, p := range [][4]bool{
		{true, false, false, false},
		{false, true, false, false},
		{false, false, true, false},
		{false, false, false, true},
	} {
		_, err := pickShareTool(false, false, p[0], p[1], p[2], p[3], "dev.example.com", "", "", "")
		if err == nil || !strings.Contains(err.Error(), "--domain works with Cloudflare Tunnel or ngrok") {
			t.Errorf("pickShareTool%v: error = %v, want '--domain works with Cloudflare Tunnel or ngrok'", p, err)
		}
	}
}

// ngrok reserves domains of its own, so --domain means the same thing there: a
// public URL that survives the next run.
func TestPickShareTool_domain_withExplicitNgrok(t *testing.T) {
	t.Setenv("PATH", fakeBin(t, "ngrok", "cloudflared"))
	tool, err := pickShareTool(true, false, false, false, false, false, "myapp.ngrok.app", "", "", "")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if tool.mode != shareModeNgrok {
		t.Errorf("mode = %v, want shareModeNgrok", tool.mode)
	}
	if tool.ngrok.domain != "myapp.ngrok.app" {
		t.Errorf("ngrok.domain = %q, want myapp.ngrok.app", tool.ngrok.domain)
	}
}

func TestPickShareTool_domain_cloudflaredAbsent(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	_, err := pickShareTool(false, true, false, false, false, false, "dev.example.com", "", "", "")
	if err == nil || !strings.Contains(err.Error(), "cloudflared not found") {
		t.Errorf("error = %v, want 'cloudflared not found'", err)
	}
}

func TestPickShareTool_defaultTool_used(t *testing.T) {
	t.Setenv("PATH", fakeBin(t, "ngrok", "cloudflared", "expose", "ssh"))
	cases := []struct {
		defaultTool string
		wantMode    shareMode
		wantSSHHost string
	}{
		{"ngrok", shareModeNgrok, ""},
		{"cloudflare", shareModeCloudflare, ""},
		{"expose", shareModeExpose, ""},
		{"serveo", shareModeSSH, "serveo.net"},
		{"localhost-run", shareModeSSH, "localhost.run"},
		{"pinggy", shareModeSSH, "free.pinggy.io"},
	}
	for _, c := range cases {
		tool, err := pickShareTool(false, false, false, false, false, false, "", c.defaultTool, "", "")
		if err != nil {
			t.Errorf("default %q: unexpected error: %v", c.defaultTool, err)
			continue
		}
		if tool.mode != c.wantMode {
			t.Errorf("default %q: mode = %v, want %v", c.defaultTool, tool.mode, c.wantMode)
		}
		if tool.ssh.host != c.wantSSHHost {
			t.Errorf("default %q: ssh.host = %q, want %q", c.defaultTool, tool.ssh.host, c.wantSSHHost)
		}
	}
}

func TestPickShareTool_defaultTool_flagOverrides(t *testing.T) {
	t.Setenv("PATH", fakeBin(t, "ngrok", "cloudflared"))
	tool, err := pickShareTool(true, false, false, false, false, false, "", "cloudflare", "", "")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if tool.mode != shareModeNgrok {
		t.Errorf("mode = %v, want shareModeNgrok (flag beats default)", tool.mode)
	}
}

func TestPickShareTool_defaultTool_missingBinary_namesTheDefault(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	for _, c := range []struct{ defaultTool, wantBinary string }{
		{"ngrok", "ngrok"}, {"cloudflare", "cloudflared"}, {"expose", "expose"},
	} {
		_, err := pickShareTool(false, false, false, false, false, false, "", c.defaultTool, "", "")
		if err == nil {
			t.Errorf("default %q: expected an error, got nil", c.defaultTool)
			continue
		}
		if !strings.Contains(err.Error(), c.wantBinary+" not found") {
			t.Errorf("default %q: error = %v, want %q not found", c.defaultTool, err, c.wantBinary)
		}
		if !strings.Contains(err.Error(), "lerd share:tool") {
			t.Errorf("default %q: error should point at share:tool, got %v", c.defaultTool, err)
		}
	}
}

func TestPickShareTool_explicitFlag_missingBinary_omitsTheHint(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	_, err := pickShareTool(true, false, false, false, false, false, "", "", "", "")
	if err == nil {
		t.Fatal("expected an error, got nil")
	}
	if strings.Contains(err.Error(), "share:tool") {
		t.Errorf("an explicit --ngrok should not mention the default, got %v", err)
	}
}

func TestPickShareTool_defaultTool_unknown(t *testing.T) {
	t.Setenv("PATH", fakeBin(t, "ngrok"))
	_, err := pickShareTool(false, false, false, false, false, false, "", "bogus", "", "")
	if err == nil || !strings.Contains(err.Error(), "unknown default share tool") {
		t.Errorf("error = %v, want 'unknown default share tool'", err)
	}
}

// ── ensureCloudflareTunnel ────────────────────────────────────────────────────

// fakeTunnelID is the id the fake cloudflared reports from "tunnel list", and so
// the stem of the credentials file ensureCloudflareTunnel looks for.
const fakeTunnelID = "11111111-2222-3333-4444-555555555555"

// fakeCloudflared installs a fake cloudflared script and returns its log file.
// The script logs every invocation; createExit/routeExit control the exit codes
// and output of "tunnel create" / "tunnel route dns". "tunnel login" writes
// cert.pem under $HOME/.cloudflared.
func fakeCloudflared(t *testing.T, createOut string, createExit int, routeOut string, routeExit int) string {
	t.Helper()
	dir := t.TempDir()
	logFile := filepath.Join(dir, "calls.log")
	// The route case succeeds once --overwrite-dns is passed, mirroring cloudflared
	// repointing an existing record, so a "route retries with overwrite" flow ends
	// in success.
	script := fmt.Sprintf(`#!/bin/sh
echo "$@" >> %q
case "$1 $2" in
"tunnel login") : > "$HOME/.cloudflared/cert.pem";;
"tunnel create") echo %q; exit %d;;
"tunnel list") printf '[{"id":"%s","name":"%%s"}]\n' "$4";;
"tunnel route")
  case "$*" in *--overwrite-dns*) echo routed; exit 0;; *) echo %q; exit %d;; esac;;
esac
`, logFile, createOut, createExit, fakeTunnelID, routeOut, routeExit)
	if err := os.WriteFile(filepath.Join(dir, "cloudflared"), []byte(script), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	return logFile
}

// certWithTunnelCredentials points TUNNEL_ORIGIN_CERT at a fresh cert with the
// credentials file for fakeTunnelID beside it, the state of a machine that
// created the tunnel itself.
func certWithTunnelCredentials(t *testing.T) {
	t.Helper()
	dir := newCertDir(t)
	if err := os.WriteFile(filepath.Join(dir, fakeTunnelID+".json"), []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
}

// certWithoutTunnelCredentials leaves the credentials file out, the state of a
// machine where the tunnel was created somewhere else.
func certWithoutTunnelCredentials(t *testing.T) {
	t.Helper()
	newCertDir(t)
}

func newCertDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "cert.pem"), []byte("x"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TUNNEL_ORIGIN_CERT", filepath.Join(dir, "cert.pem"))
	return dir
}

func readCalls(t *testing.T, logFile string) string {
	t.Helper()
	b, _ := os.ReadFile(logFile)
	return string(b)
}

func TestEnsureCloudflareTunnel_happyPath_logsInWhenNoCert(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("TUNNEL_ORIGIN_CERT", "")
	if err := os.MkdirAll(filepath.Join(home, ".cloudflared"), 0755); err != nil {
		t.Fatal(err)
	}
	logFile := fakeCloudflared(t, "created", 0, "routed", 0)

	name, err := ensureCloudflareTunnel("mysite", "dev.example.com", true)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if name != "lerd-mysite" {
		t.Errorf("name = %q, want lerd-mysite", name)
	}
	calls := readCalls(t, logFile)
	for _, want := range []string{"tunnel login", "tunnel create lerd-mysite", "tunnel route dns lerd-mysite dev.example.com"} {
		if !strings.Contains(calls, want) {
			t.Errorf("calls %q missing %q", calls, want)
		}
	}
}

func TestEnsureCloudflareTunnel_skipsLoginWhenCertExists(t *testing.T) {
	cert := filepath.Join(t.TempDir(), "cert.pem")
	if err := os.WriteFile(cert, []byte("x"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TUNNEL_ORIGIN_CERT", cert)
	logFile := fakeCloudflared(t, "created", 0, "routed", 0)

	if _, err := ensureCloudflareTunnel("mysite", "dev.example.com", true); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if strings.Contains(readCalls(t, logFile), "tunnel login") {
		t.Error("tunnel login was called despite existing cert")
	}
}

func TestEnsureCloudflareTunnel_toleratesExistingTunnelAndRoute(t *testing.T) {
	certWithTunnelCredentials(t)
	fakeCloudflared(t, "tunnel with name already exists", 1, "record with that host already exists", 1)

	var name string
	var err error
	out := captureStdout(t, func() { name, err = ensureCloudflareTunnel("mysite", "dev.example.com", true) })
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if name != "lerd-mysite" {
		t.Errorf("name = %q, want lerd-mysite", name)
	}
	if !strings.Contains(out, "already exists") {
		t.Errorf("expected a note about the existing record, got %q", out)
	}
}

// A tunnel that exists on the account with no local credentials is recovered
// automatically: lerd deletes the orphaned tunnel and creates a fresh one,
// rather than failing and asking the user to do it by hand.
func TestEnsureCloudflareTunnel_missingCredentialsRecreatesTunnel(t *testing.T) {
	certWithoutTunnelCredentials(t)
	logFile := fakeCloudflaredRecovering(t)

	name, err := ensureCloudflareTunnel("mysite", "dev.example.com", true)
	if err != nil {
		t.Fatalf("expected auto-recovery, got error: %v", err)
	}
	if name != "lerd-mysite" {
		t.Errorf("name = %q, want lerd-mysite", name)
	}
	calls := readCalls(t, logFile)
	if !strings.Contains(calls, "tunnel delete lerd-mysite") {
		t.Errorf("the orphaned tunnel was not deleted:\n%s", calls)
	}
	// Two creates: the first hits "already exists", the recovery one succeeds.
	if strings.Count(calls, "tunnel create lerd-mysite") < 2 {
		t.Errorf("the tunnel was not recreated after delete:\n%s", calls)
	}
	// The DNS record still points at the deleted tunnel, so the route must
	// force it onto the new one (else Cloudflare serves error 1033).
	if !strings.Contains(calls, "tunnel route dns --overwrite-dns lerd-mysite dev.example.com") {
		t.Errorf("recreated tunnel's DNS was not force-repointed:\n%s", calls)
	}
}

// A normal (non-recovery) route must not force-overwrite the DNS, so a record a
// user aimed elsewhere is respected.
func TestEnsureCloudflareTunnel_normalRouteDoesNotOverwriteDNS(t *testing.T) {
	certWithTunnelCredentials(t)
	logFile := fakeCloudflared(t, "created", 0, "routed", 0)

	if _, err := ensureCloudflareTunnel("mysite", "dev.example.com", true); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if strings.Contains(readCalls(t, logFile), "--overwrite-dns") {
		t.Errorf("a normal share must not overwrite DNS:\n%s", readCalls(t, logFile))
	}
}

// fakeCloudflaredRecovering is a stateful fake: "tunnel create" reports the
// tunnel already exists until a "tunnel delete" has run (detected in the call
// log), after which it succeeds, as a real recreate would once the orphan is gone.
func fakeCloudflaredRecovering(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	logFile := filepath.Join(dir, "calls.log")
	marker := filepath.Join(dir, "deleted")
	// Only shell builtins: the fake runs with a PATH holding just this dir, so
	// external tools (touch, grep) are unavailable. ": > file" creates the
	// marker via redirection, "[ -f ]" tests it, mirroring the login case.
	script := fmt.Sprintf(`#!/bin/sh
echo "$@" >> %q
case "$1 $2" in
"tunnel create")
  if [ -f %q ]; then echo created; exit 0; else echo "tunnel with name already exists"; exit 1; fi;;
"tunnel delete") : > %q;;
"tunnel list") printf '[{"id":"%s","name":"%%s"}]\n' "$4";;
"tunnel route")
  case "$*" in *--overwrite-dns*) echo routed; exit 0;; *) echo "record with that host already exists"; exit 1;; esac;;
esac
`, logFile, marker, marker, fakeTunnelID)
	if err := os.WriteFile(filepath.Join(dir, "cloudflared"), []byte(script), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	return logFile
}

func TestEnsureCloudflareTunnel_freshRouteWarnsAboutPropagation(t *testing.T) {
	certWithTunnelCredentials(t)
	fakeCloudflared(t, "created", 0, "Added CNAME dev.example.com which will route to this tunnel", 0)

	out := captureStdout(t, func() {
		if _, err := ensureCloudflareTunnel("mysite", "dev.example.com", true); err != nil {
			t.Errorf("unexpected error: %v", err)
		}
	})
	if !strings.Contains(out, "30 minutes") {
		t.Errorf("a freshly added record should warn about resolver caching, got %q", out)
	}
}

func TestEnsureCloudflareTunnel_reusedRouteStaysQuiet(t *testing.T) {
	certWithTunnelCredentials(t)
	fakeCloudflared(t, "created", 0, "", 0)

	out := captureStdout(t, func() {
		if _, err := ensureCloudflareTunnel("mysite", "dev.example.com", true); err != nil {
			t.Errorf("unexpected error: %v", err)
		}
	})
	if strings.Contains(out, "30 minutes") {
		t.Errorf("an unchanged route should not warn about propagation, got %q", out)
	}
}

func TestEnsureCloudflareTunnel_createFailurePropagates(t *testing.T) {
	cert := filepath.Join(t.TempDir(), "cert.pem")
	if err := os.WriteFile(cert, []byte("x"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TUNNEL_ORIGIN_CERT", cert)
	fakeCloudflared(t, "auth error", 1, "routed", 0)

	_, err := ensureCloudflareTunnel("mysite", "dev.example.com", true)
	if err == nil || !strings.Contains(err.Error(), "tunnel create") {
		t.Errorf("error = %v, want tunnel create failure", err)
	}
}

func TestEnsureCloudflareTunnel_routeFailurePropagates(t *testing.T) {
	cert := filepath.Join(t.TempDir(), "cert.pem")
	if err := os.WriteFile(cert, []byte("x"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TUNNEL_ORIGIN_CERT", cert)
	fakeCloudflared(t, "created", 0, "zone not found", 1)

	_, err := ensureCloudflareTunnel("mysite", "dev.example.com", true)
	if err == nil || !strings.Contains(err.Error(), "route dns") {
		t.Errorf("error = %v, want route dns failure", err)
	}
}

// ── startHostProxy ────────────────────────────────────────────────────────────

// proxyPort parses the port from a URL string like "http://127.0.0.1:PORT".
// onPort is an nginx that stays on one plain HTTP port.
func onPort(port int) func() (int, int) { return func() (int, int) { return port, 0 } }

func proxyPort(t *testing.T, rawURL string) int {
	t.Helper()
	_, portStr, err := net.SplitHostPort(strings.TrimPrefix(strings.TrimPrefix(rawURL, "http://"), "https://"))
	if err != nil {
		t.Fatalf("parsing port from %q: %v", rawURL, err)
	}
	var port int
	fmt.Sscanf(portStr, "%d", &port)
	return port
}

// doProxy sends a GET to the proxy with the given Host header and returns the response.
func doProxy(t *testing.T, port int, host string) *http.Response {
	t.Helper()
	req, err := http.NewRequest("GET", fmt.Sprintf("http://127.0.0.1:%d/", port), nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Host = host
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("proxy request: %v", err)
	}
	return resp
}

func TestStartHostProxy_rewritesHostHeader(t *testing.T) {
	var gotHost string
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotHost = r.Host
		w.WriteHeader(http.StatusOK)
	}))
	defer backend.Close()

	port, stop, err := startHostProxy("mysite.test", onPort(proxyPort(t, backend.URL)), false, nil)
	if err != nil {
		t.Fatalf("startHostProxy: %v", err)
	}
	defer stop()

	resp := doProxy(t, port, "abc.trycloudflare.com")
	resp.Body.Close()

	if gotHost != "mysite.test" {
		t.Errorf("backend Host = %q, want %q", gotHost, "mysite.test")
	}
}

func TestStartHostProxy_setsForwardedHeaders(t *testing.T) {
	var gotXFH, gotXFP string
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotXFH = r.Header.Get("X-Forwarded-Host")
		gotXFP = r.Header.Get("X-Forwarded-Proto")
		w.WriteHeader(http.StatusOK)
	}))
	defer backend.Close()

	port, stop, err := startHostProxy("mysite.test", onPort(proxyPort(t, backend.URL)), false, nil)
	if err != nil {
		t.Fatalf("startHostProxy: %v", err)
	}
	defer stop()

	resp := doProxy(t, port, "abc.trycloudflare.com")
	resp.Body.Close()

	if gotXFH != "abc.trycloudflare.com" {
		t.Errorf("X-Forwarded-Host = %q, want %q", gotXFH, "abc.trycloudflare.com")
	}
	if gotXFP != "https" {
		t.Errorf("X-Forwarded-Proto = %q, want https", gotXFP)
	}
}

// Expose forwards to the proxy with Host set to the proxy's own address and
// the public host in X-Forwarded-Host; the app and the body rewrite must see
// the public host, not 127.0.0.1.
func TestStartHostProxy_keepsTunnelForwardedHost(t *testing.T) {
	var gotXFH string
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotXFH = r.Header.Get("X-Forwarded-Host")
		w.Header().Set("Content-Type", "text/html")
		fmt.Fprint(w, `<link href="https://mysite.test/app.css">`)
	}))
	defer backend.Close()

	port, stop, err := startHostProxy("mysite.test", onPort(proxyPort(t, backend.URL)), false, nil)
	if err != nil {
		t.Fatalf("startHostProxy: %v", err)
	}
	defer stop()

	req, _ := http.NewRequest("GET", fmt.Sprintf("http://127.0.0.1:%d/", port), nil)
	req.Host = fmt.Sprintf("127.0.0.1:%d", port)
	req.Header.Set("X-Forwarded-Host", "mysite.share.example.com")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()

	if gotXFH != "mysite.share.example.com" {
		t.Errorf("X-Forwarded-Host = %q, want %q", gotXFH, "mysite.share.example.com")
	}
	if want := `<link href="https://mysite.share.example.com/app.css">`; string(body) != want {
		t.Errorf("body = %q, want %q", body, want)
	}
}

// ngrok, cloudflared and the SSH tunnels pass a visitor's own X-Forwarded-Host
// through, so a public Host must win over it or the app builds links for it.
func TestStartHostProxy_ignoresSpoofedForwardedHost(t *testing.T) {
	var gotXFH string
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotXFH = r.Header.Get("X-Forwarded-Host")
		w.WriteHeader(http.StatusOK)
	}))
	defer backend.Close()

	port, stop, err := startHostProxy("mysite.test", onPort(proxyPort(t, backend.URL)), false, nil)
	if err != nil {
		t.Fatalf("startHostProxy: %v", err)
	}
	defer stop()

	req, _ := http.NewRequest("GET", fmt.Sprintf("http://127.0.0.1:%d/", port), nil)
	req.Host = "abc.trycloudflare.com"
	req.Header.Set("X-Forwarded-Host", "evil.example.com")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()

	if gotXFH != "abc.trycloudflare.com" {
		t.Errorf("X-Forwarded-Host = %q, want %q", gotXFH, "abc.trycloudflare.com")
	}
}

func TestStartHostProxy_rewritesLocationHeader(t *testing.T) {
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Location", "http://mysite.test/dashboard")
		w.WriteHeader(http.StatusFound)
	}))
	defer backend.Close()

	port, stop, err := startHostProxy("mysite.test", onPort(proxyPort(t, backend.URL)), false, nil)
	if err != nil {
		t.Fatalf("startHostProxy: %v", err)
	}
	defer stop()

	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}
	req, _ := http.NewRequest("GET", fmt.Sprintf("http://127.0.0.1:%d/", port), nil)
	req.Host = "abc.trycloudflare.com"
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()

	loc := resp.Header.Get("Location")
	if !strings.Contains(loc, "abc.trycloudflare.com") {
		t.Errorf("Location = %q, want it to contain tunnel host", loc)
	}
	if strings.Contains(loc, "mysite.test") {
		t.Errorf("Location = %q still contains local domain", loc)
	}
}

func TestStartHostProxy_rewritesLocationHeader_httpToHttps(t *testing.T) {
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Location", "http://mysite.test/login")
		w.WriteHeader(http.StatusFound)
	}))
	defer backend.Close()

	port, stop, err := startHostProxy("mysite.test", onPort(proxyPort(t, backend.URL)), false, nil)
	if err != nil {
		t.Fatalf("startHostProxy: %v", err)
	}
	defer stop()

	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}
	req, _ := http.NewRequest("GET", fmt.Sprintf("http://127.0.0.1:%d/", port), nil)
	req.Host = "tunnel.example.com"
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()

	loc := resp.Header.Get("Location")
	if !strings.HasPrefix(loc, "https://") {
		t.Errorf("Location = %q, want https:// prefix after rewrite", loc)
	}
}

func TestStartHostProxy_rewritesEveryLinkHeader(t *testing.T) {
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Add("Link", `<https://mysite.test/@lerd-vite/a.woff2>; rel="preload"; as="font", <http://mysite.test/b.css>; rel="preload"; as="style"`)
		w.Header().Add("Link", `<https://mysite.test/c.js>; rel="modulepreload"`)
		w.WriteHeader(http.StatusOK)
	}))
	defer backend.Close()

	port, stop, err := startHostProxy("mysite.test", onPort(proxyPort(t, backend.URL)), false, nil)
	if err != nil {
		t.Fatalf("startHostProxy: %v", err)
	}
	defer stop()

	req, _ := http.NewRequest("GET", fmt.Sprintf("http://127.0.0.1:%d/", port), nil)
	req.Host = "share.example.com"
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()

	want := []string{
		`<https://share.example.com/@lerd-vite/a.woff2>; rel="preload"; as="font", <https://share.example.com/b.css>; rel="preload"; as="style"`,
		`<https://share.example.com/c.js>; rel="modulepreload"`,
	}
	got := resp.Header.Values("Link")
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("Link = %q, want %q", got, want)
	}
}

func TestStartHostProxy_rewritesHTMLBody(t *testing.T) {
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		fmt.Fprintf(w, `<a href="http://mysite.test/page">link</a>`)
	}))
	defer backend.Close()

	port, stop, err := startHostProxy("mysite.test", onPort(proxyPort(t, backend.URL)), false, nil)
	if err != nil {
		t.Fatalf("startHostProxy: %v", err)
	}
	defer stop()

	resp := doProxy(t, port, "abc.trycloudflare.com")
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()

	if strings.Contains(string(body), "mysite.test") {
		t.Errorf("body still contains local domain: %s", body)
	}
	if !strings.Contains(string(body), "abc.trycloudflare.com") {
		t.Errorf("body does not contain tunnel host: %s", body)
	}
}

func TestStartHostProxy_doesNotRewriteBinaryBody(t *testing.T) {
	original := []byte{0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A} // PNG header
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		w.Write(original)
	}))
	defer backend.Close()

	port, stop, err := startHostProxy("mysite.test", onPort(proxyPort(t, backend.URL)), false, nil)
	if err != nil {
		t.Fatalf("startHostProxy: %v", err)
	}
	defer stop()

	resp := doProxy(t, port, "abc.trycloudflare.com")
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()

	if string(body) != string(original) {
		t.Errorf("binary body was modified")
	}
}

func TestStartHostProxy_listensOnLoopback(t *testing.T) {
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer backend.Close()

	port, stop, err := startHostProxy("mysite.test", onPort(proxyPort(t, backend.URL)), false, nil)
	if err != nil {
		t.Fatalf("startHostProxy: %v", err)
	}
	defer stop()

	// Must be reachable on 127.0.0.1 (not just ::1)
	resp, err := http.Get(fmt.Sprintf("http://127.0.0.1:%d/", port))
	if err != nil {
		t.Fatalf("proxy not reachable on 127.0.0.1: %v", err)
	}
	resp.Body.Close()
}

func TestStartHostProxy_requestsIdentityEncoding(t *testing.T) {
	var gotAE string
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAE = r.Header.Get("Accept-Encoding")
		w.WriteHeader(http.StatusOK)
	}))
	defer backend.Close()

	port, stop, err := startHostProxy("mysite.test", onPort(proxyPort(t, backend.URL)), false, nil)
	if err != nil {
		t.Fatalf("startHostProxy: %v", err)
	}
	defer stop()

	resp := doProxy(t, port, "abc.trycloudflare.com")
	resp.Body.Close()

	if gotAE != "identity" {
		t.Errorf("upstream Accept-Encoding = %q, want %q", gotAE, "identity")
	}
}

func TestStartHostProxy_rewritesGzippedHTMLBody(t *testing.T) {
	original := `<link rel="stylesheet" href="http://mysite.test/app.css"><script src="http://mysite.test/app.js"></script>`
	var buf bytes.Buffer
	gw := gzip.NewWriter(&buf)
	if _, err := gw.Write([]byte(original)); err != nil {
		t.Fatalf("gzip write: %v", err)
	}
	gw.Close()
	compressed := buf.Bytes()

	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		w.Header().Set("Content-Encoding", "gzip")
		w.Write(compressed)
	}))
	defer backend.Close()

	port, stop, err := startHostProxy("mysite.test", onPort(proxyPort(t, backend.URL)), false, nil)
	if err != nil {
		t.Fatalf("startHostProxy: %v", err)
	}
	defer stop()

	resp := doProxy(t, port, "abc.trycloudflare.com")
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()

	if resp.Header.Get("Content-Encoding") != "" {
		t.Errorf("Content-Encoding = %q, want empty after rewrite", resp.Header.Get("Content-Encoding"))
	}
	if strings.Contains(string(body), "mysite.test") {
		t.Errorf("body still contains local domain: %s", body)
	}
	if !strings.Contains(string(body), "abc.trycloudflare.com") {
		t.Errorf("body does not contain tunnel host: %s", body)
	}
}

// JSON escapes its slashes, so an absolute URL reaches the browser as
// https:\/\/mysite.test\/x. Missed by the rewrite it stays pointed at a domain
// only this machine resolves, and the fetch it feeds is blocked cross-origin.
func TestStartHostProxy_rewritesEscapedURLsInJSONBody(t *testing.T) {
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"url":"https:\/\/mysite.test\/checkout"}`)
	}))
	defer backend.Close()

	port, stop, err := startHostProxy("mysite.test", onPort(proxyPort(t, backend.URL)), false, nil)
	if err != nil {
		t.Fatalf("startHostProxy: %v", err)
	}
	defer stop()

	resp := doProxy(t, port, "abc.trycloudflare.com")
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()

	if strings.Contains(string(body), "mysite.test") {
		t.Errorf("escaped URL kept the local domain: %s", body)
	}
	if !strings.Contains(string(body), `https:\/\/abc.trycloudflare.com\/checkout`) {
		t.Errorf("escaped URL was not rewritten in place: %s", body)
	}
}

// The tunnel is always TLS, so a plain-http local URL has to come back https or
// the browser blocks it as mixed content on the page it was rewritten into.
func TestStartHostProxy_upgradesRewrittenBodyURLsToHTTPS(t *testing.T) {
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		fmt.Fprint(w, `<img src="http://mysite.test/logo.png">`)
	}))
	defer backend.Close()

	port, stop, err := startHostProxy("mysite.test", onPort(proxyPort(t, backend.URL)), false, nil)
	if err != nil {
		t.Fatalf("startHostProxy: %v", err)
	}
	defer stop()

	resp := doProxy(t, port, "abc.trycloudflare.com")
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()

	if !strings.Contains(string(body), "https://abc.trycloudflare.com/logo.png") {
		t.Errorf("body URL was not upgraded to https: %s", body)
	}
}

// An external redirect can come back as a header of its own rather than a
// Location, and a client that follows it lands on a domain only this machine
// resolves.
func TestStartHostProxy_rewritesRedirectHeadersBesidesLocation(t *testing.T) {
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Inertia-Location", "https://mysite.test/login")
		w.Header().Set("Content-Location", "https://mysite.test/canonical")
		w.WriteHeader(http.StatusConflict)
	}))
	defer backend.Close()

	port, stop, err := startHostProxy("mysite.test", onPort(proxyPort(t, backend.URL)), false, nil)
	if err != nil {
		t.Fatalf("startHostProxy: %v", err)
	}
	defer stop()

	resp := doProxy(t, port, "abc.trycloudflare.com")
	resp.Body.Close()

	for _, h := range []string{"X-Inertia-Location", "Content-Location"} {
		if got := resp.Header.Get(h); strings.Contains(got, "mysite.test") {
			t.Errorf("%s = %q still points at the local domain", h, got)
		}
	}
}

func TestStartHostProxy_stopClosesListener(t *testing.T) {
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer backend.Close()

	port, stop, err := startHostProxy("mysite.test", onPort(proxyPort(t, backend.URL)), false, nil)
	if err != nil {
		t.Fatalf("startHostProxy: %v", err)
	}
	stop()

	_, err = http.Get(fmt.Sprintf("http://127.0.0.1:%d/", port))
	if err == nil {
		t.Error("expected connection error after stop, got nil")
	}
}

// ── share target ──────────────────────────────────────────────────────────────

// A worktree is served on its own subdomain, so a tunnel started from one must
// front that domain rather than the parent site's.
func TestShareTargetFor_worktreeUsesTheBranchDomain(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	parent, _ := makeWorktreeLayout(t, "rapids", "feature")
	site := &config.Site{Name: "rapids", Path: parent, Domains: []string{"rapids.test"}, Secured: true}

	target, err := shareTargetFor(site, "feature")
	if err != nil {
		t.Fatalf("shareTargetFor: %v", err)
	}
	if target.domain != "feature.rapids.test" {
		t.Errorf("domain = %q, want feature.rapids.test", target.domain)
	}
	if !target.secured {
		t.Error("a worktree inherits the parent's TLS state")
	}
	// The Cloudflare named tunnel is keyed off this, so a branch must not
	// reuse the parent's tunnel and take over its hostname.
	if target.name == site.Name {
		t.Errorf("name = %q, want a name distinct from the site's", target.name)
	}
}

func TestShareTargetFor_siteUsesItsPrimaryDomain(t *testing.T) {
	site := &config.Site{Name: "rapids", Domains: []string{"rapids.test"}}
	target, err := shareTargetFor(site, "")
	if err != nil {
		t.Fatalf("shareTargetFor: %v", err)
	}
	if target.domain != "rapids.test" || target.name != "rapids" {
		t.Errorf("target = %+v, want the site's own domain and name", target)
	}
}

func TestShareTargetFor_unknownBranchErrors(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	parent, _ := makeWorktreeLayout(t, "rapids", "feature")
	site := &config.Site{Name: "rapids", Path: parent, Domains: []string{"rapids.test"}}

	if _, err := shareTargetFor(site, "nope"); err == nil {
		t.Fatal("expected an error for a branch with no worktree")
	}
}

// Aiming a tunnel at nginx with a rewritten Host makes a secured site answer
// the redirect to HTTPS with its own .test domain, which is where the public
// hostname is lost. Every tool goes through the local proxy instead, which
// rewrites that Location header back to the tunnel host.
func TestBuildTunnelCommand_ngrokGoesThroughTheLocalProxy(t *testing.T) {
	target := shareTarget{name: "rapids-feature", domain: "feature.rapids.test", secured: true}
	cmd, stop, err := buildTunnelCommand(&shareTool{mode: shareModeNgrok}, "", target, true)
	if err != nil {
		t.Fatalf("buildTunnelCommand: %v", err)
	}
	defer stop()
	args := strings.Join(cmd.Args, " ")
	if strings.Contains(args, "--host-header") {
		t.Errorf("args = %v, the proxy sets Host so the tool must not rewrite it", cmd.Args)
	}
	if strings.Contains(args, target.domain) {
		t.Errorf("args = %v, want the local proxy rather than the site domain", cmd.Args)
	}
	if !strings.Contains(args, "http "+proxyPortFrom(t, cmd.Args)) {
		t.Errorf("args = %v, want ngrok pointed at the proxy port", cmd.Args)
	}
}

func TestBuildTunnelCommand_exposeGoesThroughTheLocalProxy(t *testing.T) {
	target := shareTarget{name: "rapids-feature", domain: "feature.rapids.test", secured: true}
	cmd, stop, err := buildTunnelCommand(&shareTool{mode: shareModeExpose}, "", target, true)
	if err != nil {
		t.Fatalf("buildTunnelCommand: %v", err)
	}
	defer stop()
	args := strings.Join(cmd.Args, " ")
	if strings.Contains(args, target.domain) {
		t.Errorf("args = %v, want the local proxy rather than the site domain", cmd.Args)
	}
	if !strings.Contains(args, "http://127.0.0.1:") {
		t.Errorf("args = %v, want expose pointed at the proxy on loopback", cmd.Args)
	}
}

// Expose names the tunnel after the host it is pointed at, so without an
// explicit subdomain a share claims the proxy's port number as its public name.
func TestBuildTunnelCommand_exposeAsksForTheSiteSubdomain(t *testing.T) {
	target := shareTarget{name: "rapids-feature", domain: "feature.rapids.test", secured: true}
	cmd, stop, err := buildTunnelCommand(&shareTool{mode: shareModeExpose}, "", target, true)
	if err != nil {
		t.Fatalf("buildTunnelCommand: %v", err)
	}
	defer stop()
	args := strings.Join(cmd.Args, " ")
	if !strings.Contains(args, "--subdomain=feature-rapids") {
		t.Errorf("args = %v, want the site label asked for as the subdomain", cmd.Args)
	}
}

// The two serveo-shaped providers predate the generalized SSH mode, so their
// invocation is pinned: default port, nokey user, a fixed remote port of 80.
func TestBuildTunnelCommand_serveoKeepsTheClassicSSHForm(t *testing.T) {
	target := shareTarget{name: "rapids", domain: "rapids.test", secured: false}
	tool, err := pickShareTool(false, false, false, true, false, false, "", "", "", "")
	if err != nil {
		t.Fatalf("pickShareTool: %v", err)
	}
	cmd, stop, err := buildTunnelCommand(tool, "", target, true)
	if err != nil {
		t.Fatalf("buildTunnelCommand: %v", err)
	}
	defer stop()
	if spec := sshRemoteSpec(t, cmd.Args); !strings.HasPrefix(spec, "80:localhost:") {
		t.Errorf("remote spec = %q, want the classic 80:localhost:<proxy port>", spec)
	}
	if got := cmd.Args[len(cmd.Args)-1]; got != "nokey@serveo.net" {
		t.Errorf("destination = %q, want nokey@serveo.net", got)
	}
	if strings.Contains(strings.Join(cmd.Args, " "), "-p ") {
		t.Errorf("args = %v, serveo must use ssh's default port", cmd.Args)
	}
}

// sshRemoteSpec returns the argument following -R.
func sshRemoteSpec(t *testing.T, args []string) string {
	t.Helper()
	for i, a := range args {
		if a == "-R" && i+1 < len(args) {
			return args[i+1]
		}
	}
	t.Fatalf("no -R in %v", args)
	return ""
}

// Pinggy listens on 443, wants the server to pick the remote port, and takes
// no user on the free tier.
func TestBuildTunnelCommand_pinggyUsesItsOwnSSHShape(t *testing.T) {
	target := shareTarget{name: "rapids", domain: "rapids.test", secured: false}
	tool, err := pickShareTool(false, false, false, false, false, true, "", "", "", "")
	if err != nil {
		t.Fatalf("pickShareTool: %v", err)
	}
	cmd, stop, err := buildTunnelCommand(tool, "", target, true)
	if err != nil {
		t.Fatalf("buildTunnelCommand: %v", err)
	}
	defer stop()
	if !strings.Contains(strings.Join(cmd.Args, " "), "-p 443") {
		t.Errorf("args = %v, want -p 443", cmd.Args)
	}
	if spec := sshRemoteSpec(t, cmd.Args); !strings.HasPrefix(spec, "0:localhost:") {
		t.Errorf("remote spec = %q, want a server-picked 0:localhost:<proxy port>", spec)
	}
	if got := cmd.Args[len(cmd.Args)-1]; got != "free.pinggy.io" {
		t.Errorf("destination = %q, want free.pinggy.io without a user", got)
	}
}

func TestBuildTunnelCommand_pinggyTokenBecomesTheSSHUser(t *testing.T) {
	target := shareTarget{name: "rapids", domain: "rapids.test", secured: false}
	tool, err := pickShareTool(false, false, false, false, false, true, "", "", "", "tok123")
	if err != nil {
		t.Fatalf("pickShareTool: %v", err)
	}
	cmd, stop, err := buildTunnelCommand(tool, "", target, true)
	if err != nil {
		t.Fatalf("buildTunnelCommand: %v", err)
	}
	defer stop()
	if got := cmd.Args[len(cmd.Args)-1]; got != "tok123@pro.pinggy.io" {
		t.Errorf("destination = %q, want tok123@pro.pinggy.io", got)
	}
}

// proxyPortFrom returns the last numeric argument, which is the port the tool
// was pointed at.
func proxyPortFrom(t *testing.T, args []string) string {
	t.Helper()
	for i := len(args) - 1; i >= 0; i-- {
		if _, err := strconv.Atoi(args[i]); err == nil {
			return args[i]
		}
	}
	t.Fatalf("no port in %v", args)
	return ""
}
