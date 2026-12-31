package cli

import (
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/geodro/lerd/internal/config"
	"github.com/geodro/lerd/internal/freeport"
	"github.com/geodro/lerd/internal/hostbin"
	"github.com/geodro/lerd/internal/podman"
	"github.com/geodro/lerd/internal/services"
)

func TestIsShell_fish(t *testing.T) {
	if !isShell("/usr/bin/fish", "fish") {
		t.Error("expected /usr/bin/fish to match fish")
	}
}

// Interactive install must explain NixOS resolver ownership around
// ConfigureResolver. The note itself lives in dns.NoteNixOSOwnsResolver so
// install+start in one process print once; ConfigureResolver stays silent
// because the watcher calls it on every .test failure.
func TestInstallNotesNixOSOwnsResolver(t *testing.T) {
	src, err := os.ReadFile("install.go")
	if err != nil {
		t.Fatalf("reading install.go: %v", err)
	}
	body := string(src)
	if !strings.Contains(body, "dns.NoteNixOSOwnsResolver()") {
		t.Error("install must call NoteNixOSOwnsResolver around ConfigureResolver")
	}
	if strings.Count(body, "dns.NoteNixOSOwnsResolver()") < strings.Count(body, "dns.ConfigureResolver()") {
		t.Error("every ConfigureResolver call on the install path must be paired with NoteNixOSOwnsResolver")
	}
}

func TestIsShell_zsh(t *testing.T) {
	if !isShell("/bin/zsh", "zsh") {
		t.Error("expected /bin/zsh to match zsh")
	}
}

func TestIsShell_mismatch(t *testing.T) {
	if isShell("/bin/bash", "zsh") {
		t.Error("expected /bin/bash not to match zsh")
	}
}

func TestIsShell_empty(t *testing.T) {
	if isShell("", "bash") {
		t.Error("expected empty shell not to match")
	}
}

func TestNginxStartError(t *testing.T) {
	busy := []PortCheck{
		{Port: "80", Label: "nginx HTTP", Container: "lerd-nginx"},
		{Port: "443", Label: "nginx HTTPS", Container: "lerd-nginx"},
		{Port: "5300", Label: "DNS", Container: "lerd-dns"},
	}

	t.Run("nginx started means no error", func(t *testing.T) {
		if err := nginxStartError(nil, busy, ""); err != nil {
			t.Fatalf("expected nil, got %v", err)
		}
	})

	t.Run("a holder is named and the find command stays", func(t *testing.T) {
		// A running service is only a guess at the holder, so the way to check stays.
		err := nginxStartError(fmt.Errorf("exit status 126"), busy, "another process, possibly the system nginx service")
		if err == nil {
			t.Fatal("expected an error when nginx did not start")
		}
		for _, want := range []string{"in use by another process, possibly the system nginx service", "sudo " + FindListenerCmd("80")} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("message %q lacks %q", err.Error(), want)
			}
		}
	})

	t.Run("an unknown holder gets the sudo find command", func(t *testing.T) {
		err := nginxStartError(fmt.Errorf("exit status 126"), busy, "")
		if err == nil {
			t.Fatal("expected an error when nginx did not start")
		}
		msg := err.Error()
		for _, want := range []string{"lerd-nginx did not start", "port 80/443", "sudo " + FindListenerCmd("80"), "lerd install"} {
			if !strings.Contains(msg, want) {
				t.Errorf("message %q lacks %q", msg, want)
			}
		}
		if strings.Contains(msg, "5300") {
			t.Errorf("message %q names the DNS port, which does not stop nginx", msg)
		}
	})

	t.Run("no known conflict points at lerd doctor", func(t *testing.T) {
		err := nginxStartError(fmt.Errorf("exit status 1"), nil, "")
		if err == nil || !strings.Contains(err.Error(), "lerd doctor") {
			t.Fatalf("expected a lerd doctor hint, got %v", err)
		}
	})
}

func TestPortPreflightConflicts(t *testing.T) {
	// Isolate config so nginx ports fall back to the 80/443 defaults and the
	// DNS check is the fixed 5300, making CollectPortChecks deterministic.
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmp, "config"))
	t.Setenv("XDG_DATA_HOME", filepath.Join(tmp, "data"))

	notRunning := func(string) bool { return false }
	running := func(string) bool { return true }
	dnsDown := func() bool { return false }
	dnsUp := func() bool { return true }

	hasPort := func(cs []PortCheck, port string) bool {
		for _, c := range cs {
			if c.Port == port {
				return true
			}
		}
		return false
	}

	t.Run("foreign listener on 80 is a conflict", func(t *testing.T) {
		list := "herd-nginx 1234 herd 6u IPv4 TCP 0.0.0.0:80 (LISTEN)"
		got := portPreflightConflicts(list, notRunning, dnsDown)
		if !hasPort(got, "80") {
			t.Fatalf("expected port 80 conflict, got %+v", got)
		}
	})

	t.Run("lerd-nginx already running is not a conflict", func(t *testing.T) {
		list := "conmon 1234 sdp 6u IPv4 TCP 0.0.0.0:80 (LISTEN)"
		got := portPreflightConflicts(list, running, dnsUp)
		if len(got) != 0 {
			t.Fatalf("expected no conflicts when lerd owns the ports, got %+v", got)
		}
	})

	t.Run("answering dnsmasq holding 5300 is not a conflict", func(t *testing.T) {
		list := "dnsmasq 60498 sdp 5u IPv4 TCP 127.0.0.1:5300 (LISTEN)"
		got := portPreflightConflicts(list, notRunning, dnsUp)
		if hasPort(got, "5300") {
			t.Fatalf("expected 5300 suppressed when dns is answering, got %+v", got)
		}
	})

	t.Run("all ports free yields no conflicts", func(t *testing.T) {
		got := portPreflightConflicts("", notRunning, dnsDown)
		if len(got) != 0 {
			t.Fatalf("expected no conflicts on an empty listener list, got %+v", got)
		}
	})
}

func TestEnsurePortForwarding(t *testing.T) {
	// Should not error on any platform
	if err := ensurePortForwarding(); err != nil {
		t.Errorf("ensurePortForwarding error: %v", err)
	}
}

// The NetworkManager dispatcher restarts lerd-dns on every interface event, so
// a resume that brings several links back at once can fire more restarts than
// systemd's default allows and park the unit in failed for good (#1087). The
// directive only works in [Unit], which is how #1087 shipped broken.
func TestDNSServiceHasNoStartRateLimit(t *testing.T) {
	unit, _, _ := strings.Cut(dnsServiceContent("/bin/lerd", "127.0.0.1"), "[Service]")
	if !strings.Contains(unit, "StartLimitIntervalSec=0") {
		t.Errorf("StartLimitIntervalSec=0 must sit in [Unit]:\n%s", unit)
	}
}

func TestDNSServiceRunsTheBuiltInServer(t *testing.T) {
	got := dnsServiceContent("/home/u/.local/bin/lerd", "127.0.0.1")
	for _, want := range []string{
		"ExecStart=/home/u/.local/bin/lerd dns-serve --listen 127.0.0.1\n",
		"Restart=always",
		"WantedBy=default.target",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("unit is missing %q:\n%s", want, got)
		}
	}
}

// Where lerd-dns answers the LAN itself it has to take every interface, or
// lan:expose would leave remote machines with nothing on lanIP:5300.
func TestDNSListenHostFollowsWhoBindsTheLAN(t *testing.T) {
	prev := lerdDNSBindsLANPort
	t.Cleanup(func() { lerdDNSBindsLANPort = prev })

	lerdDNSBindsLANPort = false
	if got := dnsListenHost(); got != "127.0.0.1" {
		t.Errorf("behind the forwarder lerd-dns must stay on loopback, got %s", got)
	}
	lerdDNSBindsLANPort = true
	if got := dnsListenHost(); got != "0.0.0.0" {
		t.Errorf("answering the LAN itself needs every interface, got %s", got)
	}
}

// An upgrade that only refreshes quadlets must rewrite a custom-FPM site's
// quadlet too, or additions to the shared FPM template (the shared php.ini
// mount from #944) never back-fill and `php:ini shared` silently no-ops for it.
func TestRefreshUnreferencedCustomQuadlets_RoutesCustomFPM(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())

	var got []string
	orig := writeCustomFPMQuadletFn
	writeCustomFPMQuadletFn = func(name, version string) error {
		got = append(got, name+"@"+version)
		return nil
	}
	t.Cleanup(func() { writeCustomFPMQuadletFn = orig })

	reg := &config.SiteRegistry{Sites: []config.Site{
		{Name: "shop", Path: t.TempDir(), Runtime: "fpm-custom", PHPVersion: "8.4"},
		{Name: "paused", Path: t.TempDir(), Runtime: "fpm-custom", PHPVersion: "8.4", Paused: true},
	}}

	refreshUnreferencedCustomQuadlets(map[string]bool{}, reg)

	if len(got) != 1 || got[0] != "shop@8.4" {
		t.Errorf("custom-FPM refresh routing = %v, want only [shop@8.4]", got)
	}
}

// autostartMgr records what installAutostart asks for without reaching the real
// service manager. Enable bootstraps into the live launchd domain, so driving it
// here would boot out the developer's own autostart job and replace it with one
// pointing at the test binary.
type autostartMgr struct {
	services.ServiceManager
	wroteName string
	wroteBody string
	enabled   string
}

func (m *autostartMgr) WriteServiceUnit(name, content string) error {
	m.wroteName, m.wroteBody = name, content
	return nil
}

func (m *autostartMgr) Enable(name string) error {
	m.enabled = name
	return nil
}

func TestInstallAutostart(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("autostart is only installed on macOS")
	}
	t.Setenv("HOME", t.TempDir())
	mgr := &autostartMgr{}
	orig := services.Mgr
	services.Mgr = mgr
	t.Cleanup(func() { services.Mgr = orig })

	installAutostart()

	if mgr.wroteName != "lerd-autostart" {
		t.Errorf("wrote unit %q, want lerd-autostart", mgr.wroteName)
	}
	if !strings.Contains(mgr.wroteBody, "ExecStart=") {
		t.Errorf("autostart unit carries no ExecStart:\n%s", mgr.wroteBody)
	}
	if mgr.enabled != "lerd-autostart" {
		t.Errorf("enabled %q, want lerd-autostart", mgr.enabled)
	}
}

func TestNoAutostartWhenStartAtLoginIsOff(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("autostart is only installed on macOS")
	}
	toolHome(t)
	cfg, _ := config.LoadGlobal()
	cfg.Autostart.Disabled = true
	if err := config.SaveGlobal(cfg); err != nil {
		t.Fatal(err)
	}
	mgr := &autostartMgr{}
	orig := services.Mgr
	services.Mgr = mgr
	t.Cleanup(func() { services.Mgr = orig })

	installAutostart()

	if mgr.enabled != "" {
		t.Errorf("enabled %q with start at login off", mgr.enabled)
	}
}

func TestAddShellShims_LaravelShim(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("XDG_DATA_HOME", tmp)
	t.Setenv("HOME", tmp)
	// Clear COMPOSER_HOME so the default path is used.
	t.Setenv("COMPOSER_HOME", "")
	t.Setenv("XDG_CONFIG_HOME", "")

	binDir := filepath.Join(tmp, "lerd", "bin")
	if err := os.MkdirAll(binDir, 0755); err != nil {
		t.Fatal(err)
	}

	// addShellShims expects a shell env var for the PATH block.
	t.Setenv("SHELL", "/bin/sh")

	if err := addShellShims(false); err != nil {
		t.Fatalf("addShellShims: %v", err)
	}

	data, err := os.ReadFile(filepath.Join(binDir, "laravel"))
	if err != nil {
		t.Fatalf("laravel shim not created: %v", err)
	}

	shim := string(data)
	if !strings.HasPrefix(shim, "#!/bin/sh\n") {
		t.Errorf("laravel shim missing shebang, got: %q", shim)
	}
	expectedComposerHome := filepath.Join(tmp, ".config", "composer")
	expectedPath := expectedComposerHome + "/vendor/bin/laravel"
	if !strings.Contains(shim, expectedPath) {
		t.Errorf("laravel shim does not reference %q, got:\n%s", expectedPath, shim)
	}
}

func TestRefreshUnreferencedCustomQuadlets_globalCustomServiceGetsV6Pair(t *testing.T) {
	// Simulates a preset like mongo-express installed globally via
	// `lerd service preset install`: a yaml in CustomServicesDir() with
	// loopback publish ports, but no site .lerd.yaml references it.
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmp, "config"))
	t.Setenv("XDG_DATA_HOME", filepath.Join(tmp, "data"))

	origReload := podman.DaemonReloadFn
	t.Cleanup(func() { podman.DaemonReloadFn = origReload })
	podman.DaemonReloadFn = func() error { return nil }

	// A port the host already publishes is shifted to a free one, so the
	// assertions below have to run on a port nothing here holds.
	port := freeHostPort(t)
	svc := &config.CustomService{
		Name:  "mongo-express",
		Image: "docker.io/library/mongo-express:latest",
		Ports: []string{fmt.Sprintf("127.0.0.1:%d:8081", port)},
	}
	if err := config.SaveCustomService(svc); err != nil {
		t.Fatalf("SaveCustomService: %v", err)
	}

	refreshUnreferencedCustomQuadlets(map[string]bool{}, nil)

	path := filepath.Join(config.QuadletDir(), "lerd-mongo-express.container")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("quadlet not written at %s: %v", path, err)
	}
	got := string(data)
	if want := fmt.Sprintf("PublishPort=127.0.0.1:%d:8081", port); !strings.Contains(got, want) {
		t.Errorf("v4 bind missing from rewritten quadlet:\n%s", got)
	}
	if want := fmt.Sprintf("PublishPort=[::1]:%d:8081", port); podman.HostHasIPv6Loopback() && !strings.Contains(got, want) {
		t.Errorf("v6 pair missing — PairIPv6Binds did not apply during refresh:\n%s", got)
	}
}

// freeHostPort returns a port the quadlet writer's own guard agrees is free,
// asking the kernel for an ephemeral one rather than naming a number some
// other service on the developer's machine may already publish.
func freeHostPort(t *testing.T) int {
	t.Helper()
	for i := 0; i < 20; i++ {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		port := ln.Addr().(*net.TCPAddr).Port
		_ = ln.Close()
		if freeport.Bindable(port) {
			return port
		}
	}
	t.Fatal("no free host port after 20 tries")
	return 0
}

func TestRefreshUnreferencedCustomQuadlets_skipsSeenServices(t *testing.T) {
	// If the per-site loop already handled a service, the second pass must
	// not overwrite its quadlet, so an overridden image or extra port is
	// preserved.
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmp, "config"))
	t.Setenv("XDG_DATA_HOME", filepath.Join(tmp, "data"))

	origReload := podman.DaemonReloadFn
	t.Cleanup(func() { podman.DaemonReloadFn = origReload })
	podman.DaemonReloadFn = func() error { return nil }

	svc := &config.CustomService{
		Name:  "mongo-express",
		Image: "docker.io/library/mongo-express:latest",
		Ports: []string{"127.0.0.1:8082:8081"},
	}
	if err := config.SaveCustomService(svc); err != nil {
		t.Fatalf("SaveCustomService: %v", err)
	}

	seen := map[string]bool{"mongo-express": true}
	refreshUnreferencedCustomQuadlets(seen, nil)

	path := filepath.Join(config.QuadletDir(), "lerd-mongo-express.container")
	if _, err := os.Stat(path); err == nil {
		t.Errorf("quadlet at %s should not be written when service is already in seenSvc", path)
	}
}

func TestRefreshUnreferencedCustomQuadlets_rewritesCustomContainerSite(t *testing.T) {
	// Custom-container sites (ContainerPort > 0) don't publish ports, so
	// PairIPv6Binds is a no-op. The refresh must still write a fresh
	// quadlet on disk so a migrated container restarts from current state.
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmp, "config"))
	t.Setenv("XDG_DATA_HOME", filepath.Join(tmp, "data"))

	projectDir := filepath.Join(tmp, "my-app")
	if err := os.MkdirAll(projectDir, 0755); err != nil {
		t.Fatal(err)
	}

	reg := &config.SiteRegistry{
		Sites: []config.Site{
			{
				Name:          "my-app",
				Domains:       []string{"my-app.test"},
				Path:          projectDir,
				ContainerPort: 3000,
			},
		},
	}

	// A running container keeps its old mounts until it restarts, so a changed one is reported.
	if got := refreshUnreferencedCustomQuadlets(map[string]bool{}, reg); len(got) != 1 || got[0] != "lerd-custom-my-app" {
		t.Errorf("changed units = %v, want [lerd-custom-my-app]", got)
	}
	if got := refreshUnreferencedCustomQuadlets(map[string]bool{}, reg); len(got) != 0 {
		t.Errorf("changed units on a second refresh = %v, want none", got)
	}

	path := filepath.Join(config.QuadletDir(), "lerd-custom-my-app.container")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("custom-container quadlet not written at %s: %v", path, err)
	}
	got := string(data)
	if !strings.Contains(got, "Network=lerd") {
		t.Errorf("expected Network=lerd in custom-container quadlet:\n%s", got)
	}
	if !strings.Contains(got, "ContainerName=lerd-custom-my-app") {
		t.Errorf("expected ContainerName=lerd-custom-my-app:\n%s", got)
	}
}

func TestRefreshUnreferencedCustomQuadlets_rewritesFrankenPHPSite(t *testing.T) {
	// FrankenPHP sites (Runtime=="frankenphp") don't publish ports either, but
	// the per-site loop that generates vhosts does not rewrite their quadlets.
	// The refresh pass must emit a fresh lerd-fp-<name>.container on disk so
	// the v4→v6 network migration (and any other quadlet-schema change) lands
	// on the FrankenPHP container when install restarts it.
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmp, "config"))
	t.Setenv("XDG_DATA_HOME", filepath.Join(tmp, "data"))

	projectDir := filepath.Join(tmp, "my-app")
	if err := os.MkdirAll(projectDir, 0755); err != nil {
		t.Fatal(err)
	}

	reg := &config.SiteRegistry{
		Sites: []config.Site{
			{
				Name:       "my-app",
				Domains:    []string{"my-app.test"},
				Path:       projectDir,
				PHPVersion: "8.4",
				Runtime:    "frankenphp",
			},
		},
	}

	refreshUnreferencedCustomQuadlets(map[string]bool{}, reg)

	path := filepath.Join(config.QuadletDir(), "lerd-fp-my-app.container")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("frankenphp quadlet not written at %s: %v", path, err)
	}
	got := string(data)
	wantFragments := []string{
		"ContainerName=lerd-fp-my-app",
		"Image=localhost/lerd-frankenphp84:local",
		"Network=lerd",
		"Volume=" + projectDir + ":" + projectDir + ":rw",
	}
	for _, s := range wantFragments {
		if !strings.Contains(got, s) {
			t.Errorf("quadlet missing %q:\n%s", s, got)
		}
	}
}

func TestRefreshUnreferencedCustomQuadlets_skipsPausedAndIgnoredSites(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmp, "config"))
	t.Setenv("XDG_DATA_HOME", filepath.Join(tmp, "data"))

	reg := &config.SiteRegistry{
		Sites: []config.Site{
			{Name: "paused-app", Path: tmp, ContainerPort: 3001, Paused: true},
			{Name: "ignored-app", Path: tmp, ContainerPort: 3002, Ignored: true},
		},
	}
	refreshUnreferencedCustomQuadlets(map[string]bool{}, reg)

	for _, name := range []string{"lerd-custom-paused-app", "lerd-custom-ignored-app"} {
		path := filepath.Join(config.QuadletDir(), name+".container")
		if _, err := os.Stat(path); err == nil {
			t.Errorf("quadlet %s should not be written for paused/ignored site", path)
		}
	}
}

func TestAddShellShims_LaravelShimRespectsComposerHome(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("XDG_DATA_HOME", tmp)
	t.Setenv("HOME", tmp)

	customHome := filepath.Join(tmp, "custom-composer")
	t.Setenv("COMPOSER_HOME", customHome)

	binDir := filepath.Join(tmp, "lerd", "bin")
	if err := os.MkdirAll(binDir, 0755); err != nil {
		t.Fatal(err)
	}

	t.Setenv("SHELL", "/bin/sh")

	if err := addShellShims(false); err != nil {
		t.Fatalf("addShellShims: %v", err)
	}

	data, err := os.ReadFile(filepath.Join(binDir, "laravel"))
	if err != nil {
		t.Fatalf("laravel shim not created: %v", err)
	}

	shim := string(data)
	expectedPath := customHome + "/vendor/bin/laravel"
	if !strings.Contains(shim, expectedPath) {
		t.Errorf("laravel shim should use COMPOSER_HOME=%q, got:\n%s", customHome, shim)
	}
}

func TestAddShellShims_NodeShimChecksDefaultAlias(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("XDG_DATA_HOME", tmp)
	t.Setenv("XDG_CONFIG_HOME", tmp)
	t.Setenv("HOME", tmp)
	t.Setenv("SHELL", "/bin/sh")

	binDir := filepath.Join(tmp, "lerd", "bin")
	if err := os.MkdirAll(binDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(binDir, "fnm"), []byte("x"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := addShellShims(true); err != nil {
		t.Fatalf("addShellShims: %v", err)
	}
	data, err := os.ReadFile(filepath.Join(binDir, "npm"))
	if err != nil {
		t.Fatalf("npm shim not created: %v", err)
	}
	shim := string(data)
	if !strings.Contains(shim, `exec "$LERD" npm "$@"`) {
		t.Errorf("npm shim should delegate to lerd binary first, got:\n%s", shim)
	}
	if !strings.Contains(shim, `"$FNM" exec --using=default -- true`) {
		t.Errorf("npm shim should probe the default alias in the fallback path, got:\n%s", shim)
	}
	if !strings.Contains(shim, "No Node.js version available via lerd") {
		t.Errorf("npm shim should print friendly fallback hint, got:\n%s", shim)
	}
}

func TestAddShellShims_ComposerShimDelegatesToLerd(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("XDG_DATA_HOME", tmp)
	t.Setenv("HOME", tmp)
	t.Setenv("SHELL", "/bin/sh")

	binDir := filepath.Join(tmp, "lerd", "bin")
	if err := os.MkdirAll(binDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := addShellShims(false); err != nil {
		t.Fatalf("addShellShims: %v", err)
	}
	data, err := os.ReadFile(filepath.Join(binDir, "composer"))
	if err != nil {
		t.Fatalf("composer shim not created: %v", err)
	}
	shim := string(data)
	if !strings.Contains(shim, `exec "$LERD" composer "$@"`) {
		t.Errorf("composer shim should delegate to lerd composer first, got:\n%s", shim)
	}
	if !strings.Contains(shim, "composer.phar") {
		t.Errorf("composer shim should keep a composer.phar fallback path, got:\n%s", shim)
	}
}

// A shim outlives the binary it was written against: `brew upgrade lerd` moves
// lerd into a new keg and the recorded path stops resolving. The shim has to
// reach for lerd on PATH rather than fail with no such file.
func TestShimPreambleFallsBackToLerdOnPath(t *testing.T) {
	dir := t.TempDir()
	fake := filepath.Join(dir, "lerd")
	if err := os.WriteFile(fake, []byte("#!/bin/sh\necho \"ran $*\"\n"), 0755); err != nil {
		t.Fatal(err)
	}
	script := filepath.Join(dir, "php")
	body := shimPreamble("/retired/keg/bin/lerd") + "exec \"$LERD\" php \"$@\"\n"
	if err := os.WriteFile(script, []byte(body), 0755); err != nil {
		t.Fatal(err)
	}

	cmd := exec.Command(script, "-v")
	cmd.Env = append(os.Environ(), "PATH="+dir)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("shim failed: %v\n%s\n%s", err, out, body)
	}
	if strings.TrimSpace(string(out)) != "ran php -v" {
		t.Errorf("shim did not fall back to lerd on PATH, got: %q", out)
	}
}

func TestDetectSystemNode_findsNvmDirEvenWhenPathIsEmpty(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("PATH", filepath.Join(tmp, "lerd", "bin"))

	nvm := filepath.Join(tmp, ".nvm", "versions", "node", "v22.0.0")
	if err := os.MkdirAll(nvm, 0755); err != nil {
		t.Fatal(err)
	}
	got := detectSystemNode()
	if got == "" {
		t.Fatal("detectSystemNode returned empty even though ~/.nvm contains a version")
	}
	if !strings.Contains(got, ".nvm") {
		t.Errorf("expected detectSystemNode to point at the nvm dir, got %q", got)
	}
}

// detectUserManager resolves the nvm dir through the global config first and, on macOS,
// through the Homebrew prefixes, so without this the assertions read whatever
// the developer's own machine has installed.
func isolateNvmLookup(t *testing.T) {
	t.Helper()
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	prev := hostbin.ExtraDirs
	hostbin.ExtraDirs = func() []string { return nil }
	t.Cleanup(func() { hostbin.ExtraDirs = prev })
}

// A user's own fnm counts like an nvm, an nvm next to it wins, and an fnm lerd
// installed is not the user's.
func TestDetectUserManager_Fnm(t *testing.T) {
	isolateNvmLookup(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("PATH", t.TempDir())
	t.Setenv("NVM_DIR", "")
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	write := func(path string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("#!/bin/sh\n"), 0755); err != nil {
			t.Fatal(err)
		}
	}

	write(filepath.Join(home, ".cargo", "bin", "fnm"))
	if got := detectUserManager(); got != "fnm" {
		t.Errorf("user's fnm: got %q", got)
	}
	write(filepath.Join(home, ".nvm", "nvm.sh"))
	if got := detectUserManager(); got != "nvm" {
		t.Errorf("nvm next to fnm: got %q", got)
	}
	if err := os.Remove(filepath.Join(home, ".nvm", "nvm.sh")); err != nil {
		t.Fatal(err)
	}
	write(filepath.Join(config.BinDir(), "fnm"))
	if got := detectUserManager(); got != "" {
		t.Errorf("lerd's own fnm: got %q", got)
	}
}

// An nvm with no Node versions in it is invisible to detectSystemNode, so
// detectUserManager is what makes the management question reach that user at all.
func TestDetectUserManager_Nvm(t *testing.T) {
	t.Run("empty nvm dir under NVM_DIR counts", func(t *testing.T) {
		isolateNvmLookup(t)
		tmp := t.TempDir()
		t.Setenv("NVM_DIR", tmp)
		if detectUserManager() == "nvm" {
			t.Error("detectUserManager true for a directory with no nvm.sh")
		}
		if err := os.WriteFile(filepath.Join(tmp, "nvm.sh"), []byte("#!/bin/bash\n"), 0644); err != nil {
			t.Fatal(err)
		}
		if detectUserManager() != "nvm" {
			t.Error("detectUserManager false even though $NVM_DIR holds nvm.sh")
		}
	})

	t.Run("falls back to ~/.nvm", func(t *testing.T) {
		isolateNvmLookup(t)
		tmp := t.TempDir()
		t.Setenv("NVM_DIR", "")
		t.Setenv("HOME", tmp)
		if err := os.MkdirAll(filepath.Join(tmp, ".nvm"), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(tmp, ".nvm", "nvm.sh"), []byte("#!/bin/bash\n"), 0644); err != nil {
			t.Fatal(err)
		}
		if detectUserManager() != "nvm" {
			t.Error("detectUserManager false for an nvm.sh in the default ~/.nvm")
		}
	})
}

func TestDetectSystemNode_findsNpmInPath(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)

	binDir := filepath.Join(tmp, "shim-bin")
	if err := os.MkdirAll(binDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(binDir, "npm"), []byte("#!/bin/sh\n"), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", binDir)
	got := detectSystemNode()
	if got == "" {
		t.Fatal("detectSystemNode returned empty even though npm is on PATH")
	}
	if !strings.HasSuffix(got, "/npm") {
		t.Errorf("expected detectSystemNode to find npm, got %q", got)
	}
}

// TestAddShellShims_OptOutRemovesNodeShims covers re-running `lerd install`
// after a previous managed-node install: answering "no" to the prompt must
// actually unblock system node, which means deleting the fnm-backed shims
// that would otherwise keep masking it in PATH.
func TestAddShellShims_OptOutRemovesNodeShims(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("XDG_DATA_HOME", tmp)
	t.Setenv("HOME", tmp)
	t.Setenv("SHELL", "/bin/sh")

	binDir := filepath.Join(tmp, "lerd", "bin")
	if err := os.MkdirAll(binDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := addShellShims(true); err != nil {
		t.Fatalf("addShellShims(true): %v", err)
	}
	for _, bin := range []string{"node", "npm", "npx"} {
		if _, err := os.Stat(filepath.Join(binDir, bin)); err != nil {
			t.Fatalf("%s shim missing after addShellShims(true): %v", bin, err)
		}
	}

	if err := addShellShims(false); err != nil {
		t.Fatalf("addShellShims(false): %v", err)
	}
	for _, bin := range []string{"node", "npm", "npx"} {
		if _, err := os.Stat(filepath.Join(binDir, bin)); err == nil {
			t.Errorf("%s shim should be removed when manageNode=false", bin)
		} else if !os.IsNotExist(err) {
			t.Errorf("%s shim stat: %v", bin, err)
		}
	}

	// Non-node shims must be preserved across the opt-out.
	for _, bin := range []string{"php", "composer", "laravel"} {
		if _, err := os.Stat(filepath.Join(binDir, bin)); err != nil {
			t.Errorf("%s shim should survive opt-out: %v", bin, err)
		}
	}
}

// TestAddShellShims_NvmSkipsNodeShims: with node.manager=nvm, managed mode must
// not put node/npm/npx wrappers on PATH (nvm already owns them) and must clear
// any stale shims left from a prior fnm install.
func TestAddShellShims_NvmSkipsNodeShims(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("XDG_DATA_HOME", tmp)
	t.Setenv("XDG_CONFIG_HOME", tmp)
	t.Setenv("HOME", tmp)
	t.Setenv("SHELL", "/bin/sh")

	cfg, err := config.LoadGlobal()
	if err != nil || cfg == nil {
		t.Fatalf("LoadGlobal: %v", err)
	}
	cfg.SetNodeManager("nvm")
	if err := config.SaveGlobal(cfg); err != nil {
		t.Fatal(err)
	}

	binDir := filepath.Join(tmp, "lerd", "bin")
	if err := os.MkdirAll(binDir, 0755); err != nil {
		t.Fatal(err)
	}
	for _, bin := range []string{"node", "npm", "npx"} {
		if err := os.WriteFile(filepath.Join(binDir, bin), []byte("#!/bin/sh\n"), 0755); err != nil {
			t.Fatal(err)
		}
	}
	if err := addShellShims(true); err != nil {
		t.Fatalf("addShellShims(true) with nvm: %v", err)
	}
	for _, bin := range []string{"node", "npm", "npx"} {
		if _, err := os.Stat(filepath.Join(binDir, bin)); err == nil {
			t.Errorf("%s shim must not exist when manager is nvm", bin)
		} else if !os.IsNotExist(err) {
			t.Errorf("%s shim stat: %v", bin, err)
		}
	}
	for _, bin := range []string{"php", "composer", "laravel"} {
		if _, err := os.Stat(filepath.Join(binDir, bin)); err != nil {
			t.Errorf("%s shim should still be written: %v", bin, err)
		}
	}
}

// TestAddShellShims_OptOutWhenNoNodeShims is the fresh-install opt-out path
// (no prior managed node). os.Remove on a missing file must not surface as
// an error and must not block writing the rest of the shims.
func TestAddShellShims_OptOutWhenNoNodeShims(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("XDG_DATA_HOME", tmp)
	t.Setenv("HOME", tmp)
	t.Setenv("SHELL", "/bin/sh")

	binDir := filepath.Join(tmp, "lerd", "bin")
	if err := os.MkdirAll(binDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := addShellShims(false); err != nil {
		t.Fatalf("addShellShims(false) on clean bin dir: %v", err)
	}
	if _, err := os.Stat(filepath.Join(binDir, "php")); err != nil {
		t.Errorf("php shim should still be written: %v", err)
	}
}

// withSilencedStdout pipes os.Stdout to a discarded sink for the duration of
// f, so prompt prints don't pollute test output.
func withSilencedStdout(t *testing.T, f func()) {
	t.Helper()
	orig := os.Stdout
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe: %v", err)
	}
	os.Stdout = w
	done := make(chan struct{})
	go func() {
		_, _ = io.Copy(io.Discard, r)
		close(done)
	}()
	defer func() {
		_ = w.Close()
		<-done
		os.Stdout = orig
	}()
	f()
}

func TestReadConfirmAnswer(t *testing.T) {
	cases := []struct {
		name       string
		input      string
		defaultYes bool
		want       bool
	}{
		{"empty defaults yes", "\n", true, true},
		{"empty defaults no", "\n", false, false},
		{"eof defaults yes", "", true, true},
		{"eof defaults no", "", false, false},
		{"y", "y\n", false, true},
		{"yes", "yes\n", false, true},
		{"Y", "Y\n", false, true},
		{"n", "n\n", true, false},
		{"no", "no\n", true, false},
		{"NO", "NO\n", true, false},
		{"whitespace defaults yes", "  \n", true, true},
		{"random falls back to yes", "maybe\n", true, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var got bool
			withSilencedStdout(t, func() {
				got = readConfirmAnswer(strings.NewReader(tc.input), "test?", tc.defaultYes)
			})
			if got != tc.want {
				t.Errorf("readConfirmAnswer(%q, default=%v) = %v, want %v",
					tc.input, tc.defaultYes, got, tc.want)
			}
		})
	}
}

// Successive prompts share one input source (reconcile asks per tool), so a
// single answer must consume exactly its own line. Reading ahead past the
// newline swallows a user's typed-ahead Enter and makes the next prompt appear
// to hang until they press Enter again.
func TestReadConfirmAnswerConsumesSingleLine(t *testing.T) {
	r := strings.NewReader("\ny\n")
	var first, second bool
	withSilencedStdout(t, func() {
		first = readConfirmAnswer(r, "one?", false)
		second = readConfirmAnswer(r, "two?", false)
	})
	if first {
		t.Fatalf("first answer = true, want false (empty line keeps the no default)")
	}
	if !second {
		t.Fatalf("second answer = false, want true; the first read consumed past its own line")
	}
}

// When stdin is a pipe (not a TTY) and /dev/tty isn't accessible either,
// promptSource must report no terminal so confirmInstallPromptDefault can
// fall back to the default rather than reading EOF from the pipe.
func TestPromptSource_PipedStdinFallsBackToTTY(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe: %v", err)
	}
	defer r.Close()
	defer w.Close()

	origStdin := os.Stdin
	os.Stdin = r
	defer func() { os.Stdin = origStdin }()

	src, closer, ok := promptSource()
	if closer != nil {
		_ = closer.Close()
	}

	// On a developer machine /dev/tty usually opens fine, so we accept either
	// outcome but assert the invariants: when ok is true, src must not be the
	// piped stdin (since stdin isn't a character device here).
	if ok && src == os.Stdin {
		t.Fatal("promptSource returned piped stdin as the prompt source")
	}
	if !ok && src != nil {
		t.Fatal("promptSource reported no source but returned non-nil reader")
	}
}

func TestParseDNSMode(t *testing.T) {
	cases := []struct {
		in          string
		wantEnabled bool
		wantOK      bool
	}{
		{"managed", true, true},
		{"enabled", true, true},
		{"test", true, true},
		{"  TEST  ", true, true},
		{"localhost", false, true},
		{"disabled", false, true},
		{"off", false, true},
		{"LocalHost", false, true},
		{"", false, false},
		{"bogus", false, false},
	}
	for _, c := range cases {
		gotEnabled, gotOK := parseDNSMode(c.in)
		if gotEnabled != c.wantEnabled || gotOK != c.wantOK {
			t.Errorf("parseDNSMode(%q) = (%v, %v), want (%v, %v)",
				c.in, gotEnabled, gotOK, c.wantEnabled, c.wantOK)
		}
	}
}

// TestMergeMigrationRestarts_keepsHealTornDownContainers guards the install
// regression where a run that triggered both the podman-upgrade heal and a
// network migration overwrote the heal-torn-down container list with the
// migration's, leaving those services stopped. The merge must keep both sets,
// de-duplicated.
func TestMergeMigrationRestarts_keepsHealTornDownContainers(t *testing.T) {
	healed := []string{"lerd-mysql", "lerd-redis"}
	recreated := []string{"lerd-redis", "lerd-postgres"}

	got := mergeMigrationRestarts(healed, recreated)

	has := func(s string) bool {
		for _, c := range got {
			if c == s {
				return true
			}
		}
		return false
	}
	for _, c := range []string{"lerd-mysql", "lerd-redis", "lerd-postgres"} {
		if !has(c) {
			t.Errorf("%s missing from merged restart set %v", c, got)
		}
	}
	if len(got) != 3 {
		t.Errorf("expected the de-duplicated union of 3 containers, got %v", got)
	}
}

// On macOS lerd-dns, nginx, the watcher and the UI all run under lerd-supervisor,
// so a first install that starts any of them before writing it gets "plist not found".
func TestInstallWritesSupervisorBeforeStartingDaemons(t *testing.T) {
	src, err := os.ReadFile("install.go")
	if err != nil {
		t.Fatalf("reading install.go: %v", err)
	}
	body := string(src)
	sup := strings.Index(body, "installSupervisor(autostartOn)")
	if sup < 0 {
		t.Fatal("install must call installSupervisor")
	}
	for _, start := range []string{`step("Starting lerd-dns")`, `step("Starting lerd-nginx")`, `step("Restarting watcher service")`, `step("Starting lerd-ui")`} {
		if i := strings.Index(body, start); i >= 0 && i < sup {
			t.Errorf("%s runs before installSupervisor", start)
		}
	}
}

// An uninstall from an older lerd could leave nginx's runner unit disabled.
// Install arms it again under autostart, as installDNSService does for lerd-dns.
func TestInstallArmsHostNginxUnderAutostart(t *testing.T) {
	src, err := os.ReadFile("install.go")
	if err != nil {
		t.Fatalf("reading install.go: %v", err)
	}
	body := string(src)
	start := strings.Index(body, `step("Writing nginx service unit")`)
	end := strings.Index(body, `step("Writing nginx quadlet")`)
	if start < 0 || end < start {
		t.Fatal("could not find the host nginx unit step")
	}
	if !strings.Contains(body[start:end], "services.Mgr.Enable(podman.WebServerUnit)") {
		t.Error("the host nginx step must enable its unit under autostart")
	}
}

// Uninstall removes the native PHP pools' units, so install brings them back the
// way lerd start does, or a reinstall under the native runtime serves no site.
func TestInstallStartsTheNativeRuntime(t *testing.T) {
	src, err := os.ReadFile("install.go")
	if err != nil {
		t.Fatalf("reading install.go: %v", err)
	}
	if !strings.Contains(string(src), "startNativeRuntime()") {
		t.Error("install must call startNativeRuntime, as lerd start does")
	}
}
