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
		units:     map[string]unitOwner{"lerd-queue-my-app": {site: "my-app", worker: "queue"}, "lerd-queue-my-app-wip": {site: "my-app", worker: "queue", worktree: "wip"}},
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
	if c := got["lerd-queue-my-app"]; c.Kind != KindWorker || c.Site != "my-app" || c.Worker != "queue" {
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
	rc := rowContext{sites: []siteIdent{{name: "app"}, {name: "my-app"}}, units: map[string]unitOwner{"lerd-queue-my-app": {}}}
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

// The worker and worktree come from the site's own names, not from the first
// place the site's name turns up: worker send-mail on site mail is not "send".
func TestWorkerPartsSplitsAUnitAtItsSite(t *testing.T) {
	rc := rowContext{
		sites: []siteIdent{{name: "mail"}, {name: "acme", worktrees: map[string]bool{"feat-x": true}}},
		units: map[string]unitOwner{"lerd-send-mail-mail": {site: "mail", worker: "send-mail"}},
	}
	cases := []struct{ name, site, worker, worktree string }{
		{"lerd-send-mail-mail", "mail", "send-mail", ""},
		{"lerd-queue-mail", "mail", "queue", ""},
		{"lerd-vite-acme-feat-x", "acme", "vite", "feat-x"},
		{"lerd-vite-acme", "acme", "vite", ""},
	}
	for _, c := range cases {
		if w, wt, _ := workerParts(c.name, c.site, rc); w != c.worker || wt != c.worktree {
			t.Errorf("workerParts(%q) = %q, %q, want %q, %q", c.name, w, wt, c.worker, c.worktree)
		}
	}
}

// A unit the site declares carries its worker and worktree from the declaration.
func TestAddSiteRecordsEachUnitsWorker(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, ".lerd.yaml"), "custom_workers:\n  send-mail:\n    command: php artisan mail:send\n")
	var rc rowContext
	rc.addSite(config.Site{Name: "mail", Path: dir}, nil)
	if w, wt, _ := workerParts("lerd-send-mail-mail", "mail", rc); w != "send-mail" || wt != "" {
		t.Errorf("workerParts = %q, %q, want send-mail on the main checkout", w, wt)
	}
}

// An instance's unit is the site's worker row, for that instance.
func TestAddSiteRecordsEachInstancesUnits(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, ".lerd.yaml"), "workers:\n  - queue\ninstances:\n  eu: {}\n  us: {}\n")
	var rc rowContext
	rc.addSite(config.Site{Name: "acme", Path: dir}, nil)
	if kind, site := classify("lerd-queue-acme-us", rc); kind != KindWorker || site != "acme" {
		t.Fatalf("classify = %q, %q, want acme's worker", kind, site)
	}
	if w, wt, inst := workerParts("lerd-queue-acme-us", "acme", rc); w != "queue" || wt != "" || inst != "us" {
		t.Errorf("workerParts = %q, %q, %q, want queue for instance us", w, wt, inst)
	}
}
