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
// with its own, and takes the copies out of the worktrees' records, leaving
// the other instances' copies and other sites alone.
func TestRemovedInstanceDBs_dropsEveryWorktreeCopy(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	for _, e := range []config.WorktreeDBEntry{
		{Site: "acme", Branch: "feat", Service: "mysql", DBName: "acme_feat", InstanceDBs: []string{"acme_eu_feat", "acme_us_feat"}},
		{Site: "acme", Branch: "fix", Service: "mysql", DBName: "acme_fix", InstanceDBs: []string{"acme_eu_fix"}},
		{Site: "other", Branch: "feat", Service: "mysql", DBName: "other_feat", InstanceDBs: []string{"acme_eu_feat"}},
	} {
		if err := config.AddWorktreeDB(e); err != nil {
			t.Fatal(err)
		}
	}
	var dropped []string
	prev := dropDatabaseFn
	dropDatabaseFn = func(_, name string) (bool, error) { dropped = append(dropped, name); return true, nil }
	t.Cleanup(func() { dropDatabaseFn = prev })

	dbs := removedInstanceDBs("acme", "acme_eu")
	if want := []string{"acme_eu", "acme_eu_feat", "acme_eu_fix"}; !slices.Equal(dbs, want) {
		t.Fatalf("databases = %v, want %v", dbs, want)
	}
	if err := dropInstanceDBs("acme", "mysql", dbs); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(dropped, dbs) {
		t.Errorf("dropped %v, want %v", dropped, dbs)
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
