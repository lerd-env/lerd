package cli

import (
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/geodro/lerd/internal/config"
)

// sharedInstanceSite is site acme with instances eu, on a domain of its own,
// and us, behind a stand-in for nginx that answers with the host it was asked for.
func sharedInstanceSite(t *testing.T) *config.Site {
	t.Helper()
	site := isolateInstanceSite(t)
	nginx := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, r.Host) }))
	t.Cleanup(nginx.Close)
	u, _ := url.Parse(nginx.URL)
	port, _ := strconv.Atoi(u.Port())
	cfg, err := config.LoadGlobal()
	if err != nil {
		t.Fatal(err)
	}
	cfg.Nginx.HTTPPort = port
	cfg.Share.PublicBaseDomain = "dev.example.test"
	if err := config.SaveGlobal(cfg); err != nil {
		t.Fatal(err)
	}
	declareInstances(t, site.Path, "instances:\n  eu:\n    domains: [europe]\n  us: {}\n")
	for _, k := range []string{":eu", ":us"} {
		if err := config.AddWorktreeLAN(config.WorktreeLANEntry{Site: site.Name, Branch: k, Port: unusedPort(t)}); err != nil {
			t.Fatal(err)
		}
		if err := setWorktreePublicPort(site.Name, k, unusedPort(t)); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() {
		for _, k := range []string{"", ":eu", ":us"} {
			closeLANShareServer(tunnelKey(site.Name, k))
			closePublicShareServer(tunnelKey(site.Name, k))
		}
	})
	return &site
}

// unusedPort keeps the test off 9100 and up, which the machine's own shares hold.
func unusedPort(t *testing.T) int {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port
}

func declareInstances(t *testing.T, dir, body string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, ".lerd.yaml"), []byte("framework: acme\n"+body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func servedOn(t *testing.T, port int) string {
	t.Helper()
	resp, err := http.Get(fmt.Sprintf("http://127.0.0.1:%d/", port))
	if err != nil {
		return ""
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return string(b)
}

// Each instance shares its own domain on a port of its own, beside the others,
// and stopping one leaves the rest up.
func TestLANShare_perInstance(t *testing.T) {
	site := sharedInstanceSite(t)
	ports := map[string]int{}
	for _, name := range []string{"eu", "us"} {
		port, err := LANShareStartWorktree(site.Name, config.CheckoutKey("", name))
		if err != nil {
			t.Fatal(err)
		}
		ports[name] = port
	}
	if ports["eu"] == ports["us"] {
		t.Fatalf("eu and us share port %d", ports["eu"])
	}
	if a, b := assignWorktreeLANPort(site.Name, "feat:eu"), ports["eu"]; a == b {
		t.Errorf("eu in a worktree was handed eu's port %d", a)
	}
	target, err := shareTargetFor(site, ":eu")
	if err != nil || target.domain != "europe.test" || target.name != "acme-eu" {
		t.Errorf("tunnel target = %+v, %v; want europe.test as acme-eu", target, err)
	}
	for name, want := range map[string]string{"eu": "europe.test", "us": "us.acme.test"} {
		if got := servedOn(t, ports[name]); got != want {
			t.Errorf("%s's port serves %q, want %q", name, got, want)
		}
	}
	if _, err := LANShareStartWorktree(site.Name, ":zz"); err == nil {
		t.Error("an instance the site does not declare was shared")
	}
	if err := LANShareStopWorktree(site.Name, ":eu"); err != nil {
		t.Fatal(err)
	}
	if servedOn(t, ports["eu"]) != "" || servedOn(t, ports["us"]) == "" {
		t.Error("stopping eu should leave us served alone")
	}
}

// A pause releases the instances' ports and a resume shares them again.
func TestInstanceShares_followAPause(t *testing.T) {
	site := sharedInstanceSite(t)
	lan, err := LANShareStartWorktree(site.Name, ":eu")
	if err != nil {
		t.Fatal(err)
	}
	LANShareStopServer(site.Name)
	if servedOn(t, lan) != "" {
		t.Error("a paused site's instance is still shared")
	}
	restoreCheckoutShares(site)
	if servedOn(t, lan) != "europe.test" {
		t.Error("a resume should share eu again on its port")
	}
}

// A daemon restart brings an instance's shares back, and the orphan pass that
// drops a removed worktree's keeps them while the instance is declared.
func TestInstanceShares_surviveARestart(t *testing.T) {
	site := sharedInstanceSite(t)
	lan, err := LANShareStartWorktree(site.Name, ":eu")
	if err != nil {
		t.Fatal(err)
	}
	host, err := PublicShareStartWorktree(site.Name, ":us")
	if err != nil || host != "acme-us.dev.example.test" {
		t.Fatalf("public host = %q, %v", host, err)
	}
	// A server closed before it began serving still holds its port, so wait for both.
	saved, err := config.FindSite(site.Name)
	if err != nil || servedOn(t, lan) == "" || servedOn(t, saved.WorktreePublicPorts[":us"]) == "" {
		t.Fatalf("the shares should serve before the restart: %v", err)
	}
	closeLANShareServer(tunnelKey(site.Name, ":eu"))
	closePublicShareServer(tunnelKey(site.Name, ":us"))
	RestoreLANShareProxies()
	RestorePublicShareProxies()
	if servedOn(t, lan) == "" || !PublicShareWorktreeRunning(site.Name, ":us") {
		t.Error("a restart lost an instance's share")
	}
	if orphanedCheckout(site, ":eu", nil) || !orphanedCheckout(site, "gone:eu", nil) {
		t.Error("a declared instance is live, and its copy in a removed worktree is not")
	}
}

// An instance taken out of .lerd.yaml stops being shared and frees its ports.
func TestPruneInstanceShares_dropsARemovedInstance(t *testing.T) {
	site := sharedInstanceSite(t)
	lan, err := LANShareStartWorktree(site.Name, ":eu")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := PublicShareStartWorktree(site.Name, ":us"); err != nil {
		t.Fatal(err)
	}
	declareInstances(t, site.Path, "workers: [queue]\n")
	PruneInstanceShares(site.Name)
	if servedOn(t, lan) != "" || PublicShareWorktreeRunning(site.Name, ":us") {
		t.Error("a removed instance is still shared")
	}
	if left, _ := config.WorktreeLANsForSite(site.Name); len(left) != 0 {
		t.Errorf("LAN entries left: %v", left)
	}
	if s, _ := config.FindSite(site.Name); len(s.WorktreePublicPorts) != 0 {
		t.Errorf("public ports left: %v", s.WorktreePublicPorts)
	}
}
