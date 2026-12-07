//go:build !darwin

package cli

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/geodro/lerd/internal/config"
	"github.com/geodro/lerd/internal/hostbin"
	"github.com/geodro/lerd/internal/siteops"
)

func providerSite(t *testing.T, provider string) config.Site {
	t.Helper()
	if runtime.GOOS != "linux" {
		t.Skip("env_provider is Linux-only")
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_DATA_HOME", filepath.Join(home, "data"))
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "config"))
	t.Setenv("XDG_RUNTIME_DIR", filepath.Join(home, "run"))
	site := config.Site{Name: "app", Path: t.TempDir()}
	if err := config.SaveProjectConfig(site.Path, &config.ProjectConfig{EnvProvider: provider}); err != nil {
		t.Fatalf("write .lerd.yaml: %v", err)
	}
	if err := config.SaveSites(&config.SiteRegistry{Sites: []config.Site{site}}); err != nil {
		t.Fatalf("SaveSites: %v", err)
	}
	return site
}

func TestRefreshProvidedEnv_WritesOwnerOnlyFile(t *testing.T) {
	provider := "printf 'SECRET=s3cret\\n'"
	site := providerSite(t, provider)
	if err := config.ApproveSiteCommand(site.Name, provider); err != nil {
		t.Fatalf("ApproveSiteCommand: %v", err)
	}
	if err := refreshProvidedEnv(site, false); err != nil {
		t.Fatalf("refreshProvidedEnv: %v", err)
	}
	file := config.ProvidedEnvFile(site.Name)
	body, err := os.ReadFile(file)
	if err != nil {
		t.Fatalf("provided env not written: %v", err)
	}
	root, _ := filepath.EvalSymlinks(site.Path)
	if !strings.HasPrefix(string(body), "#lerd-root="+root+"\n#lerd-tools=") || !strings.HasSuffix(string(body), "\nSECRET=s3cret\n") {
		t.Errorf("body = %q", body)
	}
	if info, _ := os.Stat(file); info.Mode().Perm() != 0o600 {
		t.Errorf("mode = %v, want 0600", info.Mode().Perm())
	}
}

// The file left by an earlier approved command goes too, so a changed provider
// that waits for approval serves no secrets from the old one.
func TestRefreshProvidedEnv_UnapprovedIsRefused(t *testing.T) {
	site := providerSite(t, "printf 'SECRET=x\\n'")
	file := config.ProvidedEnvFile(site.Name)
	if err := writeProvidedEnv(file, []byte("OLD=1\n")); err != nil {
		t.Fatal(err)
	}
	if err := refreshProvidedEnv(site, false); err == nil {
		t.Fatal("an unapproved provider must not run")
	}
	if _, err := os.Stat(file); !os.IsNotExist(err) {
		t.Errorf("an unapproved provider must leave no file: %v", err)
	}
}

// A failed provider drops the file it wrote before, so the app runs without the
// secret, loudly, rather than on a value the manager may have rotated.
func TestRefreshProvidedEnv_FailingProviderDropsPreviousFile(t *testing.T) {
	site := providerSite(t, "exit 3")
	if err := config.ApproveSiteCommand(site.Name, "exit 3"); err != nil {
		t.Fatal(err)
	}
	file := config.ProvidedEnvFile(site.Name)
	if err := writeProvidedEnv(file, []byte("OLD=1\n")); err != nil {
		t.Fatal(err)
	}
	if err := refreshProvidedEnv(site, false); err == nil {
		t.Fatal("expected the provider's failure to surface")
	}
	if _, err := os.Stat(file); !os.IsNotExist(err) {
		t.Errorf("a failed refresh must drop the last file: %v", err)
	}
}

// A slow run that fails holds the lock until its drop, so a refresh started
// meanwhile waits and writes after it, and the late failure cannot remove it.
func TestRefreshProvidedEnv_RunsTakeTurns(t *testing.T) {
	d := t.TempDir()
	provider := fmt.Sprintf(`if mkdir %[1]q/first 2>/dev/null; then touch %[1]q/started; while [ ! -e %[1]q/release ]; do sleep 0.01; done; exit 3; fi; printf 'SECRET=new\\n'`, d)
	site := providerSite(t, provider)
	if err := config.ApproveSiteCommand(site.Name, provider); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.WriteFile(filepath.Join(d, "release"), nil, 0o600) })
	first := make(chan error, 1)
	go func() { first <- refreshProvidedEnv(site, false) }()
	for _, err := os.Stat(filepath.Join(d, "started")); err != nil; _, err = os.Stat(filepath.Join(d, "started")) {
		time.Sleep(5 * time.Millisecond)
	}
	second := make(chan error, 1)
	go func() { second <- refreshProvidedEnv(site, false) }()
	select {
	case <-second:
		t.Fatal("the second refresh ran while the first held the lock")
	case <-time.After(300 * time.Millisecond):
	}
	if err := os.WriteFile(filepath.Join(d, "release"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := <-first; err == nil {
		t.Error("the first refresh's failure was not reported")
	}
	if err := <-second; err != nil {
		t.Fatalf("second refresh: %v", err)
	}
	if body, _ := os.ReadFile(config.ProvidedEnvFile(site.Name)); !strings.Contains(string(body), "SECRET=new") {
		t.Errorf("provided env = %q, want the newer run's output", body)
	}
}

// hangingProvider is a provider that signals when it runs and then waits for
// release, so a test can act while a refresh of the site and instances is in progress.
func hangingProvider(t *testing.T, instances config.Instances) (site config.Site, release func(), done <-chan error) {
	t.Helper()
	d := t.TempDir()
	provider := fmt.Sprintf(`touch %[1]q/started; while [ ! -e %[1]q/release ]; do sleep 0.01; done; printf 'SECRET=x\\n'`, d)
	site = providerSite(t, provider)
	site.Domains = []string{"app.test"}
	if err := config.SaveProjectConfig(site.Path, &config.ProjectConfig{EnvProvider: provider, Instances: instances}); err != nil {
		t.Fatal(err)
	}
	if err := config.ApproveSiteCommand(site.Name, provider); err != nil {
		t.Fatal(err)
	}
	release = func() { _ = os.WriteFile(filepath.Join(d, "release"), nil, 0o600) }
	t.Cleanup(release)
	run := make(chan error, 1)
	go func() { run <- refreshProvidedEnv(site, false) }()
	for _, err := os.Stat(filepath.Join(d, "started")); err != nil; _, err = os.Stat(filepath.Join(d, "started")) {
		time.Sleep(5 * time.Millisecond)
	}
	return site, release, run
}

// Unlink never waits on the provider lock, so a provider that hangs cannot
// hold an unlink, or the watcher behind it, after the site left the registry.
func TestTeardownSite_ReturnsWhileAProviderHangs(t *testing.T) {
	site, release, run := hangingProvider(t, nil)
	stop := siteops.StopSiteWorkers
	siteops.StopSiteWorkers = nil
	t.Cleanup(func() { siteops.StopSiteWorkers = stop })
	torn := make(chan struct{})
	go func() { siteops.TeardownSite(&site, nil); close(torn) }()
	select {
	case <-torn:
	case <-time.After(5 * time.Second):
		t.Error("unlink waited on a provider run that had not finished")
	}
	release()
	<-run
	<-torn
}

// A run the unlink overtook drops what it wrote, so its secrets cannot
// outlive a site that left the registry while the provider ran.
func TestRefreshProvidedEnv_SiteUnregisteredMidRunLeavesNoFile(t *testing.T) {
	site, release, run := hangingProvider(t, nil)
	if err := config.RemoveSite(site.Name); err != nil {
		t.Fatal(err)
	}
	release()
	if err := <-run; err != nil {
		t.Fatalf("refresh: %v", err)
	}
	if _, err := os.Stat(config.ProvidedEnvFile(site.Name)); !os.IsNotExist(err) {
		t.Errorf("the run's file outlived the site: %v", err)
	}
}

// A run whose command .lerd.yaml no longer names drops what it wrote, its
// instances' files too, so a changed provider's old output is never served.
func TestRefreshProvidedEnv_ProviderChangedMidRunLeavesNoFile(t *testing.T) {
	site, release, run := hangingProvider(t, config.Instances{"eu": {}})
	if err := config.SaveProjectConfig(site.Path, &config.ProjectConfig{EnvProvider: "printf 'NEWER=1\\n'", Instances: config.Instances{"eu": {}}}); err != nil {
		t.Fatal(err)
	}
	release()
	if err := <-run; err != nil {
		t.Fatalf("refresh: %v", err)
	}
	for _, key := range []string{site.Name, config.ProvidedEnvKey("app", "eu", "")} {
		if _, err := os.Stat(config.ProvidedEnvFile(key)); !os.IsNotExist(err) {
			t.Errorf("the old command's file %s outlived it: %v", key, err)
		}
	}
}

// Instance remove never waits on the provider lock either, so a provider that
// hangs cannot hold it.
func TestRemoveInstance_ReturnsWhileAProviderHangs(t *testing.T) {
	site, release, run := hangingProvider(t, config.Instances{"eu": {}, "us": {}})
	removed := make(chan error, 1)
	go func() { removed <- removeInstance(&site, "eu") }()
	select {
	case err := <-removed:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Error("instance remove waited on a provider run that had not finished")
	}
	release()
	<-run
}

// A run the instance remove overtook drops what it wrote for that instance,
// and only that, since the instance left .lerd.yaml while the provider ran.
func TestRefreshProvidedEnv_InstanceRemovedMidRunLeavesNoFile(t *testing.T) {
	site, release, run := hangingProvider(t, config.Instances{"eu": {}, "us": {}})
	if err := removeInstance(&site, "eu"); err != nil {
		t.Fatal(err)
	}
	release()
	if err := <-run; err != nil {
		t.Fatalf("refresh: %v", err)
	}
	if _, err := os.Stat(config.ProvidedEnvFile(config.ProvidedEnvKey("app", "eu", ""))); !os.IsNotExist(err) {
		t.Errorf("the run's file outlived the instance: %v", err)
	}
	if _, err := os.Stat(config.ProvidedEnvFile(config.ProvidedEnvKey("app", "us", ""))); err != nil {
		t.Errorf("the remaining instance lost its file: %v", err)
	}
}

// A site with no provider needs no file, so a name that cannot name one is
// no error there, as an unslugged directory name such as "my app" is not.
func TestRefreshProvidedEnv_NoProviderTakesAnyName(t *testing.T) {
	site := providerSite(t, "")
	site.Name = "my app"
	if err := refreshProvidedEnv(site, false); err != nil {
		t.Errorf("refreshProvidedEnv: %v, want nil for a site with no provider", err)
	}
}

func TestRefreshProvidedEnv_RemovesStaleFileWithoutProvider(t *testing.T) {
	site := providerSite(t, "")
	file := config.ProvidedEnvFile(site.Name)
	if err := writeProvidedEnv(file, []byte("OLD=1\n")); err != nil {
		t.Fatal(err)
	}
	if err := refreshProvidedEnv(site, false); err != nil {
		t.Fatalf("refreshProvidedEnv: %v", err)
	}
	if _, err := os.Stat(file); !os.IsNotExist(err) {
		t.Errorf("stale provided env should be removed: %v", err)
	}
}

func TestRefreshProvidedEnv_YesApprovesAndRemembers(t *testing.T) {
	provider := "printf 'SECRET=x\\n'"
	site := providerSite(t, provider)
	if err := refreshProvidedEnv(site, true); err != nil {
		t.Fatalf("--yes should approve the provider: %v", err)
	}
	if err := refreshProvidedEnv(site, false); err != nil {
		t.Errorf("the approval should be remembered for later runs: %v", err)
	}
}

// Unlinking a site drops its env_provider secrets through the real
// dropProvidedEnv the CLI wires into siteops, so nothing is left for another
// site's PHP to find.
func TestTeardownSite_RemovesProvidedEnv(t *testing.T) {
	site := providerSite(t, "")
	file := config.ProvidedEnvFile(site.Name)
	if err := writeProvidedEnv(file, []byte("SECRET=x\n")); err != nil {
		t.Fatal(err)
	}
	stop := siteops.StopSiteWorkers
	siteops.StopSiteWorkers = nil
	t.Cleanup(func() { siteops.StopSiteWorkers = stop })
	siteops.TeardownSite(&site, nil)
	if _, err := os.Stat(file); !os.IsNotExist(err) {
		t.Errorf("provided env should be removed on unlink: %v", err)
	}
}

// A reboot empties tmpfs and systemd starts the sites without lerd start, so
// the watcher's RestoreProvidedEnv is what writes the files again.
func TestRestoreProvidedEnv_RefillsActiveSitesOnly(t *testing.T) {
	provider := "printf 'SECRET=x\\n'"
	site := providerSite(t, provider)
	paused := config.Site{Name: "paused", Path: t.TempDir(), Paused: true}
	if err := config.SaveProjectConfig(paused.Path, &config.ProjectConfig{EnvProvider: provider}); err != nil {
		t.Fatal(err)
	}
	if err := config.SaveSites(&config.SiteRegistry{Sites: []config.Site{site, paused}}); err != nil {
		t.Fatal(err)
	}
	for _, s := range []config.Site{site, paused} {
		if err := config.ApproveSiteCommand(s.Name, provider); err != nil {
			t.Fatal(err)
		}
	}

	RestoreProvidedEnv()

	if _, err := os.Stat(config.ProvidedEnvFile(site.Name)); err != nil {
		t.Errorf("active site's provided env not restored: %v", err)
	}
	if _, err := os.Stat(config.ProvidedEnvFile(paused.Name)); !os.IsNotExist(err) {
		t.Errorf("a paused site's provider must not run: %v", err)
	}
}

// An unlink while the provider runs drops the file before the provider's output
// lands, so the restore must not leave the removed site's secrets behind.
func TestRestoreProvidedEnv_SiteRemovedDuringProviderRun(t *testing.T) {
	site := providerSite(t, "")
	provider := "rm -f '" + config.SitesFile() + "'; printf 'SECRET=x\\n'"
	if err := config.SaveProjectConfig(site.Path, &config.ProjectConfig{EnvProvider: provider}); err != nil {
		t.Fatal(err)
	}
	if err := config.ApproveSiteCommand(site.Name, provider); err != nil {
		t.Fatal(err)
	}

	RestoreProvidedEnv()

	if _, err := os.Stat(config.ProvidedEnvFile(site.Name)); !os.IsNotExist(err) {
		t.Errorf("a site removed mid-run kept its provided env: %v", err)
	}
}

// A registry that cannot be read says nothing about the site, so the file the
// provider just wrote must not be taken for an unlinked site's and dropped.
func TestRestoreProvidedEnv_UnreadableRegistryKeepsFile(t *testing.T) {
	site := providerSite(t, "")
	provider := "printf 'sites: [' > '" + config.SitesFile() + "'; printf 'SECRET=x\\n'"
	if err := config.SaveProjectConfig(site.Path, &config.ProjectConfig{EnvProvider: provider}); err != nil {
		t.Fatal(err)
	}
	if err := config.ApproveSiteCommand(site.Name, provider); err != nil {
		t.Fatal(err)
	}

	RestoreProvidedEnv()

	if _, err := os.Stat(config.ProvidedEnvFile(site.Name)); err != nil {
		t.Errorf("an unreadable registry dropped the restored file: %v", err)
	}
}

// lerd env runs the provider after it writes .env, so a provider that reads
// .env sees the values this run wrote rather than the ones before it.
func TestRunEnv_ProviderReadsTheEnvItWrote(t *testing.T) {
	dir, _ := foreignDBSite(t, "APP_KEY=base64:x\n")
	t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
	provider := "sed -n 's/^APP_URL=/SEEN_URL=/p' .env"
	if err := config.SaveProjectConfig(dir, &config.ProjectConfig{EnvProvider: provider}); err != nil {
		t.Fatal(err)
	}
	if err := config.ApproveSiteCommand("shop", provider); err != nil {
		t.Fatal(err)
	}
	if err := runEnv(nil, nil); err != nil {
		t.Fatal(err)
	}
	if body, _ := os.ReadFile(config.ProvidedEnvFile("shop")); !strings.Contains(string(body), "SEEN_URL=http://shop.test") {
		t.Errorf("provided env = %q, want the APP_URL lerd env just wrote", body)
	}
}

// A site lerd env writes no env file for still gets its provider run, since
// lerd env is how its secrets are refreshed.
func TestRunEnv_ProviderRunsForASiteWithNoFramework(t *testing.T) {
	provider := "printf 'SECRET=plain\\n'"
	site := providerSite(t, provider)
	if err := config.ApproveSiteCommand(site.Name, provider); err != nil {
		t.Fatal(err)
	}
	t.Chdir(site.Path)
	if err := runEnv(nil, nil); err == nil {
		t.Fatal("want lerd env to refuse a site with no framework")
	}
	if body, _ := os.ReadFile(config.ProvidedEnvFile(site.Name)); !strings.Contains(string(body), "SECRET=plain") {
		t.Errorf("provided env = %q, want the provider's output", body)
	}
}

// The provider finds a CLI in an install dir hostbin knows, as the watcher's
// start on boot, with systemd's bare PATH, has to.
func TestRefreshProvidedEnv_FindsACLIOutsideADaemonsPath(t *testing.T) {
	provider := "fake-secrets"
	site := providerSite(t, provider)
	bin := filepath.Join(os.Getenv("HOME"), ".local", "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bin, "fake-secrets"), []byte("#!/bin/sh\nprintf 'SECRET=found\\n'\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", "/usr/bin:/bin")
	prev := hostbin.ExtraDirs
	hostbin.ExtraDirs = func() []string { return []string{bin} }
	t.Cleanup(func() { hostbin.ExtraDirs = prev })
	if err := config.ApproveSiteCommand(site.Name, provider); err != nil {
		t.Fatal(err)
	}
	if err := refreshProvidedEnv(site, false); err != nil {
		t.Fatalf("refreshProvidedEnv: %v", err)
	}
	if body, _ := os.ReadFile(config.ProvidedEnvFile(site.Name)); !strings.Contains(string(body), "SECRET=found") {
		t.Errorf("provided env = %q, want the toolchain CLI's output", body)
	}
}

// Each instance gets its own file: the provider run for that instance, with its
// name and values in the environment, followed by lerd's values for it.
func TestRefreshProvidedEnv_WritesAFilePerInstance(t *testing.T) {
	provider := `printf 'SECRET=%s\nAPP_REGION=provider\n' "${LERD_INSTANCE:-none}"`
	site := providerSite(t, provider)
	site.Domains = []string{"app.test"}
	proj := &config.ProjectConfig{EnvProvider: provider, Instances: config.Instances{
		"eu": {EnvOverrides: map[string]string{"APP_REGION": "eu", "QUOTE": `a"b`}},
	}}
	if err := config.SaveProjectConfig(site.Path, proj); err != nil {
		t.Fatal(err)
	}
	if err := config.ApproveSiteCommand(site.Name, provider); err != nil {
		t.Fatal(err)
	}
	stale := config.ProvidedEnvFile(config.ProvidedEnvKey(site.Name, "gone", ""))
	if err := writeProvidedEnv(stale, []byte("OLD=1\n")); err != nil {
		t.Fatal(err)
	}
	if err := refreshProvidedEnv(site, false); err != nil {
		t.Fatalf("refreshProvidedEnv: %v", err)
	}
	body, err := os.ReadFile(config.ProvidedEnvFile(config.ProvidedEnvKey(site.Name, "eu", "")))
	if err != nil {
		t.Fatalf("instance file not written: %v", err)
	}
	got := string(body)
	provided, ours := strings.Index(got, "APP_REGION=provider\n"), strings.Index(got, "APP_REGION=\"eu\"\n")
	if !strings.Contains(got, "SECRET=eu\n") || provided < 0 || ours < provided || !strings.Contains(got, `QUOTE="a\"b"`) {
		t.Errorf("instance file = %q, want the provider run as eu, then lerd's values after it", got)
	}
	if body, _ := os.ReadFile(config.ProvidedEnvFile(site.Name)); !strings.Contains(string(body), "SECRET=none\n") {
		t.Errorf("site file = %q, want the provider run with no instance", body)
	}
	if _, err := os.Stat(stale); !os.IsNotExist(err) {
		t.Errorf("a file of an undeclared instance was kept: %v", err)
	}
}

// Instances get their values without any provider, and dropping the instances
// drops the files.
func TestRefreshProvidedEnv_InstanceValuesWithoutProvider(t *testing.T) {
	site := providerSite(t, "")
	site.Domains = []string{"app.test"}
	file := config.ProvidedEnvFile(config.ProvidedEnvKey(site.Name, "us", ""))
	write := func(proj *config.ProjectConfig) {
		t.Helper()
		if err := config.SaveProjectConfig(site.Path, proj); err != nil {
			t.Fatal(err)
		}
		if err := refreshProvidedEnv(site, false); err != nil {
			t.Fatalf("refreshProvidedEnv: %v", err)
		}
	}
	write(&config.ProjectConfig{Instances: config.Instances{"us": {}}})
	if body, _ := os.ReadFile(file); !strings.Contains(string(body), "APP_URL=\"http://us.app.test\"\n") {
		t.Errorf("instance file = %q, want its URL", body)
	}
	write(&config.ProjectConfig{Framework: "laravel"})
	if _, err := os.Stat(file); !os.IsNotExist(err) {
		t.Errorf("instance file outlived its instance: %v", err)
	}
}

// Removing an instance drops its provided env file and keeps the others'.
func TestRemoveInstance_dropsItsProvidedEnv(t *testing.T) {
	site := providerSite(t, "")
	site.Domains = []string{"app.test"}
	if err := config.SaveProjectConfig(site.Path, &config.ProjectConfig{Instances: config.Instances{"eu": {}, "us": {}}}); err != nil {
		t.Fatal(err)
	}
	if err := refreshProvidedEnv(site, false); err != nil {
		t.Fatal(err)
	}
	if err := removeInstance(&site, "eu"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(config.ProvidedEnvFile(config.ProvidedEnvKey("app", "eu", ""))); !os.IsNotExist(err) {
		t.Errorf("the removed instance's file is still there: %v", err)
	}
	if _, err := os.Stat(config.ProvidedEnvFile(config.ProvidedEnvKey("app", "us", ""))); err != nil {
		t.Errorf("the remaining instance lost its file: %v", err)
	}
}

// One instance's failed run drops that instance's file and names it, and the
// other instances still get theirs.
func TestRefreshProvidedEnv_FailingInstanceDropsOnlyItsFile(t *testing.T) {
	provider := `[ "$LERD_INSTANCE" != eu ] || exit 3; printf 'SECRET=x\n'`
	site := providerSite(t, provider)
	site.Domains = []string{"app.test"}
	if err := config.SaveProjectConfig(site.Path, &config.ProjectConfig{EnvProvider: provider, Instances: config.Instances{"eu": {}, "us": {}}}); err != nil {
		t.Fatal(err)
	}
	if err := config.ApproveSiteCommand(site.Name, provider); err != nil {
		t.Fatal(err)
	}
	eu := config.ProvidedEnvFile(config.ProvidedEnvKey("app", "eu", ""))
	if err := writeProvidedEnv(eu, []byte("OLD=1\n")); err != nil {
		t.Fatal(err)
	}
	err := refreshProvidedEnv(site, false)
	if err == nil || !strings.Contains(err.Error(), "instance eu") {
		t.Fatalf("err = %v, want instance eu's failure named", err)
	}
	if _, err := os.Stat(eu); !os.IsNotExist(err) {
		t.Errorf("eu's old file survived its failed run: %v", err)
	}
	for _, f := range []string{config.ProvidedEnvFile("app"), config.ProvidedEnvFile(config.ProvidedEnvKey("app", "us", ""))} {
		if body, _ := os.ReadFile(f); !strings.Contains(string(body), "SECRET=x") {
			t.Errorf("%s = %q, want its provider output", f, body)
		}
	}
}

// An instance's file carries the provider's output too, so a refused provider
// drops it with the site's.
func TestRefreshProvidedEnv_UnapprovedDropsInstanceFiles(t *testing.T) {
	provider := "printf 'SECRET=x\\n'"
	site := providerSite(t, provider)
	site.Domains = []string{"app.test"}
	if err := config.SaveProjectConfig(site.Path, &config.ProjectConfig{EnvProvider: provider, Instances: config.Instances{"eu": {}}}); err != nil {
		t.Fatal(err)
	}
	eu := config.ProvidedEnvFile(config.ProvidedEnvKey("app", "eu", ""))
	if err := writeProvidedEnv(eu, []byte("SECRET=old\n")); err != nil {
		t.Fatal(err)
	}
	if err := refreshProvidedEnv(site, false); err == nil {
		t.Fatal("an unapproved provider must not run")
	}
	if _, err := os.Stat(eu); !os.IsNotExist(err) {
		t.Errorf("an unapproved provider must leave no instance file: %v", err)
	}
}

// Each instance has a file per checkout, the provider run in that checkout
// with its branch named, and each names its own checkout alone as its root,
// so a worktree's script never reads the main checkout's values.
func TestRefreshProvidedEnv_writesAFilePerInstanceAndWorktree(t *testing.T) {
	provider := `printf 'REGION=%s-%s\nDIR=%s\n' "${LERD_INSTANCE:-none}" "${LERD_BRANCH:-main}" "$(pwd -P)"`
	site := providerSite(t, provider)
	site.Path = gitRepo(t, ".lerd.yaml\n")
	site.Domains = []string{"app.test"}
	for _, args := range [][]string{
		{"add", ".gitignore"},
		{"commit", "-qm", "init"},
		{"worktree", "add", "-q", "-b", "feat", filepath.Join(site.Path, "app-feat")},
	} {
		cmd := exec.Command("git", args...)
		cmd.Dir = site.Path
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v (%s)", args, err, out)
		}
	}
	wt, _ := filepath.EvalSymlinks(filepath.Join(site.Path, "app-feat"))
	main, _ := filepath.EvalSymlinks(site.Path)
	if err := config.SaveSites(&config.SiteRegistry{Sites: []config.Site{site}}); err != nil {
		t.Fatal(err)
	}
	proj := &config.ProjectConfig{EnvProvider: provider, Instances: config.Instances{"eu": {}}}
	if err := config.SaveProjectConfig(site.Path, proj); err != nil {
		t.Fatal(err)
	}
	if err := config.ApproveSiteCommand(site.Name, provider); err != nil {
		t.Fatal(err)
	}
	if err := refreshProvidedEnv(site, false); err != nil {
		t.Fatalf("refreshProvidedEnv: %v", err)
	}

	for key, want := range map[string][2]string{
		config.ProvidedEnvKey("app", "eu", ""):     {main, "REGION=eu-main\n"},
		config.ProvidedEnvKey("app", "eu", "feat"): {wt, "REGION=eu-feat\n"},
	} {
		body, err := os.ReadFile(config.ProvidedEnvFile(key))
		if err != nil {
			t.Fatalf("%s not written: %v", key, err)
		}
		got := string(body)
		roots := strings.Count(got, "#lerd-root=")
		if !strings.Contains(got, "#lerd-root="+want[0]+"\n") || !strings.Contains(got, want[1]) || !strings.Contains(got, "DIR="+want[0]+"\n") {
			t.Errorf("%s = %q, want the provider run in %s and %q", key, got, want[0], want[1])
		}
		if other := map[string]string{main: wt, wt: main}[want[0]]; strings.Contains(got, "#lerd-root="+other+"\n") || roots == 0 {
			t.Errorf("%s names %s as a root too:\n%s", key, other, got)
		}
	}
}

// A TLD move rewrites the instances' values for their new domains, as it does
// the checkout's .env.
func TestMigrateSiteTLD_rewritesInstanceValues(t *testing.T) {
	site := providerSite(t, "")
	site.Domains = []string{"app.test"}
	if err := config.SaveSites(&config.SiteRegistry{Sites: []config.Site{site}}); err != nil {
		t.Fatal(err)
	}
	if err := config.SaveProjectConfig(site.Path, &config.ProjectConfig{Instances: config.Instances{"us": {}, "eu": {Domains: []string{"europe"}}}}); err != nil {
		t.Fatal(err)
	}
	if err := refreshProvidedEnv(site, false); err != nil {
		t.Fatal(err)
	}
	migrateSiteTLD("test", "localhost", true)
	for inst, want := range map[string]string{"us": "http://us.app.localhost", "eu": "http://europe.localhost"} {
		body, _ := os.ReadFile(config.ProvidedEnvFile(config.ProvidedEnvKey("app", inst, "")))
		if !strings.Contains(string(body), "APP_URL=\""+want+"\"") {
			t.Errorf("%s values = %q, want APP_URL %s", inst, body, want)
		}
	}
}

// lerd env writes the instances' values and creates their databases from the
// env file it has just written, so a move off SQLite takes the instances along.
func TestRunEnv_instancesFollowAMoveOffSQLite(t *testing.T) {
	site := providerSite(t, "")
	site.Name, site.Domains, site.Framework = "shop", []string{"shop.test"}, "laravel"
	if err := config.SaveSites(&config.SiteRegistry{Sites: []config.Site{site}}); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{
		"artisan":    "",
		".env":       "APP_KEY=base64:x\nDB_CONNECTION=sqlite\n",
		".lerd.yaml": "services: [mysql]\ninstances:\n  eu: {}\n  us: {}\n",
	} {
		if err := os.WriteFile(filepath.Join(site.Path, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	t.Chdir(site.Path)
	calls := stubProvisionSeams(t, nil)

	if err := runEnv(nil, nil); err != nil {
		t.Fatal(err)
	}
	for _, db := range []string{"mysql/shop_eu", "mysql/shop_us"} {
		if !slices.Contains(calls.databases, db) {
			t.Errorf("created %v, want %s among them", calls.databases, db)
		}
	}
	body, _ := os.ReadFile(config.ProvidedEnvFile(config.ProvidedEnvKey("shop", "eu", "")))
	if !strings.Contains(string(body), "DB_DATABASE=\"shop_eu\"") {
		t.Errorf("eu's values = %q, want its own database", body)
	}
}
