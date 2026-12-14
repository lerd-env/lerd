package cli

import (
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/geodro/lerd/internal/config"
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

// The project's env_overrides reach the main checkout over lerd's own APP_URL,
// under the personal override, and without a value that names a worktree.
// A worktree still holding the parent's old value is left to resolve its own.
func TestRunEnv_AppliesProjectEnvOverridesInTheMainCheckout(t *testing.T) {
	dir, _ := foreignDBSite(t, "APP_KEY=base64:x\nAPP_URL=http://old.test\nSESSION_DOMAIN=null\nBRANCH_DB=main_db\nSITE_DB=main_site\nPERSONAL=env\n")
	checkout := t.TempDir()
	meta := filepath.Join(dir, ".git", "worktrees", "feat")
	if err := os.MkdirAll(meta, 0o755); err != nil {
		t.Fatal(err)
	}
	for path, body := range map[string]string{
		filepath.Join(meta, "HEAD"):         "ref: refs/heads/feat\n",
		filepath.Join(meta, "gitdir"):       filepath.Join(checkout, ".git") + "\n",
		filepath.Join(checkout, ".env"):     "SESSION_DOMAIN=null\n",
		filepath.Join(dir, envOverrideFile): "PERSONAL=mine\n",
		filepath.Join(dir, ".lerd.yaml"): `env_overrides:
  APP_URL: "{{scheme}}://app.{{domain}}"
  SESSION_DOMAIN: ".{{domain}}"
  CACHE_PREFIX: "{{parent}}_"
  STATIC_KEY: static
  BRANCH_DB: "{{parent}}_{{branch}}"
  SITE_DB: "{{site}}"
  PERSONAL: from-yaml
`,
	} {
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	if err := runEnv(nil, nil); err != nil {
		t.Fatal(err)
	}

	got := envOf(t, dir)
	for _, line := range []string{"APP_URL=http://app.shop.test\n", "SESSION_DOMAIN=.shop.test\n", "CACHE_PREFIX=shop_\n", "STATIC_KEY=static\n", "BRANCH_DB=main_db\n", "SITE_DB=main_site\n", "PERSONAL=mine\n"} {
		if !strings.Contains(got, line) {
			t.Errorf("main .env lacks %q:\n%s", line, got)
		}
	}
	if wt, _ := os.ReadFile(filepath.Join(checkout, ".env")); !strings.Contains(string(wt), "SESSION_DOMAIN=null\n") {
		t.Errorf("the parent's resolved value was carried into the worktree:\n%s", wt)
	}
}

// An application key env_overrides declares is the key, not one to generate
// over. The console path takes the same check, so the fallback stands for both.
func TestRunEnv_KeepsAnAppKeyEnvOverridesDeclare(t *testing.T) {
	dir, _ := foreignDBSite(t, "APP_KEY=\n")
	if err := os.WriteFile(filepath.Join(dir, ".lerd.yaml"), []byte("env_overrides:\n  APP_KEY: base64:declared\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := runEnv(nil, nil); err != nil {
		t.Fatal(err)
	}
	if got := envOf(t, dir); !strings.Contains(got, "APP_KEY=base64:declared\n") {
		t.Errorf("the declared key was replaced:\n%s", got)
	}
}

// An empty application key in env_overrides must not blank a working one, or
// the key generation that follows replaces it and encrypted values are lost.
func TestRunEnv_KeepsTheExistingAppKeyOverAnEmptyEnvOverride(t *testing.T) {
	for name, value := range map[string]string{"plain": `""`, "double-quoted": `'""'`, "single-quoted": `"''"`} {
		t.Run(name, func(t *testing.T) {
			dir, _ := foreignDBSite(t, "APP_KEY=base64:existing\n")
			if err := os.WriteFile(filepath.Join(dir, ".lerd.yaml"), []byte("env_overrides:\n  APP_KEY: "+value+"\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := runEnv(nil, nil); err != nil {
				t.Fatal(err)
			}
			if got := envOf(t, dir); !strings.Contains(got, "APP_KEY=base64:existing\n") {
				t.Errorf("the existing key was replaced:\n%s", got)
			}
		})
	}
}

// Reverb wired through env_overrides gets its keys, as one wired in .env does.
func TestRunEnv_WiresReverbWhenEnvOverridesPickIt(t *testing.T) {
	for _, value := range []string{"reverb", "' reverb '"} {
		dir, _ := foreignDBSite(t, "APP_KEY=base64:x\nBROADCAST_CONNECTION=log\n")
		for name, body := range map[string]string{
			"composer.json": `{"require": {"laravel/framework": "^12.0", "laravel/reverb": "^1.0"}}`,
			".lerd.yaml":    "env_overrides:\n  BROADCAST_CONNECTION: " + value + "\n",
		} {
			if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		if err := runEnv(nil, nil); err != nil {
			t.Fatal(err)
		}
		if got := envOf(t, dir); !strings.Contains(got, "REVERB_APP_ID=") {
			t.Errorf("BROADCAST_CONNECTION: %s, reverb not wired:\n%s", value, got)
		}
	}
}

// Reverb's derived keys follow the declared ones on the first run, whether the
// project's env_overrides or .env.lerd_override declare them.
func TestRunEnv_DerivesReverbKeysFromDeclaredValues(t *testing.T) {
	for _, files := range []map[string]string{
		{".lerd.yaml": "env_overrides:\n  BROADCAST_CONNECTION: reverb\n  REVERB_APP_KEY: declared\n  REVERB_SERVER_PORT: \"8099\"\n"},
		{".lerd.yaml": "env_overrides:\n  BROADCAST_CONNECTION: reverb\n", envOverrideFile: "REVERB_APP_KEY=declared\nREVERB_SERVER_PORT=8099\n"},
	} {
		dir, _ := foreignDBSite(t, "APP_KEY=base64:x\nBROADCAST_CONNECTION=log\n")
		files["composer.json"] = `{"require": {"laravel/framework": "^12.0", "laravel/reverb": "^1.0"}}`
		for name, body := range files {
			if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		if err := runEnv(nil, nil); err != nil {
			t.Fatal(err)
		}
		got := envOf(t, dir)
		for _, line := range []string{"REVERB_APP_KEY=declared\n", "VITE_REVERB_APP_KEY=declared\n", "REVERB_SERVER_PORT=8099\n", "REVERB_PORT=8099\n"} {
			if !strings.Contains(got, line) {
				t.Errorf("with %v, .env lacks %q:\n%s", slices.Sorted(maps.Keys(files)), line, got)
			}
		}
	}
}

// A declared value is compared the way dotenv reads it back, so a quoted empty
// key is still empty.
func TestRunEnv_ReadsAQuotedEmptyDeclaredKeyAsEmpty(t *testing.T) {
	dir, _ := foreignDBSite(t, "APP_KEY=\n")
	if err := os.WriteFile(filepath.Join(dir, ".lerd.yaml"), []byte("env_overrides:\n  APP_KEY: '\"\"'\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := runEnv(nil, nil); err != nil {
		t.Fatal(err)
	}
	if got := envOf(t, dir); !strings.Contains(got, "APP_KEY=base64:") {
		t.Errorf("an empty key was taken as set:\n%s", got)
	}
}

// A service the map's values name is detected and wired like one .env names.
func TestRunEnv_DetectsAServiceEnvOverridesName(t *testing.T) {
	dir, _ := foreignDBSite(t, "APP_KEY=base64:x\n")
	if err := os.WriteFile(filepath.Join(dir, ".lerd.yaml"), []byte("env_overrides:\n  CACHE_STORE: redis\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := runEnv(nil, nil); err != nil {
		t.Fatal(err)
	}
	if got := envOf(t, dir); !strings.Contains(got, "REDIS_HOST=") {
		t.Errorf("redis not wired:\n%s", got)
	}
}

// A key .env.lerd_override sets is the user's, so the map's value for it starts
// nothing, on the first run or any later one.
func TestRunEnv_DetectsNoServiceFromAMapKeyThePersonalFileSets(t *testing.T) {
	dir, calls := foreignDBSite(t, "APP_KEY=base64:x\nCACHE_STORE=file\n")
	for name, body := range map[string]string{
		".lerd.yaml":    "env_overrides:\n  CACHE_STORE: redis\n",
		envOverrideFile: "CACHE_STORE=file\n",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for range 2 {
		if err := runEnv(nil, nil); err != nil {
			t.Fatal(err)
		}
	}
	if got := envOf(t, dir); strings.Contains(got, "REDIS_HOST=") || slices.Contains(calls.started, "redis") {
		t.Errorf("redis wired, started %v:\n%s", calls.started, got)
	}
}

// An installed database service's keys are the database connection too.
func TestRunEnv_SkipsAnInstalledDatabaseServiceKeyEnvOverridesSet(t *testing.T) {
	dir, calls := foreignDBSite(t, "APP_KEY=base64:x\nDB_CONNECTION=sqlite\n")
	if err := config.SaveCustomService(&config.CustomService{
		Name:      "mongo",
		Family:    "mongo",
		Image:     "docker.io/library/mongo:7",
		EnvVars:   []string{"MONGO_DSN=mongodb://root:lerd@lerd-mongo:27017/{{site}}?authSource=admin"},
		EnvDetect: &config.EnvDetect{Key: "MONGO_DSN", ValuePrefix: "mongodb://"},
	}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".lerd.yaml"), []byte("env_overrides:\n  MONGO_DSN: \"mongodb://root:lerd@lerd-mongo:27017/{{parent}}_other\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	out := captureStdout(t, func() {
		if err := runEnv(nil, nil); err != nil {
			t.Fatal(err)
		}
	})
	if !strings.Contains(out, "env_overrides sets MONGO_DSN, skipped in the main checkout") {
		t.Errorf("no line names the skipped key:\n%s", out)
	}
	if got := envOf(t, dir); strings.Contains(got, "MONGO_DSN=") || slices.Contains(calls.started, "mongo") {
		t.Errorf("the map set the database, started %v:\n%s", calls.started, got)
	}
}

// The main checkout's database is chosen by services, db:use and .env.lerd_override,
// so the map's connection keys are skipped there, with a line naming them.
func TestRunEnv_SkipsTheConnectionKeysEnvOverridesSet(t *testing.T) {
	dir, calls := foreignDBSite(t, "APP_KEY=base64:x\nDB_CONNECTION=mysql\nDB_HOST=lerd-mysql\nDB_PORT=3306\nDB_DATABASE=shop\nDB_USERNAME=root\nDB_PASSWORD=lerd\n")
	yaml := "services:\n  - mysql\nenv_overrides:\n  DB_CONNECTION: pgsql\n  DB_HOST: lerd-postgres\n  DB_PORT: \"5432\"\n  DB_DATABASE: \"{{parent}}_local\"\n  DB_USERNAME: postgres\n  DB_PASSWORD: secret\n  SESSION_DOMAIN: \".{{domain}}\"\n"
	if err := os.WriteFile(filepath.Join(dir, ".lerd.yaml"), []byte(yaml), 0o644); err != nil {
		t.Fatal(err)
	}
	out := captureStdout(t, func() {
		if err := runEnv(nil, nil); err != nil {
			t.Fatal(err)
		}
	})
	if !strings.Contains(out, "env_overrides sets DB_CONNECTION, DB_DATABASE, DB_HOST, DB_PASSWORD, DB_PORT, DB_USERNAME, skipped in the main checkout") {
		t.Errorf("no line names the skipped keys:\n%s", out)
	}
	got := envOf(t, dir)
	for _, line := range []string{"DB_CONNECTION=mysql\n", "DB_PORT=3306\n", "DB_DATABASE=shop\n", "DB_USERNAME=root\n", "DB_PASSWORD=lerd\n", "SESSION_DOMAIN=.shop.test\n"} {
		if !strings.Contains(got, line) {
			t.Errorf(".env lacks %q:\n%s", line, got)
		}
	}
	if strings.Contains(got, "postgres") || slices.Contains(calls.started, "postgres") || !slices.Contains(calls.databases, "mysql/shop") {
		t.Errorf("started %v, created %v, want mysql with shop", calls.started, calls.databases)
	}
}

// Run inside a worktree, the URL step resolves the worktree's env_overrides
// rather than writing the bare branch domain the watcher then puts right.
func TestRunEnv_KeepsTheEnvOverridesURLInAWorktree(t *testing.T) {
	got := worktreeEnvAfterRun(t, `"{{scheme}}://app.{{domain}}"`)
	if !strings.Contains(got, "APP_URL=http://app.feat.shop.test\n") {
		t.Errorf("worktree APP_URL lost its env_overrides value:\n%s", got)
	}
}

// A URL the map declares empty is a value too, as the watcher writes it.
func TestRunEnv_KeepsAnEmptyEnvOverridesURLInAWorktree(t *testing.T) {
	got := worktreeEnvAfterRun(t, `""`)
	if !strings.Contains(got, "APP_URL=\n") && !strings.Contains(got, `APP_URL=""`+"\n") {
		t.Errorf("worktree APP_URL should be the declared empty value:\n%s", got)
	}
}

// worktreeEnvAfterRun runs lerd env inside a worktree of a site whose map sets
// APP_URL to appURL, and returns the worktree's .env afterwards.
func worktreeEnvAfterRun(t *testing.T, appURL string) string {
	t.Helper()
	dir, _ := foreignDBSite(t, "APP_KEY=base64:x\nAPP_URL=http://app.shop.test\n")
	checkout := t.TempDir()
	meta := filepath.Join(dir, ".git", "worktrees", "feat")
	if err := os.MkdirAll(meta, 0o755); err != nil {
		t.Fatal(err)
	}
	yaml := "env_overrides:\n  APP_URL: " + appURL + "\n"
	for path, body := range map[string]string{
		filepath.Join(meta, "HEAD"):           "ref: refs/heads/feat\n",
		filepath.Join(meta, "gitdir"):         filepath.Join(checkout, ".git") + "\n",
		filepath.Join(checkout, ".git"):       "gitdir: " + meta + "\n",
		filepath.Join(checkout, "artisan"):    "",
		filepath.Join(checkout, ".env"):       "APP_KEY=base64:x\nAPP_URL=http://app.feat.shop.test\n",
		filepath.Join(dir, ".lerd.yaml"):      yaml,
		filepath.Join(checkout, ".lerd.yaml"): yaml,
	} {
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	t.Chdir(checkout)
	if err := runEnv(nil, nil); err != nil {
		t.Fatal(err)
	}
	return envOf(t, checkout)
}
