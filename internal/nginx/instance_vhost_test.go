package nginx

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/geodro/lerd/internal/config"
)

// instanceSite is a Laravel site whose .lerd.yaml carries yaml under it.
func instanceSite(t *testing.T, yaml string) config.Site {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, ".lerd.yaml"), []byte("framework: laravel\n"+yaml), 0644); err != nil {
		t.Fatal(err)
	}
	return config.Site{Name: "app", Domains: []string{"app.test"}, Path: dir, Framework: "laravel"}
}

const twoInstances = `instances:
  us: {}
  eu:
    domains: [europe]
`

// Each instance gets the whole app on its own domains, tagged with its name,
// and the bare domain keeps serving the app as its main checkout.
func TestGenerateVhost_instancesGetAVhostEachAndTheBareDomainServesTheMain(t *testing.T) {
	confD := setupConfD(t)
	site := instanceSite(t, twoInstances)
	if err := GenerateVhost(site, "8.4"); err != nil {
		t.Fatalf("GenerateVhost: %v", err)
	}
	main := readConf(t, filepath.Join(confD, "app.test.conf"))
	if !strings.Contains(main, "fastcgi_pass") || strings.Contains(main, "LERD_INSTANCE") {
		t.Errorf("bare domain should serve the app as no instance, got:\n%s", main)
	}
	for name, want := range map[string][]string{
		"eu": {"server_name europe.test *.europe.test;", "fastcgi_param LERD_INSTANCE eu;", "fastcgi_param LERD_SITE app;"},
		"us": {"server_name us.app.test *.us.app.test;", "fastcgi_param LERD_INSTANCE us;"},
	} {
		conf := readConf(t, filepath.Join(confD, "app.test.instance-"+name+".conf"))
		for _, w := range want {
			if !strings.Contains(conf, w) {
				t.Errorf("instance %s: expected %q in:\n%s", name, w, conf)
			}
		}
	}
}

// Secured, an instance is served under the site's certificate, which carries
// the instances' domains.
func TestGenerateSSLVhost_instanceUsesTheSiteCert(t *testing.T) {
	confD := setupConfD(t)
	site := instanceSite(t, twoInstances)
	if err := GenerateSSLVhost(site, "8.4"); err != nil {
		t.Fatalf("GenerateSSLVhost: %v", err)
	}
	conf := readConf(t, filepath.Join(confD, "app.test.instance-eu.conf"))
	if !strings.Contains(conf, "ssl_certificate /etc/nginx/certs/app.test.crt;") {
		t.Errorf("instance not under the site certificate:\n%s", conf)
	}
}

// A site without instances keeps serving the app on its own domain.
func TestGenerateVhost_noInstancesServesTheApp(t *testing.T) {
	confD := setupConfD(t)
	site := instanceSite(t, "")
	if err := GenerateVhost(site, "8.4"); err != nil {
		t.Fatalf("GenerateVhost: %v", err)
	}
	if main := readConf(t, filepath.Join(confD, "app.test.conf")); !strings.Contains(main, "fastcgi_pass") || strings.Contains(main, "LERD_INSTANCE") {
		t.Errorf("site without instances changed:\n%s", main)
	}
}

// Dropping the instances drops their vhosts and the list, and the app is back
// on the bare domain.
func TestGenerateVhost_droppedInstancesAreRemoved(t *testing.T) {
	confD := setupConfD(t)
	site := instanceSite(t, twoInstances)
	if err := GenerateVhost(site, "8.4"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(site.Path, ".lerd.yaml"), []byte("framework: laravel\n# no instances any more\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := GenerateVhost(site, "8.4"); err != nil {
		t.Fatal(err)
	}
	if m, _ := filepath.Glob(filepath.Join(confD, "app.test.instance-*.conf")); len(m) != 0 {
		t.Errorf("dropped instances still served: %v", m)
	}
	if _, err := os.Stat(filepath.Join(config.PausedDir(), "instances-app.test.html")); !os.IsNotExist(err) {
		t.Errorf("instance list left behind: %v", err)
	}
	if main := readConf(t, filepath.Join(confD, "app.test.conf")); !strings.Contains(main, "fastcgi_pass") {
		t.Errorf("bare domain does not serve the app again:\n%s", main)
	}
}

// An instance domain another site serves stays with that site.
func TestGenerateVhost_instanceYieldsToARegisteredSite(t *testing.T) {
	confD := setupConfD(t)
	site := instanceSite(t, twoInstances)
	if err := config.AddSite(config.Site{Name: "europe", Domains: []string{"europe.test"}, Path: t.TempDir()}); err != nil {
		t.Fatal(err)
	}
	if err := GenerateVhost(site, "8.4"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(confD, "app.test.instance-eu.conf")); !os.IsNotExist(err) {
		t.Errorf("instance eu took europe.test from its site: %v", err)
	}
	readConf(t, filepath.Join(confD, "app.test.instance-us.conf"))
}

// A paused site's page answers on the instances' domains too.
func TestGeneratePausedVhost_coversInstanceDomains(t *testing.T) {
	confD := setupConfD(t)
	site := instanceSite(t, twoInstances)
	if err := GenerateVhost(site, "8.4"); err != nil {
		t.Fatal(err)
	}
	if err := GeneratePausedVhost(site); err != nil {
		t.Fatal(err)
	}
	main := readConf(t, filepath.Join(confD, "app.test.conf"))
	if !strings.Contains(main, "europe.test *.europe.test") || !strings.Contains(main, "paused.html") {
		t.Errorf("paused page does not cover the instances:\n%s", main)
	}
	if m, _ := filepath.Glob(filepath.Join(confD, "app.test.instance-*.conf")); len(m) != 0 {
		t.Errorf("instances still served while paused: %v", m)
	}
}

// A missing instance vhost is drift, and regenerating restores it.
func TestVhostDrift_reportsAMissingInstanceVhost(t *testing.T) {
	confD := setupConfD(t)
	site := instanceSite(t, twoInstances)
	if err := ApplySite(site); err != nil {
		t.Fatal(err)
	}
	if r, err := VhostDrift(site); err != nil || r.Drifted {
		t.Fatalf("fresh vhosts drifted: %+v %v", r, err)
	}
	path := filepath.Join(confD, "app.test.instance-us.conf")
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	r, err := VhostDrift(site)
	if err != nil || !r.Drifted || r.Path != path {
		t.Fatalf("missing instance vhost not reported: %+v %v", r, err)
	}
	if err := RegenerateVhost(site); err != nil {
		t.Fatal(err)
	}
	readConf(t, path)
}

// What is served is compared with what is declared by name, and only where
// lerd serves the app: a paused site, one whose service sleeps and one with no
// vhost at all have none of their instances' vhosts on purpose.
func TestInstanceVhostsOutOfStep(t *testing.T) {
	confD := setupConfD(t)
	site := instanceSite(t, twoInstances)
	check := func(when string, s config.Site, wantMissing, wantStale []string) {
		t.Helper()
		if missing, stale := InstanceVhostsOutOfStep(s); !slices.Equal(missing, wantMissing) || !slices.Equal(stale, wantStale) {
			t.Errorf("%s: missing %v, stale %v; want %v, %v", when, missing, stale, wantMissing, wantStale)
		}
	}
	check("never served", site, nil, nil)
	if err := ApplySite(site); err != nil {
		t.Fatal(err)
	}
	check("fresh", site, nil, nil)
	if err := os.Rename(filepath.Join(confD, "app.test.instance-us.conf"), filepath.Join(confD, "app.test.instance-apac.conf")); err != nil {
		t.Fatal(err)
	}
	check("us swapped for apac", site, []string{"us"}, []string{"apac"})
	paused := site
	paused.Paused = true
	check("paused", paused, nil, nil)
}

// A worktree serves each instance too, so one setup is told to run, and brings
// it back, when the worktree's vhost of an instance is missing.
func TestMissingInstanceVhost_coversWorktrees(t *testing.T) {
	confD := setupConfD(t)
	site := instanceSite(t, twoInstances)
	wt := filepath.Join(t.TempDir(), "app-feat")
	for _, args := range [][]string{
		{"init", "-q"},
		{"-c", "user.email=t@example.com", "-c", "user.name=t", "commit", "-q", "--allow-empty", "-m", "init"},
		{"worktree", "add", "-q", "-b", "feat", wt},
	} {
		cmd := exec.Command("git", args...)
		cmd.Dir = site.Path
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v (%s)", args, err, out)
		}
	}
	if err := config.AddSite(site); err != nil {
		t.Fatal(err)
	}
	if err := ApplySite(site); err != nil {
		t.Fatal(err)
	}
	if err := GenerateWorktreeVhost("feat.app.test", wt, "8.4", "app", "feat"); err != nil {
		t.Fatal(err)
	}
	if got := MissingInstanceVhost(site); got != "" {
		t.Fatalf("fresh vhosts: missing %q, want none", got)
	}
	if err := os.Remove(filepath.Join(confD, "feat.app.test.instance-us.conf")); err != nil {
		t.Fatal(err)
	}
	if got := MissingInstanceVhost(site); got != "feat.us.app.test" {
		t.Errorf("missing %q, want feat.us.app.test", got)
	}
}

// A worktree checked out in a directory named us would run instance us's units,
// so it serves no instance, and the missing-vhost check passes it by; the other
// worktree still serves every instance.
func TestGenerateWorktreeVhost_leavesOutAWorktreeNamedLikeAnInstance(t *testing.T) {
	confD := setupConfD(t)
	site := instanceSite(t, twoInstances)
	root := t.TempDir()
	feat, us := filepath.Join(root, "app-feat"), filepath.Join(root, "us")
	for _, args := range [][]string{
		{"init", "-q"},
		{"-c", "user.email=t@example.com", "-c", "user.name=t", "commit", "-q", "--allow-empty", "-m", "init"},
		{"worktree", "add", "-q", "-b", "feat", feat},
		{"worktree", "add", "-q", "-b", "fix", us},
	} {
		cmd := exec.Command("git", args...)
		cmd.Dir = site.Path
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v (%s)", args, err, out)
		}
	}
	if err := config.AddSite(site); err != nil {
		t.Fatal(err)
	}
	if err := ApplySite(site); err != nil {
		t.Fatal(err)
	}
	for _, wt := range []struct{ domain, path, branch string }{{"feat.app.test", feat, "feat"}, {"fix.app.test", us, "fix"}} {
		if err := GenerateWorktreeVhost(wt.domain, wt.path, "8.4", "app", wt.branch); err != nil {
			t.Fatal(err)
		}
	}
	if m, _ := filepath.Glob(filepath.Join(confD, "fix.app.test.instance-*.conf")); len(m) != 0 {
		t.Errorf("the worktree in us serves instances: %v", m)
	}
	for _, name := range []string{"eu", "us"} {
		readConf(t, filepath.Join(confD, "feat.app.test.instance-"+name+".conf"))
	}
	if got := MissingInstanceVhost(site); got != "" {
		t.Errorf("missing %q, want none, the worktree in us being left out", got)
	}
}

const instanceWorkerSubdomain = `custom_workers:
  ws:
    command: php artisan ws:serve
    proxy: {path: /ws, subdomain: ws, port_env_key: WS_PORT, default_port: 6001}
workers: [ws]
instances:
  us:
    workers: [queue]
  eu:
    domains: [europe]
    workers: [ws]
    env_overrides: {WS_PORT: "6002"}
`

// A worker run per instance is served on each instance's domain, on the port
// that instance's values give it, and not at all where the instance leaves it
// out; its subdomain vhost goes with the instance.
func TestGenerateVhost_perInstanceWorkerIsServedPerInstance(t *testing.T) {
	confD := setupConfD(t)
	site := instanceSite(t, instanceWorkerSubdomain)
	if err := GenerateVhost(site, "8.4"); err != nil {
		t.Fatalf("GenerateVhost: %v", err)
	}
	sub := readConf(t, filepath.Join(confD, "app.test.worker-ws.eu.conf"))
	for _, w := range []string{"server_name ws.europe.test;", "proxy_pass http://$backend:6002;"} {
		if !strings.Contains(sub, w) {
			t.Errorf("expected %q in eu's worker vhost:\n%s", w, sub)
		}
	}
	for _, gone := range []string{"app.test.worker-ws.conf", "app.test.worker-ws.us.conf"} {
		if _, err := os.Stat(filepath.Join(confD, gone)); !os.IsNotExist(err) {
			t.Errorf("%s should not be written: %v", gone, err)
		}
	}
	if eu := readConf(t, filepath.Join(confD, "app.test.instance-eu.conf")); !strings.Contains(eu, "proxy_pass http://$proxybackend:6002;") {
		t.Errorf("eu's vhost should proxy /ws to its own port:\n%s", eu)
	}
	if us := readConf(t, filepath.Join(confD, "app.test.instance-us.conf")); strings.Contains(us, "$proxybackend") {
		t.Errorf("us runs no ws, so its vhost proxies nothing:\n%s", us)
	}

	if err := os.WriteFile(filepath.Join(site.Path, ".lerd.yaml"), []byte("framework: laravel\n"+strings.Split(instanceWorkerSubdomain, "  eu:")[0]), 0644); err != nil {
		t.Fatal(err)
	}
	if err := GenerateVhost(site, "8.4"); err != nil {
		t.Fatalf("GenerateVhost: %v", err)
	}
	if _, err := os.Stat(filepath.Join(confD, "app.test.worker-ws.eu.conf")); !os.IsNotExist(err) {
		t.Errorf("the removed instance's worker vhost is still there: %v", err)
	}
}

// A worktree of an app with instances is served as the app is: its own domain
// serves the worktree, and each answers under the worktree's label with its
// instance and branch named; removing the worktree's vhost takes them all.
func TestGenerateWorktreeSSLVhost_servesEachInstance(t *testing.T) {
	confD := setupConfD(t)
	site := instanceSite(t, twoInstances)
	if err := config.AddSite(site); err != nil {
		t.Fatal(err)
	}
	if err := GenerateWorktreeSSLVhost("feat.app.test", t.TempDir(), "8.4", "app.test", "app", "feat"); err != nil {
		t.Fatal(err)
	}
	own := readConf(t, filepath.Join(confD, "feat.app.test.conf"))
	if !strings.Contains(own, "fastcgi_pass") || !strings.Contains(own, "ssl_certificate /etc/nginx/certs/app.test.crt;") || strings.Contains(own, "LERD_INSTANCE") {
		t.Errorf("the worktree's own domain should serve the worktree as no instance under the app's certificate:\n%s", own)
	}
	for name, host := range map[string]string{"eu": "feat.europe.test", "us": "feat.us.app.test"} {
		conf := readConf(t, filepath.Join(confD, "feat.app.test.instance-"+name+".conf"))
		for _, w := range []string{"server_name " + host + " *." + host + ";", "fastcgi_param LERD_INSTANCE " + name + ";", "fastcgi_param LERD_BRANCH feat;", "ssl_certificate /etc/nginx/certs/app.test.crt;"} {
			if !strings.Contains(conf, w) {
				t.Errorf("worktree instance %s: expected %q in:\n%s", name, w, conf)
			}
		}
	}
	if err := RemoveVhost("feat.app.test"); err != nil {
		t.Fatal(err)
	}
	if left, _ := filepath.Glob(filepath.Join(confD, "feat.app.test*")); len(left) != 0 {
		t.Errorf("removing the worktree left %v", left)
	}
}

// Pausing a worktree pauses its instances: their hosts get the paused page, and
// unpausing serves them again.
func TestGeneratePausedWorktreeVhost_pausesEachInstance(t *testing.T) {
	confD := setupConfD(t)
	site := instanceSite(t, twoInstances)
	if err := config.AddSite(site); err != nil {
		t.Fatal(err)
	}
	wt := t.TempDir()
	if err := GenerateWorktreeVhost("feat.app.test", wt, "8.4", "app", "feat"); err != nil {
		t.Fatal(err)
	}
	if err := GeneratePausedWorktreeVhost("feat.app.test", "app.test", t.TempDir(), false); err != nil {
		t.Fatal(err)
	}
	if m, _ := filepath.Glob(filepath.Join(confD, "feat.app.test.instance-*.conf")); len(m) != 0 {
		t.Errorf("worktree instances still served while paused: %v", m)
	}
	if own := readConf(t, filepath.Join(confD, "feat.app.test.conf")); !strings.Contains(own, "feat.europe.test *.feat.europe.test") || !strings.Contains(own, "feat.us.app.test *.feat.us.app.test") || !strings.Contains(own, "paused.html") {
		t.Errorf("paused page does not cover the worktree's instances:\n%s", own)
	}
	if err := GenerateWorktreeVhost("feat.app.test", wt, "8.4", "app", "feat"); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"eu", "us"} {
		if conf := readConf(t, filepath.Join(confD, "feat.app.test.instance-"+name+".conf")); !strings.Contains(conf, "LERD_INSTANCE "+name) {
			t.Errorf("unpause did not serve instance %s again:\n%s", name, conf)
		}
	}
}

// A worktree of an app that drops its instances serves the app again on its
// own domain, and its instance hosts are no longer answered.
func TestGenerateWorktreeVhost_droppedInstancesAreRemoved(t *testing.T) {
	confD := setupConfD(t)
	site := instanceSite(t, twoInstances)
	if err := config.AddSite(site); err != nil {
		t.Fatal(err)
	}
	wt := t.TempDir()
	if err := GenerateWorktreeVhost("feat.app.test", wt, "8.4", "app", "feat"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(site.Path, ".lerd.yaml"), []byte("framework: laravel\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := GenerateWorktreeVhost("feat.app.test", wt, "8.4", "app", "feat"); err != nil {
		t.Fatal(err)
	}
	if m, _ := filepath.Glob(filepath.Join(confD, "feat.app.test.instance-*.conf")); len(m) != 0 {
		t.Errorf("dropped worktree instances still served: %v", m)
	}
	if own := readConf(t, filepath.Join(confD, "feat.app.test.conf")); !strings.Contains(own, "fastcgi_pass") {
		t.Errorf("worktree does not serve the app again:\n%s", own)
	}
}

// A domain that names a path outside conf.d, read back from a sites.yaml no
// link checked, never reaches a file: none is removed.
func TestInstanceVhosts_refuseADomainThatNamesAnotherPath(t *testing.T) {
	confD := setupConfD(t)
	victim := filepath.Join(filepath.Dir(confD), "victim.instance-x.conf")
	if err := os.MkdirAll(filepath.Dir(victim), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(victim, []byte("keep"), 0644); err != nil {
		t.Fatal(err)
	}
	for _, domain := range []string{"../victim", `x\y`, "x/../..", ""} {
		if err := checkVhostPrimary(domain); err == nil {
			t.Errorf("%q: accepted, want it refused", domain)
		}
		removeInstanceVhosts(domain)
	}
	if _, err := os.Stat(victim); err != nil {
		t.Errorf("a file outside the paused pages was removed: %v", err)
	}
}

// A worker whose rule holds only in an instance's values is served on that
// instance, on its path and its subdomain, though .env rules it out.
func TestGenerateVhost_instanceValuesDecideAProxiedWorker(t *testing.T) {
	confD := setupConfD(t)
	site := instanceSite(t, `custom_workers:
  ws:
    command: php artisan ws:serve
    check: {file: ws.php, when_env: WS_ENABLED=true}
    proxy: {path: /ws, subdomain: ws, port_env_key: WS_PORT, default_port: 6001}
workers: [ws]
instances:
  us:
    workers: [ws]
  eu:
    workers: [ws]
    env_overrides: {WS_ENABLED: "true", WS_PORT: "6002"}
`)
	for name, body := range map[string]string{".env": "WS_ENABLED=false\n", "ws.php": ""} {
		if err := os.WriteFile(filepath.Join(site.Path, name), []byte(body), 0644); err != nil {
			t.Fatal(err)
		}
	}
	if err := GenerateVhost(site, "8.4"); err != nil {
		t.Fatalf("GenerateVhost: %v", err)
	}
	if eu := readConf(t, filepath.Join(confD, "app.test.instance-eu.conf")); !strings.Contains(eu, "proxy_pass http://$proxybackend:6002;") {
		t.Errorf("eu's vhost should proxy /ws to its own port:\n%s", eu)
	}
	if sub := readConf(t, filepath.Join(confD, "app.test.worker-ws.eu.conf")); !strings.Contains(sub, "server_name ws.eu.app.test;") {
		t.Errorf("eu's worker vhost should answer on ws.eu.app.test:\n%s", sub)
	}
	if us := readConf(t, filepath.Join(confD, "app.test.instance-us.conf")); strings.Contains(us, "$proxybackend") {
		t.Errorf("us's values rule ws out, so its vhost proxies nothing:\n%s", us)
	}
	for _, gone := range []string{"app.test.worker-ws.conf", "app.test.worker-ws.us.conf"} {
		if _, err := os.Stat(filepath.Join(confD, gone)); !os.IsNotExist(err) {
			t.Errorf("%s should not be written: %v", gone, err)
		}
	}
}
