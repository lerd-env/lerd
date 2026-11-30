package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReadEnvOverride_MissingFile(t *testing.T) {
	dir := t.TempDir()
	overrides, external := readEnvOverride(dir)
	if len(overrides) != 0 {
		t.Errorf("expected no overrides, got %v", overrides)
	}
	if len(external) != 0 {
		t.Errorf("expected no external services, got %v", external)
	}
}

func TestReadEnvOverride_ParsesValuesAndStripsReservedKey(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, envOverrideFile, `# personal overrides
DB_USERNAME=postgres
DB_PASSWORD="se cret"
LERD_EXTERNAL_SERVICES = postgres, Redis  mysql
`)

	overrides, external := readEnvOverride(dir)

	if overrides["DB_USERNAME"] != "postgres" {
		t.Errorf("DB_USERNAME = %q, want postgres", overrides["DB_USERNAME"])
	}
	// Quotes are preserved verbatim so the value round-trips into .env correctly.
	if overrides["DB_PASSWORD"] != `"se cret"` {
		t.Errorf("DB_PASSWORD = %q, want '\"se cret\"' (quotes preserved)", overrides["DB_PASSWORD"])
	}
	if _, leaked := overrides[envOverrideExternalKey]; leaked {
		t.Error("reserved key leaked into overrides map; it must never reach .env")
	}
	for _, want := range []string{"postgres", "redis", "mysql"} {
		if !external[want] {
			t.Errorf("expected %q in external set (comma/space split, lowercased); got %v", want, external)
		}
	}
}

func TestApplyEnvOverrideFile_CreatesTemplateAndKeepsItOutOfGit(t *testing.T) {
	dir := gitRepo(t, "/vendor\n")

	created, err := applyEnvOverrideFile(dir, nil)
	if err != nil {
		t.Fatalf("applyEnvOverrideFile: %v", err)
	}
	if !created {
		t.Error("expected created=true on first run")
	}

	body, err := os.ReadFile(filepath.Join(dir, envOverrideFile))
	if err != nil {
		t.Fatalf("override file not created: %v", err)
	}
	if !strings.Contains(string(body), envOverrideExternalKey) {
		t.Error("template should document the reserved external-services key")
	}

	// Second run is not a create, and must not exclude the file twice.
	created, err = applyEnvOverrideFile(dir, nil)
	if err != nil {
		t.Fatalf("second applyEnvOverrideFile: %v", err)
	}
	if created {
		t.Error("expected created=false when file already exists")
	}
	if gi, _ := os.ReadFile(filepath.Join(dir, ".gitignore")); string(gi) != "/vendor\n" {
		t.Errorf("the project's .gitignore changed:\n%s", gi)
	}
	exclude, _ := os.ReadFile(filepath.Join(dir, ".git", "info", "exclude"))
	if strings.Count(string(exclude), "/"+envOverrideFile+"\n") != 1 {
		t.Errorf("info/exclude should list /%s once:\n%s", envOverrideFile, exclude)
	}
	if status := gitOut(t, dir, "status", "--porcelain"); strings.Contains(status, envOverrideFile) {
		t.Errorf("git status still lists %s:\n%s", envOverrideFile, status)
	}
}

func TestApplyEnvOverrideFile_LeavesAFolderOutsideGitAlone(t *testing.T) {
	dir := t.TempDir()
	if _, err := applyEnvOverrideFile(dir, nil); err != nil {
		t.Fatalf("applyEnvOverrideFile: %v", err)
	}
	for _, name := range []string{".gitignore", ".git"} {
		if _, err := os.Stat(filepath.Join(dir, name)); !os.IsNotExist(err) {
			t.Errorf("%s was created outside git: %v", name, err)
		}
	}
}

func TestApplyEnvOverrideFile_SeedsKeyValueArgs(t *testing.T) {
	dir := t.TempDir()
	if _, err := applyEnvOverrideFile(dir, []string{"DB_USERNAME=postgres", "DB_PASSWORD=secret"}); err != nil {
		t.Fatalf("applyEnvOverrideFile: %v", err)
	}
	overrides, _ := readEnvOverride(dir)
	if overrides["DB_USERNAME"] != "postgres" || overrides["DB_PASSWORD"] != "secret" {
		t.Errorf("seeded args not readable back: %v", overrides)
	}
}

func TestApplyEnvOverrideFile_RejectsMalformedArg(t *testing.T) {
	dir := t.TempDir()
	if _, err := applyEnvOverrideFile(dir, []string{"NOTAPAIR"}); err == nil {
		t.Error("expected error for arg without '='")
	}
}

func TestExternalDBPicked(t *testing.T) {
	cases := []struct {
		name string
		set  map[string]bool
		want bool
	}{
		{"builtin postgres", map[string]bool{"postgres": true}, true},
		{"builtin mysql", map[string]bool{"mysql": true}, true},
		{"non-db service", map[string]bool{"mailpit": true}, false},
		{"empty", map[string]bool{}, false},
	}
	for _, c := range cases {
		if got := externalDBPicked(c.set); got != c.want {
			t.Errorf("%s: externalDBPicked = %v, want %v", c.name, got, c.want)
		}
	}
}

func TestOverrideOr(t *testing.T) {
	base := map[string]string{"APP_KEY": "base", "OTHER": "x"}
	overrides := map[string]string{"APP_KEY": "from-override"}
	if got := overrideOr(overrides, base, "APP_KEY"); got != "from-override" {
		t.Errorf("override should win: got %q", got)
	}
	if got := overrideOr(overrides, base, "OTHER"); got != "x" {
		t.Errorf("base value when no override: got %q", got)
	}
	if got := overrideOr(overrides, base, "MISSING"); got != "" {
		t.Errorf("absent key yields empty: got %q", got)
	}
}

func TestDropServerKeysFromOverrides(t *testing.T) {
	overrides := map[string]string{"DB_HOST": "old", "DB_PASSWORD": "stale", "DB_DATABASE": "mine", "MAIL_HOST": "kept"}
	wired := []string{"DB_CONNECTION=mysql", "DB_HOST=new", "DB_PASSWORD=fresh", "DB_DATABASE=app"}

	dropped := dropServerKeys(overrides, wired, "DB_DATABASE")

	if strings.Join(dropped, ",") != "DB_HOST,DB_PASSWORD" {
		t.Errorf("dropped = %v, want DB_HOST and DB_PASSWORD", dropped)
	}
	if _, ok := overrides["DB_HOST"]; ok {
		t.Error("a stale host in the override must not beat the chosen server")
	}
	if overrides["DB_DATABASE"] != "mine" {
		t.Error("the database name stays the developer's to override")
	}
	if overrides["MAIL_HOST"] != "kept" {
		t.Error("keys outside the server's connection are left alone")
	}
}

func TestDropServerKeysFromOverrides_NothingToDrop(t *testing.T) {
	overrides := map[string]string{"MAIL_HOST": "kept"}
	if dropped := dropServerKeys(overrides, []string{"DB_HOST=new"}, "DB_DATABASE"); len(dropped) != 0 {
		t.Errorf("dropped = %v, want none", dropped)
	}
}
