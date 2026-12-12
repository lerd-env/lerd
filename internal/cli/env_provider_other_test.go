//go:build !darwin

package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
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
// release, so a test can act while a refresh is in progress.
func hangingProvider(t *testing.T) (site config.Site, release func(), done <-chan error) {
	t.Helper()
	d := t.TempDir()
	provider := fmt.Sprintf(`touch %[1]q/started; while [ ! -e %[1]q/release ]; do sleep 0.01; done; printf 'SECRET=x\\n'`, d)
	site = providerSite(t, provider)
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
	site, release, run := hangingProvider(t)
	stop := siteops.StopSiteWorkers
	siteops.StopSiteWorkers = nil
	t.Cleanup(func() { siteops.StopSiteWorkers = stop })
	site.Domains = []string{"app.test"}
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
	site, release, run := hangingProvider(t)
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

// A run whose command .lerd.yaml no longer names drops what it wrote, so a
// removed or changed provider cannot have its old output served.
func TestRefreshProvidedEnv_ProviderChangedMidRunLeavesNoFile(t *testing.T) {
	site, release, run := hangingProvider(t)
	if err := config.SaveProjectConfig(site.Path, &config.ProjectConfig{EnvProvider: "printf 'NEWER=1\\n'"}); err != nil {
		t.Fatal(err)
	}
	release()
	if err := <-run; err != nil {
		t.Fatalf("refresh: %v", err)
	}
	if _, err := os.Stat(config.ProvidedEnvFile(site.Name)); !os.IsNotExist(err) {
		t.Errorf("the old command's file outlived it: %v", err)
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
	site.Domains = []string{"app.test"}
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
