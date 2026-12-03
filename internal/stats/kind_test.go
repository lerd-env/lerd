package stats

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/geodro/lerd/internal/config"
	"github.com/geodro/lerd/internal/git"
)

func testRowContext() rowContext {
	return rowContext{
		lerd: map[string]bool{"lerd-ui": true, "lerd-watcher": true, "lerd-nginx": true, "lerd-dns": true},
		sites: []siteIdent{
			{name: "app"},
			{name: "my-app", worktrees: map[string]bool{"wip": true}},
			{name: "acme", worktrees: map[string]bool{"feat-x": true}},
		},
		units:     map[string]string{"lerd-queue-my-app": "my-app", "lerd-queue-my-app-wip": "my-app"},
		installed: func(n string) bool { return n == "mysql" || n == "mariadb-11" },
		orphaned:  func(n string) bool { return n == "phpmyadmin" },
	}
}

func TestClassifyNamesWhatEachRowIs(t *testing.T) {
	cases := []struct{ name, kind, site string }{
		{"lerd-ui", KindLerd, ""},
		{"lerd-nginx", KindLerd, ""},
		{"lerd-mysql", KindService, ""},
		{"lerd-mariadb-11", KindService, ""},
		{"lerd-phpmyadmin", KindOrphaned, ""},
		{"lerd-php84-fpm", KindSiteRuntime, ""},
		{"lerd-native-php84", KindNativePHP, ""},
		{"lerd-fp-acme", KindSiteRuntime, "acme"},
		{"lerd-custom-my-app", KindSiteRuntime, "my-app"},
		{"lerd-cfpm-app", KindSiteRuntime, "app"},
		{"lerd-queue-acme", KindWorker, "acme"},
		{"lerd-vite-acme-feat-x", KindWorker, "acme"},
		{"lerd-unknown", "", ""},
	}
	for _, c := range cases {
		kind, site := classify(c.name, testRowContext())
		if kind != c.kind || site != c.site {
			t.Errorf("classify(%q) = %q, %q, want %q, %q", c.name, kind, site, c.kind, c.site)
		}
	}
}

// A site whose name ends another site's name must not claim that site's rows:
// a site's own declared worker units name it outright.
func TestClassifyGoesByTheSitesOwnWorkers(t *testing.T) {
	for name, want := range map[string]string{
		"lerd-queue-my-app":     "my-app",
		"lerd-queue-app":        "app",
		"lerd-queue-my-app-wip": "my-app",
	} {
		if _, site := classify(name, testRowContext()); site != want {
			t.Errorf("classify(%q) site = %q, want %q", name, site, want)
		}
	}
}

func TestReadTagsEachRow(t *testing.T) {
	pinNumCPU(t, 1)
	pinRowContext(t, testRowContext())
	t.Cleanup(SetHostReader(func() ([]ContainerStat, error) {
		return []ContainerStat{{Name: "lerd-phpmyadmin", MemBytes: 2}, {Name: "lerd-queue-my-app", MemBytes: 1}}, nil
	}))

	got := map[string]ContainerStat{}
	for _, c := range Read().Containers {
		got[c.Name] = c
	}
	if c := got["lerd-phpmyadmin"]; c.Kind != KindOrphaned || !c.Orphaned {
		t.Errorf("phpmyadmin = %+v, want an orphaned row", c)
	}
	if c := got["lerd-queue-my-app"]; c.Kind != KindWorker || c.Site != "my-app" {
		t.Errorf("queue = %+v, want my-app's worker", c)
	}
}

// A worktree's unit, lerd-vite-acme-feat-x, also reads as site acme-feat's
// worktree "x"; only a worktree that exists counts, so it stays acme's.
func TestClassifyChecksTheWorktreeExists(t *testing.T) {
	rc := rowContext{sites: []siteIdent{{name: "acme", worktrees: map[string]bool{"feat-x": true}}, {name: "acme-feat"}}}
	if _, site := classify("lerd-vite-acme-feat-x", rc); site != "acme" {
		t.Fatalf("site = %q, want acme, whose worktree feat-x it is", site)
	}
	snap := Snapshot{Containers: []ContainerStat{{Name: "lerd-vite-acme-feat-x", Site: "acme"}}}
	if out := WithoutSites(snap, map[string]bool{"acme": true}); len(out.Containers) != 0 {
		t.Errorf("private acme's worktree row showed: %+v", out.Containers)
	}
}

// When two sites fit, acme's worktree beta and a site called acme-beta, the row
// has no site, so streaming mode goes by its name and hides it for either.
func TestClassifyLeavesAnAmbiguousRowWithoutASite(t *testing.T) {
	rc := rowContext{sites: []siteIdent{{name: "acme", worktrees: map[string]bool{"beta": true}}, {name: "acme-beta"}}}
	kind, site := classify("lerd-vite-acme-beta", rc)
	if site != "" {
		t.Fatalf("site = %q, want none for a name both sites fit", site)
	}
	for _, private := range []string{"acme", "acme-beta"} {
		snap := Snapshot{Containers: []ContainerStat{{Name: "lerd-vite-acme-beta", Kind: kind}}}
		if out := WithoutSites(snap, map[string]bool{private: true}); len(out.Containers) != 0 {
			t.Errorf("with %s private the ambiguous row showed", private)
		}
	}
}

// Two sites declaring the same unit name cannot both own it.
func TestClassifyTreatsAUnitTwoSitesDeclareAsAmbiguous(t *testing.T) {
	rc := rowContext{sites: []siteIdent{{name: "app"}, {name: "my-app"}}, units: map[string]string{"lerd-queue-my-app": ""}}
	if _, site := classify("lerd-queue-my-app", rc); site != "" {
		t.Errorf("site = %q, want none for a unit two sites declare", site)
	}
}

// A worktree's workers live in its own checkout. Private secret's worktree dev
// enables queue only in .lerd.local.yaml, and public dev declares custom worker
// queue-secret: both are lerd-queue-secret-dev, so the row has no owner to trust.
func TestAddSiteReadsEachWorktreesOwnWorkers(t *testing.T) {
	root := t.TempDir()
	secret, wt, dev := filepath.Join(root, "secret"), filepath.Join(root, "secret-wt", "dev"), filepath.Join(root, "dev")
	writeFile(t, filepath.Join(wt, ".lerd.local.yaml"), "workers:\n  - queue\n")
	writeFile(t, filepath.Join(dev, ".lerd.yaml"), "custom_workers:\n  queue-secret:\n    command: php artisan queue:work\n")
	if err := os.MkdirAll(secret, 0o755); err != nil {
		t.Fatal(err)
	}

	var rc rowContext
	rc.addSite(config.Site{Name: "secret", Path: secret}, []git.Worktree{{Path: wt}})
	rc.addSite(config.Site{Name: "dev", Path: dev}, nil)

	kind, site := classify("lerd-queue-secret-dev", rc)
	if kind != KindWorker || site != "" {
		t.Fatalf("classify = %q, %q, want a worker with no site", kind, site)
	}
	snap := Snapshot{Containers: []ContainerStat{{Name: "lerd-queue-secret-dev", Kind: kind}}}
	if out := WithoutSites(snap, map[string]bool{"secret": true}); len(out.Containers) != 0 {
		t.Errorf("private secret's worktree worker showed: %+v", out.Containers)
	}
}

func writeFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}
