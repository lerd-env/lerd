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

// A database the project's env_overrides name is the one created, twin and all;
// a name .env.lerd_override pins is left to the developer, as without the map.
func TestRunEnv_CreatesTheDatabaseEnvOverridesName(t *testing.T) {
	for personal, want := range map[string]string{"": "mysql/shop_local", "DB_DATABASE=mine\n": "mysql/shop"} {
		dir, calls := foreignDBSite(t, "APP_KEY=base64:x\nDB_CONNECTION=mysql\nDB_HOST=lerd-mysql\nDB_PORT=3306\nDB_DATABASE=shop\nDB_USERNAME=root\nDB_PASSWORD=lerd\n")
		files := map[string]string{".lerd.yaml": "env_overrides:\n  DB_DATABASE: \"{{parent}}_local\"\n"}
		if personal != "" {
			files[envOverrideFile] = personal
		}
		for name, body := range files {
			if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		if err := runEnv(nil, nil); err != nil {
			t.Fatal(err)
		}
		if got := strings.Join(calls.databases, ","); got != want+","+want+"_testing" {
			t.Errorf("with override %q, databases = %q, want %s and its twin", personal, got, want)
		}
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

// Reverb wired through env_overrides gets its keys, as one wired in .env does.
func TestRunEnv_WiresReverbWhenEnvOverridesPickIt(t *testing.T) {
	dir, _ := foreignDBSite(t, "APP_KEY=base64:x\nBROADCAST_CONNECTION=log\n")
	for name, body := range map[string]string{
		"composer.json": `{"require": {"laravel/framework": "^12.0", "laravel/reverb": "^1.0"}}`,
		".lerd.yaml":    "env_overrides:\n  BROADCAST_CONNECTION: reverb\n",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := runEnv(nil, nil); err != nil {
		t.Fatal(err)
	}
	if got := envOf(t, dir); !strings.Contains(got, "BROADCAST_CONNECTION=reverb\n") || !strings.Contains(got, "REVERB_APP_ID=") {
		t.Errorf("reverb not wired:\n%s", got)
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

// The server env_overrides pick is the one detected, started and provisioned,
// not the one the env file named before the map applied.
func TestRunEnv_ProvisionsTheServerEnvOverridesPick(t *testing.T) {
	dir, calls := foreignDBSite(t, "APP_KEY=base64:x\nDB_CONNECTION=mysql\nDB_HOST=lerd-mysql\nDB_PORT=3306\nDB_DATABASE=shop\nDB_USERNAME=root\nDB_PASSWORD=lerd\n")
	yaml := "env_overrides:\n  DB_CONNECTION: pgsql\n  DB_HOST: lerd-postgres\n  DB_PORT: \"5432\"\n  DB_DATABASE: \"{{parent}}_pg\"\n"
	if err := os.WriteFile(filepath.Join(dir, ".lerd.yaml"), []byte(yaml), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := runEnv(nil, nil); err != nil {
		t.Fatal(err)
	}
	if slices.Contains(calls.started, "mysql") || !slices.Contains(calls.databases, "postgres/shop_pg") {
		t.Errorf("started %v, created %v, want postgres with shop_pg", calls.started, calls.databases)
	}
	if got := envOf(t, dir); !strings.Contains(got, "DB_HOST=lerd-postgres\n") || !strings.Contains(got, "DB_DATABASE=shop_pg\n") {
		t.Errorf("env does not name the declared server:\n%s", got)
	}
}

// On a server the site was pointed at, the database env_overrides declare is the
// one created, not the name the env file held before.
func TestRunEnv_CreatesTheDeclaredDatabaseOnAnExternalServer(t *testing.T) {
	dir, calls := foreignDBSite(t, "APP_KEY=base64:x\nDB_CONNECTION=mysql\nDB_HOST=host.containers.internal\nDB_PORT=3306\nDB_DATABASE=shop\nDB_USERNAME=root\nDB_PASSWORD=\n")
	svc := &config.CustomService{
		Name: "dbngin80", Family: "mysql",
		EnvVars:  []string{"DB_CONNECTION=mysql", "DB_HOST=lerd-mysql", "DB_PORT=3306", "DB_DATABASE=lerd", "DB_USERNAME=root", "DB_PASSWORD=lerd"},
		External: &config.ExternalDB{Host: "host.containers.internal", Port: 3306, User: "root"},
	}
	if err := config.SaveCustomService(svc); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(config.ExternalDBPasswordFile("dbngin80")), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(config.ExternalDBPasswordFile("dbngin80"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := config.ReplaceProjectDBService(dir, "dbngin80"); err != nil {
		t.Fatal(err)
	}
	proj, _ := config.LoadProjectConfig(dir)
	proj.EnvOverrides = map[string]string{"DB_DATABASE": "{{parent}}_local"}
	if err := config.SaveProjectConfig(dir, proj); err != nil {
		t.Fatal(err)
	}
	if err := runEnv(nil, nil); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(calls.databases, ","); got != "dbngin80/shop_local" {
		t.Errorf("databases = %q, want dbngin80/shop_local", got)
	}
	if got := envOf(t, dir); !strings.Contains(got, "DB_DATABASE=shop_local\n") {
		t.Errorf("env does not name the declared database:\n%s", got)
	}
}

// The personal override has the last word on the server, as it does on the
// connection it writes, so the server provisioned is the one the app reaches.
func TestRunEnv_ProvisionsTheServerThePersonalOverridePicks(t *testing.T) {
	dir, calls := foreignDBSite(t, "APP_KEY=base64:x\nDB_CONNECTION=mysql\nDB_HOST=lerd-mysql\nDB_PORT=3306\nDB_DATABASE=shop\nDB_USERNAME=root\nDB_PASSWORD=lerd\n")
	for name, body := range map[string]string{
		".lerd.yaml":    "env_overrides:\n  DB_CONNECTION: pgsql\n  DB_HOST: lerd-postgres\n  DB_PORT: \"5432\"\n",
		envOverrideFile: "DB_CONNECTION=mysql\nDB_HOST=lerd-mysql\nDB_PORT=3306\n",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := runEnv(nil, nil); err != nil {
		t.Fatal(err)
	}
	if slices.Contains(calls.started, "postgres") || !slices.Contains(calls.databases, "mysql/shop") {
		t.Errorf("started %v, created %v, want mysql with shop", calls.started, calls.databases)
	}
	if got := envOf(t, dir); !strings.Contains(got, "DB_HOST=lerd-mysql\n") {
		t.Errorf("env does not name the personal server:\n%s", got)
	}
}

// Values layered over the env file are compared the way the file's own are read,
// so quoting or padding that dotenv drops never changes what lerd decides.
func TestRunEnv_ReadsDeclaredValuesTheWayTheEnvFileReadsThem(t *testing.T) {
	t.Run("a quoted connection still picks its server", func(t *testing.T) {
		dir, calls := foreignDBSite(t, "APP_KEY=base64:x\nDB_CONNECTION=pgsql\nDB_HOST=lerd-postgres\nDB_PORT=5432\nDB_DATABASE=shop\nDB_USERNAME=postgres\nDB_PASSWORD=lerd\n")
		if err := os.WriteFile(filepath.Join(dir, envOverrideFile), []byte("DB_CONNECTION=\"pgsql\"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := runEnv(nil, nil); err != nil {
			t.Fatal(err)
		}
		if !slices.Contains(calls.started, "postgres") || !slices.Contains(calls.databases, "postgres/shop") {
			t.Errorf("started %v, created %v, want postgres with shop", calls.started, calls.databases)
		}
	})
	t.Run("a quoted empty key is still empty", func(t *testing.T) {
		dir, _ := foreignDBSite(t, "APP_KEY=\n")
		if err := os.WriteFile(filepath.Join(dir, envOverrideFile), []byte("APP_KEY=\"\"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := runEnv(nil, nil); err != nil {
			t.Fatal(err)
		}
		if got := envOf(t, dir); !strings.Contains(got, "APP_KEY=base64:") {
			t.Errorf("an empty key was taken as set:\n%s", got)
		}
	})
	t.Run("a padded database name is created as the app reads it", func(t *testing.T) {
		dir, calls := foreignDBSite(t, "APP_KEY=base64:x\nDB_CONNECTION=mysql\nDB_HOST=lerd-mysql\nDB_PORT=3306\nDB_DATABASE=shop\nDB_USERNAME=root\nDB_PASSWORD=lerd\n")
		if err := os.WriteFile(filepath.Join(dir, ".lerd.yaml"), []byte("env_overrides:\n  DB_DATABASE: \" {{parent}}_local \"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := runEnv(nil, nil); err != nil {
			t.Fatal(err)
		}
		if !slices.Contains(calls.databases, "mysql/shop_local") {
			t.Errorf("created %q, want mysql/shop_local", calls.databases)
		}
	})
}

// A connection declared over the env file is the site's database choice, ahead
// of the services list, so the server provisioned is the one the app reaches.
func TestRunEnv_DeclaredConnectionBeatsTheListedDatabase(t *testing.T) {
	pgsql := map[string]string{
		".lerd.yaml": "services:\n  - mysql\nenv_overrides:\n  DB_CONNECTION: pgsql\n  DB_HOST: lerd-postgres\n  DB_PORT: \"5432\"\n",
	}
	personal := map[string]string{
		".lerd.yaml":    "services:\n  - mysql\n",
		envOverrideFile: "DB_CONNECTION=pgsql\nDB_HOST=lerd-postgres\nDB_PORT=5432\n",
	}
	for name, files := range map[string]map[string]string{"env_overrides": pgsql, ".env.lerd_override": personal} {
		t.Run(name, func(t *testing.T) {
			dir, calls := foreignDBSite(t, "APP_KEY=base64:x\nDB_CONNECTION=mysql\nDB_HOST=lerd-mysql\nDB_PORT=3306\nDB_DATABASE=shop\nDB_USERNAME=root\nDB_PASSWORD=lerd\n")
			for file, body := range files {
				if err := os.WriteFile(filepath.Join(dir, file), []byte(body), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			if err := runEnv(nil, nil); err != nil {
				t.Fatal(err)
			}
			if slices.Contains(calls.started, "mysql") || !slices.Contains(calls.databases, "postgres/shop") {
				t.Errorf("started %v, created %v, want postgres with shop", calls.started, calls.databases)
			}
		})
	}
}

// The same holds for a definition that binds its database through a URL.
func TestRunEnv_DeclaredDatabaseURLBeatsTheListedDatabase(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	dir := t.TempDir()
	for name, body := range map[string]string{
		"symfony.lock": "",
		".env.local":   "DATABASE_URL=mysql://root:lerd@lerd-mysql:3306/shop\n",
		".lerd.yaml":   "services:\n  - mysql\nenv_overrides:\n  DATABASE_URL: \"postgresql://postgres:lerd@lerd-postgres:5432/{{parent}}\"\n",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := config.AddSite(config.Site{Name: "shop", Domains: []string{"shop.test"}, Path: dir, Framework: "symfony", HostPort: 3100}); err != nil {
		t.Fatal(err)
	}
	t.Chdir(dir)
	calls := stubProvisionSeams(t, nil)
	if err := runEnv(nil, nil); err != nil {
		t.Fatal(err)
	}
	if slices.Contains(calls.started, "mysql") || !slices.Contains(calls.databases, "postgres/shop") {
		t.Errorf("started %v, created %v, want postgres with shop", calls.started, calls.databases)
	}
}

// A framework without env services is wired by lerd's own detection, which the
// declared connection decides the same way.
func TestRunEnv_DeclaredConnectionBeatsTheListedDatabaseWithoutEnvServices(t *testing.T) {
	dir, calls := foreignDBSite(t, "APP_KEY=base64:x\nDB_CONNECTION=mysql\nDB_HOST=lerd-mysql\nDB_DATABASE=shop\n")
	if err := config.SaveFramework(&config.Framework{Name: "plainfw", Env: config.FrameworkEnvConf{File: ".env"}}); err != nil {
		t.Fatal(err)
	}
	if err := config.AddSite(config.Site{Name: "shop", Domains: []string{"shop.test"}, Path: dir, Framework: "plainfw", HostPort: 3100}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".lerd.yaml"), []byte("services:\n  - mysql\nenv_overrides:\n  DB_CONNECTION: pgsql\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := runEnv(nil, nil); err != nil {
		t.Fatal(err)
	}
	if slices.Contains(calls.started, "mysql") || !slices.Contains(calls.databases, "postgres/shop") {
		t.Errorf("started %v, created %v, want postgres with shop", calls.started, calls.databases)
	}
}

// A refresh that keeps a foreign database reads the connection the env will hold,
// so a declared lerd server is started and created and a declared foreign one kept.
func TestRunEnv_KeepsTheConnectionTheDeclaredValuesLeave(t *testing.T) {
	cases := []struct {
		name, env, overrides string
		want                 string
	}{
		{"a declared lerd server over a foreign env", "DB_HOST=remote.example\n", "DB_HOST: lerd-mysql\n  DB_DATABASE: \"{{parent}}_local\"\n", "mysql/shop_local"},
		{"a declared foreign server over a lerd env", "DB_HOST=lerd-mysql\n", "DB_HOST: remote.example\n", ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			dir, calls := foreignDBSite(t, "APP_KEY=base64:x\nDB_CONNECTION=mysql\n"+c.env+"DB_PORT=3306\nDB_DATABASE=shop\nDB_USERNAME=root\nDB_PASSWORD=lerd\n")
			if err := os.WriteFile(filepath.Join(dir, ".lerd.yaml"), []byte("env_overrides:\n  "+c.overrides), 0o644); err != nil {
				t.Fatal(err)
			}
			envKeepForeignDB = true
			if err := runEnv(nil, nil); err != nil {
				t.Fatal(err)
			}
			if (c.want == "") != (len(calls.databases) == 0) || (c.want != "" && !slices.Contains(calls.databases, c.want)) {
				t.Errorf("created %q, want %q", calls.databases, c.want)
			}
		})
	}
}

// `lerd env` inside a worktree writes the values env_overrides resolve for its
// domain, as its watcher pass does, rather than the bare <scheme>://<domain>.
func TestRunEnv_AppliesProjectEnvOverridesInAWorktree(t *testing.T) {
	dir, _ := foreignDBSite(t, "APP_KEY=base64:x\n")
	checkout := t.TempDir()
	meta := filepath.Join(dir, ".git", "worktrees", "feat")
	if err := os.MkdirAll(meta, 0o755); err != nil {
		t.Fatal(err)
	}
	for path, body := range map[string]string{
		filepath.Join(meta, "HEAD"):        "ref: refs/heads/feat\n",
		filepath.Join(meta, "gitdir"):      filepath.Join(checkout, ".git") + "\n",
		filepath.Join(checkout, "artisan"): "",
		filepath.Join(checkout, ".env"):    "APP_KEY=base64:x\nAPP_URL=http://app.feat.shop.test\nCACHE_PREFIX=stale\n",
		filepath.Join(dir, ".lerd.yaml"):   "env_overrides:\n  APP_URL: \"{{scheme}}://app.{{domain}}\"\n  CACHE_PREFIX: \"{{parent}}_{{branch}}_\"\n",
	} {
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	t.Chdir(checkout)

	if err := runEnv(nil, nil); err != nil {
		t.Fatal(err)
	}

	got := envOf(t, checkout)
	for _, line := range []string{"APP_URL=http://app.feat.shop.test\n", "CACHE_PREFIX=shop_feat_\n"} {
		if !strings.Contains(got, line) {
			t.Errorf("worktree .env lacks %q:\n%s", line, got)
		}
	}
}

// A worktree sharing the parent's database creates the one its map names, as
// the main checkout does; an isolated one, a pinned name and a kept server do not.
func TestRunEnv_CreatesTheDatabaseAWorktreesEnvOverridesName(t *testing.T) {
	for _, tc := range []struct {
		name, personal, host string
		isolated, keep       bool
		want                 bool
	}{
		{name: "shared", want: true},
		{name: "shared on an automatic run", keep: true, want: true},
		{name: "isolated", isolated: true},
		{name: "pinned", personal: "DB_DATABASE=mine\n"},
		{name: "kept on a foreign server", host: "db.example.com", keep: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			host := "lerd-mysql"
			if tc.host != "" {
				host = tc.host
			}
			env := "APP_KEY=base64:x\nDB_CONNECTION=mysql\nDB_HOST=" + host + "\nDB_PORT=3306\nDB_DATABASE=shop\nDB_USERNAME=root\nDB_PASSWORD=lerd\n"
			dir, calls := foreignDBSite(t, env)
			envKeepForeignDB = tc.keep
			checkout := t.TempDir()
			meta := filepath.Join(dir, ".git", "worktrees", "feat")
			if err := os.MkdirAll(meta, 0o755); err != nil {
				t.Fatal(err)
			}
			files := map[string]string{
				filepath.Join(meta, "HEAD"):        "ref: refs/heads/feat\n",
				filepath.Join(meta, "gitdir"):      filepath.Join(checkout, ".git") + "\n",
				filepath.Join(checkout, "artisan"): "",
				filepath.Join(checkout, ".env"):    env,
				filepath.Join(dir, ".lerd.yaml"):   "env_overrides:\n  DB_DATABASE: \"{{parent}}_{{branch}}\"\n",
			}
			if tc.personal != "" {
				files[filepath.Join(checkout, envOverrideFile)] = tc.personal
			}
			for path, body := range files {
				if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			if tc.isolated {
				if err := config.AddWorktreeDB(config.WorktreeDBEntry{Site: "shop", Branch: "feat", Service: "mysql", DBName: "shop_feat_isolated"}); err != nil {
					t.Fatal(err)
				}
			}
			t.Chdir(checkout)

			if err := runEnv(nil, nil); err != nil {
				t.Fatal(err)
			}
			if got := slices.Contains(calls.databases, "mysql/shop_feat"); got != tc.want {
				t.Errorf("created %v, want mysql/shop_feat created: %v", calls.databases, tc.want)
			}
		})
	}
}
