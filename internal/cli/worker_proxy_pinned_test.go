package cli

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/geodro/lerd/internal/config"
)

// stageSites writes a registry holding the given sites and points lerd at it.
func stageSites(t *testing.T, sites ...config.Site) {
	t.Helper()
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("XDG_DATA_HOME", tmp)
	t.Setenv("XDG_CONFIG_HOME", tmp)
	for _, s := range sites {
		if err := config.AddSite(s); err != nil {
			t.Fatal(err)
		}
	}
}

// A pinned port is allocated once and then reused, so the vhost and the worker
// keep agreeing across restarts.
func TestPinnedWorkerPort_StableAcrossCalls(t *testing.T) {
	stageSites(t, config.Site{Name: "app", Path: t.TempDir()})

	first := pinnedWorkerPort("app", "vite", 5173)
	if first < 5173 {
		t.Fatalf("port = %d, want the default or above", first)
	}
	if second := pinnedWorkerPort("app", "vite", 5173); second != first {
		t.Errorf("second call = %d, want the recorded %d", second, first)
	}
	stored, err := config.FindSite("app")
	if err != nil {
		t.Fatal(err)
	}
	if stored.WorkerPorts["vite"] != first {
		t.Errorf("registry = %d, want %d", stored.WorkerPorts["vite"], first)
	}
}

// Another site's pinned port and another site's dev server are both out of
// bounds: two servers on one port is the failure this allocation exists to
// prevent.
func TestPinnedWorkerPort_AvoidsPortsOtherSitesHold(t *testing.T) {
	stageSites(t,
		config.Site{Name: "other", Path: t.TempDir(), WorkerPorts: map[string]int{"vite": 5173}},
		config.Site{Name: "third", Path: t.TempDir(), DevServerPort: 5174},
		config.Site{Name: "app", Path: t.TempDir()},
	)

	got := pinnedWorkerPort("app", "vite", 5173)
	if got == 5173 || got == 5174 {
		t.Errorf("port = %d, want one no other site holds", got)
	}
}

// The port reaches the process through the key the definition names, in front
// of the command, since the command may take no port flag at all.
func TestWithPinnedWorkerPort_PrefixesTheCommand(t *testing.T) {
	stageSites(t, config.Site{Name: "app", Path: t.TempDir()})

	w := config.FrameworkWorker{
		Command: "php artisan vite:watch theme",
		Host:    true,
		Proxy:   &config.WorkerProxy{Paths: []string{"/build"}, Upstream: "host", Port: "pinned", PortEnvKey: "VITE_PORT", DefaultPort: 5173},
	}
	got := withPinnedWorkerPort("app", "vite", w, w.Command)
	stored, err := config.FindSite("app")
	if err != nil {
		t.Fatal(err)
	}
	// env(1), not a bare assignment: a host worker's command is spliced after
	// the version manager's exec, where a prefix would be read as a program name.
	want := "env VITE_PORT=" + strconv.Itoa(stored.WorkerPorts["vite"]) + " LERD_PASSTHROUGH_ENV=VITE_PORT php artisan vite:watch theme"
	if got != want {
		t.Errorf("command = %q, want %q", got, want)
	}
}

// A proxy that reads its port from .env keeps the old behaviour and is left
// alone here.
func TestWithPinnedWorkerPort_LeavesEnvPortWorkersAlone(t *testing.T) {
	stageSites(t, config.Site{Name: "app", Path: t.TempDir()})

	w := config.FrameworkWorker{
		Command: "php artisan reverb:start",
		Proxy:   &config.WorkerProxy{Paths: []string{"/app"}, PortEnvKey: "REVERB_SERVER_PORT", DefaultPort: 8080},
	}
	if got := withPinnedWorkerPort("app", "reverb", w, w.Command); got != w.Command {
		t.Errorf("command = %q, want it unchanged", got)
	}
}

// A command that wants the port as an argument writes it as $KEY. The shell
// would expand that before env(1) sets anything, so lerd fills it in itself.
func TestWithPinnedWorkerPort_FillsThePortIntoTheCommand(t *testing.T) {
	stageSites(t, config.Site{Name: "app", Path: t.TempDir()})

	w := config.FrameworkWorker{
		Command: "python3 -m http.server ${PROBE_PORT} --bind $PROBE_PORT",
		Host:    true,
		Proxy:   &config.WorkerProxy{Paths: []string{"/probe"}, Upstream: "host", Port: "pinned", PortEnvKey: "PROBE_PORT", DefaultPort: 4321},
	}
	got := withPinnedWorkerPort("app", "probe", w, w.Command)
	stored, err := config.FindSite("app")
	if err != nil {
		t.Fatal(err)
	}
	port := strconv.Itoa(stored.WorkerPorts["probe"])
	want := "env PROBE_PORT=" + port + " LERD_PASSTHROUGH_ENV=PROBE_PORT python3 -m http.server " + port + " --bind " + port
	if got != want {
		t.Errorf("command = %q, want %q", got, want)
	}
}

// A worker start rewrites a FrankenPHP site's vhost with its own container
// render, so a dev server pinned by that start gets its location, and never
// with the FPM render, which points at a shared FPM service the site no longer uses.
func TestRegenNginxVhost_RewritesFrankenPHPContainerVhost(t *testing.T) {
	stageSites(t, config.Site{Name: "fp", Path: t.TempDir(), Runtime: "frankenphp", PHPVersion: "8.5", Domains: []string{"fp.test"}})

	regenNginxVhost("fp", t.TempDir())

	got, err := os.ReadFile(filepath.Join(config.NginxConfD(), "fp.test.conf"))
	if err != nil {
		t.Fatalf("no vhost written for the FrankenPHP site: %v", err)
	}
	if strings.Contains(string(got), "fastcgi_pass") || !strings.Contains(string(got), `set $backend "lerd-fp-fp";`) {
		t.Errorf("vhost is not the FrankenPHP container render:\n%s", got)
	}
}

// A FrankenPHP site's loopback port and a host proxy's port are held too, so a
// worker never lands on one.
func TestPinnedWorkerPort_AvoidsEveryPortASiteHolds(t *testing.T) {
	stageSites(t,
		config.Site{Name: "franken", Path: t.TempDir(), Runtime: "frankenphp", FrankenPHPHostPort: 5173},
		config.Site{Name: "proxy", Path: t.TempDir(), HostPort: 5174},
		config.Site{Name: "app", Path: t.TempDir()},
	)

	if got := pinnedWorkerPort("app", "vite", 5173); got == 5173 || got == 5174 {
		t.Errorf("port = %d, want one no other site holds", got)
	}
}

// A host proxy's port is picked clear of the ports a site holds for a stopped
// dev server or worker as well, apart from its own.
func TestSiteHostPorts_CountsEveryPortASiteHolds(t *testing.T) {
	stageSites(t,
		config.Site{Name: "vite", Path: t.TempDir(), DevServerPort: 5174, WorkerPorts: map[string]int{"reverb": 8080}},
		config.Site{Name: "app", Path: t.TempDir(), HostPort: 3000},
	)

	ports, own := siteHostPorts("app")
	if !ports[5174] || !ports[8080] {
		t.Errorf("ports = %v, want the dev server's 5174 and the worker's 8080", ports)
	}
	if ports[3000] || own != 3000 {
		t.Errorf("ports = %v, own = %d; want app's 3000 as its own, not taken", ports, own)
	}
}

// A dev-server site's vhost now routes its workers' servers and Vite, so a
// worker start rewrites it too, or Vite's pinned port never gets its location.
func TestRegenNginxVhost_RewritesAHostProxyVhost(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "node_modules", "vite"), 0o755); err != nil {
		t.Fatal(err)
	}
	stageSites(t, config.Site{Name: "gl", Path: dir, Domains: []string{"gl.test"}, HostPort: 8000, DevServerPort: 5180})

	regenNginxVhost("gl", dir)

	got, err := os.ReadFile(filepath.Join(config.NginxConfD(), "gl.test.conf"))
	if err != nil {
		t.Fatalf("no vhost written for the host-proxy site: %v", err)
	}
	if !strings.Contains(string(got), "location ^~ /@lerd-vite/ {") || !strings.Contains(string(got), ":8000;") {
		t.Errorf("vhost does not route Vite beside the app:\n%s", got)
	}
}
