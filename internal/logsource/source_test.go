package logsource

import (
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/geodro/lerd/internal/config"
)

var fpmRe = regexp.MustCompile(`^lerd-php\d+-fpm$`)

// seedSite points the data dir at a temp location and registers a site whose
// project dir declares two workers.
func seedSite(t *testing.T) (siteName, sitePath string) {
	t.Helper()
	t.Setenv("XDG_DATA_HOME", t.TempDir())

	sitePath = t.TempDir()
	yaml := "workers:\n  - queue\n  - horizon\n"
	if err := os.WriteFile(filepath.Join(sitePath, ".lerd.yaml"), []byte(yaml), 0644); err != nil {
		t.Fatalf("write .lerd.yaml: %v", err)
	}
	site := config.Site{Name: "myapp", Domains: []string{"myapp.test"}, Path: sitePath, PHPVersion: "8.4"}
	if err := config.AddSite(site); err != nil {
		t.Fatalf("AddSite: %v", err)
	}
	return "myapp", sitePath
}

func sourceByName(srcs []Source, name string) (Source, bool) {
	for _, s := range srcs {
		if s.Name == name {
			return s, true
		}
	}
	return Source{}, false
}

func TestSources_EnumeratesSiteAndGlobals(t *testing.T) {
	// These assert the container-runtime target, so pin the runtime rather than
	// reading whatever the developer's own install happens to be set to.
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	name, path := seedSite(t)
	srcs, err := Sources(name, path)
	if err != nil {
		t.Fatalf("Sources: %v", err)
	}

	want := map[string]struct {
		kind  Kind
		scope Scope
	}{
		"fpm":            {KindPodman, ScopeSite},
		"worker:queue":   {KindJournal, ScopeSite},
		"worker:horizon": {KindJournal, ScopeSite},
		"nginx":          {KindPodman, ScopeGlobal},
		"dns":            {KindJournal, ScopeGlobal},
		"watcher":        {KindJournal, ScopeGlobal},
		"ui":             {KindJournal, ScopeGlobal},
	}
	for n, exp := range want {
		s, ok := sourceByName(srcs, n)
		if !ok {
			t.Errorf("missing source %q", n)
			continue
		}
		if s.Kind != exp.kind {
			t.Errorf("%s kind = %v, want %v", n, s.Kind, exp.kind)
		}
		if s.Scope != exp.scope {
			t.Errorf("%s scope = %v, want %v", n, s.Scope, exp.scope)
		}
	}

	// The FPM container follows the detected/registered PHP version; assert the
	// shape rather than a fixed version, which varies by machine default.
	if fpm, _ := sourceByName(srcs, "fpm"); !fpmRe.MatchString(fpm.Locator) {
		t.Errorf("fpm locator = %q, want lerd-php<NN>-fpm", fpm.Locator)
	}
	if w, _ := sourceByName(srcs, "worker:queue"); w.Locator != "lerd-queue-myapp" {
		t.Errorf("worker locator = %q, want lerd-queue-myapp", w.Locator)
	}
}

func TestSources_NoSiteStillReturnsGlobals(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	srcs, err := Sources("", "")
	if err != nil {
		t.Fatalf("Sources: %v", err)
	}
	if _, ok := sourceByName(srcs, "nginx"); !ok {
		t.Error("expected global nginx source even without a site")
	}
	if _, ok := sourceByName(srcs, "fpm"); ok {
		t.Error("did not expect a site fpm source without a site")
	}
}

func TestResolve_UnknownListsValidNames(t *testing.T) {
	name, path := seedSite(t)
	_, err := Resolve(name, path, "bogus")
	if err == nil {
		t.Fatal("expected error for unknown source")
	}
	if !strings.Contains(err.Error(), "nginx") {
		t.Errorf("error should list valid names, got %q", err.Error())
	}
}

func TestResolve_FindsKnownSource(t *testing.T) {
	name, path := seedSite(t)
	s, err := Resolve(name, path, "worker:horizon")
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if s.Locator != "lerd-horizon-myapp" {
		t.Errorf("locator = %q, want lerd-horizon-myapp", s.Locator)
	}
}

func TestFPMContainer_SiteTypes(t *testing.T) {
	// These assert the container-runtime target, so pin the runtime rather than
	// reading whatever the developer's own install happens to be set to.
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	cases := []struct {
		name string
		site config.Site
		want string
	}{
		{"custom-container", config.Site{Name: "nestapp", ContainerPort: 3000}, "lerd-custom-nestapp"},
		{"frankenphp", config.Site{Name: "fapp", Runtime: "frankenphp"}, "lerd-fp-fapp"},
		{"custom-fpm", config.Site{Name: "cfapp", Runtime: "fpm-custom"}, "lerd-cfpm-cfapp"},
		{"host-proxy", config.Site{Name: "hp", HostPort: 5173}, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := tc.site
			if got := FPMContainer(&s); got != tc.want {
				t.Errorf("FPMContainer = %q, want %q", got, tc.want)
			}
		})
	}
	// A normal site falls back to the shared per-version container.
	plain := config.Site{Name: "plain", PHPVersion: "8.4", Path: t.TempDir()}
	if got := FPMContainer(&plain); !fpmRe.MatchString(got) {
		t.Errorf("normal FPMContainer = %q, want lerd-php<NN>-fpm", got)
	}
}

func TestResolve_DirectSources(t *testing.T) {
	// These assert the container-runtime target, so pin the runtime rather than
	// reading whatever the developer's own install happens to be set to.
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	name, path := seedSite(t)
	cases := []struct{ in, wantLocator string }{
		{"fpm", ""}, // matched by pattern below
		{"worker:queue", "lerd-queue-myapp"},
		{"nginx", "lerd-nginx"},
		{"dns", "lerd-dns"},
		{"php8.4", "lerd-php84-fpm"},
	}
	for _, tc := range cases {
		s, err := Resolve(name, path, tc.in)
		if err != nil {
			t.Errorf("Resolve(%q): %v", tc.in, err)
			continue
		}
		if tc.in == "fpm" {
			if !fpmRe.MatchString(s.Locator) {
				t.Errorf("fpm locator = %q, want lerd-php<NN>-fpm", s.Locator)
			}
			continue
		}
		if s.Locator != tc.wantLocator {
			t.Errorf("Resolve(%q) locator = %q, want %q", tc.in, s.Locator, tc.wantLocator)
		}
	}
}

// Without a framework to say the worker runs per instance, an app with
// instances still resolves its worker by the full listing.
func TestResolve_InstanceAppWorkerTakesTheListing(t *testing.T) {
	name, path := seedSite(t)
	if err := os.WriteFile(filepath.Join(path, ".lerd.yaml"), []byte("workers:\n  - queue\ninstances:\n  eu: {}\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if _, ok := resolveSiteDirect(&config.Site{Name: name, Path: path}, "worker:queue"); ok {
		t.Fatal("the fast path cannot tell whether the site's own queue runs")
	}
	if src, err := Resolve(name, path, "worker:queue"); err != nil || src.Locator != "lerd-queue-myapp" {
		t.Fatalf("Resolve = %+v, %v", src, err)
	}
}

func TestResolve_UndeclaredWorkerIsUnknown(t *testing.T) {
	name, path := seedSite(t)
	if _, err := Resolve(name, path, "worker:bogus"); err == nil {
		t.Error("expected undeclared worker to be unknown")
	}
}

// seedWorktree makes sitePath a git repo with a "feature" worktree beside it.
func seedWorktree(t *testing.T, sitePath string) string {
	t.Helper()
	wtPath := filepath.Join(t.TempDir(), "feature")
	for _, args := range [][]string{
		{"init", "-q", "-b", "main"},
		{"-c", "user.email=t@example.com", "-c", "user.name=t", "commit", "-q", "--allow-empty", "-m", "init"},
		{"worktree", "add", "-q", "-b", "feature", wtPath},
	} {
		if out, err := exec.Command("git", append([]string{"-C", sitePath}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	return wtPath
}

// A worktree is not registered as its own site, so a fetch by its checkout path
// has to land on the parent site with the worktree's files.
func TestResolveSite_WorktreePathMapsToParentSite(t *testing.T) {
	name, sitePath := seedSite(t)
	wtPath := seedWorktree(t, sitePath)

	site := resolveSite("", wtPath)
	if site == nil {
		t.Fatal("resolveSite returned nil for a worktree path")
	}
	if site.Name != name || !config.SamePath(site.Path, wtPath) {
		t.Errorf("site = %s at %s, want %s at %s", site.Name, site.Path, name, wtPath)
	}
}

// A worker started from a worktree runs as its own unit named after the
// checkout, whatever the framework says, as cli.workerNames builds it.
func TestResolve_WorktreeWorkerReadsItsOwnUnit(t *testing.T) {
	_, sitePath := seedSite(t)
	wtPath := seedWorktree(t, sitePath)
	if err := os.WriteFile(filepath.Join(wtPath, ".lerd.yaml"), []byte("workers:\n  - queue\n"), 0644); err != nil {
		t.Fatal(err)
	}

	src, err := Resolve("", wtPath, "worker:queue")
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if want := "lerd-queue-myapp-" + config.WorktreeUnitSlug("feature"); src.Locator != want {
		t.Errorf("locator = %q, want %q", src.Locator, want)
	}
}

// Each instance has its own copy of a per-instance worker, us's even though its
// list leaves it out, so each copy is a source beside the main checkout's unit.
func TestWorkerSources_OnePerInstanceCopy(t *testing.T) {
	_, sitePath := seedSite(t)
	yaml := "workers:\n  - queue\n  - vite\ninstances:\n  eu: {}\n  us:\n    workers: [vite]\n"
	if err := os.WriteFile(filepath.Join(sitePath, ".lerd.yaml"), []byte(yaml), 0644); err != nil {
		t.Fatal(err)
	}
	site, err := config.FindSite("myapp")
	if err != nil {
		t.Fatal(err)
	}
	off := false
	fw := &config.Framework{Workers: map[string]config.FrameworkWorker{
		"queue": {Command: "php artisan queue:work"},
		"vite":  {Command: "npm run dev", PerInstance: &off},
	}}
	got := map[string]string{}
	for _, s := range workerSources(site, fw) {
		got[s.Name] = s.Locator
	}
	want := map[string]string{"worker:vite": "lerd-vite-myapp", "worker:queue": "lerd-queue-myapp", "worker:queue@eu": "lerd-queue-myapp-eu", "worker:queue@us": "lerd-queue-myapp-us"}
	if !maps.Equal(got, want) {
		t.Fatalf("sources = %v, want %v", got, want)
	}
}

// An instance's own values decide whether it runs a worker, so of the copies only
// the one on the instance that queues on Redis is a source; the main's listed unit stays.
func TestWorkerSources_readsEachInstancesValues(t *testing.T) {
	_, sitePath := seedSite(t)
	for name, body := range map[string]string{
		"composer.json": `{"require": {"laravel/horizon": "^5.0"}}`,
		".env":          "QUEUE_CONNECTION=database\n",
		".lerd.yaml":    "workers: [horizon]\ninstances:\n  eu: {}\n  us:\n    env_overrides: {QUEUE_CONNECTION: redis}\n",
	} {
		if err := os.WriteFile(filepath.Join(sitePath, name), []byte(body), 0644); err != nil {
			t.Fatal(err)
		}
	}
	site, err := config.FindSite("myapp")
	if err != nil {
		t.Fatal(err)
	}
	fw := &config.Framework{Workers: map[string]config.FrameworkWorker{
		"horizon": {Command: "php artisan horizon", Check: &config.FrameworkRule{Composer: "laravel/horizon", WhenEnv: "QUEUE_CONNECTION=redis"}},
	}}
	got := map[string]string{}
	for _, s := range workerSources(site, fw) {
		got[s.Name] = s.Locator
	}
	if want := map[string]string{"worker:horizon": "lerd-horizon-myapp", "worker:horizon@us": "lerd-horizon-myapp-us"}; !maps.Equal(got, want) {
		t.Fatalf("sources = %v, want %v", got, want)
	}
}

// A worktree runs its own copy of a per-instance worker for each instance beside
// its own, so each is a source, read from the unit named for the worktree's checkout.
func TestWorkerSources_aWorktreeListsItsInstanceCopies(t *testing.T) {
	_, sitePath := seedSite(t)
	wtPath := seedWorktree(t, sitePath)
	for _, dir := range []string{sitePath, wtPath} {
		if err := os.WriteFile(filepath.Join(dir, ".lerd.yaml"), []byte("workers:\n  - queue\ninstances:\n  eu: {}\n"), 0644); err != nil {
			t.Fatal(err)
		}
	}
	site := resolveSite("", wtPath)
	fw := &config.Framework{Workers: map[string]config.FrameworkWorker{"queue": {Command: "php artisan queue:work"}}}
	got := map[string]string{}
	for _, s := range workerSources(site, fw) {
		got[s.Name] = s.Locator
	}
	want := map[string]string{
		"worker:queue":    "lerd-queue-myapp-" + config.WorktreeUnitSlug(filepath.Base(wtPath)),
		"worker:queue@eu": config.WorktreeInstanceWorkerUnit("queue", "myapp", "eu", filepath.Base(wtPath)),
	}
	if !maps.Equal(got, want) {
		t.Fatalf("sources = %v, want %v", got, want)
	}
}
