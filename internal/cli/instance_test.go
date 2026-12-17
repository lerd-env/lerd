package cli

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/geodro/lerd/internal/config"
	gitpkg "github.com/geodro/lerd/internal/git"
	"github.com/geodro/lerd/internal/linker"
	"github.com/geodro/lerd/internal/webserver"
)

// An instance change on a paused site keeps it and its worktrees on the paused
// page, which now lists the instances, instead of serving the app again.
func TestApplyInstanceChange_keepsAPausedSitePaused(t *testing.T) {
	var steps []string
	prevChange, prevSite, prevWts, prevWt, prevHosts, prevReload := instanceDomainChangeFn, applyPausedSiteFn, unmovedWorktreesFn, unmovedPausedWorktreeFn, instanceHostsFn, instanceReloadFn
	t.Cleanup(func() {
		instanceDomainChangeFn, applyPausedSiteFn, unmovedWorktreesFn, unmovedPausedWorktreeFn, instanceHostsFn, instanceReloadFn = prevChange, prevSite, prevWts, prevWt, prevHosts, prevReload
	})
	instanceDomainChangeFn = func(*config.Site, string) ([]error, error) { steps = append(steps, "live"); return nil, nil }
	applyPausedSiteFn = func(config.Site) error { steps = append(steps, "paused site"); return nil }
	unmovedWorktreesFn = func(string, string) ([]gitpkg.Worktree, error) {
		return []gitpkg.Worktree{{Branch: "feat", Domain: "feat.acme.test"}}, nil
	}
	unmovedPausedWorktreeFn = func(domain, _, _ string, _ bool) error { steps = append(steps, "paused "+domain); return nil }
	instanceHostsFn = func() error { steps = append(steps, "hosts"); return nil }
	instanceReloadFn = func() error { steps = append(steps, "reload"); return nil }

	site := config.Site{Name: "acme", Path: t.TempDir(), Domains: []string{"acme.test"}, Paused: true}
	if err := applyInstanceChange(&site); err != nil {
		t.Fatal(err)
	}
	if want := []string{"paused site", "paused feat.acme.test", "hosts", "reload"}; !slices.Equal(steps, want) {
		t.Errorf("steps = %v, want %v", steps, want)
	}
}

// lerd instance add makes the instance's database, serves it, and runs its
// default-on per_instance setup; it starts no worker, since a new instance's
// workers wait to be started. A failed setup warns and keeps the instance served.
func TestRunInstanceAdd_servesThenSetsUpBeforeWorkers(t *testing.T) {
	for _, c := range []struct {
		name     string
		setupErr error
	}{
		{"setup passes", nil},
		{"setup fails", errors.New("migrate failed")},
	} {
		t.Run(c.name, func(t *testing.T) {
			site := isolateInstanceSite(t)
			t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
			def := filepath.Join(config.StoreFrameworksDir(), "acme.yaml")
			body, _ := os.ReadFile(def)
			if err := os.WriteFile(def, append(body, "workers:\n  queue:\n    command: php artisan queue:work\n"...), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(site.Path, ".lerd.yaml"), []byte("framework: acme\nworkers: [queue]\ninstances:\n  eu:\n    workers: [queue]\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			t.Chdir(site.Path)
			var steps []string
			prevRun, prevDB, prevSetup, prevApply, prevWorker := ensureServiceRunning, createDatabase, instanceSetupFn, applyInstanceChangeFn, startInstanceWorkerFn
			t.Cleanup(func() {
				ensureServiceRunning, createDatabase, instanceSetupFn, applyInstanceChangeFn, startInstanceWorkerFn = prevRun, prevDB, prevSetup, prevApply, prevWorker
			})
			ensureServiceRunning = func(string) error { return nil }
			createDatabase = func(svc, name string) (bool, error) { steps = append(steps, "db "+svc+"/"+name); return true, nil }
			instanceSetupFn = func(_ *config.Site, name string) error { steps = append(steps, "setup "+name); return c.setupErr }
			applyInstanceChangeFn = func(*config.Site) error { steps = append(steps, "apply"); return nil }
			startInstanceWorkerFn = func(_, _, inst, _, worker string, _ config.FrameworkWorker, _ bool) error {
				steps = append(steps, "worker "+inst+" "+worker)
				return nil
			}

			resolved, err := resolveSiteForCwd()
			if err != nil {
				t.Fatal(err)
			}
			var log bytes.Buffer
			warnings, err := AddInstance(resolved, "ap", config.InstanceConfig{}, "", &log)
			if err != nil {
				t.Fatalf("err = %v, want the add to keep the instance and warn instead", err)
			}
			if want := []string{"db mysql/acme_ap", "apply", "setup ap"}; !slices.Equal(steps, want) {
				t.Errorf("steps = %v, want %v", steps, want)
			}
			var want []string
			if c.setupErr != nil {
				want = []string{"[WARN] setup failed: migrate failed"}
			}
			if !slices.Equal(warnings, want) || (c.setupErr != nil) != strings.Contains(log.String(), "rerun 'lerd setup'") {
				t.Errorf("warnings = %q, want %q, and a pointer at lerd setup only when setup fails:\n%s", warnings, want, log.String())
			}
			if proj, _ := os.ReadFile(filepath.Join(site.Path, ".lerd.yaml")); !strings.Contains(string(proj), "ap:") {
				t.Error("the instance is no longer in .lerd.yaml")
			}
		})
	}
}

// clone-main fills the new instance's database with a copy of the main's before
// its setup, so the setup migrates only what the copy lacks; an unknown choice
// is refused before the instance is declared.
func TestAddInstance_cloneMainCopiesTheMainsDatabase(t *testing.T) {
	site := isolateInstanceSite(t)
	t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
	t.Chdir(site.Path)
	var steps []string
	prevRun, prevDB, prevClone, prevSetup, prevApply := ensureServiceRunning, createDatabase, cloneDatabaseFn, instanceSetupFn, applyInstanceChangeFn
	t.Cleanup(func() {
		ensureServiceRunning, createDatabase, cloneDatabaseFn, instanceSetupFn, applyInstanceChangeFn = prevRun, prevDB, prevClone, prevSetup, prevApply
	})
	ensureServiceRunning = func(string) error { return nil }
	createDatabase = func(svc, name string) (bool, error) { steps = append(steps, "db "+svc+"/"+name); return true, nil }
	cloneDatabaseFn = func(svc, src, dst string) error { steps = append(steps, "clone "+svc+" "+src+">"+dst); return nil }
	instanceSetupFn = func(_ *config.Site, name string) error { steps = append(steps, "setup "+name); return nil }
	applyInstanceChangeFn = func(*config.Site) error { steps = append(steps, "apply"); return nil }

	resolved, err := resolveSiteForCwd()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := AddInstance(resolved, "zz", config.InstanceConfig{}, "copy-everything", io.Discard); err == nil || !strings.Contains(err.Error(), "copy-everything") {
		t.Errorf("err = %v, want the unknown choice named", err)
	}
	if proj, _ := os.ReadFile(filepath.Join(site.Path, ".lerd.yaml")); strings.Contains(string(proj), "zz:") {
		t.Error("a refused choice still declared the instance")
	}
	if _, err := AddInstance(resolved, "ap", config.InstanceConfig{}, "clone-main", io.Discard); err != nil {
		t.Fatal(err)
	}
	if want := []string{"db mysql/acme_ap", "clone mysql acme>acme_ap", "db mysql/acme_ap", "apply", "setup ap"}; !slices.Equal(steps, want) {
		t.Errorf("steps = %v, want %v", steps, want)
	}
}

// A copy never lands on a database that is already there, such as one kept from
// a removed instance, and one that fails leaves neither instance nor database.
func TestAddInstance_cloneMainLeavesNothingBehindWhenItCannotCopy(t *testing.T) {
	site := isolateInstanceSite(t)
	var exists bool
	var cloned, dropped []string
	prevRun, prevDB, prevClone, prevDrop, prevApply := ensureServiceRunning, createDatabase, cloneDatabaseFn, dropDatabaseFn, applyInstanceChangeFn
	t.Cleanup(func() {
		ensureServiceRunning, createDatabase, cloneDatabaseFn, dropDatabaseFn, applyInstanceChangeFn = prevRun, prevDB, prevClone, prevDrop, prevApply
	})
	ensureServiceRunning = func(string) error { return nil }
	createDatabase = func(string, string) (bool, error) { return !exists, nil }
	cloneDatabaseFn = func(_, _, dst string) error { cloned = append(cloned, dst); return errors.New("pipe broke") }
	dropDatabaseFn = func(_, name string) (bool, error) { dropped = append(dropped, name); return true, nil }
	applyInstanceChangeFn = func(*config.Site) error { return nil }

	for _, c := range []struct {
		name            string
		exists          bool
		inst            config.InstanceConfig
		want            string
		cloned, dropped []string
	}{
		{"ap", true, config.InstanceConfig{}, "acme_ap already exists", nil, nil},
		{"ap", false, config.InstanceConfig{}, "pipe broke", []string{"acme_ap"}, []string{"acme_ap"}},
		{"Bad_Name", false, config.InstanceConfig{}, "Bad_Name", nil, nil},
		{"eu", false, config.InstanceConfig{}, "eu", nil, nil},
	} {
		exists, cloned, dropped = c.exists, nil, nil
		_, err := AddInstance(&site, c.name, c.inst, "clone-main", io.Discard)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: err = %v, want %q", c.name, err, c.want)
		}
		if !slices.Equal(cloned, c.cloned) || !slices.Equal(dropped, c.dropped) {
			t.Errorf("%s: cloned %v, dropped %v; want %v, %v", c.name, cloned, dropped, c.cloned, c.dropped)
		}
		if proj, _ := os.ReadFile(filepath.Join(site.Path, ".lerd.yaml")); strings.Contains(string(proj), "ap:") {
			t.Errorf("%s: the instance was declared without its copy:\n%s", c.name, proj)
		}
	}
}

// A new instance runs the definition's default per_instance steps as itself and
// nothing else: not the seed, which is off by default, nor a checkout's step.
func TestRunInstanceSetup_runsTheNewInstancesDefaultSteps(t *testing.T) {
	site := isolateInstanceSite(t)
	def := filepath.Join(config.StoreFrameworksDir(), "acme.yaml")
	body, _ := os.ReadFile(def)
	steps := "setup:\n" +
		"  - {label: link, command: php artisan storage:link, default: true}\n" +
		"  - {label: migrate, command: php artisan migrate, default: true, per_instance: true}\n" +
		"  - {label: seed, command: php artisan db:seed, per_instance: true}\n"
	if err := os.WriteFile(def, append(body, steps...), 0o644); err != nil {
		t.Fatal(err)
	}
	var ran []string
	prev := setupExecFn
	t.Cleanup(func() { setupExecFn = prev })
	setupExecFn = func(_, command string, env ...string) error {
		ran = append(ran, strings.Join(append([]string{command}, env...), " "))
		return nil
	}
	if err := runInstanceSetup(&site, "eu"); err != nil {
		t.Fatal(err)
	}
	if want := []string{"php artisan migrate LERD_SITE=acme LERD_INSTANCE=eu"}; !slices.Equal(ran, want) {
		t.Errorf("ran %q, want %q", ran, want)
	}
}

// lerd setup runs a per_instance step on the main checkout and then once per
// instance with its LERD_INSTANCE; any other step runs once on the checkout.
func TestPlanSetupSteps_perInstanceRunsOnTheMainAndEachInstance(t *testing.T) {
	site := isolateInstanceSite(t)
	def := filepath.Join(config.StoreFrameworksDir(), "acme.yaml")
	body, _ := os.ReadFile(def)
	setup := "setup:\n  - {label: link, command: php artisan storage:link, default: true}\n  - {label: migrate, command: php artisan migrate, default: true, per_instance: true}\n"
	if err := os.WriteFile(def, append(body, setup...), 0o644); err != nil {
		t.Fatal(err)
	}
	var ran []string
	prev := setupExecFn
	t.Cleanup(func() { setupExecFn = prev })
	setupExecFn = func(dir, command string, env ...string) error {
		ran = append(ran, strings.Join(append([]string{command}, env...), " "))
		return nil
	}
	steps := planSetupSteps(site.Path, true)
	for _, label := range []string{"link", "migrate"} {
		i := slices.IndexFunc(steps, func(s setupStep) bool { return s.label == label })
		if i < 0 {
			t.Fatalf("lerd setup planned no %s step", label)
		}
		if err := steps[i].run(); err != nil {
			t.Fatal(err)
		}
	}
	want := []string{"php artisan storage:link", "php artisan migrate", "php artisan migrate LERD_SITE=acme LERD_INSTANCE=eu", "php artisan migrate LERD_SITE=acme LERD_INSTANCE=us"}
	if !slices.Equal(ran, want) {
		t.Errorf("ran %q, want %q", ran, want)
	}
}

// linkedSite registers the site lerd would link at dir and writes its vhosts.
func linkedSite(t *testing.T, dir string) config.Site {
	t.Helper()
	cfg, err := config.LoadGlobal()
	if err != nil {
		t.Fatal(err)
	}
	plan, err := linker.Resolve(dir, cfg, linker.CLIPolicy("", false, nil))
	if err != nil {
		t.Fatal(err)
	}
	if err := config.AddSite(plan.Site); err != nil {
		t.Fatal(err)
	}
	if err := webserver.ApplySite(plan.Site); err != nil {
		t.Fatal(err)
	}
	return plan.Site
}

// An instance declared while the watcher was not running leaves the registration
// as it was, yet lerd setup must still link to serve it.
func TestSettledRegistration_anUnservedInstanceIsNotSettled(t *testing.T) {
	site := linkedSite(t, isolateInstanceSite(t).Path)
	if _, settled := settledRegistration(site.Path); !settled {
		t.Fatal("a served site with its instances should be settled")
	}
	if err := os.Remove(filepath.Join(config.NginxConfD(), site.PrimaryDomain()+".instance-us.conf")); err != nil {
		t.Fatal(err)
	}
	if _, settled := settledRegistration(site.Path); settled {
		t.Error("an instance with no vhost reads as settled, so lerd setup would not serve it")
	}
	if err := webserver.ApplySite(site); err != nil {
		t.Fatal(err)
	}
	if _, settled := settledRegistration(site.Path); !settled {
		t.Error("serving the instance again should settle the site")
	}
}

// A site without instances is settled as before, whatever else its vhost says.
func TestSettledRegistration_otherVhostDriftStaysSettled(t *testing.T) {
	dir := isolateInstanceSite(t).Path
	if err := os.WriteFile(filepath.Join(dir, ".lerd.yaml"), []byte("framework: acme\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	site := linkedSite(t, dir)
	vhost := filepath.Join(config.NginxConfD(), site.PrimaryDomain()+".conf")
	body, err := os.ReadFile(vhost)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(vhost, append(body, "# edited by hand\n"...), 0o644); err != nil {
		t.Fatal(err)
	}
	if d, err := webserver.Drift(site); err != nil || !d.Drifted {
		t.Fatalf("the edited vhost should read as drifted: %+v %v", d, err)
	}
	if _, settled := settledRegistration(dir); !settled {
		t.Error("a drifted vhost on a site without instances made lerd setup link")
	}
}

// An instance on a worktree's name or address is refused, by its default domain
// or a declared one, before anything is declared; another name is not.
func TestWorktreeAddressFree(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	sitePath, _ := makeFakeWorktree(t, "feature")
	site := &config.Site{Name: "acme", Path: sitePath, Domains: []string{"acme.test"}}
	if _, err := AddInstance(site, "feature", config.InstanceConfig{}, "", io.Discard); err == nil || !strings.Contains(err.Error(), "worktree feature already answers on feature.acme.test") {
		t.Errorf("err = %v, want the worktree and its address named", err)
	}
	if err := worktreeAddressFree(site, "eu", config.InstanceConfig{Domains: []string{"feature.acme"}}); err == nil {
		t.Error("a declared domain the worktree answers on was accepted")
	}
	if err := worktreeAddressFree(site, "eu", config.InstanceConfig{}); err != nil {
		t.Errorf("a free name was refused: %v", err)
	}
	// Its database and public address are named for it, whatever its domain.
	if err := worktreeAddressFree(site, "feature", config.InstanceConfig{Domains: []string{"elsewhere"}}); err == nil {
		t.Error("the worktree's name on another domain was accepted")
	}
}

// A framework that declares no database, such as CodeIgniter 3 with its own in
// a PHP file, may give every instance the main's, so the add has to say so.
func TestAddInstance_warnsWhenLerdCannotGiveItADatabase(t *testing.T) {
	for _, c := range []struct {
		name, env string
		warns     bool
	}{
		{"declares no database", "env:\n  format: none\n", true},
		{"declares one it is not using yet", "env:\n  file: .env\n  services:\n    mysql:\n      detect:\n        - key: DB_CONNECTION\n          value_prefix: mysql\n", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			site, _ := sqliteParent(t, "")
			site.Framework, site.Domains = "plain", []string{"shop.test"}
			writeFixture(t, filepath.Join(config.StoreFrameworksDir(), "plain.yaml"), "name: plain\nlabel: Plain\npublic_dir: .\n"+c.env)
			writeFixture(t, filepath.Join(site.Path, ".lerd.yaml"), "framework: plain\n")
			if err := config.AddSite(*site); err != nil {
				t.Fatal(err)
			}
			prevSetup, prevApply := instanceSetupFn, applyInstanceChangeFn
			t.Cleanup(func() { instanceSetupFn, applyInstanceChangeFn = prevSetup, prevApply })
			instanceSetupFn = func(*config.Site, string) error { return nil }
			applyInstanceChangeFn = func(*config.Site) error { return nil }

			warnings, err := AddInstance(site, "eu", config.InstanceConfig{}, "", io.Discard)
			if err != nil {
				t.Fatal(err)
			}
			if got := strings.Contains(strings.Join(warnings, "\n"), "main's database"); got != c.warns {
				t.Errorf("warnings = %q, want one about the main's database: %v", warnings, c.warns)
			}
		})
	}
}
