package cli

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/geodro/lerd/internal/config"
)

// sqliteParent writes a parent project on SQLite with the given env and returns
// it as a site next to an empty worktree checkout.
func sqliteParent(t *testing.T, env string) (*config.Site, string) {
	t.Helper()
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	parent := t.TempDir()
	if err := os.WriteFile(filepath.Join(parent, ".env"), []byte(env), 0o644); err != nil {
		t.Fatal(err)
	}
	return &config.Site{Name: "shop", Path: parent}, t.TempDir()
}

func writeFixture(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestSeedWorktreeSQLite_copiesTheParentDatabaseAndItsLog(t *testing.T) {
	site, wt := sqliteParent(t, "DB_CONNECTION=sqlite\nDB_DATABASE=database/database.sqlite\n")
	writeFixture(t, filepath.Join(site.Path, "database", "database.sqlite"), "main data")
	writeFixture(t, filepath.Join(site.Path, "database", "database.sqlite-wal"), "main wal")

	seeded, err := SeedWorktreeSQLite(site, wt)
	if err != nil || !seeded {
		t.Fatalf("SeedWorktreeSQLite = %v, %v; want true, nil", seeded, err)
	}
	for file, want := range map[string]string{"database.sqlite": "main data", "database.sqlite-wal": "main wal"} {
		got, err := os.ReadFile(filepath.Join(wt, "database", file))
		if err != nil || string(got) != want {
			t.Errorf("worktree %s = %q, %v; want %q", file, got, err, want)
		}
	}
}

// A worktree that already has its database keeps it: that data is the branch's.
func TestSeedWorktreeSQLite_neverOverwritesTheWorktreeFile(t *testing.T) {
	site, wt := sqliteParent(t, "DB_CONNECTION=sqlite\n")
	writeFixture(t, filepath.Join(site.Path, "database", "database.sqlite"), "main data")
	writeFixture(t, filepath.Join(wt, "database", "database.sqlite"), "branch data")

	if seeded, err := SeedWorktreeSQLite(site, wt); err != nil || seeded {
		t.Fatalf("SeedWorktreeSQLite = %v, %v; want false, nil", seeded, err)
	}
	if got, _ := os.ReadFile(filepath.Join(wt, "database", "database.sqlite")); string(got) != "branch data" {
		t.Errorf("worktree database = %q, want the branch's own", got)
	}
}

func TestSeedWorktreeSQLite_ignoresAServerDatabase(t *testing.T) {
	site, wt := sqliteParent(t, "DB_CONNECTION=mysql\nDB_DATABASE=shop\n")

	if seeded, err := SeedWorktreeSQLite(site, wt); err != nil || seeded {
		t.Fatalf("SeedWorktreeSQLite = %v, %v; want false, nil", seeded, err)
	}
}

// instancesOnSQLite declares instances on a parent whose framework names a
// SQLite file of its own.
func instancesOnSQLite(t *testing.T, instances string) (*config.Site, string) {
	t.Helper()
	site, wt := sqliteParent(t, "DB_CONNECTION=sqlite\nDB_DATABASE=database/database.sqlite\n")
	site.Framework, site.Domains = "acme", []string{"shop.test"}
	writeFixture(t, filepath.Join(config.StoreFrameworksDir(), "acme.yaml"), "name: acme\nlabel: Acme\npublic_dir: public\nenv:\n  file: .env\n  sqlite:\n    detect:\n      - key: DB_CONNECTION\n        value_prefix: sqlite\n    vars:\n      - DB_CONNECTION=sqlite\n      - DB_DATABASE=database/database.sqlite\n")
	writeFixture(t, filepath.Join(site.Path, ".lerd.yaml"), "framework: acme\ninstances:\n"+instances)
	if err := config.AddSite(*site); err != nil {
		t.Fatal(err)
	}
	return site, wt
}

// An instance on SQLite gets its file made, whatever its setup then runs, and
// keeps one that is there.
func TestCreateInstanceDatabases_makesASQLiteFilePerInstance(t *testing.T) {
	site, _ := instancesOnSQLite(t, "  eu: {}\n  us: {}\n")
	writeFixture(t, filepath.Join(site.Path, "database", "database_us.sqlite"), "us data")
	if errs := createInstanceDatabases(site.Path); len(errs) > 0 {
		t.Fatal(errs)
	}
	for file, want := range map[string]string{"database_eu.sqlite": "", "database_us.sqlite": "us data"} {
		if got, err := os.ReadFile(filepath.Join(site.Path, "database", file)); err != nil || string(got) != want {
			t.Errorf("%s = %q, %v; want %q", file, got, err, want)
		}
	}
	if err := os.Remove(filepath.Join(site.Path, "database", "database_eu.sqlite")); err != nil {
		t.Fatal(err)
	}
	instanceAdded(site, "eu")
	if _, err := os.Stat(filepath.Join(site.Path, "database", "database_eu.sqlite")); err != nil {
		t.Errorf("an added instance has no file: %v", err)
	}
}

// A worktree serves the instances too, so it gets a copy of each one's file,
// one added after the worktree as well.
func TestSeedWorktreeSQLite_copiesEachInstancesFile(t *testing.T) {
	site, wt := instancesOnSQLite(t, "  eu: {}\n")
	writeFixture(t, filepath.Join(site.Path, "database", "database.sqlite"), "main data")
	writeFixture(t, filepath.Join(site.Path, "database", "database_eu.sqlite"), "eu data")
	writeFixture(t, filepath.Join(wt, "database", "database.sqlite"), "branch data")
	if seeded, err := SeedWorktreeSQLite(site, wt); err != nil || !seeded {
		t.Fatalf("SeedWorktreeSQLite = %v, %v; want true, nil", seeded, err)
	}
	for file, want := range map[string]string{"database.sqlite": "branch data", "database_eu.sqlite": "eu data"} {
		if got, err := os.ReadFile(filepath.Join(wt, "database", file)); err != nil || string(got) != want {
			t.Errorf("worktree %s = %q, %v; want %q", file, got, err, want)
		}
	}
}

// A file the app keeps under its docroot is copied from there.
func TestSeedWorktreeSQLite_copiesAnInstancesFileUnderTheDocroot(t *testing.T) {
	site, wt := instancesOnSQLite(t, "  eu: {}\n")
	writeFixture(t, filepath.Join(site.Path, "public", "database", "database_eu.sqlite"), "eu data")
	if _, err := SeedWorktreeSQLite(site, wt); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(filepath.Join(wt, "public", "database", "database_eu.sqlite")); err != nil || string(got) != "eu data" {
		t.Errorf("worktree file = %q, %v; want the instance's data", got, err)
	}
}

// An absolute path inside the project is lerd's to fill, one outside is not.
func TestCreateInstanceSQLiteFiles_absolutePaths(t *testing.T) {
	site, _ := instancesOnSQLite(t, "  eu: {}\n")
	outside := filepath.Join(t.TempDir(), "data", "us.sqlite")
	inside := filepath.Join(site.Path, "database", "eu.sqlite")
	writeFixture(t, filepath.Join(site.Path, ".lerd.yaml"), "framework: acme\ninstances:\n  eu:\n    env_overrides:\n      DB_DATABASE: "+inside+"\n  us:\n    env_overrides:\n      DB_DATABASE: "+outside+"\n")
	if errs := createInstanceSQLiteFiles(site, site.Path); len(errs) > 0 {
		t.Fatal(errs)
	}
	if _, err := os.Stat(inside); err != nil {
		t.Errorf("file inside the project not made: %v", err)
	}
	if _, err := os.Stat(outside); err == nil {
		t.Error("made a file outside the project")
	}
}

// An instance added after a worktree fills the worktree's empty file once it is
// set up, leaves one with data, and never brings in the main's.
func TestSeedInstanceSQLite_fillsOnlyTheInstancesEmptyFile(t *testing.T) {
	site, wt := instancesOnSQLite(t, "  eu: {}\n  us: {}\n")
	db := func(dir, name string) string { return filepath.Join(dir, "database", name) }
	writeFixture(t, db(site.Path, "database.sqlite"), "main data")
	writeFixture(t, db(site.Path, "database_eu.sqlite"), "eu data")
	writeFixture(t, db(site.Path, "database_us.sqlite"), "us data")
	writeFixture(t, db(wt, "database_eu.sqlite"), "")
	writeFixture(t, db(wt, "database_us.sqlite"), "branch data")
	if _, err := seedInstanceSQLite(site, wt); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{"database_eu.sqlite": "eu data", "database_us.sqlite": "branch data"} {
		if got, _ := os.ReadFile(db(wt, name)); string(got) != want {
			t.Errorf("worktree %s = %q, want %q", name, got, want)
		}
	}
	if _, err := os.Stat(db(wt, "database.sqlite")); err == nil {
		t.Error("the main's file was copied too")
	}
}

// An instance that arrives by a pull has empty files until setup makes its
// tables, and a worktree that was already there gets them then, even when a
// later step fails.
func TestSetup_fillsTheWorktreesInstanceFiles(t *testing.T) {
	site, _ := instancesOnSQLite(t, "  eu: {}\n")
	fw := filepath.Join(config.StoreFrameworksDir(), "acme.yaml")
	body, err := os.ReadFile(fw)
	if err != nil {
		t.Fatal(err)
	}
	writeFixture(t, fw, string(body)+"setup:\n  - label: Migrate\n    command: migrate\n  - label: Seed\n    command: seed\n")
	wt := filepath.Join(t.TempDir(), "feat")
	for _, args := range [][]string{{"init", "-q"}, {"-c", "user.name=t", "-c", "user.email=t@example.test", "commit", "-q", "--allow-empty", "-m", "init"}, {"worktree", "add", "-q", "-b", "feat", wt}} {
		cmd := exec.Command("git", args...)
		cmd.Dir = site.Path
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v (%s)", args, err, out)
		}
	}
	instanceAdded(site, "eu")
	file := filepath.Join(wt, "database", "database_eu.sqlite")
	if info, err := os.Stat(file); err != nil || info.Size() != 0 {
		t.Fatalf("worktree file before setup: %v, %v; want it empty", info, err)
	}
	prev := setupExecFn
	t.Cleanup(func() { setupExecFn = prev })
	setupExecFn = func(dir, command string, _ ...string) error {
		if command == "seed" {
			return errors.New("already seeded")
		}
		return os.WriteFile(filepath.Join(dir, "database", "database_eu.sqlite"), []byte("tables"), 0o644)
	}
	if err := runNamedSetupSteps(site.Path, []string{"Migrate", "Seed"}, true); err == nil {
		t.Fatal("setup passed, want the seeder's failure")
	}
	if got, _ := os.ReadFile(file); string(got) != "tables" {
		t.Errorf("worktree file after setup = %q, want the instance's tables", got)
	}
}

// A relative path that leaves the project is the user's own file, as an
// absolute one outside is: neither made nor copied into a worktree.
func TestInstanceSQLiteFiles_leaveARelativePathOutsideAlone(t *testing.T) {
	site, wt := instancesOnSQLite(t, "  eu:\n    env_overrides:\n      DB_DATABASE: ../shared/eu.sqlite\n")
	outside := filepath.Join(filepath.Dir(site.Path), "shared", "eu.sqlite")
	if errs := createInstanceSQLiteFiles(site, site.Path); len(errs) > 0 {
		t.Fatal(errs)
	}
	if _, err := os.Stat(outside); err == nil {
		t.Error("made a file outside the project")
	}
	writeFixture(t, outside, "shared data")
	if seeded, err := seedInstanceSQLite(site, wt); err != nil || seeded {
		t.Errorf("seedInstanceSQLite = %v, %v; want false, nil", seeded, err)
	}
}

// The CLI and the watcher can both find the file missing and then make it, so
// the later one must not empty what the app has written meanwhile.
func TestMakeEmptyFile_keepsAFileMadeMeanwhile(t *testing.T) {
	file := filepath.Join(t.TempDir(), "database", "eu.sqlite")
	if made, err := makeEmptyFile(file); err != nil || !made {
		t.Fatalf("makeEmptyFile = %v, %v; want true, nil", made, err)
	}
	writeFixture(t, file, "eu data")
	if made, err := makeEmptyFile(file); err != nil || made {
		t.Errorf("makeEmptyFile on a file with data = %v, %v; want false, nil", made, err)
	}
	if got, _ := os.ReadFile(file); string(got) != "eu data" {
		t.Errorf("file = %q, want its data kept", got)
	}
}
