package podman

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/geodro/lerd/internal/config"
)

// A container has no wildcard lookups, so an app reaching its own instance or a
// worktree over HTTP needs a line for each name nginx serves it on.
func TestRenderContainerHosts_ListsInstanceAndWorktreeDomains(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmp, "config"))
	t.Setenv("XDG_DATA_HOME", filepath.Join(tmp, "data"))

	site := filepath.Join(tmp, "acme")
	checkout := filepath.Join(tmp, "acme-feat")
	wtMeta := filepath.Join(site, ".git", "worktrees", "feat")
	for _, d := range []string{checkout, wtMeta} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	files := map[string]string{
		filepath.Join(site, ".lerd.yaml"):   "instances:\n  eu: {}\n",
		filepath.Join(wtMeta, "HEAD"):       "ref: refs/heads/feat\n",
		filepath.Join(wtMeta, "gitdir"):     filepath.Join(checkout, ".git") + "\n",
		filepath.Join(checkout, ".git"):     "gitdir: " + wtMeta + "\n",
		filepath.Join(site, ".git", "HEAD"): "ref: refs/heads/main\n",
	}
	for p, body := range files {
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	reg := &config.SiteRegistry{Sites: []config.Site{{Name: "acme", Domains: []string{"acme.test"}, Path: site}}}
	got := renderContainerHosts(reg, "169.254.1.2", "10.89.0.3", nil)

	for _, host := range []string{"acme.test", "eu.acme.test", "feat.acme.test", "feat.eu.acme.test"} {
		if strings.Count(got, "10.89.0.3 "+host+"\n") != 1 {
			t.Errorf("want exactly one line for %s in the container hosts file:\n%s", host, got)
		}
	}
}
