package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// helper: create a .lerd.yaml with the given config in a temp dir.
func setupProjectConfig(t *testing.T, cfg *ProjectConfig) string {
	t.Helper()
	dir := t.TempDir()
	data, err := yaml.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".lerd.yaml"), data, 0644); err != nil {
		t.Fatal(err)
	}
	return dir
}

func loadConfig(t *testing.T, dir string) *ProjectConfig {
	t.Helper()
	cfg, err := LoadProjectConfig(dir)
	if err != nil {
		t.Fatal(err)
	}
	return cfg
}

// ── updateProjectConfig (no-op when file missing) ───────────────────────────

func TestUpdateProjectConfig_NoOpWhenMissing(t *testing.T) {
	dir := t.TempDir()
	called := false
	err := updateProjectConfig(dir, func(cfg *ProjectConfig) {
		called = true
	})
	if err != nil {
		t.Fatal(err)
	}
	if called {
		t.Error("callback should not be called when .lerd.yaml is missing")
	}
}

func TestUpdateProjectConfig_CallsWhenExists(t *testing.T) {
	dir := setupProjectConfig(t, &ProjectConfig{PHPVersion: "8.1"})
	called := false
	err := updateProjectConfig(dir, func(cfg *ProjectConfig) {
		called = true
		cfg.PHPVersion = "8.4"
	})
	if err != nil {
		t.Fatal(err)
	}
	if !called {
		t.Error("callback should be called")
	}
	cfg := loadConfig(t, dir)
	if cfg.PHPVersion != "8.4" {
		t.Errorf("PHPVersion = %q, want 8.4", cfg.PHPVersion)
	}
}

// ── SetProjectSecured ───────────────────────────────────────────────────────

func TestSetProjectSecured(t *testing.T) {
	dir := setupProjectConfig(t, &ProjectConfig{Secured: false})
	if err := SetProjectSecured(dir, true); err != nil {
		t.Fatal(err)
	}
	cfg := loadConfig(t, dir)
	if !cfg.Secured {
		t.Error("expected Secured=true")
	}
}

// ── SetProjectPHPVersion ────────────────────────────────────────────────────

func TestSetProjectPHPVersion(t *testing.T) {
	dir := setupProjectConfig(t, &ProjectConfig{PHPVersion: "8.1"})
	if err := SetProjectPHPVersion(dir, "8.4"); err != nil {
		t.Fatal(err)
	}
	cfg := loadConfig(t, dir)
	if cfg.PHPVersion != "8.4" {
		t.Errorf("PHPVersion = %q, want 8.4", cfg.PHPVersion)
	}
}

func TestSetProjectPHPVersion_PreservesOtherFields(t *testing.T) {
	dir := setupProjectConfig(t, &ProjectConfig{
		PHPVersion: "8.1",
		Framework:  "laravel",
		Domains:    []string{"myapp"},
		Secured:    true,
	})
	if err := SetProjectPHPVersion(dir, "8.4"); err != nil {
		t.Fatal(err)
	}
	cfg := loadConfig(t, dir)
	if cfg.PHPVersion != "8.4" {
		t.Errorf("PHPVersion = %q, want 8.4", cfg.PHPVersion)
	}
	if cfg.Framework != "laravel" {
		t.Errorf("Framework = %q, want laravel", cfg.Framework)
	}
	if len(cfg.Domains) != 1 || cfg.Domains[0] != "myapp" {
		t.Errorf("Domains = %v, want [myapp]", cfg.Domains)
	}
	if !cfg.Secured {
		t.Error("expected Secured=true")
	}
}

func TestSetProjectPHPVersion_NoOpWhenMissing(t *testing.T) {
	dir := t.TempDir()
	if err := SetProjectPHPVersion(dir, "8.4"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, ".lerd.yaml")); !os.IsNotExist(err) {
		t.Error(".lerd.yaml should not be created")
	}
}

// ── SetProjectDomains ───────────────────────────────────────────────────────

func TestSetProjectDomains(t *testing.T) {
	dir := setupProjectConfig(t, &ProjectConfig{Domains: []string{"old"}})
	if err := SetProjectDomains(dir, []string{"new1", "new2"}); err != nil {
		t.Fatal(err)
	}
	cfg := loadConfig(t, dir)
	if len(cfg.Domains) != 2 || cfg.Domains[0] != "new1" || cfg.Domains[1] != "new2" {
		t.Errorf("Domains = %v, want [new1 new2]", cfg.Domains)
	}
}

// ── SyncProjectDomains ──────────────────────────────────────────────────────

func TestSyncProjectDomains_MergesAndDeduplicates(t *testing.T) {
	dir := setupProjectConfig(t, &ProjectConfig{Domains: []string{"myapp", "conflict-domain"}})
	err := SyncProjectDomains(dir, []string{"myapp.test", "api.test"}, "test")
	if err != nil {
		t.Fatal(err)
	}
	cfg := loadConfig(t, dir)
	// myapp and api from fullDomains, conflict-domain preserved from existing
	want := []string{"myapp", "api", "conflict-domain"}
	if len(cfg.Domains) != len(want) {
		t.Fatalf("Domains = %v, want %v", cfg.Domains, want)
	}
	for i, d := range want {
		if cfg.Domains[i] != d {
			t.Errorf("Domains[%d] = %q, want %q", i, cfg.Domains[i], d)
		}
	}
}

func TestSyncProjectDomains_CaseInsensitiveDedup(t *testing.T) {
	dir := setupProjectConfig(t, &ProjectConfig{Domains: []string{"MyApp"}})
	err := SyncProjectDomains(dir, []string{"myapp.test"}, "test")
	if err != nil {
		t.Fatal(err)
	}
	cfg := loadConfig(t, dir)
	// "myapp" from fullDomains wins, "MyApp" is deduplicated
	if len(cfg.Domains) != 1 || cfg.Domains[0] != "myapp" {
		t.Errorf("Domains = %v, want [myapp]", cfg.Domains)
	}
}

func TestReplaceProjectDomain_dropsRenamedDomain(t *testing.T) {
	// admin-starlane grouped into admin.starlane: the old standalone domain
	// must not survive in .lerd.yaml, while a genuine conflict-filtered extra is.
	dir := setupProjectConfig(t, &ProjectConfig{Domains: []string{"admin-starlane", "conflict-domain"}})
	if err := ReplaceProjectDomain(dir, []string{"admin.starlane.test"}, "admin-starlane.test", "test"); err != nil {
		t.Fatal(err)
	}
	cfg := loadConfig(t, dir)
	want := []string{"admin.starlane", "conflict-domain"}
	if len(cfg.Domains) != len(want) {
		t.Fatalf("Domains = %v, want %v", cfg.Domains, want)
	}
	for i, d := range want {
		if cfg.Domains[i] != d {
			t.Errorf("Domains[%d] = %q, want %q", i, cfg.Domains[i], d)
		}
	}
}

func TestReplaceProjectDomain_keepsStillCurrentDomain(t *testing.T) {
	// When oldDomain is still in the new set (no real rename), it is kept.
	dir := setupProjectConfig(t, &ProjectConfig{Domains: []string{"myapp"}})
	if err := ReplaceProjectDomain(dir, []string{"myapp.test", "api.test"}, "myapp.test", "test"); err != nil {
		t.Fatal(err)
	}
	cfg := loadConfig(t, dir)
	if len(cfg.Domains) != 2 || cfg.Domains[0] != "myapp" || cfg.Domains[1] != "api" {
		t.Errorf("Domains = %v, want [myapp api]", cfg.Domains)
	}
}

func TestSyncProjectDomains_NoOpWhenMissing(t *testing.T) {
	dir := t.TempDir()
	if err := SyncProjectDomains(dir, []string{"myapp.test"}, "test"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, ".lerd.yaml")); !os.IsNotExist(err) {
		t.Error(".lerd.yaml should not be created")
	}
}

// ── RemoveProjectDomain ─────────────────────────────────────────────────────

func TestRemoveProjectDomain(t *testing.T) {
	dir := setupProjectConfig(t, &ProjectConfig{Domains: []string{"myapp", "api", "admin"}})
	if err := RemoveProjectDomain(dir, "api", "test"); err != nil {
		t.Fatal(err)
	}
	cfg := loadConfig(t, dir)
	if len(cfg.Domains) != 2 || cfg.Domains[0] != "myapp" || cfg.Domains[1] != "admin" {
		t.Errorf("Domains = %v, want [myapp admin]", cfg.Domains)
	}
}

func TestRemoveProjectDomain_CaseInsensitive(t *testing.T) {
	dir := setupProjectConfig(t, &ProjectConfig{Domains: []string{"MyApp", "api"}})
	if err := RemoveProjectDomain(dir, "myapp", "test"); err != nil {
		t.Fatal(err)
	}
	cfg := loadConfig(t, dir)
	if len(cfg.Domains) != 1 || cfg.Domains[0] != "api" {
		t.Errorf("Domains = %v, want [api]", cfg.Domains)
	}
}

func TestRemoveProjectDomain_NotFound(t *testing.T) {
	dir := setupProjectConfig(t, &ProjectConfig{Domains: []string{"myapp"}})
	if err := RemoveProjectDomain(dir, "other", "test"); err != nil {
		t.Fatal(err)
	}
	cfg := loadConfig(t, dir)
	if len(cfg.Domains) != 1 || cfg.Domains[0] != "myapp" {
		t.Errorf("Domains = %v, want [myapp]", cfg.Domains)
	}
}

// ── SetProjectFrameworkVersion ──────────────────────────────────────────────

func TestSetProjectFrameworkVersion(t *testing.T) {
	dir := setupProjectConfig(t, &ProjectConfig{Framework: "laravel", FrameworkVersion: "11"})
	if err := SetProjectFrameworkVersion(dir, "12"); err != nil {
		t.Fatal(err)
	}
	cfg := loadConfig(t, dir)
	if cfg.FrameworkVersion != "12" {
		t.Errorf("FrameworkVersion = %q, want 12", cfg.FrameworkVersion)
	}
}

// ── SetProjectFrameworkDef ──────────────────────────────────────────────────

func TestSetProjectFrameworkDef(t *testing.T) {
	dir := setupProjectConfig(t, &ProjectConfig{Framework: "custom"})
	def := &Framework{Name: "custom", Label: "Custom Framework"}
	if err := SetProjectFrameworkDef(dir, def); err != nil {
		t.Fatal(err)
	}
	cfg := loadConfig(t, dir)
	if cfg.FrameworkDef == nil || cfg.FrameworkDef.Label != "Custom Framework" {
		t.Errorf("FrameworkDef = %v, want Label=Custom Framework", cfg.FrameworkDef)
	}
}

// ── SetProjectCustomWorker ──────────────────────────────────────────────────

func TestSetProjectCustomWorker_New(t *testing.T) {
	dir := setupProjectConfig(t, &ProjectConfig{})
	w := FrameworkWorker{Label: "My Worker", Command: "php worker.php"}
	if err := SetProjectCustomWorker(dir, "myworker", w); err != nil {
		t.Fatal(err)
	}
	cfg := loadConfig(t, dir)
	if cfg.CustomWorkers == nil {
		t.Fatal("CustomWorkers is nil")
	}
	got, exists := cfg.CustomWorkers["myworker"]
	if !exists {
		t.Fatal("myworker not found")
	}
	if got.Label != "My Worker" || got.Command != "php worker.php" {
		t.Errorf("got %+v", got)
	}
}

func TestSetProjectCustomWorker_Update(t *testing.T) {
	dir := setupProjectConfig(t, &ProjectConfig{
		CustomWorkers: map[string]FrameworkWorker{
			"myworker": {Label: "Old", Command: "old"},
		},
	})
	w := FrameworkWorker{Label: "New", Command: "new"}
	if err := SetProjectCustomWorker(dir, "myworker", w); err != nil {
		t.Fatal(err)
	}
	cfg := loadConfig(t, dir)
	if cfg.CustomWorkers["myworker"].Label != "New" {
		t.Errorf("expected updated label, got %q", cfg.CustomWorkers["myworker"].Label)
	}
}

// ── RemoveProjectCustomWorker ───────────────────────────────────────────────

func TestRemoveProjectCustomWorker(t *testing.T) {
	dir := setupProjectConfig(t, &ProjectConfig{
		CustomWorkers: map[string]FrameworkWorker{
			"a": {Label: "A"},
			"b": {Label: "B"},
		},
	})
	if err := RemoveProjectCustomWorker(dir, "a"); err != nil {
		t.Fatal(err)
	}
	cfg := loadConfig(t, dir)
	if _, exists := cfg.CustomWorkers["a"]; exists {
		t.Error("worker a should be removed")
	}
	if _, exists := cfg.CustomWorkers["b"]; !exists {
		t.Error("worker b should still exist")
	}
}

func TestRemoveProjectCustomWorker_LastCleansMap(t *testing.T) {
	dir := setupProjectConfig(t, &ProjectConfig{
		CustomWorkers: map[string]FrameworkWorker{
			"only": {Label: "Only"},
		},
	})
	if err := RemoveProjectCustomWorker(dir, "only"); err != nil {
		t.Fatal(err)
	}
	cfg := loadConfig(t, dir)
	if cfg.CustomWorkers != nil {
		t.Errorf("CustomWorkers should be nil, got %v", cfg.CustomWorkers)
	}
}

func TestRemoveProjectCustomWorker_NotFound(t *testing.T) {
	dir := setupProjectConfig(t, &ProjectConfig{
		CustomWorkers: map[string]FrameworkWorker{
			"a": {Label: "A"},
		},
	})
	err := RemoveProjectCustomWorker(dir, "missing")
	if err == nil {
		t.Fatal("expected error for missing worker")
	}
	if _, ok := err.(*WorkerNotFoundError); !ok {
		t.Errorf("expected WorkerNotFoundError, got %T", err)
	}
}

func TestRemoveProjectCustomWorker_NoOpWhenMissing(t *testing.T) {
	dir := t.TempDir()
	err := RemoveProjectCustomWorker(dir, "anything")
	if err != nil {
		t.Fatal(err)
	}
}

// ── ReplaceProjectDBService ─────────────────────────────────────────────────

func TestReplaceProjectDBService_ReplacesExisting(t *testing.T) {
	dir := setupProjectConfig(t, &ProjectConfig{
		Services: []ProjectService{
			{Name: "mysql"},
			{Name: "redis"},
		},
	})
	if err := ReplaceProjectDBService(dir, "postgres"); err != nil {
		t.Fatal(err)
	}
	cfg := loadConfig(t, dir)
	if len(cfg.Services) != 2 {
		t.Fatalf("expected 2 services, got %d: %v", len(cfg.Services), cfg.Services)
	}
	// Services persist sorted: postgres replaced mysql, redis is preserved.
	if cfg.Services[0].Name != "postgres" {
		t.Errorf("Services[0] = %q, want postgres", cfg.Services[0].Name)
	}
	if cfg.Services[1].Name != "redis" {
		t.Errorf("Services[1] = %q, want redis", cfg.Services[1].Name)
	}
}

func TestReplaceProjectDBService_AddsWhenNoDB(t *testing.T) {
	dir := setupProjectConfig(t, &ProjectConfig{
		Services: []ProjectService{{Name: "redis"}},
	})
	if err := ReplaceProjectDBService(dir, "sqlite"); err != nil {
		t.Fatal(err)
	}
	cfg := loadConfig(t, dir)
	if len(cfg.Services) != 2 {
		t.Fatalf("expected 2 services, got %d", len(cfg.Services))
	}
	if cfg.Services[1].Name != "sqlite" {
		t.Errorf("Services[1] = %q, want sqlite", cfg.Services[1].Name)
	}
}

func TestReplaceProjectDBService_SyncsExplicitDBServiceBlock(t *testing.T) {
	dir := setupProjectConfig(t, &ProjectConfig{
		Services: []ProjectService{{Name: "postgres"}},
		DB:       ProjectDB{Service: "postgres"},
	})
	if err := ReplaceProjectDBService(dir, "postgres-18"); err != nil {
		t.Fatal(err)
	}
	cfg := loadConfig(t, dir)
	if cfg.DB.Service != "postgres-18" {
		t.Errorf("db.service = %q, want postgres-18 (stale block would point later db commands at the old service)", cfg.DB.Service)
	}
}

func TestReplaceProjectDBService_ClearsDBServiceForSqlite(t *testing.T) {
	dir := setupProjectConfig(t, &ProjectConfig{
		Services: []ProjectService{{Name: "mysql"}},
		DB:       ProjectDB{Service: "mysql"},
	})
	if err := ReplaceProjectDBService(dir, "sqlite"); err != nil {
		t.Fatal(err)
	}
	cfg := loadConfig(t, dir)
	if cfg.DB.Service != "" {
		t.Errorf("db.service = %q, want empty (sqlite has no container service; a stale value resolves to a bogus host)", cfg.DB.Service)
	}
}

func TestReplaceProjectDBService_LeavesDBServiceEmptyWhenUnset(t *testing.T) {
	dir := setupProjectConfig(t, &ProjectConfig{
		Services: []ProjectService{{Name: "mysql"}},
	})
	if err := ReplaceProjectDBService(dir, "postgres"); err != nil {
		t.Fatal(err)
	}
	cfg := loadConfig(t, dir)
	if cfg.DB.Service != "" {
		t.Errorf("db.service = %q, want empty (must not introduce a block the user didn't have)", cfg.DB.Service)
	}
}

func TestReplaceProjectDBService_CreatesFileIfMissing(t *testing.T) {
	dir := t.TempDir()
	if err := ReplaceProjectDBService(dir, "mysql"); err != nil {
		t.Fatal(err)
	}
	cfg := loadConfig(t, dir)
	if len(cfg.Services) != 1 || cfg.Services[0].Name != "mysql" {
		t.Errorf("Services = %v, want [{mysql}]", cfg.Services)
	}
}

func TestReplaceProjectDBService_ReplacesFamilyAlternate(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", tmp)
	if err := os.MkdirAll(filepath.Join(tmp, "lerd", "services"), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	yaml := `name: postgres-pgvector
family: postgres
image: docker.io/pgvector/pgvector:pg18
`
	if err := os.WriteFile(filepath.Join(tmp, "lerd", "services", "postgres-pgvector.yaml"), []byte(yaml), 0o644); err != nil {
		t.Fatalf("write fake service: %v", err)
	}
	dir := setupProjectConfig(t, &ProjectConfig{
		Services: []ProjectService{
			{Name: "postgres-pgvector"},
			{Name: "redis"},
		},
	})
	if err := ReplaceProjectDBService(dir, "mysql"); err != nil {
		t.Fatal(err)
	}
	cfg := loadConfig(t, dir)
	for _, svc := range cfg.Services {
		if svc.Name == "postgres-pgvector" {
			t.Errorf("postgres-pgvector should have been replaced, got services: %v", cfg.Services)
		}
	}
}

func TestIsDBServiceName(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", tmp)
	if err := os.MkdirAll(filepath.Join(tmp, "lerd", "services"), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	yaml := `name: postgres-pgvector
family: postgres
image: docker.io/pgvector/pgvector:pg18
`
	if err := os.WriteFile(filepath.Join(tmp, "lerd", "services", "postgres-pgvector.yaml"), []byte(yaml), 0o644); err != nil {
		t.Fatalf("write fake service: %v", err)
	}
	for _, tc := range []struct {
		name string
		want bool
	}{
		{"sqlite", true},
		{"mysql", true},
		{"postgres", true},
		{"postgres-pgvector", true},
		{"redis", false},
		{"meilisearch", false},
		{"", false},
		{"made-up-service", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := IsDBServiceName(tc.name); got != tc.want {
				t.Errorf("IsDBServiceName(%q) = %v, want %v", tc.name, got, tc.want)
			}
		})
	}
}

// ── SetProjectWorkerReload ──────────────────────────────────────────────────

func TestSetProjectWorkerReload_EnableCreatesMissingFile(t *testing.T) {
	dir := t.TempDir() // no .lerd.yaml on disk

	if err := SetProjectWorkerReload(dir, "horizon", true); err != nil {
		t.Fatalf("SetProjectWorkerReload: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, ".lerd.yaml")); err != nil {
		t.Fatalf("expected .lerd.yaml to be created, stat: %v", err)
	}
	if !ProjectReloadsWorker(dir, "horizon") {
		t.Errorf("horizon should be opted into reload after enabling")
	}
}

func TestSetProjectWorkerReload_DisableOnMissingFileIsNoOp(t *testing.T) {
	dir := t.TempDir() // no .lerd.yaml on disk

	if err := SetProjectWorkerReload(dir, "horizon", false); err != nil {
		t.Fatalf("SetProjectWorkerReload: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, ".lerd.yaml")); !os.IsNotExist(err) {
		t.Errorf("disabling on a project with no .lerd.yaml must not create one (stat err: %v)", err)
	}
}

func TestSetProjectWorkerReload_Toggle(t *testing.T) {
	dir := setupProjectConfig(t, &ProjectConfig{Domains: []string{"app"}})

	if err := SetProjectWorkerReload(dir, "horizon", true); err != nil {
		t.Fatalf("enable: %v", err)
	}
	if !loadConfig(t, dir).ReloadsWorker("horizon") {
		t.Fatalf("horizon should be enabled")
	}

	// Enabling again is idempotent (no duplicate entries).
	if err := SetProjectWorkerReload(dir, "horizon", true); err != nil {
		t.Fatalf("re-enable: %v", err)
	}
	if got := loadConfig(t, dir).ReloadWorkers; len(got) != 1 {
		t.Fatalf("expected one entry, got %v", got)
	}

	if err := SetProjectWorkerReload(dir, "horizon", false); err != nil {
		t.Fatalf("disable: %v", err)
	}
	cfg := loadConfig(t, dir)
	if cfg.ReloadsWorker("horizon") {
		t.Errorf("horizon should be disabled")
	}
	if len(cfg.Domains) != 1 || cfg.Domains[0] != "app" {
		t.Errorf("unrelated fields should survive the toggle, got domains %v", cfg.Domains)
	}
}

// GetFrameworkForDir is reached from every vhost render, dashboard poll and TUI
// row, so it must not write to the project. It used to repin framework_version on
// the way past, which rewrote a worktree's committed .lerd.yaml under the user.
func TestGetFrameworkForDirDoesNotWriteTheProject(t *testing.T) {
	dir := t.TempDir()
	body := "framework: laravel\nframework_version: \"11\"\n"
	path := filepath.Join(dir, ".lerd.yaml")
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	// composer.json disagreeing with the pinned version is what used to trigger
	// the drive-by rewrite.
	if err := os.WriteFile(filepath.Join(dir, "composer.json"),
		[]byte(`{"require":{"laravel/framework":"^12.0"}}`), 0o644); err != nil {
		t.Fatal(err)
	}

	GetFrameworkForDir("laravel", dir)

	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != body {
		t.Errorf("resolving a framework rewrote .lerd.yaml:\ngot:  %q\nwant: %q", got, body)
	}
}

// SyncProjectFrameworkVersion is the explicit repin the commands that own
// .lerd.yaml call instead.
func TestSyncProjectFrameworkVersion(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, ".lerd.yaml"),
		[]byte("framework: laravel\nframework_version: \"11\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "composer.json"),
		[]byte(`{"require":{"laravel/framework":"^12.0"}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := SyncProjectFrameworkVersion("laravel", dir); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadProjectConfig(dir)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.FrameworkVersion != "12" {
		t.Errorf("framework_version = %q, want 12", cfg.FrameworkVersion)
	}
}

// AddProjectServices re-reads before it writes, so it cannot roll back the fields
// another writer persisted earlier in the same command (lerd link writes the
// domains, then folds in the framework's required services).
func TestAddProjectServicesDoesNotClobberEarlierWrites(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, ".lerd.yaml"),
		[]byte("domains:\n    - old\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// A snapshot taken before the domain sync, as runLink holds.
	if _, err := LoadProjectConfig(dir); err != nil {
		t.Fatal(err)
	}
	if err := SyncProjectDomains(dir, []string{"old.test", "new.test"}, "test"); err != nil {
		t.Fatal(err)
	}
	if err := AddProjectServices(dir, []ProjectService{{Name: "opensearch"}}); err != nil {
		t.Fatal(err)
	}

	cfg, err := LoadProjectConfig(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Domains) != 2 {
		t.Errorf("domains = %v, want both kept: the service append rolled back the domain sync", cfg.Domains)
	}
	if len(cfg.Services) != 1 || cfg.Services[0].Name != "opensearch" {
		t.Errorf("services = %+v, want opensearch appended", cfg.Services)
	}
}

func TestAddProjectServicesCreatesTheFileAndSkipsDuplicates(t *testing.T) {
	dir := t.TempDir()
	if err := AddProjectServices(dir, []ProjectService{{Name: "opensearch"}}); err != nil {
		t.Fatal(err)
	}
	if err := AddProjectServices(dir, []ProjectService{{Name: "opensearch"}}); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadProjectConfig(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Services) != 1 {
		t.Errorf("services = %+v, want a single opensearch entry", cfg.Services)
	}
}

func TestRemoveProjectServiceKeepsTheRest(t *testing.T) {
	dir := t.TempDir()
	if err := AddProjectServices(dir, []ProjectService{{Name: "mysql"}, {Name: "redis"}}); err != nil {
		t.Fatal(err)
	}
	if err := RemoveProjectService(dir, "mysql"); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadProjectConfig(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Services) != 1 || cfg.Services[0].Name != "redis" {
		t.Errorf("services = %+v, want only redis left", cfg.Services)
	}
}

// A service the site only reaches through its .env is not ours to drop, so the
// caller hears about it instead of getting a silent no-op.
func TestRemoveProjectServiceRefusesAnUnlistedService(t *testing.T) {
	dir := t.TempDir()
	if err := AddProjectServices(dir, []ProjectService{{Name: "redis"}}); err != nil {
		t.Fatal(err)
	}
	if err := RemoveProjectService(dir, "mysql"); err == nil {
		t.Fatal("removing an unlisted service succeeded")
	}
	if err := RemoveProjectService(t.TempDir(), "mysql"); err == nil {
		t.Fatal("removing from a project without .lerd.yaml succeeded")
	}
}

// ── ReplaceProjectRoleService ───────────────────────────────────────────────

// Whatever filled the role goes, a drop-in included, and nothing else does.
func TestReplaceProjectRoleService_ReplacesWhatFilledTheRole(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	if err := SaveCustomService(&CustomService{Name: "valkey", Image: "img", Family: "valkey", EnvRole: "redis"}); err != nil {
		t.Fatal(err)
	}
	dir := setupProjectConfig(t, &ProjectConfig{
		Services: []ProjectService{{Name: "mysql"}, {Name: "redis"}, {Name: "valkey"}, {Name: "meilisearch"}},
	})
	if err := ReplaceProjectRoleService(dir, "cache", "redis"); err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, s := range loadConfig(t, dir).Services {
		got = append(got, s.Name)
	}
	if strings.Join(got, ",") != "cache,meilisearch,mysql" {
		t.Errorf("services = %v", got)
	}
}

// An entry naming a preset that is not installed still counts by the preset's family.
func TestReplaceProjectRoleService_ReplacesAnUninstalledPresetEntry(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	dir := setupProjectConfig(t, &ProjectConfig{
		Services: []ProjectService{{Name: "local-cache", Preset: "redis"}, {Name: "mysql"}},
	})
	if err := ReplaceProjectRoleService(dir, "cache", "redis"); err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, s := range loadConfig(t, dir).Services {
		got = append(got, s.Name)
	}
	if strings.Join(got, ",") != "cache,mysql" {
		t.Errorf("services = %v", got)
	}
}

// A project with no .lerd.yaml yet used to lose the worker silently.
func TestSetProjectCustomWorker_CreatesTheFile(t *testing.T) {
	dir := t.TempDir()
	if err := SetProjectCustomWorker(dir, "long", FrameworkWorker{Command: "php artisan queue:work --queue=long"}); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadProjectConfig(dir)
	if err != nil {
		t.Fatal(err)
	}
	if got := cfg.CustomWorkers["long"].Command; got != "php artisan queue:work --queue=long" {
		t.Errorf("custom worker not saved, got %q", got)
	}
}

// A removed worker left in workers: would be brought back by name with no
// definition behind it.
func TestRemoveProjectCustomWorker_ForgetsItIsWanted(t *testing.T) {
	dir := t.TempDir()
	yml := "workers:\n  - long\n  - queue\ncustom_workers:\n  long:\n    command: php artisan queue:work --queue=long\n"
	if err := os.WriteFile(filepath.Join(dir, ".lerd.yaml"), []byte(yml), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".lerd.local.yaml"), []byte("worker_overrides:\n  long: true\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := RemoveProjectCustomWorker(dir, "long"); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadProjectConfig(dir)
	if err != nil {
		t.Fatal(err)
	}
	if got := cfg.WantedWorkers(); len(got) != 1 || got[0] != "queue" {
		t.Errorf("wanted workers: got %v, want [queue]", got)
	}
}
