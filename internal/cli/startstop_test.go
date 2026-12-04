package cli

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/geodro/lerd/internal/config"
	"github.com/geodro/lerd/internal/lifecycle"
	"github.com/geodro/lerd/internal/portforward"
)

// A host-proxy site whose .lerd.yaml dev command has drifted from the approved
// one must still be enumerated, because this list also drives lerd stop/quit:
// excluding the unit would leave a running dev server unstoppable.
func TestRegisteredFrameworkWorkerUnits_EnumeratesDriftedHostProxy(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	dir := t.TempDir()
	if err := config.SaveProjectConfig(dir, &config.ProjectConfig{
		Proxy: &config.ProxyConfig{Command: "npm run drifted", Port: 5173},
	}); err != nil {
		t.Fatal(err)
	}
	if err := config.AddSite(config.Site{
		Name: "site", Domains: []string{"site.test"}, Path: dir,
		HostPort: 5173, HostCommand: "npm run approved",
	}); err != nil {
		t.Fatal(err)
	}
	want := config.HostProxyWorkerUnit("site")
	found := false
	for _, u := range lifecycle.RegisteredFrameworkWorkerUnits() {
		if u == want {
			found = true
		}
	}
	if !found {
		t.Errorf("drifted host-proxy unit %q must stay enumerated so stop/quit can stop it", want)
	}
}

func TestFilterSuspendedUnits(t *testing.T) {
	suspended := map[string]bool{
		"lerd-queue-site":          true,
		"lerd-schedule-site":       true,
		"lerd-vite-site-feature-x": true,
	}
	units := []string{
		"lerd-queue-site",          // suspended -> dropped
		"lerd-schedule-site.timer", // suspended (timer sibling) -> dropped
		"lerd-reverb-site",         // running -> kept
		"lerd-vite-site-feature-x", // suspended worktree worker -> dropped
		"lerd-queue-other",         // different site -> kept
	}
	got := filterSuspendedUnits(units, suspended)
	want := []string{"lerd-reverb-site", "lerd-queue-other"}
	if len(got) != len(want) {
		t.Fatalf("filterSuspendedUnits = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("filterSuspendedUnits[%d] = %q, want %q", i, got[i], want[i])
		}
	}
	// No suspended set is a passthrough.
	if out := filterSuspendedUnits(units, nil); len(out) != len(units) {
		t.Errorf("nil suspended set should be a passthrough, got %v", out)
	}
}

// A site with idle-suspended workers must not have those workers (or a suspended
// worktree worker) resurrected by the start path, so lerd start doesn't drift the
// registry's suspend state apart from what is actually running.
func TestSuspendedWorkerUnitSet_CoversMainAndWorktree(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	if err := config.AddSite(config.Site{
		Name: "site", Domains: []string{"site.test"}, Path: t.TempDir(),
		IdleSuspendedWorkers:  []string{"queue", "schedule"},
		WorktreeIdleSuspended: map[string][]string{"feature-x": {"vite"}},
	}); err != nil {
		t.Fatal(err)
	}
	set := suspendedWorkerUnitSet()
	for _, want := range []string{"lerd-queue-site", "lerd-schedule-site", "lerd-vite-site-feature-x"} {
		if !set[want] {
			t.Errorf("suspended set missing %q: %v", want, set)
		}
	}
	// And the start filter actually drops them.
	start := []string{"lerd-queue-site", "lerd-schedule-site.timer", "lerd-vite-site-feature-x", "lerd-reverb-site"}
	got := dropIdleSuspendedUnits(start)
	if len(got) != 1 || got[0] != "lerd-reverb-site" {
		t.Errorf("dropIdleSuspendedUnits kept %v, want only lerd-reverb-site", got)
	}
}

func TestQuadletImage_found(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", tmp)

	dir := filepath.Join(tmp, "containers", "systemd")
	os.MkdirAll(dir, 0755)
	os.WriteFile(filepath.Join(dir, "lerd-nginx.container"), []byte("[Container]\nImage=docker.io/library/nginx:alpine\n"), 0644)

	got := quadletImage("lerd-nginx")
	if got != "docker.io/library/nginx:alpine" {
		t.Errorf("quadletImage = %q, want docker.io/library/nginx:alpine", got)
	}
}

func TestQuadletImage_missing(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", tmp)

	got := quadletImage("lerd-nonexistent")
	if got != "" {
		t.Errorf("quadletImage = %q, want empty for missing unit", got)
	}
}

func TestQuadletImage_noImageLine(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", tmp)

	dir := filepath.Join(tmp, "containers", "systemd")
	os.MkdirAll(dir, 0755)
	os.WriteFile(filepath.Join(dir, "lerd-test.container"), []byte("[Container]\nContainerName=test\n"), 0644)

	got := quadletImage("lerd-test")
	if got != "" {
		t.Errorf("quadletImage = %q, want empty when no Image= line", got)
	}
}

func TestIsPortConflict(t *testing.T) {
	const portList = "dnsmasq 60498 sdp 5u IPv4 TCP 127.0.0.1:5300 (LISTEN)"
	dnsCheck := PortCheck{Port: "5300", Label: "dns", Container: "lerd-dns"}
	mariadb := PortCheck{Port: "3306", Label: "mariadb", Container: "lerd-mariadb"}
	nginxOn := func(port string) PortCheck { return PortCheck{Port: port, Label: "nginx", Container: "lerd-nginx"} }

	// Only port 80 has a launchd port-forward job installed.
	plistDir := t.TempDir()
	orig := portforward.PlistDir
	portforward.PlistDir = plistDir
	t.Cleanup(func() { portforward.PlistDir = orig })
	if err := os.WriteFile(portforward.PlistPath(80), nil, 0o644); err != nil {
		t.Fatal(err)
	}

	running := func(string) bool { return true }
	notRunning := func(string) bool { return false }
	dnsUp := func() bool { return true }
	dnsDown := func() bool { return false }

	tests := []struct {
		name             string
		check            PortCheck
		ports            string
		containerRunning func(string) bool
		dnsAnswering     func() bool
		want             bool
	}{
		// The regression this fixes: lerd-dns is a launchd dnsmasq (no
		// container), already answering, holding 5300 — NOT a conflict.
		{"dns self-owns port via launchd dnsmasq", dnsCheck, portList, notRunning, dnsUp, false},
		// dns genuinely down but something foreign holds 5300 — real conflict.
		{"dns down with foreign listener on 5300", dnsCheck, portList, notRunning, dnsDown, true},
		// A running container owns its port directly — never a conflict.
		{"running container owns its port", mariadb, "mysqld 1 sdp 3u TCP 127.0.0.1:3306 (LISTEN)", running, dnsDown, false},
		// Non-dns service, not running, foreign listener — real conflict.
		{"foreign process holds a service port", mariadb, "someapp 999 sdp 3u TCP 127.0.0.1:3306 (LISTEN)", notRunning, dnsDown, true},
		// The macOS regression: gvproxy (podman machine's own forwarder) holds
		// the published port — a lerd forward into the VM, NOT a conflict.
		{"gvproxy forward owns a service port", mariadb, "gvproxy 82853 sdp 12u TCP 127.0.0.1:3306 (LISTEN)", notRunning, dnsDown, false},
		// macOS launchd `lerd port-forward` job holds 80/443 for nginx.
		{"lerd port-forward owns nginx port", nginxOn("80"), "lerd 5199 george 4u IPv4 0x45 0t0 TCP *:80 (LISTEN)", notRunning, dnsDown, false},
		// The dashboard is also a `lerd` process, but has no forward job.
		{"lerd dashboard on a port nginx wants", nginxOn("7073"), "lerd 812 george 7u IPv4 0x46 0t0 TCP 127.0.0.1:7073 (LISTEN)", notRunning, dnsDown, true},
		// Port is free — no conflict regardless.
		{"port free", mariadb, portList, notRunning, dnsDown, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := isPortConflict(tt.check, tt.ports, tt.containerRunning, tt.dnsAnswering)
			if got != tt.want {
				t.Errorf("isPortConflict() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestEnsurePodmanMachineRunning_linux(t *testing.T) {
	// On Linux this is a no-op — should not panic
	_ = ensurePodmanMachineRunning()
}

func TestMigrateExecWorkerPlists_linux(t *testing.T) {
	// On Linux this is a no-op — should not panic
	migrateExecWorkerPlists()
}

// TestStopUnitSet_KeepsDNSRunning pins that `lerd stop` excludes lerd-dns even
// when lerd manages DNS, while the start path's core units still include it.
// The resolver keeps pointing .test at lerd-dns until uninstall, so stopping
// it would strand that pointer at a dead :5300.
func TestStopUnitSet_KeepsDNSRunning(t *testing.T) {
	withTempXDG(t)
	cfg := &config.GlobalConfig{}
	cfg.DNS.Enabled = true
	if err := config.SaveGlobal(cfg); err != nil {
		t.Fatalf("SaveGlobal: %v", err)
	}

	if !slices.Contains(lifecycle.CoreUnits(), "lerd-dns") {
		t.Fatal("CoreUnits must include lerd-dns when DNS is managed (start path)")
	}
	if slices.Contains(lifecycle.StopUnitSet(), "lerd-dns") {
		t.Error("StopUnitSet must exclude lerd-dns so it stays running across `lerd stop`")
	}
}

// A PHP no active site needs is left out of the start, but a command run in a
// paused site can bring it up, so a stop takes every installed FPM down once.
func TestStopUnitSet_StopsFPMsNoActiveSiteUses(t *testing.T) {
	withTempXDG(t)
	cfg := &config.GlobalConfig{}
	cfg.PHP.DefaultVersion = "8.5"
	if err := config.SaveGlobal(cfg); err != nil {
		t.Fatalf("SaveGlobal: %v", err)
	}
	if err := os.MkdirAll(config.QuadletDir(), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, u := range []string{"lerd-php83-fpm", "lerd-php85-fpm"} {
		if err := os.WriteFile(filepath.Join(config.QuadletDir(), u+".container"), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := config.AddSite(config.Site{Name: "shop", Path: t.TempDir(), Domains: []string{"shop.test"}, PHPVersion: "8.3", Paused: true}); err != nil {
		t.Fatal(err)
	}

	if slices.Contains(lifecycle.CoreUnits(), "lerd-php83-fpm") {
		t.Error("start must leave the paused site's FPM down")
	}
	stop := lifecycle.StopUnitSet()
	for _, u := range []string{"lerd-php83-fpm", "lerd-php85-fpm"} {
		n := 0
		for _, got := range stop {
			if got == u {
				n++
			}
		}
		if n != 1 {
			t.Errorf("%s listed %d times to stop, want once: %v", u, n, stop)
		}
	}
}

// TestQuitProcessUnits_FullTeardown pins that `lerd quit` is a full teardown: it
// stops lerd-dns (unlike `lerd stop`), and stops lerd-watcher before lerd-dns so
// the watcher can't restart dns after it goes down.
func TestQuitProcessUnits_FullTeardown(t *testing.T) {
	units := lifecycle.QuitProcessUnits()
	dns := slices.Index(units, "lerd-dns")
	watcher := slices.Index(units, "lerd-watcher")
	if dns < 0 {
		t.Fatal("quit must stop lerd-dns for a full teardown")
	}
	if watcher < 0 {
		t.Fatal("quit must stop lerd-watcher")
	}
	if watcher > dns {
		t.Errorf("lerd-watcher (%d) must be stopped before lerd-dns (%d) so the watcher can't restart dns", watcher, dns)
	}
}

// A user who disabled DNS must not get the DNS sudoers drop-in written (or a sudo
// prompt) on start: ConfigureResolver already returns early when disabled, and the
// sibling InstallSudoers must respect the same opt-out.
func TestRunStart_skipsSudoersRefreshWhenDNSDisabled(t *testing.T) {
	src, err := os.ReadFile("startstop.go")
	if err != nil {
		t.Fatalf("reading startstop.go: %v", err)
	}
	if !strings.Contains(string(src), "if dnsEnabled() && canPromptForPassword() {") {
		t.Error("the sudoers refresh must be gated on dnsEnabled(), or a disabled-DNS host still installs DNS grants on start")
	}
}

// Interactive start must explain NixOS resolver ownership around
// ConfigureResolver. The helper is once-per-process so install+start in one
// process do not spam; ConfigureResolver itself stays silent.
func TestRunStart_notesNixOSOwnsResolver(t *testing.T) {
	src, err := os.ReadFile("startstop.go")
	if err != nil {
		t.Fatalf("reading startstop.go: %v", err)
	}
	body := string(src)
	if !strings.Contains(body, "dns.NoteNixOSOwnsResolver()") {
		t.Error("start must call NoteNixOSOwnsResolver around ConfigureResolver")
	}
	if strings.Count(body, "dns.NoteNixOSOwnsResolver()") < strings.Count(body, "dns.ConfigureResolver()") {
		t.Error("every ConfigureResolver call on the start path must be paired with NoteNixOSOwnsResolver")
	}
}

// A pull that failed must not be followed by starting the unit anyway: the
// quadlet would pull again inside systemd and time out minutes later.
func TestUnitsMissingImage(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", tmp)
	units := []string{"lerd-php84-fpm", "lerd-php85-fpm", "lerd-nothing"}
	exists := func(image string) bool { return image == "lerd-php85-fpm:local" }
	got := unitsMissingImage(units, exists)
	if len(got) != 1 || got[0] != "lerd-php84-fpm" {
		t.Errorf("unitsMissingImage = %v, want [lerd-php84-fpm]", got)
	}
}
