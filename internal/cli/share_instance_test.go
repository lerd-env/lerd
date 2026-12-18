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
	"time"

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

// worktreeOf lists a worktree on branch under the site, as git does.
func worktreeOf(t *testing.T, sitePath, branch string) {
	t.Helper()
	meta, checkout := filepath.Join(sitePath, ".git", "worktrees", branch), filepath.Join(t.TempDir(), branch)
	for _, dir := range []string{meta, checkout} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for name, body := range map[string]string{"HEAD": "ref: refs/heads/" + branch, "gitdir": filepath.Join(checkout, ".git")} {
		if err := os.WriteFile(filepath.Join(meta, name), []byte(body+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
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
	if _, err := LANShareStartWorktree(site.Name, "gone"); err == nil {
		t.Error("a branch without a worktree was shared")
	}
	if _, found, _ := config.FindWorktreeLAN(site.Name, "gone"); found {
		t.Error("a refused share was recorded")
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

// A worktree and an instance of one name answer on addresses of their own, so
// their shares and tunnels do too.
func TestShares_worktreeBesideAnInstanceOfItsName(t *testing.T) {
	site := sharedInstanceSite(t)
	worktreeOf(t, site.Path, "eu")
	worktree, err := PublicShareStartWorktree(site.Name, "eu")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = PublicShareStopWorktree(site.Name, "eu") })
	instance, err := PublicShareStartWorktree(site.Name, ":eu")
	if err != nil {
		t.Fatal(err)
	}
	if worktree != "acme-eu-wt.dev.example.test" || instance != "acme-eu.dev.example.test" {
		t.Errorf("worktree on %q and instance on %q, want acme-eu-wt and acme-eu", worktree, instance)
	}
	wt, err := shareTargetFor(site, "eu")
	if err != nil || wt.name != "acme-eu-wt" {
		t.Errorf("worktree tunnel = %+v, %v; want it named acme-eu-wt", wt, err)
	}
}

// An instance in a worktree and a worktree named for both answer on addresses
// of their own too.
func TestShares_instanceInAWorktreeBesideABranchOfBothNames(t *testing.T) {
	site := sharedInstanceSite(t)
	names := map[string]bool{}
	for _, b := range []string{"feat", "eu-feat"} {
		worktreeOf(t, site.Path, b)
	}
	for _, key := range []string{"feat:eu", "eu-feat"} {
		target, err := shareTargetFor(site, key)
		if err != nil || names[target.name] {
			t.Errorf("%s is shared as %q, %v; want a name of its own", key, target.name, err)
		}
		names[target.name] = true
	}
}

// A worktree whose address an instance took keeps serving itself on its running
// share, never the instance that now has the old address.
func TestPruneInstanceShares_followsAWorktreeThatMoved(t *testing.T) {
	site := sharedInstanceSite(t)
	worktreeOf(t, site.Path, "fr")
	worktreeOf(t, site.Path, "it")
	if err := config.AddWorktreeLAN(config.WorktreeLANEntry{Site: site.Name, Branch: "fr", Port: unusedPort(t)}); err != nil {
		t.Fatal(err)
	}
	if err := setWorktreePublicPort(site.Name, "it", unusedPort(t)); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		closeLANShareServer(worktreeLANServerKey(site.Name, "fr"))
		closePublicShareServer(publicWorktreeKey(site.Name, "it"))
	})
	lan, err := LANShareStartWorktree(site.Name, "fr")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := PublicShareStartWorktree(site.Name, "it"); err != nil {
		t.Fatal(err)
	}
	saved, err := config.FindSite(site.Name)
	if err != nil {
		t.Fatal(err)
	}
	public := saved.WorktreePublicPorts["it"]
	if servedOn(t, lan) != "fr.acme.test" || servedOn(t, public) != "it.acme.test" {
		t.Fatal("the worktrees should be shared on their own names first")
	}
	declareInstances(t, site.Path, "instances:\n  fr: {}\n  it: {}\n")
	PruneInstanceShares(site.Name)
	if got := servedOn(t, lan); got != "fr-wt.acme.test" {
		t.Errorf("the LAN share serves %q, want fr-wt.acme.test", got)
	}
	if got := servedOn(t, public); got != "it-wt.acme.test" {
		t.Errorf("the public share serves %q, want it-wt.acme.test", got)
	}
}

// A running tunnel cannot change the domain it sends requests to, so one whose
// worktree moved is stopped rather than left opening the main; others stay up.
func TestPruneInstanceShares_stopsATunnelWhoseWorktreeMoved(t *testing.T) {
	tunnelStateHome(t)
	site := sharedInstanceSite(t)
	for _, b := range []string{"fr", "it", "de"} {
		worktreeOf(t, site.Path, b)
	}
	for _, b := range []string{"fr", "de"} {
		cmd := shellTunnel(`echo "https://abc123.serveo.net"; sleep 30`)
		if _, err := startTunnelProcess(tunnelKey(site.Name, b), b+".acme.test", "serveo", cmd, nil, 5*time.Second, "", ""); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = TunnelStop(site.Name, b) })
	}
	terminal := startSleeper(t)
	if err := writeTunnelState(tunnelKey(site.Name, "it"), tunnelState{Site: site.Name, Branch: "it", Tool: "serveo", URL: "https://it.serveo.net", PID: terminal.Process.Pid, Domain: "it.acme.test"}); err != nil {
		t.Fatal(err)
	}
	declareInstances(t, site.Path, "instances:\n  fr: {domains: [france]}\n  it: {}\n")
	PruneInstanceShares(site.Name)
	if TunnelActive(site.Name, "fr") {
		t.Error("fr moved to fr-wt, yet its tunnel still sends requests to fr.acme.test")
	}
	if !TunnelActive(site.Name, "de") {
		t.Error("de did not move, yet its tunnel was stopped")
	}
	if err := terminal.Wait(); err == nil {
		t.Error("the share in a terminal was not signalled")
	}
}

// A worktree removed while it was shared is not shared again by a refresh, and
// does not keep the site's other shares from coming back.
func TestLANShareRefresh_skipsARemovedWorktree(t *testing.T) {
	site := sharedInstanceSite(t)
	for _, branch := range []string{"it", "later"} {
		worktreeOf(t, site.Path, branch)
		t.Cleanup(func() { closeLANShareServer(worktreeLANServerKey(site.Name, branch)) })
	}
	removed, err := LANShareStartWorktree(site.Name, "it")
	if err != nil {
		t.Fatal(err)
	}
	kept, err := LANShareStartWorktree(site.Name, "later")
	if err != nil {
		t.Fatal(err)
	}
	if servedOn(t, removed) == "" || servedOn(t, kept) == "" {
		t.Fatal("both should be shared first")
	}
	// Its old listener would go on answering if the refresh never reached it.
	server := func() *http.Server {
		lanShareMu.Lock()
		defer lanShareMu.Unlock()
		return lanShareServers[worktreeLANServerKey(site.Name, "later")]
	}
	before := server()
	if err := os.RemoveAll(filepath.Join(site.Path, ".git", "worktrees", "it")); err != nil {
		t.Fatal(err)
	}
	if err := LANShareRefreshIfRunning(site.Name); err != nil {
		t.Errorf("refresh: %v", err)
	}
	if servedOn(t, removed) != "" || servedOn(t, kept) != "later.acme.test" {
		t.Error("the removed worktree should be closed and the one shared after it still up")
	}
	if server() == before {
		t.Error("the refresh stopped at the removed worktree")
	}
}
