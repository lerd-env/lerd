package cli

import (
	"slices"
	"testing"

	"github.com/geodro/lerd/internal/config"
	"github.com/geodro/lerd/internal/plugins"
	"github.com/geodro/lerd/internal/siteops"
)

// siteProcessFixture installs relay with a site process allowed to run, links
// shop and blog, and runs relay's tunnel for both.
func siteProcessFixture(t *testing.T) (*unitFake, *config.Site) {
	t.Helper()
	installNamedProcessPlugin(t, "relay", siteRelayManifest)
	addProcessSite(t, "shop", false)
	addProcessSite(t, "blog", false)
	f := fakeUnits(t)
	prevStates := unitStatesOKFn
	unitStatesOKFn = func() (map[string]string, bool) { return map[string]string{}, true }
	t.Cleanup(func() { unitStatesOKFn = prevStates })
	for _, u := range []string{"lerd-plugin-relay-tunnel_shop", "lerd-plugin-relay-tunnel_blog"} {
		f.units[u], f.states[u] = "x", "active"
	}
	site, err := config.FindSite("shop")
	if err != nil {
		t.Fatal(err)
	}
	return f, site
}

// An idle site's plugin processes go to sleep with its workers, listed beside
// them so the wake brings them back, and another site's keep running.
func TestSuspendWorkersForIdle_SuspendsTheSitesPluginProcesses(t *testing.T) {
	f, site := siteProcessFixture(t)

	got := SuspendWorkersForIdle(site)
	if !slices.Contains(got, "plugin-relay-tunnel") {
		t.Fatalf("suspended = %v, want the plugin process listed", got)
	}
	if _, ok := f.units["lerd-plugin-relay-tunnel_shop"]; ok {
		t.Error("the idle site's plugin process unit is still there, so login would start it")
	}
	if f.states["lerd-plugin-relay-tunnel_blog"] != "active" {
		t.Error("another site's plugin process went to sleep too")
	}
}

// The wake starts what the suspend listed, for the waking site only; one the
// plugin no longer runs per site, or no longer declares, stays down.
func TestResumeWorkersForIdle_WakesTheSitesPluginProcesses(t *testing.T) {
	f, site := siteProcessFixture(t)
	delete(f.units, "lerd-plugin-relay-tunnel_shop")
	delete(f.states, "lerd-plugin-relay-tunnel_shop")
	asleep := []string{"plugin-relay-tunnel", "plugin-relay-server", "plugin-relay-gone"}
	if err := config.SetSiteIdleSuspendedWorkers(site.Name, asleep); err != nil {
		t.Fatal(err)
	}

	ResumeWorkersForIdle(site, asleep)
	if f.states["lerd-plugin-relay-tunnel_shop"] != "active" {
		t.Errorf("the plugin process did not wake: %v", f.states)
	}
	for _, u := range []string{"lerd-plugin-relay-server_shop", "lerd-plugin-relay-server", "lerd-plugin-relay-gone_shop"} {
		if _, ok := f.units[u]; ok {
			t.Errorf("%s was started", u)
		}
	}
}

// Taking the allowance back while the site slept keeps the process down.
func TestResumeWorkersForIdle_KeepsADisallowedPluginProcessDown(t *testing.T) {
	f, site := siteProcessFixture(t)
	delete(f.units, "lerd-plugin-relay-tunnel_shop")
	prev := plugins.OnProcessesDenied
	plugins.OnProcessesDenied = nil
	t.Cleanup(func() { plugins.OnProcessesDenied = prev })
	if err := plugins.SetPermission("relay", plugins.PermissionProcess, false); err != nil {
		t.Fatal(err)
	}

	ResumeWorkersForIdle(site, []string{"plugin-relay-tunnel"})
	if _, ok := f.units["lerd-plugin-relay-tunnel_shop"]; ok {
		t.Error("a process the user no longer allows woke with its site")
	}
}

// A listed plugin process that runs means the site is awake.
func TestIdleSuspendStateIsStale_SeesARunningPluginProcess(t *testing.T) {
	_, site := siteProcessFixture(t)
	site.IdleSuspendedWorkers = []string{"plugin-relay-tunnel"}
	if !IdleSuspendStateIsStale(site) {
		t.Error("a suspended plugin process that runs should make the state stale")
	}
	if got := IdleWorkersStillAsleep(site); len(got) != 0 {
		t.Errorf("still asleep = %v, want none", got)
	}
}

// Pausing stops the site's plugin processes and keeps them for unpause, which
// starts them while the site still counts as paused.
func TestPauseStopsAndUnpauseRestartsPluginProcesses(t *testing.T) {
	f, site := siteProcessFixture(t)

	stopped := stopSiteWorkersForPause(site)
	if !slices.Contains(stopped, "plugin-relay-tunnel") {
		t.Fatalf("stopped = %v, want the plugin process", stopped)
	}
	if _, ok := f.units["lerd-plugin-relay-tunnel_shop"]; ok {
		t.Error("the paused site's plugin process unit is still there")
	}
	if err := config.SetSitePaused(site.Name, true, stopped); err != nil {
		t.Fatal(err)
	}
	site.Paused = true
	resumeSiteWorkers(site, stopped, site.PHPVersion)
	if f.states["lerd-plugin-relay-tunnel_shop"] != "active" {
		t.Errorf("unpause did not bring the plugin process back: %v", f.states)
	}
}

// Unlinking removes every plugin process unit of the site, a failed one too,
// and leaves other sites' alone.
func TestUnlinkRemovesTheSitesPluginProcesses(t *testing.T) {
	f, site := siteProcessFixture(t)
	f.units["lerd-plugin-relay-tunnel_shop"], f.states["lerd-plugin-relay-tunnel_shop"] = "x", "failed"

	siteops.StopSiteWorkers(site)
	if _, ok := f.units["lerd-plugin-relay-tunnel_shop"]; ok {
		t.Error("the unlinked site's plugin process unit is still there")
	}
	if _, ok := f.units["lerd-plugin-relay-tunnel_blog"]; !ok {
		t.Error("another site's plugin process was removed")
	}
}

// Stopping a site process while its site sleeps or is paused takes it off the
// list the wake or unpause starts again, so it stays stopped.
func TestStopPluginProcess_ForgetsItOnASleepingOrPausedSite(t *testing.T) {
	_, site := siteProcessFixture(t)
	if err := config.SetSiteIdleSuspendedWorkers(site.Name, []string{"queue", "plugin-relay-tunnel"}); err != nil {
		t.Fatal(err)
	}
	if err := config.SetSitePaused("blog", true, []string{"plugin-relay-tunnel"}); err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{"shop", "blog"} {
		if err := StopPluginProcess("relay", "tunnel", s); err != nil {
			t.Fatal(err)
		}
	}
	shop, _ := config.FindSite("shop")
	blog, _ := config.FindSite("blog")
	if !slices.Equal(shop.IdleSuspendedWorkers, []string{"queue"}) {
		t.Errorf("shop still asleep with %v", shop.IdleSuspendedWorkers)
	}
	if !blog.Paused || len(blog.PausedWorkers) != 0 {
		t.Errorf("blog paused %v with %v", blog.Paused, blog.PausedWorkers)
	}
}

// A process that belongs to no site sleeps with its unit gone and wakes as
// it was; stopping it while it sleeps keeps it down.
func TestGlobalPluginProcesses_SleepWakeAndAStopThatHolds(t *testing.T) {
	f, _ := siteProcessFixture(t)
	if err := StartPluginProcess("relay", "server", ""); err != nil {
		t.Fatal(err)
	}
	if got := RunningGlobalPluginProcesses(); !slices.Equal(got, []string{"lerd-plugin-relay-server"}) {
		t.Fatalf("running = %v, want only the process that belongs to no site", got)
	}
	SuspendGlobalPluginProcesses([]string{"lerd-plugin-relay-server"})
	if _, ok := f.units["lerd-plugin-relay-server"]; ok {
		t.Error("the sleeping process kept its unit, so login would start it")
	}
	if got := config.IdleSuspendedPluginProcesses(); !slices.Equal(got, []string{"lerd-plugin-relay-server"}) {
		t.Fatalf("asleep = %v", got)
	}
	WakeGlobalPluginProcesses(config.IdleSuspendedPluginProcesses())
	if f.states["lerd-plugin-relay-server"] != "active" || len(config.IdleSuspendedPluginProcesses()) != 0 {
		t.Fatalf("after waking: state %q, asleep %v", f.states["lerd-plugin-relay-server"], config.IdleSuspendedPluginProcesses())
	}
	SuspendGlobalPluginProcesses([]string{"lerd-plugin-relay-server"})
	if err := StopPluginProcess("relay", "server", ""); err != nil {
		t.Fatal(err)
	}
	if got := config.IdleSuspendedPluginProcesses(); len(got) != 0 {
		t.Errorf("a stop while asleep left it to wake: %v", got)
	}
}

// A pause takes down a failed or stopped site process unit too, so lerd start
// can't run it while the site is paused, but only a running one comes back.
func TestPauseRemovesAStoppedPluginProcessWithoutRememberingIt(t *testing.T) {
	f, site := siteProcessFixture(t)
	f.states["lerd-plugin-relay-tunnel_shop"] = "failed"

	stopped := stopSiteWorkersForPause(site)
	if slices.Contains(stopped, "plugin-relay-tunnel") {
		t.Errorf("stopped = %v, a failed process would start on unpause", stopped)
	}
	if _, ok := f.units["lerd-plugin-relay-tunnel_shop"]; ok {
		t.Error("the failed unit is still there, so lerd start would run it while paused")
	}
}

// A stop that lands after a wake read its list wins: the wake skips what is
// no longer marked asleep, for a site process and one that belongs to no site.
func TestWakeSkipsAProcessStoppedSinceItsListWasRead(t *testing.T) {
	f, site := siteProcessFixture(t)
	if err := StartPluginProcess("relay", "server", ""); err != nil {
		t.Fatal(err)
	}
	SuspendGlobalPluginProcesses([]string{"lerd-plugin-relay-server"})
	globalList := config.IdleSuspendedPluginProcesses()
	SuspendWorkersForIdle(site)
	if err := config.SetSiteIdleSuspendedWorkers(site.Name, []string{"plugin-relay-tunnel"}); err != nil {
		t.Fatal(err)
	}
	siteList := []string{"plugin-relay-tunnel"}

	if err := StopPluginProcess("relay", "server", ""); err != nil {
		t.Fatal(err)
	}
	if err := StopPluginProcess("relay", "tunnel", site.Name); err != nil {
		t.Fatal(err)
	}
	WakeGlobalPluginProcesses(globalList)
	ResumeWorkersForIdle(site, siteList)
	for _, u := range []string{"lerd-plugin-relay-server", "lerd-plugin-relay-tunnel_shop"} {
		if _, ok := f.units[u]; ok {
			t.Errorf("%s came back after its stop", u)
		}
	}
}
