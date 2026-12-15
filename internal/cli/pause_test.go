package cli

import (
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/geodro/lerd/internal/config"
	"github.com/geodro/lerd/internal/podman"
)

// TestSetSiteContainerAutostart_stripAndRestore guards the fix for a paused
// FrankenPHP site whose container came back at boot: pausing must strip the
// quadlet's [Install] so the podman generator stops auto-wiring it into
// default.target.wants, and unpausing must put it back.
func TestSetSiteContainerAutostart_stripAndRestore(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir()) // QuadletDir + global config live here

	site := &config.Site{Name: "personal", Runtime: "frankenphp"}
	unit := podman.FrankenPHPContainerName(site.Name)
	dir := config.QuadletDir()
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatalf("mkdir quadlet dir: %v", err)
	}
	path := filepath.Join(dir, unit+".container")
	const withInstall = "[Container]\nImage=x\n\n[Install]\nWantedBy=default.target\n"
	if err := os.WriteFile(path, []byte(withInstall), 0644); err != nil {
		t.Fatalf("seed quadlet: %v", err)
	}

	// Pause strips [Install].
	if !setSiteContainerAutostart(site, false) {
		t.Fatal("strip reported no change")
	}
	if b, _ := os.ReadFile(path); strings.Contains(string(b), "[Install]") {
		t.Errorf("[Install] not stripped:\n%s", b)
	}

	// Unpause restores it (no config file => global autostart enabled by default).
	if !setSiteContainerAutostart(site, true) {
		t.Fatal("restore reported no change")
	}
	b, _ := os.ReadFile(path)
	if !strings.Contains(string(b), "[Install]") || !strings.Contains(string(b), "WantedBy=default.target") {
		t.Errorf("[Install] not restored:\n%s", b)
	}
}

// TestRefreshHostProxyEnvOnResume covers the unpause env-follow: a host-proxy
// site's .env must be regenerated on resume (a port move that landed while it was
// paused was skipped by the move-time follow), while a container site is left
// alone — it reaches services by name on the unchanged internal port.
func TestRefreshHostProxyEnvOnResume(t *testing.T) {
	saved := hostProxyEnvRefresh
	t.Cleanup(func() { hostProxyEnvRefresh = saved })

	var refreshed []string
	hostProxyEnvRefresh = func(dir string) error {
		refreshed = append(refreshed, dir)
		return nil
	}

	// Container site under the container runtime: no refresh.
	container := &config.Site{Name: "shop", Path: "/p/shop"}
	if refreshHostProxyEnvOnResume(container, config.PHPRuntimeContainer) {
		t.Error("container site should not trigger an env refresh on resume")
	}

	// Host-proxy site (HostPort > 0): refresh its path.
	proxy := &config.Site{Name: "api", Path: "/p/api", HostPort: 3100}
	if !refreshHostProxyEnvOnResume(proxy, config.PHPRuntimeContainer) {
		t.Error("host-proxy site should trigger an env refresh on resume")
	}
	if len(refreshed) != 1 || refreshed[0] != "/p/api" {
		t.Errorf("refreshed = %v, want exactly [/p/api]", refreshed)
	}

	// The same site under the native runtime reaches services over loopback too.
	if !refreshHostProxyEnvOnResume(container, config.PHPRuntimeNative) {
		t.Error("native site should trigger an env refresh on resume")
	}
}

// TestSetSiteContainerAutostart_plainFPMNoop confirms a plain FPM site (no
// dedicated container quadlet) is a no-op, so pause/unpause never touch the
// shared FPM container's autostart.
func TestSetSiteContainerAutostart_plainFPMNoop(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	site := &config.Site{Name: "plain"} // no runtime, no custom container
	if setSiteContainerAutostart(site, false) {
		t.Error("plain FPM site should have no container quadlet to strip")
	}
}

// The idle engine asks this for every worker of every suspended site on every
// tick, so it reads the batched snapshot rather than fetching a unit's whole
// property dictionary over DBus one worker at a time.
func TestTimerIsActive(t *testing.T) {
	states := map[string]string{
		"lerd-schedule-acme.timer":  "active",
		"lerd-schedule-other.timer": "inactive",
		"lerd-queue-acme.service":   "active",
		"lerd-queue-acme":           "active",
	}
	if !timerIsActive(states, "lerd-schedule-acme") {
		t.Error("an active timer was not detected")
	}
	if timerIsActive(states, "lerd-schedule-other") {
		t.Error("an inactive timer reported active")
	}
	if timerIsActive(states, "lerd-queue-acme") {
		t.Error("a service with no sibling timer reported active")
	}
	if timerIsActive(states, "lerd-missing-site") {
		t.Error("an absent unit reported active")
	}
	if timerIsActive(nil, "lerd-schedule-acme") {
		t.Error("a failed enumeration must not report a timer active")
	}
}

// A worktree added while its site was paused claims its port during unpause, so
// unpause must not save the copy of the site it loaded before that claim.
func TestUnpauseSite_keepsPortOfWorktreeAddedWhilePaused(t *testing.T) {
	xdg := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", xdg)
	t.Setenv("XDG_DATA_HOME", xdg)
	savedRefresh, savedReload := hostProxyEnvRefresh, pauseNginxReload
	t.Cleanup(func() { hostProxyEnvRefresh, pauseNginxReload = savedRefresh, savedReload })
	hostProxyEnvRefresh = func(string) error { return nil }
	pauseNginxReload = func(string) {}
	dir := gitRepo(t, "/node_modules\n")
	if err := config.AddSite(config.Site{Name: "myapp", Path: dir, Domains: []string{"myapp.test"}, HostPort: 3000, Paused: true}); err != nil {
		t.Fatal(err)
	}
	wt := addWorktree(t, dir, "feature")

	if err := UnpauseSite("myapp"); err != nil {
		t.Fatal(err)
	}
	site, err := config.FindSite("myapp")
	if err != nil {
		t.Fatal(err)
	}
	if site.Paused {
		t.Error("site still paused")
	}
	if site.WorktreeHostPorts[filepath.Base(wt)] == 0 {
		t.Errorf("the port claimed for the worktree during unpause was lost: %v", site.WorktreeHostPorts)
	}
}

// Pausing a site closes the public share of each worktree too, so resuming must
// open them again on the same port, as it does the site's own.
func TestUnpauseSite_reopensAWorktreesPublicShare(t *testing.T) {
	xdg := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", xdg)
	t.Setenv("XDG_DATA_HOME", xdg)
	savedRefresh, savedReload := hostProxyEnvRefresh, pauseNginxReload
	t.Cleanup(func() { hostProxyEnvRefresh, pauseNginxReload = savedRefresh, savedReload })
	hostProxyEnvRefresh = func(string) error { return nil }
	pauseNginxReload = func(string) {}
	if _, err := SetPublicBaseDomain("dev.example.com"); err != nil {
		t.Fatal(err)
	}
	dir := gitRepo(t, "/node_modules\n")
	if err := config.AddSite(config.Site{Name: "myapp", Path: dir, Domains: []string{"myapp.test"}, HostPort: 3000}); err != nil {
		t.Fatal(err)
	}
	addWorktree(t, dir, "feature")
	free, err := net.Listen("tcp", "0.0.0.0:0")
	if err != nil {
		t.Fatal(err)
	}
	port := free.Addr().(*net.TCPAddr).Port
	free.Close()
	if err := setWorktreePublicPort("myapp", "feature", port); err != nil {
		t.Fatal(err)
	}
	if _, err := PublicShareStartWorktree("myapp", "feature"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { PublicShareStopServer("myapp") })
	// A share whose worktree is gone must not be what resuming trips over.
	if err := setWorktreePublicPort("myapp", "gone", port+1); err != nil {
		t.Fatal(err)
	}
	PublicShareStopServer("myapp")
	if err := config.SetSitePaused("myapp", true, nil); err != nil {
		t.Fatal(err)
	}

	if err := UnpauseSite("myapp"); err != nil {
		t.Fatal(err)
	}
	if !PublicShareWorktreeRunning("myapp", "feature") {
		t.Error("the worktree's public share stayed closed")
	}
	if site, _ := config.FindSite("myapp"); site.WorktreePublicPorts["feature"] != port {
		t.Errorf("port = %d, want the one it was shared on, %d", site.WorktreePublicPorts["feature"], port)
	}
	if PublicShareWorktreeRunning("myapp", "gone") {
		t.Error("a worktree that is gone was shared")
	}
}
