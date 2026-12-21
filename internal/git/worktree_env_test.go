package git

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/geodro/lerd/internal/config"
	"github.com/geodro/lerd/internal/envfile"
)

// EnsureWorktreeEnv must materialise .env in a fresh worktree (git worktree
// add does not carry it across because the file is gitignored). The main
// repo's .env is the source; APP_URL is rewritten to the worktree domain.
func TestEnsureWorktreeEnv_copiesFromMainAndRewritesAppURL(t *testing.T) {
	main := t.TempDir()
	wt := t.TempDir()

	mainEnv := "APP_NAME=acme\nAPP_URL=http://acme.test\nDB_HOST=mysql\n"
	if err := os.WriteFile(filepath.Join(main, ".env"), []byte(mainEnv), 0644); err != nil {
		t.Fatal(err)
	}

	EnsureWorktreeEnv(main, wt, "feat-a.acme.test", false)

	got, err := os.ReadFile(filepath.Join(wt, ".env"))
	if err != nil {
		t.Fatalf("worktree .env not created: %v", err)
	}
	if !strings.Contains(string(got), "APP_URL=http://feat-a.acme.test") {
		t.Errorf("APP_URL not rewritten:\n%s", got)
	}
	if !strings.Contains(string(got), "DB_HOST=mysql") {
		t.Errorf(".env not copied in full:\n%s", got)
	}
}

// When the worktree already has its own .env, we keep it but realign APP_URL.
func TestEnsureWorktreeEnv_preservesExistingEnvAndRealignsURL(t *testing.T) {
	main := t.TempDir()
	wt := t.TempDir()

	if err := os.WriteFile(filepath.Join(main, ".env"), []byte("APP_URL=http://main.test\n"), 0644); err != nil {
		t.Fatal(err)
	}
	custom := "APP_URL=http://stale.test\nMY_KEY=keep-me\n"
	if err := os.WriteFile(filepath.Join(wt, ".env"), []byte(custom), 0644); err != nil {
		t.Fatal(err)
	}

	EnsureWorktreeEnv(main, wt, "feat-a.acme.test", true)

	got, err := os.ReadFile(filepath.Join(wt, ".env"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(got), "APP_URL=https://feat-a.acme.test") {
		t.Errorf("APP_URL not realigned to https worktree:\n%s", got)
	}
	if !strings.Contains(string(got), "MY_KEY=keep-me") {
		t.Errorf("worktree-specific keys lost:\n%s", got)
	}
}

// When .lerd.yaml has env_overrides, templates are resolved and applied.
func TestEnsureWorktreeEnv_appliesEnvOverrides(t *testing.T) {
	main := t.TempDir()
	wt := t.TempDir()

	mainEnv := "APP_URL=http://acme.test\nCENTRAL_DOMAIN=acme.test\nDB_HOST=mysql\n"
	if err := os.WriteFile(filepath.Join(main, ".env"), []byte(mainEnv), 0644); err != nil {
		t.Fatal(err)
	}
	lerdYAML := "domains:\n  - acme\nenv_overrides:\n  APP_URL: \"{{scheme}}://app.{{domain}}\"\n  CENTRAL_DOMAIN: \"{{domain}}\"\n"
	if err := os.WriteFile(filepath.Join(main, ".lerd.yaml"), []byte(lerdYAML), 0644); err != nil {
		t.Fatal(err)
	}

	EnsureWorktreeEnv(main, wt, "feat-a.acme.test", true)

	got, err := os.ReadFile(filepath.Join(wt, ".env"))
	if err != nil {
		t.Fatalf("worktree .env not created: %v", err)
	}
	s := string(got)
	if !strings.Contains(s, "APP_URL=https://app.feat-a.acme.test") {
		t.Errorf("APP_URL not resolved from override:\n%s", s)
	}
	if !strings.Contains(s, "CENTRAL_DOMAIN=feat-a.acme.test") {
		t.Errorf("CENTRAL_DOMAIN not resolved from override:\n%s", s)
	}
	if !strings.Contains(s, "DB_HOST=mysql") {
		t.Errorf("non-overridden keys should be preserved:\n%s", s)
	}
}

// env_overrides with {{site}} placeholder resolves to underscored domain.
func TestEnsureWorktreeEnv_siteTemplatePlaceholder(t *testing.T) {
	main := t.TempDir()
	wt := t.TempDir()

	mainEnv := "APP_URL=http://acme.test\nDB_DATABASE=acme\n"
	if err := os.WriteFile(filepath.Join(main, ".env"), []byte(mainEnv), 0644); err != nil {
		t.Fatal(err)
	}
	lerdYAML := "domains:\n  - acme\nenv_overrides:\n  DB_DATABASE: \"{{site}}\"\n"
	if err := os.WriteFile(filepath.Join(main, ".lerd.yaml"), []byte(lerdYAML), 0644); err != nil {
		t.Fatal(err)
	}

	EnsureWorktreeEnv(main, wt, "feat-a.acme.test", false)

	got, err := os.ReadFile(filepath.Join(wt, ".env"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(got), "DB_DATABASE=feat_a_acme_test") {
		t.Errorf("{{site}} not resolved:\n%s", got)
	}
}

// TestEnsureWorktreeEnv_branchAndParentTokens pins the new explicit
// templating tokens that disambiguate the surprising {{site}} semantics:
//
//   - {{branch}}: the worktree branch slug, no parent context. Lets users
//     write DB_DATABASE=app_{{branch}} and get app_feat_a (sane).
//   - {{parent}}: the parent site name, slugified. Lets users write
//     DB_PREFIX={{parent}}_ and get acme_ (matches their mental model
//     of "this is project acme").
//
// {{site}} is intentionally left alone for backward compatibility — it
// continues to resolve to the worktree FQDN slug (feat_a_acme_test).
// Documented as such; new templates should prefer {{parent}}/{{branch}}.
func TestEnsureWorktreeEnv_branchAndParentTokens(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", tmp)
	t.Setenv("XDG_DATA_HOME", tmp)
	main := filepath.Join(tmp, "acme")
	if err := os.MkdirAll(main, 0755); err != nil {
		t.Fatal(err)
	}
	wt := t.TempDir()

	if err := config.AddSite(config.Site{
		Name: "acme", Path: main, Domains: []string{"acme.test"},
	}); err != nil {
		t.Fatal(err)
	}

	mainEnv := "APP_URL=http://acme.test\n"
	if err := os.WriteFile(filepath.Join(main, ".env"), []byte(mainEnv), 0644); err != nil {
		t.Fatal(err)
	}
	lerdYAML := `domains:
  - acme
env_overrides:
  DB_BRANCH: "{{branch}}"
  DB_PARENT: "{{parent}}"
  DB_NAME: "{{parent}}_{{branch}}"
`
	if err := os.WriteFile(filepath.Join(main, ".lerd.yaml"), []byte(lerdYAML), 0644); err != nil {
		t.Fatal(err)
	}

	EnsureWorktreeEnv(main, wt, "feat-a.acme.test", false)

	got, err := os.ReadFile(filepath.Join(wt, ".env"))
	if err != nil {
		t.Fatalf("worktree .env not created: %v", err)
	}
	s := string(got)
	if !strings.Contains(s, "DB_BRANCH=feat-a") {
		t.Errorf("{{branch}} should resolve to the worktree branch slug; got:\n%s", s)
	}
	if !strings.Contains(s, "DB_PARENT=acme") {
		t.Errorf("{{parent}} should resolve to the parent site primary subdomain slug; got:\n%s", s)
	}
	if !strings.Contains(s, "DB_NAME=acme_feat-a") {
		t.Errorf("composite {{parent}}_{{branch}} should resolve; got:\n%s", s)
	}
}

// Static values (no placeholders) are written as-is.
func TestEnsureWorktreeEnv_staticOverrideValues(t *testing.T) {
	main := t.TempDir()
	wt := t.TempDir()

	mainEnv := "APP_URL=http://acme.test\nCACHE_DRIVER=file\nQUEUE_CONNECTION=sync\n"
	if err := os.WriteFile(filepath.Join(main, ".env"), []byte(mainEnv), 0644); err != nil {
		t.Fatal(err)
	}
	lerdYAML := "domains:\n  - acme\nenv_overrides:\n  APP_URL: \"{{scheme}}://app.{{domain}}\"\n  CACHE_DRIVER: \"redis\"\n  NEW_KEY: \"static-value\"\n"
	if err := os.WriteFile(filepath.Join(main, ".lerd.yaml"), []byte(lerdYAML), 0644); err != nil {
		t.Fatal(err)
	}

	EnsureWorktreeEnv(main, wt, "feat-a.acme.test", true)

	got, err := os.ReadFile(filepath.Join(wt, ".env"))
	if err != nil {
		t.Fatal(err)
	}
	s := string(got)
	if !strings.Contains(s, "APP_URL=https://app.feat-a.acme.test") {
		t.Errorf("templated override not applied:\n%s", s)
	}
	if !strings.Contains(s, "CACHE_DRIVER=redis") {
		t.Errorf("static override not applied:\n%s", s)
	}
	if !strings.Contains(s, "NEW_KEY=static-value") {
		t.Errorf("new static key not appended:\n%s", s)
	}
	if !strings.Contains(s, "QUEUE_CONNECTION=sync") {
		t.Errorf("non-overridden keys should be preserved:\n%s", s)
	}
}

// env_overrides should only override the keys it declares. APP_URL must still
// get the default scheme://worktreeDomain rewrite when the user only overrides
// some other key (e.g. SESSION_DOMAIN).
func TestEnsureWorktreeEnv_partialOverridesStillRewriteAppURL(t *testing.T) {
	main := t.TempDir()
	wt := t.TempDir()

	mainEnv := "APP_URL=http://acme.test\nSESSION_DOMAIN=acme.test\n"
	if err := os.WriteFile(filepath.Join(main, ".env"), []byte(mainEnv), 0644); err != nil {
		t.Fatal(err)
	}
	lerdYAML := "domains:\n  - acme\nenv_overrides:\n  SESSION_DOMAIN: \"{{domain}}\"\n"
	if err := os.WriteFile(filepath.Join(main, ".lerd.yaml"), []byte(lerdYAML), 0644); err != nil {
		t.Fatal(err)
	}

	EnsureWorktreeEnv(main, wt, "feat-a.acme.test", true)

	got, err := os.ReadFile(filepath.Join(wt, ".env"))
	if err != nil {
		t.Fatal(err)
	}
	s := string(got)
	if !strings.Contains(s, "APP_URL=https://feat-a.acme.test") {
		t.Errorf("APP_URL must still be rewritten when env_overrides omits it:\n%s", s)
	}
	if !strings.Contains(s, "SESSION_DOMAIN=feat-a.acme.test") {
		t.Errorf("declared override not applied:\n%s", s)
	}
}

// Without env_overrides in .lerd.yaml, falls back to default APP_URL rewrite.
func TestEnsureWorktreeEnv_fallsBackWithoutOverrides(t *testing.T) {
	main := t.TempDir()
	wt := t.TempDir()

	mainEnv := "APP_URL=http://acme.test\n"
	if err := os.WriteFile(filepath.Join(main, ".env"), []byte(mainEnv), 0644); err != nil {
		t.Fatal(err)
	}
	lerdYAML := "domains:\n  - acme\n"
	if err := os.WriteFile(filepath.Join(main, ".lerd.yaml"), []byte(lerdYAML), 0644); err != nil {
		t.Fatal(err)
	}

	EnsureWorktreeEnv(main, wt, "feat-a.acme.test", true)

	got, err := os.ReadFile(filepath.Join(wt, ".env"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(got), "APP_URL=https://feat-a.acme.test") {
		t.Errorf("should fall back to default APP_URL rewrite:\n%s", got)
	}
}

// TestEnsureWorktreeEnv_isolatedDBOverrideSkipped pins the isolation /
// env_overrides conflict resolution. When the user opts into an isolated
// worktree DB (lerd db:isolate writes a per-branch DB_DATABASE into the
// worktree's .env and sets db_isolated:true in its .lerd.yaml), subsequent
// EnsureWorktreeEnv ticks must NOT clobber DB_DATABASE from a parent
// env_overrides template, or the isolated DB silently goes back to the
// templated value on the next watcher refresh.
//
// Modelled on the real harborlist.test fixture (Laravel parent at
// /home/george/Projects/rapids with a branch worktree), but uses
// tempdirs so the suite stays hermetic.
func TestEnsureWorktreeEnv_isolatedDBOverrideSkipped(t *testing.T) {
	main := t.TempDir()
	wt := t.TempDir()

	mainEnv := "APP_URL=http://harborlist.test\nDB_DATABASE=rapids\n"
	if err := os.WriteFile(filepath.Join(main, ".env"), []byte(mainEnv), 0644); err != nil {
		t.Fatal(err)
	}
	lerdYAML := "domains:\n  - harborlist\nenv_overrides:\n  DB_DATABASE: \"{{parent}}_{{branch}}\"\n"
	if err := os.WriteFile(filepath.Join(main, ".lerd.yaml"), []byte(lerdYAML), 0644); err != nil {
		t.Fatal(err)
	}
	// Seed the worktree as if `lerd db:isolate` already ran: explicit
	// DB_DATABASE plus db_isolated:true in its .lerd.yaml.
	wtEnv := "APP_URL=http://harborlist.test\nDB_DATABASE=rapids_feat_x\n"
	if err := os.WriteFile(filepath.Join(wt, ".env"), []byte(wtEnv), 0644); err != nil {
		t.Fatal(err)
	}
	if err := config.SetWorktreeDBIsolated(wt, true); err != nil {
		t.Fatal(err)
	}

	EnsureWorktreeEnv(main, wt, "feat-x.harborlist.test", false)

	got, err := os.ReadFile(filepath.Join(wt, ".env"))
	if err != nil {
		t.Fatal(err)
	}
	s := string(got)
	if !strings.Contains(s, "DB_DATABASE=rapids_feat_x") {
		t.Errorf("isolated DB_DATABASE was clobbered by env_overrides:\n%s", s)
	}
	if strings.Contains(s, "DB_DATABASE=rapids_feat-x") || strings.Contains(s, "DB_DATABASE=_feat-x") {
		t.Errorf("env_overrides template replaced isolated DB:\n%s", s)
	}
	// APP_URL must still be rewritten — only DB_DATABASE is sticky.
	if !strings.Contains(s, "APP_URL=http://feat-x.harborlist.test") {
		t.Errorf("APP_URL rewrite skipped alongside DB_DATABASE:\n%s", s)
	}
}

// TestEnsureWorktreeEnv_envOverridesWinWhenNotIsolated is the symmetric
// invariant: with db_isolated:false (the default), env_overrides for
// DB_DATABASE still apply. This protects users who deliberately template
// per-branch DBs without going through `lerd db:isolate`.
func TestEnsureWorktreeEnv_envOverridesWinWhenNotIsolated(t *testing.T) {
	main := t.TempDir()
	wt := t.TempDir()

	mainEnv := "APP_URL=http://harborlist.test\nDB_DATABASE=rapids\n"
	if err := os.WriteFile(filepath.Join(main, ".env"), []byte(mainEnv), 0644); err != nil {
		t.Fatal(err)
	}
	lerdYAML := "domains:\n  - harborlist\nenv_overrides:\n  DB_DATABASE: \"{{parent}}_{{branch}}\"\n"
	if err := os.WriteFile(filepath.Join(main, ".lerd.yaml"), []byte(lerdYAML), 0644); err != nil {
		t.Fatal(err)
	}

	EnsureWorktreeEnv(main, wt, "feat-x.harborlist.test", false)

	got, err := os.ReadFile(filepath.Join(wt, ".env"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(got), "DB_DATABASE=_feat-x") {
		// The exact value depends on whether parent resolves; with no
		// site registered, {{parent}} resolves to "". The point is that
		// env_overrides DID apply (DB_DATABASE changed away from the
		// inherited "rapids").
		if strings.Contains(string(got), "DB_DATABASE=rapids\n") {
			t.Errorf("env_overrides was skipped even though db_isolated is false:\n%s", got)
		}
	}
}

// No-op when the main repo has no .env (lerd should not invent one out of
// thin air; it simply has nothing to copy).
func TestEnsureWorktreeEnv_noopWhenMainHasNoEnv(t *testing.T) {
	main := t.TempDir()
	wt := t.TempDir()

	EnsureWorktreeEnv(main, wt, "feat-a.acme.test", false)

	if _, err := os.Stat(filepath.Join(wt, ".env")); !os.IsNotExist(err) {
		t.Errorf("expected no .env in worktree, got err=%v", err)
	}
}

// Symfony commits .env and gitignores .env.local as the local override, so lerd
// writes its connection values into .env.local and its base URL under DEFAULT_URI.
// A worktree must seed that file and rewrite that key, not a hardcoded root .env
// with APP_URL, which the app never reads.
func TestEnsureWorktreeEnv_symfonySeedsEnvLocalAndDefaultURI(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())

	main := t.TempDir()
	wt := t.TempDir()

	if err := os.WriteFile(filepath.Join(main, ".lerd.yaml"), []byte("framework: symfony\n"), 0644); err != nil {
		t.Fatal(err)
	}
	envLocal := "DEFAULT_URI=https://acme.test\nDATABASE_URL=mysql://root:lerd@lerd-mysql:3306/acme\n"
	if err := os.WriteFile(filepath.Join(main, ".env.local"), []byte(envLocal), 0644); err != nil {
		t.Fatal(err)
	}

	EnsureWorktreeEnv(main, wt, "feat-a.acme.test", true)

	got, err := os.ReadFile(filepath.Join(wt, ".env.local"))
	if err != nil {
		t.Fatalf("worktree .env.local not seeded: %v", err)
	}
	s := string(got)
	if !strings.Contains(s, "DEFAULT_URI=https://feat-a.acme.test") {
		t.Errorf("DEFAULT_URI not rewritten to worktree domain:\n%s", s)
	}
	if !strings.Contains(s, "DATABASE_URL=mysql://root:lerd@lerd-mysql:3306/acme") {
		t.Errorf(".env.local not seeded in full:\n%s", s)
	}
	if _, err := os.Stat(filepath.Join(wt, ".env")); !os.IsNotExist(err) {
		t.Errorf("a root .env was wrongly created for a Symfony worktree")
	}
}

// The env file and url_key are resolved from the framework definition, so a
// framework serving its env from config/.env under app.baseURL (CodeIgniter's
// shape) is addressed through the store def, not the hardcoded .env / APP_URL.
func TestEnsureWorktreeEnv_resolvesStoreFileAndURLKey(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())

	storeDir := config.StoreFrameworksDir()
	if err := os.MkdirAll(storeDir, 0o755); err != nil {
		t.Fatal(err)
	}
	def := "name: igniter\nlabel: Igniter\nenv:\n  file: config/.env\n  url_key: app.baseURL\n  format: dotenv\n"
	if err := os.WriteFile(filepath.Join(storeDir, "igniter.yaml"), []byte(def), 0o644); err != nil {
		t.Fatal(err)
	}

	main := t.TempDir()
	wt := t.TempDir()
	if err := os.WriteFile(filepath.Join(main, ".lerd.yaml"), []byte("framework: igniter\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(main, "config"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(main, "config", ".env"), []byte("app.baseURL='http://acme.test'\nKEEP=1\n"), 0644); err != nil {
		t.Fatal(err)
	}
	// The committed config/ dir exists in the checkout; only the env is gitignored.
	if err := os.MkdirAll(filepath.Join(wt, "config"), 0o755); err != nil {
		t.Fatal(err)
	}

	EnsureWorktreeEnv(main, wt, "feat-a.acme.test", false)

	got, err := os.ReadFile(filepath.Join(wt, "config", ".env"))
	if err != nil {
		t.Fatalf("worktree config/.env not seeded: %v", err)
	}
	s := string(got)
	if !strings.Contains(s, "app.baseURL=http://feat-a.acme.test") {
		t.Errorf("app.baseURL not rewritten:\n%s", s)
	}
	if !strings.Contains(s, "KEEP=1") {
		t.Errorf("config/.env not seeded in full:\n%s", s)
	}
	if _, err := os.Stat(filepath.Join(wt, ".env")); !os.IsNotExist(err) {
		t.Errorf("a root .env was wrongly created")
	}
}

// Magento's env is a php-array file (app/etc/env.php) nested under app/etc, and
// its base URL lives in the database so it declares no url_key. The worktree must
// seed that file so its database credentials carry across, write no root .env,
// and leave the file's values otherwise intact (no url rewrite).
func TestEnsureWorktreeEnv_seedsPhpArrayEnvFile(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())

	storeDir := config.StoreFrameworksDir()
	if err := os.MkdirAll(storeDir, 0o755); err != nil {
		t.Fatal(err)
	}
	def := "name: magish\nlabel: Magish\npublic_dir: pub\nenv:\n  file: app/etc/env.php\n  format: php-array\n  url_key: none\n"
	if err := os.WriteFile(filepath.Join(storeDir, "magish.yaml"), []byte(def), 0o644); err != nil {
		t.Fatal(err)
	}

	main := t.TempDir()
	wt := t.TempDir()
	if err := os.WriteFile(filepath.Join(main, ".lerd.yaml"), []byte("framework: magish\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(main, "app", "etc"), 0o755); err != nil {
		t.Fatal(err)
	}
	envPhp := "<?php\nreturn [\n    'db' => ['connection' => ['default' => ['host' => 'lerd-mysql', 'dbname' => 'shop']]],\n];\n"
	if err := os.WriteFile(filepath.Join(main, "app", "etc", "env.php"), []byte(envPhp), 0644); err != nil {
		t.Fatal(err)
	}
	// A stray root .env in main must not be copied across for a php-format site.
	if err := os.WriteFile(filepath.Join(main, ".env"), []byte("STRAY=1\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(wt, "app", "etc"), 0o755); err != nil {
		t.Fatal(err)
	}

	EnsureWorktreeEnv(main, wt, "feat.shop.test", false)

	vals, err := envfile.ReadPhpArray(filepath.Join(wt, "app", "etc", "env.php"))
	if err != nil {
		t.Fatalf("worktree app/etc/env.php not seeded: %v", err)
	}
	if vals["db.connection.default.host"] != "lerd-mysql" || vals["db.connection.default.dbname"] != "shop" {
		t.Errorf("database credentials not carried across: %+v", vals)
	}
	if _, err := os.Stat(filepath.Join(wt, ".env")); !os.IsNotExist(err) {
		t.Errorf("a root .env was wrongly created for a php-array site")
	}
}

// A framework whose url_key is none but which declares worktree_url_keys (Magento
// overriding its database-hosted base URL through env.php) must have each of those
// keys pointed at the worktree's own domain so it serves itself instead of
// redirecting to the parent.
func TestEnsureWorktreeEnv_writesWorktreeURLKeys(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())

	storeDir := config.StoreFrameworksDir()
	if err := os.MkdirAll(storeDir, 0o755); err != nil {
		t.Fatal(err)
	}
	def := "name: magish\nlabel: Magish\nenv:\n  file: app/etc/env.php\n  format: php-array\n  url_key: none\n  worktree_url_keys:\n    - system.default.web.unsecure.base_url\n    - system.default.web.secure.base_url\n"
	if err := os.WriteFile(filepath.Join(storeDir, "magish.yaml"), []byte(def), 0o644); err != nil {
		t.Fatal(err)
	}

	main := t.TempDir()
	wt := t.TempDir()
	if err := os.WriteFile(filepath.Join(main, ".lerd.yaml"), []byte("framework: magish\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(main, "app", "etc"), 0o755); err != nil {
		t.Fatal(err)
	}
	envPhp := "<?php\nreturn [\n    'db' => ['connection' => ['default' => ['host' => 'lerd-mysql', 'dbname' => 'shop']]],\n];\n"
	if err := os.WriteFile(filepath.Join(main, "app", "etc", "env.php"), []byte(envPhp), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(wt, "app", "etc"), 0o755); err != nil {
		t.Fatal(err)
	}

	EnsureWorktreeEnv(main, wt, "feat.shop.test", true)

	vals, err := envfile.ReadPhpArray(filepath.Join(wt, "app", "etc", "env.php"))
	if err != nil {
		t.Fatalf("worktree app/etc/env.php not seeded: %v", err)
	}
	if got := vals["system.default.web.unsecure.base_url"]; got != "https://feat.shop.test/" {
		t.Errorf("unsecure base_url = %q, want https://feat.shop.test/", got)
	}
	if got := vals["system.default.web.secure.base_url"]; got != "https://feat.shop.test/" {
		t.Errorf("secure base_url = %q, want https://feat.shop.test/", got)
	}
	// DB credentials still carry across alongside the base URL override.
	if vals["db.connection.default.dbname"] != "shop" {
		t.Errorf("database credentials not preserved: %+v", vals)
	}
}

// WordPress's env is a php-const file (wp-config.php) whose base URL key is
// WP_HOME. The worktree must seed the file and rewrite WP_HOME through the
// php-const writer, not the dotenv one.
func TestEnsureWorktreeEnv_seedsPhpConstAndRewritesURLKey(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())

	storeDir := config.StoreFrameworksDir()
	if err := os.MkdirAll(storeDir, 0o755); err != nil {
		t.Fatal(err)
	}
	def := "name: wpish\nlabel: WPish\nenv:\n  file: wp-config.php\n  url_key: WP_HOME\n  format: php-const\n"
	if err := os.WriteFile(filepath.Join(storeDir, "wpish.yaml"), []byte(def), 0o644); err != nil {
		t.Fatal(err)
	}

	main := t.TempDir()
	wt := t.TempDir()
	if err := os.WriteFile(filepath.Join(main, ".lerd.yaml"), []byte("framework: wpish\n"), 0644); err != nil {
		t.Fatal(err)
	}
	wpConfig := "<?php\ndefine('WP_HOME','http://acme.test');\ndefine('DB_NAME','wp');\n"
	if err := os.WriteFile(filepath.Join(main, "wp-config.php"), []byte(wpConfig), 0644); err != nil {
		t.Fatal(err)
	}

	EnsureWorktreeEnv(main, wt, "feat.acme.test", true)

	vals, err := envfile.ReadPhpConst(filepath.Join(wt, "wp-config.php"))
	if err != nil {
		t.Fatalf("worktree wp-config.php not seeded: %v", err)
	}
	if vals["WP_HOME"] != "https://feat.acme.test" {
		t.Errorf("WP_HOME not rewritten to worktree domain: %q", vals["WP_HOME"])
	}
	if vals["DB_NAME"] != "wp" {
		t.Errorf("DB_NAME not carried across: %q", vals["DB_NAME"])
	}
	if _, err := os.Stat(filepath.Join(wt, ".env")); !os.IsNotExist(err) {
		t.Errorf("a root .env was wrongly created for a php-const site")
	}
}

// A framework keeping its connection in one URL has no DB_DATABASE to protect, so
// the key to leave alone is that URL.
func TestEnsureWorktreeEnv_isolatedDBURLOverrideSkipped(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	main, wt := t.TempDir(), t.TempDir()
	if err := config.SaveStoreFramework(&config.Framework{
		Name:   "acme",
		Detect: []config.FrameworkRule{{File: "acme.lock"}},
		Env: config.FrameworkEnvConf{
			File: ".env.local",
			Services: map[string]config.FrameworkServiceDef{
				"mysql": {
					Detect: []config.FrameworkServiceDetect{{Key: "DATABASE_URL", ValuePrefix: "mysql"}},
					Vars:   []string{"DATABASE_URL=mysql://root:lerd@lerd-mysql:3306/{{site}}"},
				},
			},
		},
	}); err != nil {
		t.Fatal(err)
	}
	for path, body := range map[string]string{
		filepath.Join(main, "acme.lock"):  "",
		filepath.Join(main, ".env.local"): "DATABASE_URL=mysql://root:lerd@lerd-mysql:3306/shop\n",
		filepath.Join(main, ".lerd.yaml"): "env_overrides:\n  DATABASE_URL: \"mysql://root:lerd@lerd-mysql:3306/shop\"\n",
		filepath.Join(wt, "acme.lock"):    "",
		filepath.Join(wt, ".env.local"):   "DATABASE_URL=mysql://root:lerd@lerd-mysql:3306/shop_feat\n",
	} {
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := config.SetWorktreeDBIsolated(wt, true); err != nil {
		t.Fatal(err)
	}

	EnsureWorktreeEnv(main, wt, "feat.shop.test", false)

	got, err := os.ReadFile(filepath.Join(wt, ".env.local"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(got), "/shop_feat") {
		t.Errorf("isolated URL was clobbered by env_overrides:\n%s", got)
	}
}

func gitInTest(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-c", "user.email=t@t", "-c", "user.name=t"}, args...)...)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

// urlRepoWithWorktree is a site whose connection file is committed with the app's
// own default, as Yii's config/db.php is, and which lerd has since wired.
func urlRepoWithWorktree(t *testing.T) (main, wt string) {
	t.Helper()
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	main = t.TempDir()
	wt = filepath.Join(t.TempDir(), "wt")
	if err := config.SaveStoreFramework(&config.Framework{
		Name:   "acme",
		Detect: []config.FrameworkRule{{File: "acme.lock"}},
		Env: config.FrameworkEnvConf{
			File: "db.env",
			Services: map[string]config.FrameworkServiceDef{
				"mysql": {
					Detect: []config.FrameworkServiceDetect{{Key: "dsn", ValuePrefix: "mysql:"}},
					Vars:   []string{"dsn=mysql:host=lerd-mysql;dbname={{site}}"},
				},
			},
		},
	}); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{"acme.lock": "", "db.env": "dsn=mysql:host=localhost;dbname=appdefault\n"} {
		if err := os.WriteFile(filepath.Join(main, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	gitInTest(t, main, "init", "-q")
	gitInTest(t, main, "add", ".")
	gitInTest(t, main, "commit", "-qm", "base")
	gitInTest(t, main, "worktree", "add", "-q", wt, "-b", "feat")
	if err := os.WriteFile(filepath.Join(main, "db.env"), []byte("dsn=mysql:host=lerd-mysql;dbname=shop\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return main, wt
}

// The committed default is not a choice the worktree made: left there, it cannot
// reach the parent's database, and isolating it is refused.
func TestEnsureWorktreeEnv_replacesACommittedDefaultConnection(t *testing.T) {
	main, wt := urlRepoWithWorktree(t)

	EnsureWorktreeEnv(main, wt, "feat.shop.test", false)

	got, _ := os.ReadFile(filepath.Join(wt, "db.env"))
	if !strings.Contains(string(got), "host=lerd-mysql;dbname=shop") {
		t.Errorf("worktree env = %s", got)
	}
}

// A connection changed by hand in the worktree stays: that one is a choice.
func TestEnsureWorktreeEnv_leavesAConnectionChangedByHand(t *testing.T) {
	main, wt := urlRepoWithWorktree(t)
	const mine = "dsn=mysql:host=db.elsewhere;dbname=mine\n"
	if err := os.WriteFile(filepath.Join(wt, "db.env"), []byte(mine), 0o644); err != nil {
		t.Fatal(err)
	}

	EnsureWorktreeEnv(main, wt, "feat.shop.test", false)

	got, _ := os.ReadFile(filepath.Join(wt, "db.env"))
	if !strings.Contains(string(got), "host=db.elsewhere;dbname=mine") {
		t.Errorf("worktree env = %s", got)
	}
}

// An explicit template for a branch's connection is a choice too.
func TestEnsureWorktreeEnv_anEnvOverrideBeatsTheRepair(t *testing.T) {
	main, wt := urlRepoWithWorktree(t)
	yaml := "env_overrides:\n  dsn: \"mysql:host=branch.example;dbname={{branch}}\"\n"
	if err := os.WriteFile(filepath.Join(main, ".lerd.yaml"), []byte(yaml), 0o644); err != nil {
		t.Fatal(err)
	}

	EnsureWorktreeEnv(main, wt, "feat.shop.test", false)

	got, _ := os.ReadFile(filepath.Join(wt, "db.env"))
	if !strings.Contains(string(got), "host=branch.example;dbname=feat") {
		t.Errorf("worktree env = %s", got)
	}
}

// Yii keeps its login beside the dsn, and a server without the login is no use.
func TestEnsureWorktreeEnv_bringsTheLoginAlongInAPHPArray(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	main := t.TempDir()
	wt := filepath.Join(t.TempDir(), "wt")
	if err := config.SaveStoreFramework(&config.Framework{
		Name:   "acme",
		Detect: []config.FrameworkRule{{File: "acme.lock"}},
		Env: config.FrameworkEnvConf{
			File:   "config/db.php",
			Format: "php-array",
			URLKey: "none",
			Services: map[string]config.FrameworkServiceDef{
				"mysql": {
					Detect: []config.FrameworkServiceDetect{{Key: "dsn", ValuePrefix: "mysql:"}},
					Vars:   []string{"dsn=mysql:host=lerd-mysql;dbname={{site}}", "username=root", "password=lerd"},
				},
			},
		},
	}); err != nil {
		t.Fatal(err)
	}
	php := func(host, db, user, pass string) string {
		return "<?php\nreturn [\n    'dsn' => 'mysql:host=" + host + ";dbname=" + db + "',\n    'username' => '" + user + "',\n    'password' => '" + pass + "',\n];\n"
	}
	if err := os.MkdirAll(filepath.Join(main, "config"), 0o755); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{"acme.lock": "", "config/db.php": php("localhost", "appdefault", "scaffold", "")} {
		if err := os.WriteFile(filepath.Join(main, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	gitInTest(t, main, "init", "-q")
	gitInTest(t, main, "add", ".")
	gitInTest(t, main, "commit", "-qm", "base")
	gitInTest(t, main, "worktree", "add", "-q", wt, "-b", "feat")
	if err := os.WriteFile(filepath.Join(main, "config/db.php"), []byte(php("lerd-mysql", "shop", "root", "lerd")), 0o644); err != nil {
		t.Fatal(err)
	}

	EnsureWorktreeEnv(main, wt, "feat.shop.test", false)

	got, _ := os.ReadFile(filepath.Join(wt, "config/db.php"))
	for _, want := range []string{"host=lerd-mysql;dbname=shop", "'username' => 'root'", "'password' => 'lerd'"} {
		if !strings.Contains(string(got), want) {
			t.Errorf("lacks %s:\n%s", want, got)
		}
	}
}

// A worktree that starts its own queue gets the framework's worker_env, so its
// jobs stop landing where the parent's worker takes them.
func TestApplyWorktreeWorkerEnv_writesTemplatesIntoWorktreeEnv(t *testing.T) {
	main := t.TempDir()
	wt := t.TempDir()
	if err := os.WriteFile(filepath.Join(wt, ".env"), []byte("APP_URL=http://feat-a.acme.test\nREDIS_HOST=lerd-redis\n"), 0644); err != nil {
		t.Fatal(err)
	}

	err := ApplyWorktreeWorkerEnv(main, wt, "feat-a.acme.test", false, map[string]string{
		"REDIS_PREFIX":   "{{branch}}_database_",
		"HORIZON_PREFIX": "{{branch}}_horizon:",
	})
	if err != nil {
		t.Fatal(err)
	}
	r := envfile.Reader(filepath.Join(wt, ".env"), "dotenv")
	if got := r("REDIS_PREFIX"); got != "feat-a_database_" {
		t.Errorf("REDIS_PREFIX = %q, want feat-a_database_", got)
	}
	if got := r("HORIZON_PREFIX"); got != "feat-a_horizon:" {
		t.Errorf("HORIZON_PREFIX = %q, want feat-a_horizon:", got)
	}
	if got := r("REDIS_HOST"); got != "lerd-redis" {
		t.Errorf("REDIS_HOST = %q, other keys must stay", got)
	}
}

// The project's own env_overrides decide a key it names.
func TestApplyWorktreeWorkerEnv_projectOverrideWins(t *testing.T) {
	main := t.TempDir()
	wt := t.TempDir()
	if err := os.WriteFile(filepath.Join(main, ".lerd.yaml"), []byte("env_overrides:\n  REDIS_PREFIX: mine_\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wt, ".env"), []byte("REDIS_PREFIX=mine_\n"), 0644); err != nil {
		t.Fatal(err)
	}

	if err := ApplyWorktreeWorkerEnv(main, wt, "feat-a.acme.test", false, map[string]string{"REDIS_PREFIX": "{{branch}}_"}); err != nil {
		t.Fatal(err)
	}
	if got := envfile.Reader(filepath.Join(wt, ".env"), "dotenv")("REDIS_PREFIX"); got != "mine_" {
		t.Errorf("REDIS_PREFIX = %q, the project's override must win", got)
	}
}

// A placeholder this lerd does not know is refused by name, never written raw.
func TestApplyWorktreeWorkerEnv_refusesUnknownPlaceholder(t *testing.T) {
	main := t.TempDir()
	wt := t.TempDir()
	if err := os.WriteFile(filepath.Join(wt, ".env"), []byte("APP_URL=x\n"), 0644); err != nil {
		t.Fatal(err)
	}

	err := ApplyWorktreeWorkerEnv(main, wt, "feat-a.acme.test", false, map[string]string{"REDIS_PREFIX": "{{tenant}}_"})
	if err == nil || !strings.Contains(err.Error(), "{{tenant}}") {
		t.Fatalf("err = %v, want a refusal naming {{tenant}}", err)
	}
	if got := envfile.Reader(filepath.Join(wt, ".env"), "dotenv")("REDIS_PREFIX"); got != "" {
		t.Errorf("REDIS_PREFIX = %q, nothing may be written", got)
	}
}

// Securing or renaming a site rewrites each worktree's URL in the same pass,
// so the value env_overrides gives it must come out of that pass, not wait
// for the watcher to restore it.
func TestSyncWorktreeURL_keepsEnvOverridesURL(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	main := t.TempDir()
	wt := t.TempDir()
	if err := os.WriteFile(filepath.Join(main, ".env"), []byte("APP_URL=http://acme.test\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(main, ".lerd.yaml"), []byte("env_overrides:\n  APP_URL: \"{{scheme}}://app.{{domain}}\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wt, ".env"), []byte("APP_URL=http://app.feat-a.acme.test\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := SyncWorktreeURL(main, wt, "feat-a.acme.test", true); err != nil {
		t.Fatal(err)
	}

	got, _ := os.ReadFile(filepath.Join(wt, ".env"))
	if !strings.Contains(string(got), "APP_URL=https://app.feat-a.acme.test\n") {
		t.Errorf("APP_URL lost its env_overrides value:\n%s", got)
	}
}

// A URL the worktree's own .env.lerd_override pins survives a secure or domain
// change, as it does in the main checkout.
func TestSyncWorktreeURL_keepsTheLerdOverrideURL(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	main := t.TempDir()
	wt := t.TempDir()
	if err := os.WriteFile(filepath.Join(main, ".env"), []byte("APP_URL=http://acme.test\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wt, ".env"), []byte("APP_URL=http://localhost:8000\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wt, ".env.lerd_override"), []byte("APP_URL=http://localhost:8000\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := SyncWorktreeURL(main, wt, "feat-a.acme.test", true); err != nil {
		t.Fatal(err)
	}

	got, _ := os.ReadFile(filepath.Join(wt, ".env"))
	if !strings.Contains(string(got), "APP_URL=http://localhost:8000\n") {
		t.Errorf("APP_URL lost its .env.lerd_override value:\n%s", got)
	}
}
