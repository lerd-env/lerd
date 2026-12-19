package cli

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/geodro/lerd/internal/config"
)

// lanSharedSite is site acme behind a stand-in for nginx that answers with the
// host it was asked for.
func lanSharedSite(t *testing.T) *config.Site {
	t.Helper()
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
	nginx := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, r.Host) }))
	t.Cleanup(nginx.Close)
	u, _ := url.Parse(nginx.URL)
	port, _ := strconv.Atoi(u.Port())
	cfg, err := config.LoadGlobal()
	if err != nil {
		t.Fatal(err)
	}
	cfg.Nginx.HTTPPort = port
	if err := config.SaveGlobal(cfg); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(t.TempDir(), "acme")
	if err := os.MkdirAll(filepath.Join(dir, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	site := config.Site{Name: "acme", Path: dir, Domains: []string{"acme.test"}}
	if err := config.AddSite(site); err != nil {
		t.Fatal(err)
	}
	return &site
}

// lanWorktreeOf lists a worktree on branch under the site, as git does.
func lanWorktreeOf(t *testing.T, sitePath, branch string) {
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

func lanServedOn(port int) string {
	resp, err := http.Get(fmt.Sprintf("http://127.0.0.1:%d/", port))
	if err != nil {
		return ""
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return string(b)
}

func TestLANShareStartWorktree_refusesABranchWithoutAWorktree(t *testing.T) {
	site := lanSharedSite(t)
	t.Cleanup(func() { closeLANShareServer(worktreeLANServerKey(site.Name, "gone")) })
	if _, err := LANShareStartWorktree(site.Name, "gone"); err == nil {
		t.Error("a branch without a worktree was shared")
	}
	if _, found, _ := config.FindWorktreeLAN(site.Name, "gone"); found {
		t.Error("a refused share was recorded")
	}
}

// A worktree removed while it was shared is not shared again by a refresh, and
// does not keep the site's other shares from coming back.
func TestLANShareRefresh_skipsARemovedWorktree(t *testing.T) {
	site := lanSharedSite(t)
	for _, branch := range []string{"it", "later"} {
		lanWorktreeOf(t, site.Path, branch)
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
	if lanServedOn(removed) == "" || lanServedOn(kept) == "" {
		t.Fatal("both should be shared first")
	}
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
	if lanServedOn(removed) != "" || lanServedOn(kept) != "later.acme.test" {
		t.Error("the removed worktree should be closed and the one shared after it still up")
	}
	if server() == before {
		t.Error("the refresh stopped at the removed worktree")
	}
}
