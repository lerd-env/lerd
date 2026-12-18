package cli

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/geodro/lerd/internal/config"
)

// writeProject writes a minimal .lerd.yaml at dir with the given AppURL.
func writeProject(t *testing.T, dir, appURL string) {
	t.Helper()
	body := ""
	if appURL != "" {
		body = "app_url: " + appURL + "\n"
	}
	if err := os.WriteFile(filepath.Join(dir, ".lerd.yaml"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestResolveAppURL(t *testing.T) {
	t.Run(".lerd.yaml beats sites.yaml beats default", func(t *testing.T) {
		dir := t.TempDir()
		writeProject(t, dir, "https://from-project.test")
		site := &config.Site{AppURL: "https://from-sites.test"}
		got := resolveAppURL(dir, site)
		if got != "https://from-project.test" {
			t.Errorf("expected project value to win, got %q", got)
		}
	})

	t.Run("sites.yaml used when .lerd.yaml has no app_url", func(t *testing.T) {
		dir := t.TempDir()
		writeProject(t, dir, "") // .lerd.yaml exists but no app_url
		site := &config.Site{AppURL: "https://from-sites.test"}
		got := resolveAppURL(dir, site)
		if got != "https://from-sites.test" {
			t.Errorf("expected sites.yaml value, got %q", got)
		}
	})

	t.Run("sites.yaml used when no .lerd.yaml exists", func(t *testing.T) {
		dir := t.TempDir() // no .lerd.yaml
		site := &config.Site{AppURL: "https://from-sites.test"}
		got := resolveAppURL(dir, site)
		if got != "https://from-sites.test" {
			t.Errorf("expected sites.yaml value, got %q", got)
		}
	})

	t.Run("falls through to default generator when neither override is set", func(t *testing.T) {
		dir := t.TempDir() // no .lerd.yaml
		site := &config.Site{}
		// siteURL() reads the global registry; for an unregistered tempdir
		// it returns "", which is exactly the "leave APP_URL alone" signal.
		if got := resolveAppURL(dir, site); got != "" {
			t.Errorf("expected empty fallback for unregistered path, got %q", got)
		}
	})

	t.Run("nil site falls through to project then default", func(t *testing.T) {
		dir := t.TempDir()
		writeProject(t, dir, "https://only-project.test")
		got := resolveAppURL(dir, nil)
		if got != "https://only-project.test" {
			t.Errorf("expected project value with nil site, got %q", got)
		}
	})

	t.Run("whitespace in stored value is trimmed", func(t *testing.T) {
		dir := t.TempDir()
		writeProject(t, dir, "  https://padded.test  ")
		got := resolveAppURL(dir, nil)
		if got != "https://padded.test" {
			t.Errorf("expected trimmed value, got %q", got)
		}
	})
}

func TestS3BucketName(t *testing.T) {
	cases := []struct {
		in, want string
	}{
		{"admin_starlane", "admin-starlane"},
		{"Admin_Starlane", "admin-starlane"},
		{"my-app", "my-app"},
		{"MyApp 2", "myapp-2"},
		{"my.bucket.v2", "my.bucket.v2"},
		{"  ___  ", "lerd"},
		{"", "lerd"},
		{"--app--", "app"},
	}
	for _, tc := range cases {
		if got := s3BucketName(tc.in); got != tc.want {
			t.Errorf("s3BucketName(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}

	long := strings.Repeat("a", 80)
	if got := s3BucketName(long); len(got) != 63 {
		t.Errorf("long input should be clamped to 63, got %d", len(got))
	}
}

func TestApplySiteHandleBucket(t *testing.T) {
	ctx := siteTemplateCtx{site: "admin_starlane", bucket: "admin-starlane"}
	got := applySiteHandle("AWS_BUCKET={{bucket}}", ctx)
	if got != "AWS_BUCKET=admin-starlane" {
		t.Errorf("expected sanitised bucket, got %q", got)
	}
	gotSite := applySiteHandle("DB_DATABASE={{site}}", ctx)
	if gotSite != "DB_DATABASE=admin_starlane" {
		t.Errorf("{{site}} should preserve underscores, got %q", gotSite)
	}
}

func TestUserPickedDBFromYAML(t *testing.T) {
	for _, tc := range []struct {
		name string
		yaml map[string]bool
		want bool
	}{
		{"empty", map[string]bool{}, false},
		{"sqlite", map[string]bool{"sqlite": true}, true},
		{"mysql builtin", map[string]bool{"mysql": true}, true},
		{"postgres builtin", map[string]bool{"postgres": true}, true},
		{"redis only", map[string]bool{"redis": true}, false},
		{"redis plus mysql", map[string]bool{"redis": true, "mysql": true}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := userPickedDBFromYAML(tc.yaml); got != tc.want {
				t.Errorf("userPickedDBFromYAML(%v) = %v, want %v", tc.yaml, got, tc.want)
			}
		})
	}
}

func TestUserPickedDBFromYAML_CustomFamilyMember(t *testing.T) {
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
	if !userPickedDBFromYAML(map[string]bool{"postgres-pgvector": true}) {
		t.Errorf("userPickedDBFromYAML should count postgres-pgvector as a picked DB via Family=postgres")
	}
}

func TestBuildDatabaseOptions_IncludesInstalledFamilyAlternates(t *testing.T) {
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
	// No framework, so nothing has declared that SQLite does not apply.
	options, nameSet := buildDatabaseOptions(nil)
	if !nameSet["sqlite"] || !nameSet["mysql"] || !nameSet["postgres"] {
		t.Errorf("buildDatabaseOptions must always include the built-in trio, got %v", nameSet)
	}
	if !nameSet["postgres-pgvector"] {
		t.Errorf("buildDatabaseOptions must surface installed postgres-family alternate, got %v", nameSet)
	}
	foundPgvector := false
	for _, opt := range options {
		if opt.Value == "postgres-pgvector" {
			foundPgvector = true
			break
		}
	}
	if !foundPgvector {
		t.Errorf("buildDatabaseOptions must offer postgres-pgvector as a selectable option")
	}
}

func TestShouldApplyService(t *testing.T) {
	for _, tc := range []struct {
		name         string
		svc          string
		detected     bool
		picked       bool
		userPickedDB bool
		valkeyPicked bool
		want         bool
	}{
		// Regression: fresh Laravel project, user picks mysql in `lerd init`.
		// Existing .env still says DB_CONNECTION=sqlite, so detection misses.
		// The .lerd.yaml pick must still cause mysql vars to be applied.
		{"mysql picked, not detected", "mysql", false, true, true, false, true},

		// Detection-driven application keeps working when the user did not
		// pre-pick a DB (e.g. an imported Sail project where .env already
		// references mysql).
		{"mysql detected, no yaml", "mysql", true, false, false, false, true},

		// User picked postgres but .env mentions mysql — don't reapply mysql
		// on top of postgres, otherwise switching DBs via the wizard silently
		// keeps the old credentials.
		{"mysql detected, postgres picked", "mysql", true, false, true, false, false},

		// Non-DB services aren't affected by the userPickedDB guard.
		{"redis detected", "redis", true, false, true, false, true},
		{"redis picked", "redis", false, true, false, false, true},
		{"redis neither", "redis", false, false, false, false, false},

		// Postgres mirror of the mysql cases.
		{"postgres picked, not detected", "postgres", false, true, true, false, true},
		{"postgres detected, mysql picked", "postgres", true, false, true, false, false},

		// Valkey is a redis replacement: a redis-shaped .env must not reapply
		// the built-in redis when the project picked valkey.
		{"redis detected, valkey picked", "redis", true, false, false, true, false},

		// ...unless redis itself is also explicitly picked alongside valkey.
		{"redis picked, valkey picked", "redis", false, true, false, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := shouldApplyService(tc.svc, tc.detected, tc.picked, tc.userPickedDB, tc.valkeyPicked)
			if got != tc.want {
				t.Errorf("shouldApplyService(%q, det=%v, picked=%v, userPickedDB=%v, valkeyPicked=%v) = %v, want %v",
					tc.svc, tc.detected, tc.picked, tc.userPickedDB, tc.valkeyPicked, got, tc.want)
			}
		})
	}
}

// TestConsoleExecArgs guards that key generation runs the framework's own
// console binary, not a hardcoded "artisan". CodeIgniter (spark) was the first
// store framework to define key_generation on a non-artisan console, which is
// what surfaced the original bug.
func TestConsoleExecArgs(t *testing.T) {
	for _, tc := range []struct {
		name    string
		console string
		want    string // the console binary expected in the exec args
	}{
		{"codeigniter uses spark", "spark", "spark"},
		{"laravel uses artisan", "artisan", "artisan"},
		{"empty console falls back to artisan", "", "artisan"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := consoleExecArgs("/proj", "8.4", tc.console, "key:generate")
			want := []string{"exec", "-i", "-w", "/proj", "lerd-php84-fpm", "php", tc.want, "key:generate"}
			if strings.Join(got, " ") != strings.Join(want, " ") {
				t.Errorf("consoleExecArgs(console=%q) = %v, want %v", tc.console, got, want)
			}
		})
	}
}

// ── host-proxy env rewriting ──────────────────────────────────────────────────

func TestSplitHostContainerPort(t *testing.T) {
	cases := []struct {
		in         string
		host, cont string
		ok         bool
	}{
		{"3411:3306", "3411", "3306", true},
		{"6379:6379", "6379", "6379", true},
		{"127.0.0.1:3411:3306", "3411", "3306", true},
		{"3411:3306/tcp", "3411", "3306", true},
		{"3306", "", "", false},
		{"", "", "", false},
	}
	for _, c := range cases {
		host, cont, ok := splitHostContainerPort(c.in)
		if host != c.host || cont != c.cont || ok != c.ok {
			t.Errorf("splitHostContainerPort(%q) = (%q,%q,%v), want (%q,%q,%v)", c.in, host, cont, ok, c.host, c.cont, c.ok)
		}
	}
}

func TestApplyHostProxyEnv_rewritesHostAndPort(t *testing.T) {
	// mariadb: container 3306 publishes on host 3411.
	updates := map[string]string{
		"DB_HOST":     "lerd-mariadb-11",
		"DB_PORT":     "3306",
		"DB_DATABASE": "flowmeter",
		"REDIS_HOST":  "lerd-redis",
		"REDIS_PORT":  "6379",
		"APP_URL":     "https://flowmeter.test",
		"APP_NAME":    "ecom",
	}
	applyHostProxyEnv(updates, map[string]string{"3306": "3411", "6379": "6379"})

	if updates["DB_HOST"] != "127.0.0.1" {
		t.Errorf("DB_HOST = %q, want 127.0.0.1", updates["DB_HOST"])
	}
	if updates["REDIS_HOST"] != "127.0.0.1" {
		t.Errorf("REDIS_HOST = %q, want 127.0.0.1", updates["REDIS_HOST"])
	}
	if updates["DB_PORT"] != "3411" {
		t.Errorf("DB_PORT = %q, want 3411 (published host port)", updates["DB_PORT"])
	}
	if updates["REDIS_PORT"] != "6379" {
		t.Errorf("REDIS_PORT = %q, want 6379 (unchanged when host==container)", updates["REDIS_PORT"])
	}
	// Non-service values must be left alone.
	if updates["DB_DATABASE"] != "flowmeter" {
		t.Errorf("DB_DATABASE was mangled: %q", updates["DB_DATABASE"])
	}
	if updates["APP_URL"] != "https://flowmeter.test" {
		t.Errorf("APP_URL was mangled: %q", updates["APP_URL"])
	}
	if updates["APP_NAME"] != "ecom" {
		t.Errorf("APP_NAME was mangled: %q", updates["APP_NAME"])
	}
}

func TestApplyHostProxyEnv_rewritesEmbeddedUrlHosts(t *testing.T) {
	// Services configured via a URL (mongo, elasticsearch, …) carry the container
	// hostname inside the value; the host must be rewritten to loopback and the
	// embedded port remapped, while credentials and path survive.
	updates := map[string]string{
		"MONGO_DSN":         "mongodb://root:lerd@lerd-mongo:27017/site?authSource=admin",
		"ELASTICSEARCH_URL": "http://lerd-elasticsearch:9200",
		"DB_PORT":           "3306",
	}
	applyHostProxyEnv(updates, map[string]string{"27017": "27017", "9200": "9200", "3306": "3411"})

	if got := updates["MONGO_DSN"]; got != "mongodb://root:lerd@127.0.0.1:27017/site?authSource=admin" {
		t.Errorf("MONGO_DSN = %q", got)
	}
	if got := updates["ELASTICSEARCH_URL"]; got != "http://127.0.0.1:9200" {
		t.Errorf("ELASTICSEARCH_URL = %q", got)
	}
	// A standalone *_PORT with no host token is still remapped.
	if got := updates["DB_PORT"]; got != "3411" {
		t.Errorf("DB_PORT = %q, want 3411", got)
	}
}

func TestApplyHostProxyEnv_leavesNonConnectionKeysAlone(t *testing.T) {
	// A value carrying a "lerd-" token in a key that is NOT a connection target
	// must survive untouched — only host/port/url/dsn/endpoint keys get rewritten.
	updates := map[string]string{
		"APP_NAME":     "lerd-demo",                    // not a conn key: keep
		"CACHE_PREFIX": "lerd-cache",                   // not a conn key: keep
		"DB_HOST":      "lerd-mariadb",                 // conn key: rewrite to loopback
		"MONGO_DSN":    "mongodb://lerd-mongo:27017/x", // conn key: rewrite host
	}
	applyHostProxyEnv(updates, map[string]string{"27017": "27017"})

	if updates["APP_NAME"] != "lerd-demo" {
		t.Errorf("APP_NAME mangled: %q", updates["APP_NAME"])
	}
	if updates["CACHE_PREFIX"] != "lerd-cache" {
		t.Errorf("CACHE_PREFIX mangled: %q", updates["CACHE_PREFIX"])
	}
	if updates["DB_HOST"] != "127.0.0.1" {
		t.Errorf("DB_HOST = %q, want 127.0.0.1", updates["DB_HOST"])
	}
	if updates["MONGO_DSN"] != "mongodb://127.0.0.1:27017/x" {
		t.Errorf("MONGO_DSN = %q", updates["MONGO_DSN"])
	}
}

func TestApplyHostProxyEnv_leavesDomainsNamingLerdAlone(t *testing.T) {
	updates := map[string]string{
		"APP_URL":       "https://feature-lerd-fix.acme.test",
		"ASSET_URL":     "https://lerd-demo.test/build",
		"MAIL_HOST":     "smtp.lerd-mail.example.com",
		"REDIS_URL":     "redis://lerd-redis:6379,lerd-redis:6380",
		"SEARCH_HOST":   "lerd_meili",
		"VITE_APP_URL":  "http://my-lerd-app.test:5173",
		"DATABASE_URL":  "mysql://root:lerd@lerd-mysql:3306/app",
		"MEMCACHED_URL": "lerd-memcached",
	}
	applyHostProxyEnv(updates, map[string]string{"6379": "6379", "6380": "6380", "3306": "3411"})

	want := map[string]string{
		"APP_URL":       "https://feature-lerd-fix.acme.test",
		"ASSET_URL":     "https://lerd-demo.test/build",
		"MAIL_HOST":     "smtp.lerd-mail.example.com",
		"REDIS_URL":     "redis://127.0.0.1:6379,127.0.0.1:6380",
		"SEARCH_HOST":   "lerd_meili",
		"VITE_APP_URL":  "http://my-lerd-app.test:5173",
		"DATABASE_URL":  "mysql://root:lerd@127.0.0.1:3411/app",
		"MEMCACHED_URL": "127.0.0.1",
	}
	for k, v := range want {
		if updates[k] != v {
			t.Errorf("%s = %q, want %q", k, updates[k], v)
		}
	}
}

func TestRewriteEnvForHostProxy_usesPresetPorts(t *testing.T) {
	// postgres + redis are default presets resolvable from the embedded YAML,
	// so the full path (preset lookup -> port map -> rewrite) works offline.
	// Isolate the config dir so a real install's published-port override (e.g.
	// redis shifted to 6380 when the host owns 6379) cannot leak into the lookup.
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	updates := map[string]string{
		"DB_HOST":    "lerd-postgres",
		"DB_PORT":    "5432",
		"REDIS_HOST": "lerd-redis",
		"REDIS_PORT": "6379",
	}
	rewriteEnvForHostProxy(updates, []string{"postgres", "redis"})
	if updates["DB_HOST"] != "127.0.0.1" || updates["REDIS_HOST"] != "127.0.0.1" {
		t.Errorf("hosts not rewritten to loopback: %+v", updates)
	}
	if updates["DB_PORT"] != "5432" || updates["REDIS_PORT"] != "6379" {
		t.Errorf("ports changed unexpectedly: %+v", updates)
	}
}

// magentoLikeFramework mirrors the shape of a framework whose env file is not
// dotenv: it maps mysql/redis under its own nested keys.
func magentoLikeFramework() *config.Framework {
	return &config.Framework{
		Name: "magento",
		Env: config.FrameworkEnvConf{
			File:   "app/etc/env.php",
			Format: "php-array",
			Services: map[string]config.FrameworkServiceDef{
				"mysql": {Vars: []string{
					"db.connection.default.host=lerd-mysql",
					"db.connection.default.dbname={{site}}",
					"db.connection.default.username=root",
					"db.connection.default.password=lerd",
				}},
				"redis": {Vars: []string{
					`cache.frontend.default.backend=Magento\Framework\Cache\Backend\Redis`,
					"cache.frontend.default.backend_options.server=lerd-redis",
					"cache.frontend.default.backend_options.port=6379",
				}},
				"opensearch": {Vars: []string{
					"system.default.catalog.search.opensearch_server_hostname=lerd-opensearch",
				}},
			},
		},
	}
}

func TestFrameworkServiceRole(t *testing.T) {
	fw := magentoLikeFramework()
	for _, tc := range []struct {
		name     string
		svc      *config.CustomService
		wantRole string
		wantOK   bool
	}{
		{"exact name", &config.CustomService{Name: "mysql"}, "mysql", true},
		{"declared drop-in", &config.CustomService{Name: "mariadb-11-8", EnvRole: "mysql"}, "mysql", true},
		{"drop-in across families", &config.CustomService{Name: "valkey", Family: "valkey", EnvRole: "redis"}, "redis", true},
		{"same family alternate", &config.CustomService{Name: "mysql-5-7", Family: "mysql"}, "mysql", true},
		{"versioned alternate of the mapped preset", &config.CustomService{Name: "opensearch-2-19", Preset: "opensearch"}, "opensearch", true},
		{"unmapped service", &config.CustomService{Name: "typesense", Family: "typesense"}, "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			role, ok := frameworkServiceRole(fw, tc.svc)
			if role != tc.wantRole || ok != tc.wantOK {
				t.Errorf("got %q/%v, want %q/%v", role, ok, tc.wantRole, tc.wantOK)
			}
		})
	}
}

// symfonyLikeFramework is a dotenv framework whose keys are NOT the preset's
// Laravel-shaped DB_* ones, so its own mapping has to win over them.
func symfonyLikeFramework() *config.Framework {
	return &config.Framework{
		Name: "symfony",
		Env: config.FrameworkEnvConf{
			File:   ".env.local",
			Format: "dotenv",
			Services: map[string]config.FrameworkServiceDef{
				"mysql": {Vars: []string{"DATABASE_URL=mysql://root:lerd@lerd-mysql:3306/{{site}}"}},
			},
		},
	}
}

// mariadb and valkey must resolve their role even on an install whose service
// store predates env_role, or the alternate would silently go unwired.
func TestFrameworkServiceRole_ResolvesWithoutTheStoreField(t *testing.T) {
	fw := magentoLikeFramework()
	for _, tc := range []struct {
		name string
		svc  *config.CustomService
		want string
	}{
		{"mariadb without env_role", &config.CustomService{Name: "mariadb-11-8", Family: "mariadb"}, "mysql"},
		{"valkey without env_role", &config.CustomService{Name: "valkey", Family: "valkey"}, "redis"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			role, ok := frameworkServiceRole(fw, tc.svc)
			if !ok || role != tc.want {
				t.Errorf("got %q/%v, want %q/true", role, ok, tc.want)
			}
		})
	}
}

// A drop-in is protocol-compatible with the service it replaces, so re-pointing the
// framework's wiring at it is a container swap and nothing else.
func TestFrameworkVarsForAlternate_SwapsTheContainerOnly(t *testing.T) {
	mariadb := &config.CustomService{Name: "mariadb-11-8", EnvRole: "mysql"}
	got := frameworkVarsForAlternate(magentoLikeFramework(), "mysql", mariadb)
	want := []string{
		"db.connection.default.host=lerd-mariadb-11-8",
		"db.connection.default.dbname={{site}}",
		"db.connection.default.username=root",
		"db.connection.default.password=lerd",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("got:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	// No dotenv key leaks into the php-array key space.
	for _, kv := range got {
		if strings.HasPrefix(kv, "DB_") {
			t.Errorf("dotenv key %q must never reach a php-array env file", kv)
		}
	}
}

// The redis role's container name must not bite into an unrelated value that merely
// contains the word "redis" (Magento names a PHP class there).
func TestFrameworkVarsForAlternate_LeavesUnrelatedValuesAlone(t *testing.T) {
	valkey := &config.CustomService{Name: "valkey", Family: "valkey", EnvRole: "redis"}
	got := frameworkVarsForAlternate(magentoLikeFramework(), "redis", valkey)
	joined := strings.Join(got, "\n")
	if !strings.Contains(joined, "backend_options.server=lerd-valkey") {
		t.Errorf("the redis container was not swapped: %s", joined)
	}
	if !strings.Contains(joined, `backend=Magento\Framework\Cache\Backend\Redis`) {
		t.Errorf("an unrelated value was rewritten: %s", joined)
	}
	if !strings.Contains(joined, "backend_options.port=6379") {
		t.Errorf("the port must not move for a drop-in: %s", joined)
	}
}

// A framework may leave keys to the preset: Laravel's redis block sets the host but
// not the cache, session and queue drivers valkey switches on, and wiring valkey
// through that block must not drop them. Laravel knows all three: they are the keys
// its own redis detect rules watch.
func TestPresetVarsBeyond(t *testing.T) {
	frameworkVars := []string{"REDIS_HOST=lerd-valkey", "REDIS_PORT=6379", "REDIS_PASSWORD="}
	presetVars := []string{
		"REDIS_HOST=lerd-valkey", "REDIS_PORT=6379", "REDIS_PASSWORD=null",
		"CACHE_STORE=redis", "SESSION_DRIVER=redis", "QUEUE_CONNECTION=redis",
	}
	known := map[string]bool{
		"REDIS_HOST": true, "REDIS_PORT": true, "REDIS_PASSWORD": true,
		"CACHE_STORE": true, "SESSION_DRIVER": true, "QUEUE_CONNECTION": true,
	}
	got := presetVarsBeyond(presetVars, frameworkVars, known)
	want := []string{"CACHE_STORE=redis", "SESSION_DRIVER=redis", "QUEUE_CONNECTION=redis"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("got %v, want %v", got, want)
	}
	// A key the framework declares stays the framework's, so REDIS_PASSWORD keeps the
	// value Laravel uses for its own redis rather than the preset's.
	for _, kv := range got {
		if strings.HasPrefix(kv, "REDIS_PASSWORD") {
			t.Errorf("a framework-declared key must not be overridden by the preset: %q", kv)
		}
	}
}

// A preset publishes its connection under Laravel's key names. Spilling those onto a
// framework that never names them writes keys the app cannot read: this is what put
// six DB_* keys in a Symfony .env beside the DATABASE_URL it actually reads.
func TestPresetVarsBeyond_DropsKeysTheFrameworkNeverNames(t *testing.T) {
	known := frameworkKnownKeys(symfonyLikeFramework()) // DATABASE_URL only
	got := presetVarsBeyond(
		[]string{"DB_CONNECTION=mysql", "DB_HOST=lerd-mariadb-11-8", "DB_DATABASE=lerd"},
		[]string{"DATABASE_URL=mysql://root:lerd@lerd-mariadb-11-8:3306/{{site}}"},
		known,
	)
	if len(got) != 0 {
		t.Errorf("Laravel-shaped keys leaked into a framework that never names them: %v", got)
	}
}

// The vocabulary is the whole definition, not just the role being wired: Laravel names
// the redis drivers in its detect rules, never in its vars.
func TestFrameworkKnownKeys_CoversVarsAndDetectRules(t *testing.T) {
	fw := &config.Framework{Env: config.FrameworkEnvConf{
		Services: map[string]config.FrameworkServiceDef{
			"redis": {
				Detect: []config.FrameworkServiceDetect{{Key: "CACHE_STORE", ValuePrefix: "redis"}},
				Vars:   []string{"REDIS_HOST=lerd-redis"},
			},
		},
	}}
	known := frameworkKnownKeys(fw)
	for _, k := range []string{"REDIS_HOST", "CACHE_STORE"} {
		if !known[k] {
			t.Errorf("%q must be in the framework's vocabulary", k)
		}
	}
	if known["DB_CONNECTION"] {
		t.Error("a key the definition never names must not be known")
	}
}

// A drop-in on a framework whose keys are not Laravel-shaped gets the framework's
// own mapping, re-pointed at its container. Drupal is the shape that matters: its
// keys are flat, so nothing but the mapping tells them apart from a preset's.
func TestFrameworkVarsForAlternate_NonLaravelDotenvFramework(t *testing.T) {
	drupal := &config.Framework{
		Name: "drupal",
		Env: config.FrameworkEnvConf{File: ".env", Format: "dotenv",
			Services: map[string]config.FrameworkServiceDef{
				"mysql": {Vars: []string{
					"DB_DRIVER=mysql", "DB_HOST=lerd-mysql", "DB_PORT=3306",
					"DB_NAME={{site}}", "DB_USER=root", "DB_PASSWORD=lerd",
				}},
			}},
	}
	got := frameworkVarsForAlternate(drupal, "mysql", &config.CustomService{Name: "mariadb-11-8", EnvRole: "mysql"})
	joined := strings.Join(got, "\n")
	if !strings.Contains(joined, "DB_HOST=lerd-mariadb-11-8") {
		t.Errorf("the container was not swapped: %s", joined)
	}
	for _, key := range []string{"DB_DRIVER=", "DB_NAME=", "DB_USER="} {
		if !strings.Contains(joined, key) {
			t.Errorf("the framework's own key %q must survive: %s", key, joined)
		}
	}
}

// A drop-in on a framework whose keys are its own gets that framework's mapping and
// nothing else. Symfony reads DATABASE_URL; the preset's six Laravel-shaped DB_* keys
// are ones it cannot read, and writing them beside DATABASE_URL is the noise this
// whole path exists to stop.
func TestWiredVarsFor_DropInGetsOnlyWhatTheFrameworkReads(t *testing.T) {
	fw := symfonyLikeFramework()
	mariadb := &config.CustomService{
		Name: "mariadb-11-8", EnvRole: "mysql",
		EnvVars: []string{
			"DB_CONNECTION=mysql", "DB_HOST=lerd-mariadb-11-8", "DB_PORT=3306",
			"DB_DATABASE=lerd", "DB_USERNAME=root", "DB_PASSWORD=lerd",
		},
	}
	got := wiredVarsFor(fw, mariadb, "mysql", frameworkKnownKeys(fw), true, false, false)
	want := []string{"DATABASE_URL=mysql://root:lerd@lerd-mariadb-11-8:3306/{{site}}"}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("got %v, want %v", got, want)
	}
}

// The same drop-in on Laravel keeps every key, because Laravel's mapping names them
// all itself. The rule must not cost a Laravel project anything.
func TestWiredVarsFor_LaravelDropInKeepsItsMapping(t *testing.T) {
	fw := &config.Framework{Env: config.FrameworkEnvConf{
		Format: "dotenv",
		Services: map[string]config.FrameworkServiceDef{
			"mysql": {Vars: []string{
				"DB_CONNECTION=mysql", "DB_HOST=lerd-mysql", "DB_PORT=3306",
				"DB_DATABASE={{site}}", "DB_USERNAME=root", "DB_PASSWORD=lerd",
			}},
		},
	}}
	mariadb := &config.CustomService{Name: "mariadb-11-8", EnvRole: "mysql"}
	got := wiredVarsFor(fw, mariadb, "mysql", frameworkKnownKeys(fw), true, false, false)
	joined := strings.Join(got, "\n")
	if !strings.Contains(joined, "DB_HOST=lerd-mariadb-11-8") {
		t.Errorf("the container was not swapped: %s", joined)
	}
	for _, k := range []string{"DB_CONNECTION=", "DB_DATABASE=", "DB_USERNAME=", "DB_PASSWORD="} {
		if !strings.Contains(joined, k) {
			t.Errorf("Laravel's own key %q must survive: %s", k, joined)
		}
	}
}

// Valkey on Laravel is the case the spillover exists for: the redis block sets the
// host but not the drivers, and Laravel names all three in its detect rules.
func TestWiredVarsFor_ValkeyKeepsTheDriversLaravelKnows(t *testing.T) {
	fw := &config.Framework{Env: config.FrameworkEnvConf{
		Format: "dotenv",
		Services: map[string]config.FrameworkServiceDef{
			"redis": {
				Detect: []config.FrameworkServiceDetect{
					{Key: "CACHE_STORE", ValuePrefix: "redis"},
					{Key: "SESSION_DRIVER", ValuePrefix: "redis"},
					{Key: "QUEUE_CONNECTION", ValuePrefix: "redis"},
				},
				Vars: []string{"REDIS_HOST=lerd-redis", "REDIS_PORT=6379", "REDIS_PASSWORD="},
			},
		},
	}}
	valkey := &config.CustomService{
		Name: "valkey", Family: "valkey", EnvRole: "redis",
		EnvVars: []string{
			"REDIS_HOST=lerd-valkey", "REDIS_PORT=6379", "REDIS_PASSWORD=null",
			"CACHE_STORE=redis", "SESSION_DRIVER=redis", "QUEUE_CONNECTION=redis",
		},
	}
	joined := strings.Join(wiredVarsFor(fw, valkey, "redis", frameworkKnownKeys(fw), true, false, false), "\n")
	if !strings.Contains(joined, "REDIS_HOST=lerd-valkey") {
		t.Errorf("the container was not swapped: %s", joined)
	}
	for _, k := range []string{"CACHE_STORE=redis", "SESSION_DRIVER=redis", "QUEUE_CONNECTION=redis"} {
		if !strings.Contains(joined, k) {
			t.Errorf("valkey switches %q on and Laravel reads it, so it must survive: %s", k, joined)
		}
	}
}

// The same valkey on Symfony, whose redis block is a single REDIS_URL: the Laravel
// drivers are keys Symfony never names, so none of them may land.
func TestWiredVarsFor_ValkeyDropsTheDriversSymfonyCannotRead(t *testing.T) {
	fw := &config.Framework{Env: config.FrameworkEnvConf{
		Format: "dotenv",
		Services: map[string]config.FrameworkServiceDef{
			"redis": {
				Detect: []config.FrameworkServiceDetect{{Key: "REDIS_URL"}},
				Vars:   []string{"REDIS_URL=redis://lerd-redis:6379"},
			},
		},
	}}
	valkey := &config.CustomService{
		Name: "valkey", Family: "valkey", EnvRole: "redis",
		EnvVars: []string{
			"REDIS_HOST=lerd-valkey", "REDIS_PORT=6379", "REDIS_PASSWORD=null",
			"CACHE_STORE=redis", "SESSION_DRIVER=redis", "QUEUE_CONNECTION=redis",
		},
	}
	got := wiredVarsFor(fw, valkey, "redis", frameworkKnownKeys(fw), true, false, false)
	want := []string{"REDIS_URL=redis://lerd-valkey:6379"}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("got %v, want %v", got, want)
	}
}

// A php-array framework never takes a preset's flat keys, mapped or not.
func TestWiredVarsFor_PhpArrayNeverTakesPresetKeys(t *testing.T) {
	fw := magentoLikeFramework()
	typesense := &config.CustomService{
		Name: "typesense", Family: "typesense",
		EnvVars: []string{"TYPESENSE_HOST=lerd-typesense"},
	}
	if got := wiredVarsFor(fw, typesense, "", frameworkKnownKeys(fw), false, false, true); len(got) != 0 {
		t.Errorf("an unmapped service on a dotted env writes nothing, got %v", got)
	}
	mariadb := &config.CustomService{
		Name: "mariadb-11-8", EnvRole: "mysql",
		EnvVars: []string{"DB_HOST=lerd-mariadb-11-8", "DB_DATABASE=lerd"},
	}
	for _, kv := range wiredVarsFor(fw, mariadb, "mysql", frameworkKnownKeys(fw), true, false, true) {
		if strings.HasPrefix(kv, "DB_") {
			t.Errorf("a dotenv key reached a php-array env file: %q", kv)
		}
	}
}

// The framework loop must not wire a role a drop-in has taken over: left to itself it
// writes the replaced service's container into the env file and boots it alongside the
// one the project actually uses.
func TestReplacedFrameworkRoles(t *testing.T) {
	fw := magentoLikeFramework() // maps mysql, redis, opensearch
	roles := replacedFrameworkRoles(fw, []*config.CustomService{
		{Name: "mariadb-11-8", Family: "mariadb"},
		{Name: "valkey", Family: "valkey", EnvRole: "redis"},
		{Name: "typesense", Family: "typesense"},
	})
	for _, want := range []string{"mysql", "redis"} {
		if !roles[want] {
			t.Errorf("role %q was taken over by a drop-in and must be skipped", want)
		}
	}
	if roles["opensearch"] {
		t.Error("no drop-in stands in for opensearch, so the framework still wires it")
	}
	// A service the framework maps under its own name is not a stand-in for anything.
	if got := replacedFrameworkRoles(fw, []*config.CustomService{{Name: "opensearch"}}); len(got) != 0 {
		t.Errorf("a service mapped by its own name replaces no role, got %v", got)
	}
}

// externalMariadb is the preset as the store publishes it: Laravel-shaped keys, and a
// literal database name rather than a {{site}} handle.
func externalMariadb() *config.CustomService {
	return &config.CustomService{
		Name: "mariadb-11-8", Family: "mariadb",
		EnvVars: []string{
			"DB_CONNECTION=mysql", "DB_HOST=lerd-mariadb-11-8", "DB_PORT=3306",
			"DB_DATABASE=lerd", "DB_USERNAME=root", "DB_PASSWORD=lerd",
		},
	}
}

// Externally managed means lerd does not start or provision the service. It does not
// mean the app reads different keys: what lerd writes is what .env.lerd_override then
// overrides, so it still has to be the framework's own mapping. Symfony reads a
// DATABASE_URL, and writing six DB_* keys it cannot read instead leaves the site with
// no database wiring at all and an override file pointed at nothing.
func TestWiredVarsFor_ExternalDropInIsWiredThroughTheFramework(t *testing.T) {
	fw := symfonyLikeFramework()
	got := wiredVarsFor(fw, externalMariadb(), "mysql", frameworkKnownKeys(fw), true, true, false)
	want := []string{"DATABASE_URL=mysql://root:lerd@lerd-mariadb-11-8:3306/{{site}}"}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("got %v, want %v", got, want)
	}
}

// The preset names the database `lerd`, the framework names it {{site}}. Wiring an
// external drop-in through the preset dropped the project's own database on the floor,
// since the DB_DATABASE pin is skipped precisely when the mapping was used.
func TestWiredVarsFor_ExternalDropInKeepsTheProjectDatabase(t *testing.T) {
	fw := &config.Framework{Env: config.FrameworkEnvConf{
		Format: "dotenv",
		Services: map[string]config.FrameworkServiceDef{
			"mysql": {Vars: []string{
				"DB_CONNECTION=mysql", "DB_HOST=lerd-mysql", "DB_PORT=3306",
				"DB_DATABASE={{site}}", "DB_USERNAME=root", "DB_PASSWORD=lerd",
			}},
		},
	}}
	joined := strings.Join(wiredVarsFor(fw, externalMariadb(), "mysql", frameworkKnownKeys(fw), true, true, false), "\n")
	if !strings.Contains(joined, "DB_DATABASE={{site}}") {
		t.Errorf("the project's database was replaced by the preset's literal: %s", joined)
	}
	if !strings.Contains(joined, "DB_HOST=lerd-mariadb-11-8") {
		t.Errorf("the container was not swapped: %s", joined)
	}
}

// A php-array env takes nothing for an external service: the override file is dotenv,
// so it cannot address a dotted path, and there is no key lerd can write that the user
// could then point at their own instance.
func TestWiredVarsFor_ExternalOnDottedEnvWritesNothing(t *testing.T) {
	fw := magentoLikeFramework()
	if got := wiredVarsFor(fw, externalMariadb(), "mysql", frameworkKnownKeys(fw), true, true, true); len(got) != 0 {
		t.Errorf("an external service on a dotted env writes nothing, got %v", got)
	}
}

// An external service the framework maps nothing for still falls back to the preset's
// own keys, which is all lerd knows about it.
func TestWiredVarsFor_ExternalUnmappedKeepsThePresetKeys(t *testing.T) {
	fw := symfonyLikeFramework()
	typesense := &config.CustomService{
		Name: "typesense", Family: "typesense",
		EnvVars: []string{"TYPESENSE_HOST=lerd-typesense"},
	}
	got := wiredVarsFor(fw, typesense, "", frameworkKnownKeys(fw), false, true, false)
	if strings.Join(got, "\n") != "TYPESENSE_HOST=lerd-typesense" {
		t.Errorf("got %v, want the preset's own keys", got)
	}
}

// SQLite is deliberately absent from .lerd.yaml: it is a file the project owns,
// not a service lerd runs. That left `lerd env` with no signal at all, so a
// project that picked SQLite in the wizard got neither its database env vars nor
// the file itself, and the first request 500'd on a database that was never
// created. The project's own configuration is the signal instead.
func TestProjectUsesSQLite(t *testing.T) {
	laravelish := &config.Framework{Env: config.FrameworkEnvConf{
		SQLite: &config.FrameworkServiceDef{
			Detect: []config.FrameworkServiceDetect{{Key: "DB_CONNECTION", ValuePrefix: "sqlite"}},
			Vars:   []string{"DB_CONNECTION=sqlite", "DB_DATABASE=database/database.sqlite"},
		},
		Services: map[string]config.FrameworkServiceDef{
			"mysql": {
				Detect: []config.FrameworkServiceDetect{{Key: "DB_CONNECTION", ValuePrefix: "mysql"}},
				Vars:   []string{"DB_CONNECTION=mysql", "DB_HOST=lerd-mysql"},
			},
		},
	}}
	sqliteEnv := map[string]string{"DB_CONNECTION": "sqlite"}

	for _, tc := range []struct {
		name  string
		yaml  map[string]bool
		env   map[string]string
		fw    *config.Framework
		extDB bool
		want  bool
	}{
		{"env says sqlite and nothing else was picked", map[string]bool{}, sqliteEnv, laravelish, false, true},
		{"an older project still listing sqlite", map[string]bool{"sqlite": true}, map[string]string{}, laravelish, false, true},
		{"a database service was picked instead", map[string]bool{"mysql": true}, sqliteEnv, laravelish, false, false},
		{"the user runs their own database", map[string]bool{}, sqliteEnv, laravelish, true, false},
		{"env names a server driver", map[string]bool{}, map[string]string{"DB_CONNECTION": "mysql"}, laravelish, false, false},
		{"a framework with no sqlite wiring", map[string]bool{}, sqliteEnv, &config.Framework{}, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := projectUsesSQLite(tc.yaml, tc.env, tc.fw, tc.extDB); got != tc.want {
				t.Errorf("projectUsesSQLite = %v, want %v", got, tc.want)
			}
		})
	}
}

// SQLite has no container, so the service loop must not try to start one: the
// run ends with "could not start sqlite: custom service not found", which reads
// as a broken project when nothing is wrong. The sqlite step owns the file and
// the env vars; the loop leaves it alone.
func TestShouldStartFrameworkService_neverForSQLite(t *testing.T) {
	if startableFrameworkService("sqlite") {
		t.Error("sqlite is a file the project owns, not a service to start")
	}
	for _, svc := range []string{"mysql", "postgres", "redis", "meilisearch"} {
		if !startableFrameworkService(svc) {
			t.Errorf("%s is a service lerd runs and must still be started", svc)
		}
	}
}

func TestEnvProvisionFailure_NoErrors_ReturnsNil(t *testing.T) {
	if err := envProvisionFailure(nil); err != nil {
		t.Errorf("expected nil for a clean run, got %v", err)
	}
}

// The .env is already on disk when this fires, so the message has to say the
// file is fine and the service behind it is not, and name every missing piece.
func TestEnvProvisionFailure_NamesEveryMissingEntity(t *testing.T) {
	err := envProvisionFailure([]error{
		errors.New(`bucket "uploads": mc mb refused`),
		errors.New(`database "shop_testing": connection refused`),
	})
	if err == nil {
		t.Fatal("expected an error when state could not be created")
	}
	msg := err.Error()
	for _, want := range []string{".env was written", "rerun `lerd env`", `bucket "uploads"`, `database "shop_testing"`} {
		if !strings.Contains(msg, want) {
			t.Errorf("message missing %q, got %q", want, msg)
		}
	}
}

// A service declaration with no detect rules is not written: nothing says the
// project uses it. The database-target lookup treats empty rules the other way
// round, and the two must not be collapsed into one another.
func TestFrameworkServiceDetectedIgnoresARuleLessDeclaration(t *testing.T) {
	if frameworkServiceDetected(config.FrameworkServiceDef{}, map[string]string{"DB_CONNECTION": "mysql"}) {
		t.Error("a declaration with no rules must not be written")
	}
}
