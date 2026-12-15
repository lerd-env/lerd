package cli

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/geodro/lerd/internal/config"
)

// Removing an instance drops each copy a worktree made of its database along
// with its own, each on the service its worktree's entry records, and takes the
// copies out of the worktrees' records, leaving other copies and sites alone.
func TestRemovedInstanceDBs_dropsEveryWorktreeCopy(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	for _, e := range []config.WorktreeDBEntry{
		{Site: "acme", Branch: "feat", Service: "mysql", DBName: "acme_feat", InstanceDBs: []string{"acme_eu_feat", "acme_us_feat"}},
		{Site: "acme", Branch: "fix", Service: "postgres", DBName: "acme_fix", InstanceDBs: []string{"acme_eu_fix"}},
		{Site: "other", Branch: "feat", Service: "mysql", DBName: "other_feat", InstanceDBs: []string{"acme_eu_feat"}},
	} {
		if err := config.AddWorktreeDB(e); err != nil {
			t.Fatal(err)
		}
	}
	var dropped []string
	prev := dropDatabaseFn
	dropDatabaseFn = func(service, name string) (bool, error) {
		dropped = append(dropped, service+"/"+name)
		return true, nil
	}
	t.Cleanup(func() { dropDatabaseFn = prev })

	dbs := removedInstanceDBs("acme", "eu", "mysql", "acme_eu")
	msg, _ := instanceDBPromptPlan(false, "eu", dbs)
	if want := `databases "acme_eu", "acme_eu_feat" in "mysql" and "acme_eu_fix" in "postgres"`; !strings.Contains(msg, want) {
		t.Errorf("message %q, want it to name each copy's service: %s", msg, want)
	}
	if err := dropInstanceDBs("acme", dbs); err != nil {
		t.Fatal(err)
	}
	if want := []string{"mysql/acme_eu", "mysql/acme_eu_feat", "postgres/acme_eu_fix"}; !slices.Equal(dropped, want) {
		t.Errorf("dropped %v, want %v", dropped, want)
	}
	for branch, want := range map[string][]string{"feat": {"acme_us_feat"}, "fix": nil} {
		e, _, _ := config.FindWorktreeDB("acme", branch)
		if !slices.Equal(e.InstanceDBs, want) {
			t.Errorf("acme %s copies = %v, want %v", branch, e.InstanceDBs, want)
		}
	}
	if e, _, _ := config.FindWorktreeDB("other", "feat"); !slices.Equal(e.InstanceDBs, []string{"acme_eu_feat"}) {
		t.Errorf("another site's record changed: %v", e.InstanceDBs)
	}
}

// A copy on a service that declares no way to drop a database is reported and
// stays recorded, as dropWorktreeDB refuses it, while the others still drop.
func TestDropInstanceDBs_refusesAServiceWithNoDropAction(t *testing.T) {
	cfg := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", cfg)
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	dir := filepath.Join(cfg, "lerd", "services")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "myengine.yaml"), []byte("name: myengine\nimage: example/engine:1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := config.AddWorktreeDB(config.WorktreeDBEntry{Site: "acme", Branch: "fix", Service: "myengine", DBName: "acme_fix", InstanceDBs: []string{"acme_eu_fix"}}); err != nil {
		t.Fatal(err)
	}
	var dropped []string
	prev := dropDatabaseFn
	dropDatabaseFn = func(service, name string) (bool, error) {
		dropped = append(dropped, service+"/"+name)
		return true, nil
	}
	t.Cleanup(func() { dropDatabaseFn = prev })

	err := dropInstanceDBs("acme", removedInstanceDBs("acme", "eu", "mysql", "acme_eu"))
	if err == nil || !strings.Contains(err.Error(), `myengine declares no way to drop a database, so "acme_eu_fix" is still there`) {
		t.Errorf("err = %v, want the copy on myengine refused", err)
	}
	if want := []string{"mysql/acme_eu"}; !slices.Equal(dropped, want) {
		t.Errorf("dropped %v, want %v", dropped, want)
	}
	if e, _, _ := config.FindWorktreeDB("acme", "fix"); !slices.Equal(e.InstanceDBs, []string{"acme_eu_fix"}) {
		t.Errorf("a copy still there was forgotten: %v", e.InstanceDBs)
	}
}

// Isolating a worktree's database copies each instance's too, under the
// branch, and the worktree's instance values then name the copy.
func TestIsolateInstanceDBs_copiesEachInstancesDatabase(t *testing.T) {
	site := isolateInstanceSite(t)
	var created []string
	prev := createDatabaseFn
	createDatabaseFn = func(_, name string) (bool, error) { created = append(created, name); return true, nil }
	t.Cleanup(func() { createDatabaseFn = prev })

	made, err := isolateInstanceDBs(&site, "feat", "empty", "mysql")
	if want := []string{"acme_eu_feat", "shop_us_feat"}; err != nil || !slices.Equal(made, want) || !slices.Equal(created, want) {
		t.Fatalf("made %v, created %v, %v; want %v", made, created, err, want)
	}
	us, err := site.Instance("us")
	if err != nil {
		t.Fatal(err)
	}
	wt := t.TempDir()
	if got := site.WorktreeInstanceValues(us, "feat", wt)["DB_DATABASE"]; got != "shop_us" {
		t.Errorf("before the worktree records its databases, us in feat uses %q, want shop_us", got)
	}
	if err := config.AddWorktreeDB(config.WorktreeDBEntry{Site: "acme", Branch: "feat", Service: "mysql", DBName: "acme_feat", InstanceDBs: made}); err != nil {
		t.Fatal(err)
	}
	values := site.WorktreeInstanceValues(us, "feat", wt)
	if values["DB_DATABASE"] != "shop_us_feat" || values["APP_URL"] != "http://feat.us.acme.test" {
		t.Errorf("us in feat = %v, want its copy shop_us_feat at http://feat.us.acme.test", values)
	}
}

// A failed isolation drops only the copies it created, never a database of
// that name that was already on the service.
func TestIsolateInstanceDBs_rollsBackOnlyWhatItCreated(t *testing.T) {
	site := isolateInstanceSite(t)
	prev, prevDrop := createDatabaseFn, dropDatabaseFn
	createDatabaseFn = func(_, name string) (bool, error) {
		if name == "shop_us_feat" {
			return false, errors.New("no space")
		}
		return false, nil
	}
	var dropped []string
	dropDatabaseFn = func(_, name string) (bool, error) { dropped = append(dropped, name); return true, nil }
	t.Cleanup(func() { createDatabaseFn, dropDatabaseFn = prev, prevDrop })

	if _, err := isolateInstanceDBs(&site, "feat", "empty", "mysql"); err == nil {
		t.Fatal("want the failed copy reported")
	}
	if len(dropped) != 0 {
		t.Errorf("dropped %v, want acme_eu_feat kept since it was already there", dropped)
	}
}

// isolateInstanceSite registers acme, on MySQL, with the instances eu and us,
// us on its own database shop_us.
func isolateInstanceSite(t *testing.T) config.Site {
	t.Helper()
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
	def := "name: acme\nlabel: Acme\ndetect:\n  - file: acme.lock\nenv:\n  file: .env\n  services:\n    mysql:\n      detect:\n        - key: DB_CONNECTION\n          value_prefix: mysql\n      vars: [DB_HOST=lerd-mysql, \"DB_DATABASE={{site}}\"]\n"
	dir := filepath.Join(t.TempDir(), "acme")
	for path, body := range map[string]string{
		filepath.Join(config.StoreFrameworksDir(), "acme.yaml"): def,
		filepath.Join(dir, "acme.lock"):                         "",
		filepath.Join(dir, ".env"):                              "DB_CONNECTION=mysql\nDB_HOST=lerd-mysql\nDB_DATABASE=acme\n",
		filepath.Join(dir, ".lerd.yaml"):                        "framework: acme\ninstances:\n  eu: {}\n  us:\n    db: {database: shop_us}\n",
	} {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	site := config.Site{Name: "acme", Path: dir, Domains: []string{"acme.test"}, Framework: "acme"}
	if err := config.AddSite(site); err != nil {
		t.Fatal(err)
	}
	return site
}

// A worktree's copy of instance eu on branch feat, acme_eu_feat, is instance
// eu-feat's own database, so lerd refuses whichever comes second: isolating
// feat beside eu-feat, or eu-feat beside feat's copy.
func TestInstanceDatabases_refuseAWorktreeCopysName(t *testing.T) {
	site := isolateInstanceSite(t)
	withEUFeat := "framework: acme\ninstances:\n  eu: {}\n  eu-feat: {}\n  us:\n    db: {database: shop_us}\n"
	if err := os.WriteFile(filepath.Join(site.Path, ".lerd.yaml"), []byte(withEUFeat), 0o644); err != nil {
		t.Fatal(err)
	}
	err := site.WorktreeDatabaseFree("feat", "mysql", "acme_feat")
	if err == nil || !strings.Contains(err.Error(), "instance eu-feat's database") || !strings.Contains(err.Error(), "worktree feat's copy of instance eu's database") {
		t.Fatalf("isolating feat beside eu-feat: %v, want both owners of acme_eu_feat named", err)
	}
	if err := site.WorktreeDatabaseFree("fix", "mysql", "acme_fix"); err != nil {
		t.Fatalf("isolating fix: %v, want it free", err)
	}

	if err := os.WriteFile(filepath.Join(site.Path, ".lerd.yaml"), []byte("framework: acme\ninstances:\n  eu: {}\n  us:\n    db: {database: shop_us}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := config.AddWorktreeDB(config.WorktreeDBEntry{Site: "acme", Branch: "feat", Service: "mysql", DBName: "acme_feat", InstanceDBs: []string{"acme_eu_feat", "shop_us_feat"}}); err != nil {
		t.Fatal(err)
	}
	if err := site.AddInstance("eu-feat", config.InstanceConfig{}); err == nil || !strings.Contains(err.Error(), "worktree feat's copy of instance eu's database") {
		t.Errorf("adding eu-feat beside feat's copy: %v, want it refused", err)
	}
	if err := os.WriteFile(filepath.Join(site.Path, ".lerd.yaml"), []byte(withEUFeat), 0o644); err != nil {
		t.Fatal(err)
	}
	if insts, err := site.Instances(); err == nil {
		t.Errorf("a pull adding eu-feat resolved %v, want it refused", config.InstanceNames(insts))
	}
}

// A name is taken only on the service that holds it: worktree feat kept
// acme_feat on PostgreSQL before the app moved to MySQL, so instance feat's
// acme_feat on MySQL is free, added by lerd instance add or by an edit.
func TestInstanceDatabases_takeANameOnlyOnItsService(t *testing.T) {
	site := isolateInstanceSite(t)
	if err := config.AddWorktreeDB(config.WorktreeDBEntry{Site: "acme", Branch: "feat", Service: "postgres", DBName: "acme_feat"}); err != nil {
		t.Fatal(err)
	}
	if err := site.AddInstance("feat", config.InstanceConfig{}); err != nil {
		t.Fatalf("adding feat beside postgres's acme_feat: %v, want it free", err)
	}
	if err := os.WriteFile(filepath.Join(site.Path, ".lerd.yaml"), []byte("framework: acme\ninstances:\n  eu: {}\n  feat: {}\n  us:\n    db: {database: shop_usa}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := site.Instances(); err != nil {
		t.Errorf("an edit declaring feat: %v, want it resolved", err)
	}
	if err := site.WorktreeDatabaseFree("fix", "postgres", "acme_feat"); err == nil {
		t.Error("a second acme_feat on postgres was free, want it refused")
	}
}

// A worktree that took its own databases before instance us got its copy gets
// it on the next pass, once, while a plugin's worktree database is the plugin's.
func TestEnsureWorktreeInstanceDBs_fillsAMissingCopyOnce(t *testing.T) {
	site := isolateInstanceSite(t)
	var made []string
	stubInstanceDBFill(t, func(string) bool { return true }, func(svc, name string) (bool, error) { made = append(made, svc+"/"+name); return true, nil })
	for _, e := range []config.WorktreeDBEntry{
		{Site: "acme", Branch: "feat", Service: "mysql", DBName: "acme_feat", InstanceDBs: []string{"acme_eu_feat"}},
		{Site: "acme", Branch: "fix", Service: "mysql", DBName: "acme_fix", Provider: "neon"},
	} {
		if err := config.AddWorktreeDB(e); err != nil {
			t.Fatal(err)
		}
	}
	ensureWorktreeInstanceDBs(&site)
	ensureWorktreeInstanceDBs(&site)
	if want := []string{"mysql/shop_us_feat"}; !slices.Equal(made, want) {
		t.Errorf("created %v, want feat's missing copy of us alone, once", made)
	}
	if e, _, _ := config.FindWorktreeDB("acme", "feat"); !slices.Contains(e.InstanceDBs, "shop_us_feat") {
		t.Errorf("feat records %v, want shop_us_feat among them", e.InstanceDBs)
	}
}

// A worktree's copies live on its entry's service, where remove drops them, so
// one isolated on MySQL gets no copy once the checkout moved to PostgreSQL.
func TestEnsureWorktreeInstanceDBs_makesNoCopyOnAnotherService(t *testing.T) {
	site := isolateInstanceSite(t)
	if err := config.AddWorktreeDB(config.WorktreeDBEntry{Site: "acme", Branch: "feat", Service: "postgres", DBName: "acme_feat"}); err != nil {
		t.Fatal(err)
	}
	var made []string
	stubInstanceDBFill(t, func(string) bool { return true }, func(svc, name string) (bool, error) { made = append(made, svc+"/"+name); return true, nil })
	ensureWorktreeInstanceDBs(&site)
	if e, _, _ := config.FindWorktreeDB("acme", "feat"); len(made) > 0 || len(e.InstanceDBs) > 0 {
		t.Errorf("made %v, recorded %v, want no copy on mysql for a worktree on postgres", made, e.InstanceDBs)
	}
}

// stubInstanceDBFill stands in for the fill's view of the service and its create.
func stubInstanceDBFill(t *testing.T, up func(string) bool, create func(string, string) (bool, error)) {
	t.Helper()
	prevUp, prevRun, prevCreate := fillServiceUp, ensureServiceRunning, createDatabase
	t.Cleanup(func() { fillServiceUp, ensureServiceRunning, createDatabase = prevUp, prevRun, prevCreate })
	fillServiceUp, createDatabase = up, create
	ensureServiceRunning = func(string) error { return nil }
}

// A copy the fill could not make, because its service was stopped or the create
// failed, is not recorded, so a later pass makes it; the fill starts no service.
func TestEnsureWorktreeInstanceDBs_retriesACopyItCouldNotMake(t *testing.T) {
	site := isolateInstanceSite(t)
	if err := config.AddWorktreeDB(config.WorktreeDBEntry{Site: "acme", Branch: "feat", Service: "mysql", DBName: "acme_feat", InstanceDBs: []string{"acme_eu_feat"}}); err != nil {
		t.Fatal(err)
	}
	up, fail := false, false
	var made []string
	stubInstanceDBFill(t, func(string) bool { return up }, func(svc, name string) (bool, error) {
		if fail {
			return false, errors.New("connection refused")
		}
		made = append(made, name)
		return true, nil
	})
	recorded := func() bool {
		e, _, _ := config.FindWorktreeDB("acme", "feat")
		return slices.Contains(e.InstanceDBs, "shop_us_feat")
	}

	ensureWorktreeInstanceDBs(&site)
	if len(made) > 0 || recorded() {
		t.Fatalf("service stopped: made %v, recorded %v, want neither", made, recorded())
	}
	up, fail = true, true
	ensureWorktreeInstanceDBs(&site)
	if recorded() {
		t.Fatal("a failed create was recorded, so no later pass would retry it")
	}
	fail = false
	ensureWorktreeInstanceDBs(&site)
	if !slices.Equal(made, []string{"shop_us_feat"}) || !recorded() {
		t.Errorf("made %v, recorded %v; want shop_us_feat made and recorded on the retry", made, recorded())
	}
}

// A new instance starts in a worktree only the workers its list names, as on
// the main checkout, so one without a list starts none there either.
func TestStartInstanceWorktreeWorkers_onlyWhatTheListNames(t *testing.T) {
	s, wt := instanceWorktree(t)
	mgr := &exactListMgr{stopTrackingMgr{listResults: map[string][]string{}}}
	swapMgr(t, mgr)
	if err := os.WriteFile(filepath.Join(s.Path, ".lerd.yaml"), []byte("framework: testfw\ninstances:\n  de: {}\n  eu: {}\n  us:\n    workers: [horizon]\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, w := range []string{"queue", "horizon"} {
		unit, _ := instanceWorkerNames(s.Name, wt, "de", w)
		mgr.listResults[unit] = []string{unit}
	}
	var started []string
	prev := startInstanceWorkerFn
	startInstanceWorkerFn = func(_, _, inst, _, worker string, _ config.FrameworkWorker, _ bool) error {
		started = append(started, inst+" "+worker)
		return nil
	}
	t.Cleanup(func() { startInstanceWorkerFn = prev })
	fw, _ := config.GetFrameworkForDir("testfw", s.Path)
	for _, name := range []string{"eu", "us"} {
		startInstanceWorktreeWorkers(s, name, fw)
	}
	if want := []string{"us horizon"}; !slices.Equal(started, want) {
		t.Errorf("started %v, want %v", started, want)
	}
}
