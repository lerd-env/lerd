package config

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func TestLoadProjectConfig_localInstanceChangesOnlyItsFields(t *testing.T) {
	dir := t.TempDir()
	writeLocalFixture(t, dir,
		"instances:\n  eu:\n    db: {database: acme_eu}\n    env_overrides: {APP_REGION: eu}\n  us: {}\n",
		"instances:\n  eu:\n    env_overrides: {DEBUGBAR: \"true\"}\n")

	cfg, err := LoadProjectConfig(dir)
	if err != nil {
		t.Fatal(err)
	}
	eu := cfg.Instances["eu"]
	if eu.DB.Database != "acme_eu" {
		t.Errorf("eu.db.database = %q, want the committed acme_eu kept", eu.DB.Database)
	}
	if want := map[string]string{"APP_REGION": "eu", "DEBUGBAR": "true"}; !reflect.DeepEqual(eu.EnvOverrides, want) {
		t.Errorf("eu.env_overrides = %v, want %v", eu.EnvOverrides, want)
	}
	if _, ok := cfg.Instances["us"]; !ok {
		t.Error("us, which the local file leaves alone, was dropped")
	}
}

func TestLoadProjectConfig_dropsAnInstanceItCannotHonour(t *testing.T) {
	dir := t.TempDir()
	writeLocalFixture(t, dir, "instances:\n  EU: {}\n  us:\n    db: {database: \"a;b\"}\n  ap:\n    env_overrides: {\"A B\": x}\n  sa:\n    db: {service: postgres}\n  ok: {}\n", "")

	cfg, err := LoadProjectConfig(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Instances) != 1 || cfg.Instances["ok"].DB.Database != "" {
		t.Errorf("instances = %v, want only ok", cfg.Instances)
	}
}

func TestSiteInstances_resolvesDomainsUnderTheSite(t *testing.T) {
	setConfigDir(t)
	dir := t.TempDir()
	writeProjectFile(t, dir, ".lerd.yaml", "instances:\n  us: {}\n  eu:\n    domains: [acme-europe, shop.test]\n")
	site := Site{Name: "acme", Domains: []string{"acme.test"}, Path: dir}

	all, err := site.Instances()
	if err != nil {
		t.Fatal(err)
	}
	if got := InstanceNames(all); !reflect.DeepEqual(got, []string{"eu", "us"}) {
		t.Fatalf("names = %v, want them sorted", got)
	}
	if want := []string{"acme-europe.test", "shop.test"}; !reflect.DeepEqual(all[0].Domains, want) {
		t.Errorf("eu domains = %v, want %v", all[0].Domains, want)
	}
	if want := []string{"us.acme.test"}; !reflect.DeepEqual(all[1].Domains, want) {
		t.Errorf("us domains = %v, want %v", all[1].Domains, want)
	}

	_, err = site.Instance("ap")
	var unknown *UnknownInstanceError
	if !errors.As(err, &unknown) || !reflect.DeepEqual(unknown.Names, []string{"eu", "us"}) {
		t.Errorf("Instance(ap) err = %v, want an UnknownInstanceError listing eu and us", err)
	}
}

func TestSiteInstances_refusesARuntimeOfItsOwn(t *testing.T) {
	setConfigDir(t)
	dir := t.TempDir()
	writeProjectFile(t, dir, ".lerd.yaml", "instances:\n  eu: {}\n")
	for name, site := range map[string]Site{
		"FrankenPHP":       {Runtime: "frankenphp"},
		"custom container": {ContainerPort: 8080},
		"host process":     {HostPort: 3000},
	} {
		site.Name, site.Path, site.Domains = "acme", dir, []string{"acme.test"}
		all, err := site.Instances()
		if err == nil || !strings.Contains(err.Error(), name) || all != nil {
			t.Errorf("%s: Instances() = %v, %v, want a refusal naming the runtime", name, all, err)
		}
	}
}

// A site named with "@" may declare no instances, since its instances' keys
// could name another site's instance: acme@b's instance c and acme's b in c.
func TestSiteInstances_refusesASiteNamedWithAt(t *testing.T) {
	setConfigDir(t)
	dir := t.TempDir()
	writeProjectFile(t, dir, ".lerd.yaml", "instances:\n  eu: {}\n")
	site := Site{Name: "acme@b", Path: dir, Domains: []string{"acme.test"}}
	if all, err := site.Instances(); err == nil || !strings.Contains(err.Error(), "'@'") || all != nil {
		t.Errorf("Instances() = %v, %v, want a refusal naming '@'", all, err)
	}
}

// Site acme's instance eu would write its values as acme@eu, the file site
// acme@eu writes as its own, so the instance is refused while that site is linked.
func TestSiteInstances_refusesAKeyAnotherSiteOwns(t *testing.T) {
	setConfigDir(t)
	dir := t.TempDir()
	writeProjectFile(t, dir, ".lerd.yaml", "instances:\n  eu: {}\n")
	site := Site{Name: "acme", Domains: []string{"acme.test"}, Path: dir}
	for _, other := range []string{"acme@eu", "acme@eu@feat"} {
		t.Run(other, func(t *testing.T) {
			if err := SaveSites(&SiteRegistry{Sites: []Site{site, {Name: other, Domains: []string{"x.test"}, Path: t.TempDir()}}}); err != nil {
				t.Fatal(err)
			}
			if _, err := site.Instances(); err == nil || !strings.Contains(err.Error(), other) {
				t.Errorf("Instances err = %v, want a refusal naming site %s", err, other)
			}
		})
	}
}

// Each instance has a database of its own: on SQLite a file it names, on a
// server the one db.database names, which its env_overrides may not redirect.
func TestSiteInstances_ownDatabase(t *testing.T) {
	setConfigDir(t)
	installStoreFramework(t, acmeWithSQLite())
	cases := []struct {
		name, env, yaml, wantErr string
	}{
		{"no file named, one each by default", "DB_CONNECTION=sqlite\n", "instances:\n  eu: {}\n  us: {}\n", ""},
		{"a server database name on SQLite", "DB_CONNECTION=sqlite\n", "instances:\n  eu:\n    db: {database: shop}\n", "names no database file"},
		{"the default taken by another", "DB_CONNECTION=sqlite\n", "instances:\n  eu: {}\n  us:\n    env_overrides: {DB_DATABASE: database/database_eu.sqlite}\n", "the same database file"},
		{"one file for two", "DB_CONNECTION=sqlite\n", "instances:\n  eu:\n    env_overrides: {DB_DATABASE: database/one.sqlite}\n  us:\n    env_overrides: {DB_DATABASE: database/one.sqlite}\n", "the same database file"},
		{"the main's file", "DB_CONNECTION=sqlite\nDB_DATABASE=database/database.sqlite\n", "instances:\n  eu:\n    env_overrides: {DB_DATABASE: ./database/database.sqlite}\n", "names the app's database file"},
		{"one file written two ways", "DB_CONNECTION=sqlite\n", "instances:\n  eu:\n    env_overrides: {DB_DATABASE: database/one.sqlite}\n  us:\n    env_overrides: {DB_DATABASE: ./database/one.sqlite}\n", "the same database file"},
		{"one file through a placeholder", "DB_CONNECTION=sqlite\n", "instances:\n  eu:\n    env_overrides: {DB_DATABASE: \"database/{{instance}}.sqlite\"}\n  us:\n    env_overrides: {DB_DATABASE: database/eu.sqlite}\n", "the same database file"},
		{"a file each through a placeholder", "DB_CONNECTION=sqlite\n", "instances:\n  eu:\n    env_overrides: {DB_DATABASE: \"database/{{instance}}.sqlite\"}\n  us:\n    env_overrides: {DB_DATABASE: \"database/{{instance}}.sqlite\"}\n", ""},
		{"a file each", "DB_CONNECTION=sqlite\n", "instances:\n  eu:\n    env_overrides: {DB_DATABASE: database/eu.sqlite}\n  us:\n    env_overrides: {DB_DATABASE: database/us.sqlite}\n", ""},
		{"server, a database key", "DB_CONNECTION=mysql\nDB_DATABASE=acme\n", "instances:\n  eu:\n    env_overrides: {APP_REGION: eu, DB_DATABASE: shop}\n", "instance eu sets DB_DATABASE under env_overrides; name its database with db.database"},
		{"server, another key", "DB_CONNECTION=mysql\nDB_DATABASE=acme\n", "instances:\n  eu:\n    env_overrides: {APP_REGION: eu}\n", ""},
		{"server, one database for two", "DB_CONNECTION=mysql\nDB_DATABASE=acme\n", "instances:\n  eu:\n    db: {database: shop}\n  us:\n    db: {database: shop}\n", "instances eu and us name the same database shop"},
		{"server, the app's database", "DB_CONNECTION=mysql\nDB_DATABASE=acme\n", "instances:\n  eu:\n    db: {database: acme}\n", "instance eu names the app's database acme"},
		{"server, a database each", "DB_CONNECTION=mysql\nDB_DATABASE=acme\n", "instances:\n  eu:\n    db: {database: shop_eu}\n  us: {}\n", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			writeProjectFile(t, dir, "acme.lock", "")
			writeProjectFile(t, dir, ".env", tc.env)
			writeProjectFile(t, dir, ".lerd.yaml", tc.yaml)
			site := Site{Name: "acme", Domains: []string{"acme.test"}, Path: dir}
			_, err := site.Instances()
			if tc.wantErr == "" && err != nil || tc.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tc.wantErr)) {
				t.Errorf("err = %v, want %q", err, tc.wantErr)
			}
		})
	}
}

// An instance of a SQLite project names the file it opens, as a server's names
// its database, so a database plugin never opens the main's file for it.
func TestInstanceSQLiteFile(t *testing.T) {
	setConfigDir(t)
	installStoreFramework(t, acmeWithSQLite())
	for env, want := range map[string]string{"DB_CONNECTION=sqlite\n": "database/eu.sqlite", "DB_CONNECTION=mysql\nDB_DATABASE=acme\n": ""} {
		dir := t.TempDir()
		writeProjectFile(t, dir, "acme.lock", "")
		writeProjectFile(t, dir, ".env", env)
		site := Site{Name: "acme", Domains: []string{"acme.test"}, Path: dir}
		inst := Instance{Name: "eu", EnvOverrides: map[string]string{"DB_DATABASE": "database/{{instance}}.sqlite"}}
		if got := site.InstanceSQLiteFile(inst); got != want {
			t.Errorf("%q: file = %q, want %q", env, got, want)
		}
	}
}

// An instance that names no file gets one beside the main's, named for it, so
// the first instance of a new app on SQLite needs nothing set, and a project
// that moves to a database server later leaves no file name behind.
func TestInstanceSQLiteFile_defaultsBesideTheMains(t *testing.T) {
	setConfigDir(t)
	installStoreFramework(t, acmeWithSQLite())
	for env, want := range map[string]string{
		"DB_CONNECTION=sqlite\n":                                 "database/database_eu.sqlite",
		"DB_CONNECTION=sqlite\nDB_DATABASE=\"storage/app.db\"\n": "storage/app_eu.db",
		"DB_CONNECTION=sqlite\nDB_DATABASE=:memory:\n":           "",
	} {
		dir := t.TempDir()
		writeProjectFile(t, dir, "acme.lock", "")
		writeProjectFile(t, dir, ".env", env)
		site := Site{Name: "acme", Domains: []string{"acme.test"}, Path: dir}
		inst := Instance{Name: "eu", Domains: []string{"eu.acme.test"}}
		if got := site.InstanceSQLiteFile(inst); got != want {
			t.Errorf("%q: file = %q, want %q", env, got, want)
		}
		if got := site.InstanceValues(inst)["DB_DATABASE"]; got != want {
			t.Errorf("%q: DB_DATABASE = %q, want %q", env, got, want)
		}
	}
}

// A connection URL keeps all but the file's name.
func TestInstanceSQLiteFile_defaultsInAURL(t *testing.T) {
	if got, want := siblingSQLiteFile("sqlite:///%kernel.project_dir%/var/data.db?mode=rw", "eu"), "sqlite:///%kernel.project_dir%/var/data_eu.db?mode=rw"; got != want {
		t.Errorf("url = %q, want %q", got, want)
	}
}

// Symfony names its database in a URL, whose file is moved beside the main's.
func TestSiteInstances_defaultSQLiteFileInAURL(t *testing.T) {
	setConfigDir(t)
	fw := acmeWithSQLite()
	fw.Env.Services = map[string]FrameworkServiceDef{"mysql": {
		Detect: []FrameworkServiceDetect{{Key: "DATABASE_URL", ValuePrefix: "mysql://"}},
		Vars:   []string{"DATABASE_URL=mysql://root:lerd@lerd-mysql:3306/{{site}}"},
	}}
	fw.Env.SQLite = &FrameworkServiceDef{
		Detect: []FrameworkServiceDetect{{Key: "DATABASE_URL", ValuePrefix: "sqlite://"}},
		Vars:   []string{"DATABASE_URL=sqlite:///%kernel.project_dir%/var/data.db"},
	}
	installStoreFramework(t, fw)
	dir := t.TempDir()
	writeProjectFile(t, dir, "acme.lock", "")
	writeProjectFile(t, dir, ".env", "DATABASE_URL=\"sqlite:///%kernel.project_dir%/var/data.db\"\n")
	writeProjectFile(t, dir, ".lerd.yaml", "instances:\n  eu: {}\n  us:\n    env_overrides: {app.region: us}\n")
	site := Site{Name: "acme", Domains: []string{"acme.test"}, Path: dir}
	all, err := site.Instances()
	if err != nil || len(all) != 2 {
		t.Fatalf("instances = %v, err = %v", InstanceNames(all), err)
	}
	if got := site.InstanceValues(all[0])["DATABASE_URL"]; got != "sqlite:///%kernel.project_dir%/var/data_eu.db" {
		t.Errorf("DATABASE_URL = %q", got)
	}
	if got := site.InstanceSQLiteFile(all[0]); got != "var/data_eu.db" {
		t.Errorf("file = %q, want var/data_eu.db", got)
	}
	// Connection options name no other file.
	for _, url := range []string{"sqlite:///%kernel.project_dir%/var/data.db", "sqlite:///%kernel.project_dir%/var/data.db?mode=rw"} {
		err := site.CheckNewInstance("ap", InstanceConfig{EnvOverrides: map[string]string{"DATABASE_URL": url}})
		if err == nil || !strings.Contains(err.Error(), "names the app's database file") {
			t.Errorf("%s: err = %v, want the main's file refused", url, err)
		}
	}
}

// A framework that takes its database from a PHP file reads the main's in
// every instance, so lerd refuses them rather than share it silently. A file
// that names no database itself, such as one reading the environment, is let be.
func TestSiteInstances_refusesADatabaseSetInAPHPFile(t *testing.T) {
	setConfigDir(t)
	fw := acmeWithSQLite()
	fw.Env = FrameworkEnvConf{
		FallbackFile: "config.php", FallbackFormat: "php-const", AppFile: "config.php", AppFormat: "php-const",
		Services: map[string]FrameworkServiceDef{"mysql": {
			Detect: []FrameworkServiceDetect{{Key: "DB_HOST"}},
			Vars:   []string{"DB_NAME={{site}}", "DB_HOST=lerd-mysql"},
		}},
	}
	installStoreFramework(t, fw)
	const refused = "the database is set in config.php"
	for name, tc := range map[string]struct{ file, wantErr string }{
		"a name in the file": {"<?php\ndefine( 'DB_NAME', 'acme' );\ndefine( 'DB_HOST', 'lerd-mysql' );\n", refused},
		"read from the env":  {"<?php\ndefine( 'DB_NAME', getenv('DB_NAME') );\ndefine( 'DB_HOST', 'lerd-mysql' );\n", ""},
		"not configured yet": {"", refused},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			writeProjectFile(t, dir, "acme.lock", "")
			if tc.file != "" {
				writeProjectFile(t, dir, "config.php", tc.file)
			}
			site := Site{Name: "acme", Domains: []string{"acme.test"}, Path: dir}
			check := func(what string, err error) {
				if tc.wantErr == "" && err != nil || tc.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tc.wantErr)) {
					t.Errorf("%s: err = %v, want %q", what, err, tc.wantErr)
				}
			}
			check("add", site.CheckNewInstance("eu", InstanceConfig{}))
			writeProjectFile(t, dir, ".lerd.yaml", "instances:\n  eu: {}\n")
			_, err := site.Instances()
			check("resolve", err)
		})
	}
}

// lerd instance add refuses an instance on a server whose database another
// instance or the app already names, before it writes .lerd.yaml.
func TestSiteAddInstance_refusesADatabaseAnotherOwnerNames(t *testing.T) {
	setConfigDir(t)
	installStoreFramework(t, acmeWithSQLite())
	dir := t.TempDir()
	writeProjectFile(t, dir, "acme.lock", "")
	writeProjectFile(t, dir, ".env", "DB_CONNECTION=mysql\nDB_DATABASE=acme\n")
	writeProjectFile(t, dir, ".lerd.yaml", "instances:\n  eu:\n    db: {database: shop}\n")
	site := Site{Name: "acme", Domains: []string{"acme.test"}, Path: dir}
	for name, want := range map[string]string{"shop": "instances eu and us name the same database shop", "acme": "instance us names the app's database acme"} {
		if err := site.AddInstance("us", InstanceConfig{DB: ProjectDB{Database: name}}); err == nil || err.Error() != want {
			t.Errorf("db %s: err = %v, want %q", name, err, want)
		}
	}
	if body, _ := os.ReadFile(filepath.Join(dir, ".lerd.yaml")); strings.Contains(string(body), "us:") {
		t.Errorf("a refused add wrote .lerd.yaml:\n%s", body)
	}
}

// A request to an instance's domain, even one outside the site's own, belongs
// to the site, so idle tracking and the wake hold count it.
func TestFindSiteByHost_resolvesAnInstanceDomain(t *testing.T) {
	setConfigDir(t)
	dir := t.TempDir()
	writeProjectFile(t, dir, ".lerd.yaml", "instances:\n  us: {}\n  eu:\n    domains: [acme-europe]\n")
	if err := AddSite(Site{Name: "acme", Domains: []string{"acme.test"}, Path: dir}); err != nil {
		t.Fatal(err)
	}
	for _, host := range []string{"us.acme.test", "acme-europe.test"} {
		if s, err := FindSiteByHost(host); err != nil || s.Name != "acme" {
			t.Errorf("FindSiteByHost(%s) = %v, %v, want acme", host, s, err)
		}
	}
	if _, err := FindSiteByHost("ap.acme.test"); err == nil {
		t.Error("an undeclared instance resolved to the site")
	}
}

// An added instance lands in the committed .lerd.yaml beside the others, and a
// value only .lerd.local.yaml carries stays out of it.
func TestSiteAddInstance_writesTheCommittedFile(t *testing.T) {
	setConfigDir(t)
	dir := t.TempDir()
	writeLocalFixture(t, dir, "instances:\n  us: {}\n", "instances:\n  us:\n    env_overrides: {DEBUGBAR: \"true\"}\n")
	site := Site{Name: "acme", Domains: []string{"acme.test"}, Path: dir}

	if err := site.AddInstance("eu", InstanceConfig{DB: ProjectDB{Database: "acme_eu"}}); err != nil {
		t.Fatal(err)
	}
	committed := readProjectFile(t, dir, ".lerd.yaml")
	if !strings.Contains(committed, "acme_eu") || strings.Contains(committed, "DEBUGBAR") {
		t.Errorf("committed .lerd.yaml = %q, want eu added and the local value kept out", committed)
	}
	if names := instanceNamesOf(t, &site); !reflect.DeepEqual(names, []string{"eu", "us"}) {
		t.Errorf("instances = %v, want eu and us", names)
	}
}

func TestSiteAddInstance_refusesWhatLerdWouldNotServe(t *testing.T) {
	setConfigDir(t)
	if err := AddSite(Site{Name: "shop", Domains: []string{"shop.test"}, Path: t.TempDir()}); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name    string
		inst    InstanceConfig
		wantErr string
	}{
		{"US", InstanceConfig{}, "not a valid host label"},
		{"us", InstanceConfig{}, "already has an instance"},
		{"eu", InstanceConfig{Domains: []string{"shop"}}, `used by site "shop"`},
		{"ap", InstanceConfig{DB: ProjectDB{Database: "a;b"}}, "database"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			writeProjectFile(t, dir, ".lerd.yaml", "instances:\n  us: {}\n")
			site := Site{Name: "acme", Domains: []string{"acme.test"}, Path: dir}
			err := site.AddInstance(tc.name, tc.inst)
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Errorf("err = %v, want %q", err, tc.wantErr)
			}
			if got := readProjectFile(t, dir, ".lerd.yaml"); got != "instances:\n  us: {}\n" {
				t.Errorf("a refused instance still changed .lerd.yaml: %q", got)
			}
		})
	}
}

// An instance may not take a domain another site serves; the site's own and
// unclaimed domains are free.
func TestSiteInstanceDomainsFree(t *testing.T) {
	setConfigDir(t)
	if err := AddSite(Site{Name: "shop", Domains: []string{"shop.test"}, Path: t.TempDir()}); err != nil {
		t.Fatal(err)
	}
	site := Site{Name: "acme", Domains: []string{"acme.test"}, Path: t.TempDir()}
	if err := AddSite(site); err != nil {
		t.Fatal(err)
	}
	if err := site.InstanceDomainsFree(Instance{Name: "eu", Domains: []string{"eu.acme.test"}}); err != nil {
		t.Errorf("free domains refused: %v", err)
	}
	if err := site.InstanceDomainsFree(Instance{Name: "eu", Domains: []string{"eu.acme.test", "acme.test"}}); err == nil || !strings.Contains(err.Error(), `acme.test is already used by site "acme"`) {
		t.Errorf("err = %v, want the site's own acme.test refused", err)
	}
	if err := site.InstanceDomainsFree(Instance{Name: "eu", Domains: []string{"eu.acme.test", "shop.test"}}); err == nil || !strings.Contains(err.Error(), `shop.test is already used by site "shop"`) {
		t.Errorf("err = %v, want shop.test named as shop's", err)
	}
}

// An instance may not take a domain another instance declares, of its own site
// or of another; the instance being checked does not count against itself.
func TestSiteInstanceDomainsFree_otherInstances(t *testing.T) {
	setConfigDir(t)
	shop, acme := t.TempDir(), t.TempDir()
	writeProjectFile(t, shop, ".lerd.yaml", "instances:\n  x:\n    domains: [europe]\n")
	writeProjectFile(t, acme, ".lerd.yaml", "instances:\n  eu: {}\n  us:\n    domains: [america]\n")
	for _, s := range []Site{{Name: "shop", Domains: []string{"shop.test"}, Path: shop}, {Name: "acme", Domains: []string{"acme.test"}, Path: acme}} {
		if err := AddSite(s); err != nil {
			t.Fatal(err)
		}
	}
	site := Site{Name: "acme", Domains: []string{"acme.test"}, Path: acme}
	if err := site.InstanceDomainsFree(Instance{Name: "us", Domains: []string{"america.test"}}); err != nil {
		t.Errorf("an instance's own domain refused: %v", err)
	}
	for _, c := range []struct{ domain, want string }{
		{"america.test", `instance "us" of site "acme"`},
		{"europe.test", `instance "x" of site "shop"`},
	} {
		err := site.InstanceDomainsFree(Instance{Name: "eu", Domains: []string{"eu.acme.test", c.domain}})
		if err == nil || !strings.Contains(err.Error(), c.domain+" is already used by "+c.want) {
			t.Errorf("%s: err = %v, want it named as %s's", c.domain, err, c.want)
		}
	}
}

func readProjectFile(t *testing.T, dir, name string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func instanceNamesOf(t *testing.T, s *Site) []string {
	t.Helper()
	all, err := s.Instances()
	if err != nil {
		t.Fatal(err)
	}
	return InstanceNames(all)
}

// A duplicate is told apart from other refusals by its type.
func TestSiteAddInstance_duplicateIsTyped(t *testing.T) {
	setConfigDir(t)
	dir := t.TempDir()
	writeProjectFile(t, dir, ".lerd.yaml", "instances:\n  us: {}\n")
	site := Site{Name: "acme", Domains: []string{"acme.test"}, Path: dir}
	var exists *InstanceExistsError
	if err := site.AddInstance("us", InstanceConfig{}); !errors.As(err, &exists) || exists.Name != "us" {
		t.Errorf("err = %v, want an InstanceExistsError for us", err)
	}
}

// An entry lerd ignores is named, and the file is left as it was, since saving
// what LoadProjectConfig kept would delete the entry without a word.
func TestSiteAddInstance_refusesWhileAnEntryIsInvalid(t *testing.T) {
	setConfigDir(t)
	dir := t.TempDir()
	body := "instances:\n  us: {}\n  Bad_Name: {}\n"
	writeProjectFile(t, dir, ".lerd.yaml", body)
	site := Site{Name: "acme", Domains: []string{"acme.test"}, Path: dir}
	err := site.AddInstance("eu", InstanceConfig{})
	if err == nil || !strings.Contains(err.Error(), "instances.Bad_Name") || !strings.Contains(err.Error(), "not a valid host label") {
		t.Errorf("err = %v, want it to name instances.Bad_Name and why", err)
	}
	if got := readProjectFile(t, dir, ".lerd.yaml"); got != body {
		t.Errorf(".lerd.yaml changed to %q", got)
	}
}

// Removing an instance takes it out of the committed file and leaves the rest.
func TestSiteRemoveInstance(t *testing.T) {
	setConfigDir(t)
	dir := t.TempDir()
	writeProjectFile(t, dir, ".lerd.yaml", "framework: laravel\ninstances:\n  us: {}\n  eu:\n    db: {database: acme_eu}\n")
	site := Site{Name: "acme", Domains: []string{"acme.test"}, Path: dir}

	var unknown *UnknownInstanceError
	if err := site.RemoveInstance("ap"); !errors.As(err, &unknown) || !reflect.DeepEqual(unknown.Names, []string{"eu", "us"}) {
		t.Fatalf("err = %v, want an UnknownInstanceError listing eu and us", err)
	}
	if err := site.RemoveInstance("eu"); err != nil {
		t.Fatal(err)
	}
	if got := instanceNamesOf(t, &site); !reflect.DeepEqual(got, []string{"us"}) {
		t.Errorf("instances = %v, want us", got)
	}
	if committed := readProjectFile(t, dir, ".lerd.yaml"); strings.Contains(committed, "acme_eu") || !strings.Contains(committed, "framework: laravel") {
		t.Errorf("committed .lerd.yaml = %q", committed)
	}
	if err := site.RemoveInstance("us"); err != nil {
		t.Fatal(err)
	}
	if committed := readProjectFile(t, dir, ".lerd.yaml"); strings.Contains(committed, "instances") {
		t.Errorf("an empty instances: was left behind: %q", committed)
	}
}

// An instance .lerd.local.yaml also declares would survive the save, so it is
// refused and nothing is written.
// Removing a valid instance must not take an invalid one out with it.
func TestSiteRemoveInstance_refusesWhileAnEntryIsInvalid(t *testing.T) {
	setConfigDir(t)
	dir := t.TempDir()
	body := "instances:\n  us: {}\n  eu:\n    domains: [\"a b\"]\n"
	writeProjectFile(t, dir, ".lerd.yaml", body)
	site := Site{Name: "acme", Domains: []string{"acme.test"}, Path: dir}
	err := site.RemoveInstance("us")
	if err == nil || !strings.Contains(err.Error(), "instances.eu") || !strings.Contains(err.Error(), `invalid domain "a b"`) {
		t.Errorf("err = %v, want it to name instances.eu and why", err)
	}
	if got := readProjectFile(t, dir, ".lerd.yaml"); got != body {
		t.Errorf(".lerd.yaml changed to %q", got)
	}
}

func TestSiteRemoveInstance_refusesOneTheLocalFileDeclares(t *testing.T) {
	setConfigDir(t)
	dir := t.TempDir()
	writeLocalFixture(t, dir, "instances:\n  eu: {}\n  us: {}\n", "instances:\n  eu:\n    env_overrides: {DEBUGBAR: \"true\"}\n")
	site := Site{Name: "acme", Domains: []string{"acme.test"}, Path: dir}
	before := readProjectFile(t, dir, ".lerd.yaml")
	if err := site.RemoveInstance("eu"); err == nil || !strings.Contains(err.Error(), LocalOverrideFile) {
		t.Fatalf("err = %v, want a refusal naming %s", err, LocalOverrideFile)
	}
	if after := readProjectFile(t, dir, ".lerd.yaml"); after != before {
		t.Errorf("a refused removal changed .lerd.yaml: %q", after)
	}
}

// A store's instance_env placeholder this lerd does not know drops its key
// rather than handing the app the raw placeholder.
func TestSiteInstanceValues_dropsAnUnknownPlaceholder(t *testing.T) {
	setConfigDir(t)
	fw := acmeWithSQLite()
	fw.InstanceEnv = map[string]string{"APP_CONFIG_CACHE": "cache/config-{{instance}}.php", "REDIS_PREFIX": "{{tenant}}_"}
	installStoreFramework(t, fw)
	dir := t.TempDir()
	writeProjectFile(t, dir, "acme.lock", "")
	writeProjectFile(t, dir, ".lerd.yaml", "instances:\n  eu: {}\n")
	site := Site{Name: "acme", Domains: []string{"acme.test"}, Path: dir}
	inst, err := site.Instance("eu")
	if err != nil {
		t.Fatal(err)
	}
	got := site.InstanceValues(inst)
	if v, ok := got["REDIS_PREFIX"]; ok {
		t.Errorf("REDIS_PREFIX = %q, want the key dropped", v)
	}
	if got["APP_CONFIG_CACHE"] != "cache/config-eu.php" {
		t.Errorf("APP_CONFIG_CACHE = %q, the known placeholder should still expand", got["APP_CONFIG_CACHE"])
	}
}

// An empty app key in the project's env_overrides leaves the checkout's working
// key in place on every instance, as it does in the main checkout.
func TestSiteInstanceValues_dropsAnEmptyAppKey(t *testing.T) {
	setConfigDir(t)
	fw := acmeWithSQLite()
	fw.Env.KeyGeneration = &EnvKeyGeneration{EnvKey: "APP_KEY"}
	installStoreFramework(t, fw)
	dir := t.TempDir()
	writeProjectFile(t, dir, "acme.lock", "")
	writeProjectFile(t, dir, ".lerd.yaml", "env_overrides:\n  APP_KEY: '\"\"'\n  APP_REGION: eu\ninstances:\n  eu: {}\n")
	site := Site{Name: "acme", Domains: []string{"acme.test"}, Path: dir}
	inst, err := site.Instance("eu")
	if err != nil {
		t.Fatal(err)
	}
	got := site.InstanceValues(inst)
	if v, ok := got["APP_KEY"]; ok {
		t.Errorf("APP_KEY = %q, want the empty key dropped", v)
	}
	if got["APP_REGION"] != "eu" {
		t.Errorf("APP_REGION = %q, the other overrides should still apply", got["APP_REGION"])
	}
}

// {{instance_key}} is the instance's values-file key, so the instance in a
// worktree gets a prefix of its own, apart from the same instance in main.
func TestSiteInstanceValues_instanceKeyPerCheckout(t *testing.T) {
	setConfigDir(t)
	fw := acmeWithSQLite()
	fw.InstanceEnv = map[string]string{"REDIS_PREFIX": "{{instance_key}}_database_"}
	installStoreFramework(t, fw)
	dir := t.TempDir()
	writeProjectFile(t, dir, "acme.lock", "")
	writeProjectFile(t, dir, ".lerd.yaml", "instances:\n  eu: {}\n")
	site := Site{Name: "acme", Domains: []string{"acme.test"}, Path: dir}
	inst, err := site.Instance("eu")
	if err != nil {
		t.Fatal(err)
	}
	if got := site.InstanceValues(inst)["REDIS_PREFIX"]; got != "acme@eu_database_" {
		t.Errorf("main REDIS_PREFIX = %q, want acme@eu_database_", got)
	}
	if got := site.WorktreeInstanceValues(inst, "feat", t.TempDir())["REDIS_PREFIX"]; got != "acme@eu@feat_database_" {
		t.Errorf("worktree REDIS_PREFIX = %q, want acme@eu@feat_database_", got)
	}
}

// UnknownPlaceholder names the first {{...}} left in a value, if any.
func TestUnknownPlaceholder(t *testing.T) {
	for in, want := range map[string]string{"plain": "", "a_{{tenant}}_b": "{{tenant}}", "x{{open": "{{open", "{}": ""} {
		if got := UnknownPlaceholder(in); got != want {
			t.Errorf("UnknownPlaceholder(%q) = %q, want %q", in, got, want)
		}
	}
}

// An instance's values build up in order: its URL, the project's overrides, the
// framework's instance_env, then its own overrides, each later one winning.
func TestSiteInstanceValues_layerInOrder(t *testing.T) {
	setConfigDir(t)
	fw := acmeWithSQLite()
	fw.Env.URLKey = "APP_URL"
	fw.InstanceEnv = map[string]string{"APP_CONFIG_CACHE": "cache/config-{{instance}}.php", "APP_REGION": "store"}
	installStoreFramework(t, fw)
	dir := t.TempDir()
	writeProjectFile(t, dir, "acme.lock", "")
	writeProjectFile(t, dir, ".lerd.yaml", `env_overrides:
  APP_NAME: Acme
  APP_REGION: project
  CACHE_PREFIX: "{{site}}"
  SESSION_COOKIE: "acme_{{instance}}"
  DB_DATABASE: shared
instances:
  eu:
    env_overrides:
      APP_REGION: "{{instance}}"
      MAIL_FROM: "eu@{{domain}}"
`)
	site := Site{Name: "acme", Domains: []string{"acme.test"}, Path: dir, Secured: true}
	inst, err := site.Instance("eu")
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		"APP_URL":          "https://eu.acme.test",
		"APP_NAME":         "Acme",
		"APP_CONFIG_CACHE": "cache/config-eu.php",
		"APP_REGION":       "eu",
		"MAIL_FROM":        "eu@eu.acme.test",
		"SESSION_COOKIE":   "acme_eu",
	}
	if got := site.InstanceValues(inst); !reflect.DeepEqual(got, want) {
		t.Errorf("values = %v, want %v", got, want)
	}
}

func TestSiteResolveInstance(t *testing.T) {
	setConfigDir(t)
	dir := t.TempDir()
	writeProjectFile(t, dir, ".lerd.yaml", "instances:\n  us: {}\n  eu: {}\n")
	site := Site{Name: "acme", Domains: []string{"acme.test"}, Path: dir}
	plain := Site{Name: "plain", Domains: []string{"plain.test"}, Path: t.TempDir()}

	if inst, ok, err := site.ResolveInstance("eu"); err != nil || !ok || inst.Name != "eu" {
		t.Errorf("ResolveInstance(eu) = %v, %v, %v", inst, ok, err)
	}
	if _, ok, err := site.ResolveInstance(""); ok || err != nil {
		t.Errorf("no name runs as the main checkout: ok = %v, err = %v", ok, err)
	}
	var unknown *UnknownInstanceError
	if _, _, err := site.ResolveInstance("ap"); !errors.As(err, &unknown) {
		t.Errorf("unknown name: err = %v, want an UnknownInstanceError", err)
	}
	if inst, ok, err := site.ResolveInstanceOr("", "us"); err != nil || !ok || inst.Name != "us" {
		t.Errorf("ResolveInstanceOr with the shell's us = %v, %v, %v", inst, ok, err)
	}
	if _, ok, err := plain.ResolveInstanceOr("", "eu"); ok || err != nil {
		t.Errorf("a site without instances takes none: %v, %v", ok, err)
	}
	if _, _, err := plain.ResolveInstance("eu"); err == nil {
		t.Error("a site without instances accepted -i")
	}
}

func TestIsTestCommand(t *testing.T) {
	setConfigDir(t)
	fw := acmeWithSQLite()
	fw.Test = &TestRunner{Command: "php artisan test"}
	installStoreFramework(t, fw)
	dir := t.TempDir()
	writeProjectFile(t, dir, "acme.lock", "")
	for argv, want := range map[string]bool{
		"artisan test":              true,
		"artisan test --filter=Foo": true,
		"artisan tinker":            false,
		"artisan":                   false,
		"vendor/bin/phpunit":        false,
	} {
		if got := IsTestCommand(dir, strings.Fields(argv)); got != want {
			t.Errorf("IsTestCommand(%q) = %v, want %v", argv, got, want)
		}
	}
}

// A worker runs once per instance unless the store opts it out, and a host
// worker never does, since an instance's values reach only the PHP container.
func TestFrameworkWorkerIsPerInstance(t *testing.T) {
	no := false
	for _, c := range []struct {
		w    FrameworkWorker
		want bool
	}{
		{FrameworkWorker{}, true},
		{FrameworkWorker{PerInstance: &no}, false},
		{FrameworkWorker{Host: true}, false},
	} {
		if got := c.w.IsPerInstance(); got != c.want {
			t.Errorf("%+v.IsPerInstance() = %v, want %v", c.w, got, c.want)
		}
	}
}

// The parser reads the unit the builder writes back to its worker and instance,
// a hyphenated worker included, and leaves a unit no declared instance ends.
func TestInstanceWorkerUnit_splitsBackToWorkerAndInstance(t *testing.T) {
	declared := []string{"eu", "us"}
	if got := InstanceWorkerUnit("send-mail", "demo", "us"); got != "lerd-send-mail-demo-us" {
		t.Fatalf("InstanceWorkerUnit = %q", got)
	}
	worker, inst, ok := SplitInstanceWorkerUnit("send-mail-demo-us", "demo", declared)
	if !ok || worker != "send-mail" || inst != "us" {
		t.Errorf("split = %q, %q, %v; want send-mail, us", worker, inst, ok)
	}
	for _, body := range []string{"queue-demo", "queue-demo-ap", "demo-eu"} {
		if w, i, ok := SplitInstanceWorkerUnit(body, "demo", declared); ok {
			t.Errorf("split(%q) = %q, %q; want no match", body, w, i)
		}
	}
}

// An instance runs its own workers: list alone; one without a list runs none
// until a worker is started on it, so adding an instance starts nothing.
func TestSiteWorkerInstances_listReplacesTheSites(t *testing.T) {
	setConfigDir(t)
	dir := t.TempDir()
	writeProjectFile(t, dir, ".lerd.yaml", "workers: [queue]\ninstances:\n  eu:\n    workers: [horizon]\n  us: {}\n")
	site := Site{Name: "acme", Domains: []string{"acme.test"}, Path: dir}
	for worker, want := range map[string][]string{"queue": nil, "horizon": {"eu"}, "reverb": nil} {
		insts, ok := site.WorkerInstances(worker, FrameworkWorker{})
		if got := InstanceNames(insts); !ok || !slices.Equal(got, want) {
			t.Errorf("%s runs on %v (%v), want %v", worker, got, ok, want)
		}
	}
	proj, err := LoadProjectConfig(dir)
	if err != nil {
		t.Fatal(err)
	}
	if got := proj.RunWorkers(); !slices.Equal(got, []string{"horizon", "queue"}) {
		t.Errorf("RunWorkers = %v, want the site's list and every instance's", got)
	}
}

// An instance's units, lerd-<worker>-acme-eu, would be site acme-eu's own, so
// an instance named so is refused while that site is registered.
func TestSiteInstances_refusesUnitsAnotherSiteOwns(t *testing.T) {
	setConfigDir(t)
	dir := t.TempDir()
	writeProjectFile(t, dir, ".lerd.yaml", "instances:\n  eu: {}\n  us: {}\n")
	site := Site{Name: "acme", Domains: []string{"acme.test"}, Path: dir}
	if err := AddSite(site); err != nil {
		t.Fatal(err)
	}
	if err := AddSite(Site{Name: "acme-eu", Domains: []string{"acme-eu.test"}, Path: t.TempDir()}); err != nil {
		t.Fatal(err)
	}
	if _, err := site.Instances(); err == nil || !strings.Contains(err.Error(), "acme-eu") {
		t.Errorf("Instances err = %v, want a refusal naming site acme-eu", err)
	}
	writeProjectFile(t, dir, ".lerd.yaml", "instances:\n  us: {}\n")
	if err := site.AddInstance("eu", InstanceConfig{}); err == nil || !strings.Contains(err.Error(), "acme-eu") {
		t.Errorf("AddInstance err = %v, want a refusal naming site acme-eu", err)
	}
}

// Site acme's instance eu-x and site acme-eu's instance x would both run
// lerd-queue-acme-eu-x, so the full names are compared, not just site names.
func TestSiteInstances_refusesUnitsAnotherSitesInstanceOwns(t *testing.T) {
	setConfigDir(t)
	dir, other := t.TempDir(), t.TempDir()
	writeProjectFile(t, dir, ".lerd.yaml", "instances:\n  eu-x: {}\n")
	writeProjectFile(t, other, ".lerd.yaml", "instances:\n  x: {}\n")
	site := Site{Name: "acme", Domains: []string{"acme.test"}, Path: dir}
	for _, s := range []Site{site, {Name: "acme-eu", Domains: []string{"acme-eu.test"}, Path: other}} {
		if err := AddSite(s); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := site.Instances(); err == nil || !strings.Contains(err.Error(), "acme-eu") {
		t.Errorf("Instances err = %v, want a refusal naming site acme-eu", err)
	}
}

// A worktree whose units would be another's is left out of the instances alone,
// so the instances still resolve. A directory named eu owns instance eu's units,
// and eu's copy in worktree feat would be instance eu-feat's.
func TestSiteWorktreeInstanceClash_leavesOutTheWorktreeAlone(t *testing.T) {
	setConfigDir(t)
	dir := t.TempDir()
	site := Site{Name: "acme", Domains: []string{"acme.test"}, Path: dir}
	if err := AddSite(site); err != nil {
		t.Fatal(err)
	}
	prev := WorktreeCheckouts
	t.Cleanup(func() { WorktreeCheckouts = prev })
	WorktreeCheckouts = func(*Site) []string { return []string{"/wt/feat", "/wt/eu"} }

	writeProjectFile(t, dir, ".lerd.yaml", "instances:\n  eu: {}\n  eu-feat: {}\n")
	if insts, err := site.Instances(); err != nil || len(insts) != 2 {
		t.Fatalf("Instances = %v, %v; want both, whatever the worktrees", InstanceNames(insts), err)
	}
	for _, c := range []struct {
		path, unit string
		own        bool
	}{
		{"/wt/eu", "acme-eu", true},
		{"/wt/feat", "acme-eu-feat", false},
	} {
		got := site.WorktreeInstanceClash(c.path)
		if got.Unit != c.unit || got.OwnUnits != c.own || !strings.Contains(got.String(), "instance eu") {
			t.Errorf("%s: clash = %+v, want unit %s, own %v, naming instance eu", c.path, got, c.unit, c.own)
		}
	}
	if got := site.WorktreeInstanceClash("/wt/fix"); got.Taken() {
		t.Errorf("/wt/fix: clash = %+v, want none", got)
	}

	writeProjectFile(t, dir, ".lerd.yaml", "instances:\n  us: {}\n")
	WorktreeCheckouts = func(*Site) []string { return []string{"/wt/feat"} }
	if err := site.AddInstance("us-feat", InstanceConfig{}); err == nil || !strings.Contains(err.Error(), "us-feat") {
		t.Errorf("adding us-feat beside worktree feat: %v, want a refusal", err)
	}
}

// App acme's instance eu runs lerd-queue-acme-eu-feat in worktree feat, which
// is site acme-eu-feat's own queue: worktree feat is left out of the instances,
// and lerd instance add refuses eu while both are there.
func TestSiteWorktreeInstanceClash_anotherSitesUnits(t *testing.T) {
	setConfigDir(t)
	dir := t.TempDir()
	site := Site{Name: "acme", Domains: []string{"acme.test"}, Path: dir}
	for _, s := range []Site{site, {Name: "acme-eu-feat", Domains: []string{"acme-eu-feat.test"}, Path: t.TempDir()}} {
		if err := AddSite(s); err != nil {
			t.Fatal(err)
		}
	}
	prev := WorktreeCheckouts
	t.Cleanup(func() { WorktreeCheckouts = prev })
	WorktreeCheckouts = func(*Site) []string { return []string{"/wt/feat"} }

	// LoadProjectConfig caches by mtime and size, so a same-size rewrite within one
	// clock tick reads stale. This file is sized apart from the next one for that.
	writeProjectFile(t, dir, ".lerd.yaml", "instances:\n  usa: {}\n")
	if err := site.AddInstance("eu", InstanceConfig{}); err == nil || !strings.Contains(err.Error(), "site acme-eu-feat") {
		t.Errorf("adding eu beside worktree feat: %v, want a refusal naming site acme-eu-feat", err)
	}
	writeProjectFile(t, dir, ".lerd.yaml", "instances:\n  eu: {}\n")
	if _, err := site.Instances(); err != nil {
		t.Fatalf("Instances: %v, want eu resolved", err)
	}
	if got := site.WorktreeInstanceClash("/wt/feat"); got.Unit != "acme-eu-feat" || got.Owner != "site acme-eu-feat" {
		t.Errorf("clash = %+v, want acme-eu-feat, site acme-eu-feat's", got)
	}
}

// Site acme-eu-feat's worktree x runs lerd-<worker>-acme-eu-feat-x, the unit
// acme's instance eu would run in acme's worktree feat-x.
func TestSiteWorktreeInstanceClash_anotherSitesWorktreeUnits(t *testing.T) {
	setConfigDir(t)
	dir := t.TempDir()
	site := Site{Name: "acme", Domains: []string{"acme.test"}, Path: dir}
	for _, s := range []Site{site, {Name: "acme-eu-feat", Domains: []string{"acme-eu-feat.test"}, Path: t.TempDir()}} {
		if err := AddSite(s); err != nil {
			t.Fatal(err)
		}
	}
	prev := WorktreeCheckouts
	t.Cleanup(func() { WorktreeCheckouts = prev })
	WorktreeCheckouts = func(s *Site) []string {
		if s.Name == "acme-eu-feat" {
			return []string{"/other/x"}
		}
		return []string{"/wt/feat-x"}
	}

	// LoadProjectConfig caches by mtime and size, so a same-size rewrite within one
	// clock tick reads stale. This file is sized apart from the next one for that.
	writeProjectFile(t, dir, ".lerd.yaml", "instances:\n  usa: {}\n")
	if err := site.AddInstance("eu", InstanceConfig{}); err == nil || !strings.Contains(err.Error(), "acme-eu-feat-x") {
		t.Errorf("adding eu beside worktree feat-x: %v, want a refusal naming acme-eu-feat-x", err)
	}
	writeProjectFile(t, dir, ".lerd.yaml", "instances:\n  eu: {}\n")
	if _, err := site.Instances(); err != nil {
		t.Fatalf("Instances: %v, want eu resolved", err)
	}
	if got := site.WorktreeInstanceClash("/wt/feat-x"); got.Unit != "acme-eu-feat-x" || got.Owner != "site acme-eu-feat" {
		t.Errorf("clash = %+v, want acme-eu-feat-x, site acme-eu-feat's", got)
	}
}

// Sites acme-app and acme-eu-feat have no instances. Their worktrees feat and x
// would run lerd-<worker>-acme-app-feat, acme's instance app-feat's unit, and
// -acme-eu-feat-x, acme's instance eu's in its worktree feat-x.
func instanceUnitNeighbours(t *testing.T) (acme, acmeApp, acmeEUFeat Site) {
	t.Helper()
	setConfigDir(t)
	acme = Site{Name: "acme", Domains: []string{"acme.test"}, Path: t.TempDir()}
	acmeApp = Site{Name: "acme-app", Domains: []string{"acme-app.test"}, Path: t.TempDir()}
	acmeEUFeat = Site{Name: "acme-eu-feat", Domains: []string{"acme-eu-feat.test"}, Path: t.TempDir()}
	for _, s := range []Site{acme, acmeApp, acmeEUFeat} {
		if err := AddSite(s); err != nil {
			t.Fatal(err)
		}
	}
	prev := WorktreeCheckouts
	t.Cleanup(func() { WorktreeCheckouts = prev })
	WorktreeCheckouts = func(s *Site) []string {
		if s.Name == "acme" {
			return []string{"/wt/feat-x"}
		}
		return nil
	}
	return acme, acmeApp, acmeEUFeat
}

// A site without instances refuses a worktree whose own units another site's
// instance runs, on its checkout or in its worktree.
func TestSiteWorktreeUnitsFree_aSiteWithoutInstancesRefusesAnInstancesUnit(t *testing.T) {
	acme, acmeApp, acmeEUFeat := instanceUnitNeighbours(t)
	writeProjectFile(t, acme.Path, ".lerd.yaml", "instances:\n  eu: {}\n  app-feat: {}\n")

	if err := acmeApp.WorktreeUnitsFree("/y/feat"); err == nil || !strings.Contains(err.Error(), "acme-app-feat would be site acme's") {
		t.Errorf("acme-app adding worktree feat: %v, want a refusal naming site acme", err)
	}
	if err := acmeEUFeat.WorktreeUnitsFree("/z/x"); err == nil || !strings.Contains(err.Error(), "acme-eu-feat-x would be site acme's") {
		t.Errorf("acme-eu-feat adding worktree x: %v, want a refusal naming site acme", err)
	}
	if err := acmeApp.WorktreeUnitsFree("/y/other"); err != nil {
		t.Errorf("acme-app adding worktree other: %v, want it allowed", err)
	}
}

// Worktrees that were there first refuse a newcomer instance, and when the
// instances arrive anyway, as by a pull, the worktrees are left out, not them.
func TestSiteInstances_leavesOutAnotherSitesOlderWorktree(t *testing.T) {
	acme, acmeApp, acmeEUFeat := instanceUnitNeighbours(t)
	inner := WorktreeCheckouts
	WorktreeCheckouts = func(s *Site) []string {
		switch s.Name {
		case "acme-app":
			return []string{"/y/feat"}
		case "acme-eu-feat":
			return []string{"/z/x"}
		}
		return inner(s)
	}

	// LoadProjectConfig caches by mtime and size, so a same-size rewrite within one
	// clock tick reads stale. This file is sized apart from the next one for that.
	writeProjectFile(t, acme.Path, ".lerd.yaml", "instances:\n  usa: {}\n")
	for name, owner := range map[string]string{"app-feat": "site acme-app", "eu": "site acme-eu-feat"} {
		if err := acme.AddInstance(name, InstanceConfig{}); err == nil || !strings.Contains(err.Error(), owner) {
			t.Errorf("adding %s: %v, want a refusal naming %s", name, err, owner)
		}
	}
	writeProjectFile(t, acme.Path, ".lerd.yaml", "instances:\n  eu: {}\n  app-feat: {}\n")
	if all, err := acme.Instances(); err != nil || len(all) != 2 {
		t.Fatalf("Instances = %v, %v, want eu and app-feat", all, err)
	}
	for _, tc := range []struct {
		site       Site
		path, unit string
	}{{acmeApp, "/y/feat", "acme-app-feat"}, {acmeEUFeat, "/z/x", "acme-eu-feat-x"}} {
		got := tc.site.WorktreeInstanceClash(tc.path)
		if !got.OwnUnits || got.Unit != tc.unit || got.Owner != "site acme" {
			t.Errorf("%s's clash = %+v, want its own unit %s left to site acme", tc.site.Name, got, tc.unit)
		}
	}
}

// Two sites' claims on one unit merge. Site x's instance y-z-w and site x-y's worktree
// z-w both run x-y-z-w, which stays an instance's; site p-q-r and site p's worktree
// q-r both run p-q-r, which stays a checkout's, so p-q's instance r is refused.
func TestSiteWorktreeUnitsFree_twoSitesOwningOneUnitKeepTheInstance(t *testing.T) {
	setConfigDir(t)
	sites := []Site{
		{Name: "x", Domains: []string{"x.test"}, Path: t.TempDir()},
		{Name: "x-y", Domains: []string{"x-y.test"}, Path: t.TempDir()},
		{Name: "x-y-z", Domains: []string{"x-y-z.test"}, Path: t.TempDir()},
		{Name: "p-q-r", Domains: []string{"p-q-r.test"}, Path: t.TempDir()},
		{Name: "p", Domains: []string{"p.test"}, Path: t.TempDir()},
		{Name: "p-q", Domains: []string{"p-q.test"}, Path: t.TempDir()},
	}
	for _, s := range sites {
		if err := AddSite(s); err != nil {
			t.Fatal(err)
		}
	}
	prev := WorktreeCheckouts
	t.Cleanup(func() { WorktreeCheckouts = prev })
	WorktreeCheckouts = func(s *Site) []string {
		switch s.Name {
		case "x-y":
			return []string{"/wt/z-w"}
		case "p":
			return []string{"/wt/q-r"}
		}
		return nil
	}
	writeProjectFile(t, sites[0].Path, ".lerd.yaml", "instances:\n  y-z-w: {}\n")
	writeProjectFile(t, sites[2].Path, ".lerd.yaml", "instances:\n  q: {}\n")
	writeProjectFile(t, sites[5].Path, ".lerd.yaml", "instances:\n  r: {}\n")

	if err := sites[2].WorktreeUnitsFree("/p/w"); err == nil || !strings.Contains(err.Error(), "x-y-z-w would be site x's") {
		t.Errorf("x-y-z adding worktree w: %v, want a refusal naming site x", err)
	}
	if _, err := sites[5].Instances(); err == nil || !strings.Contains(err.Error(), "site p-q-r") {
		t.Errorf("p-q's instance r: %v, want a refusal naming site p-q-r", err)
	}
}

// A per-instance worker's subdomain sits under each instance's domain, so the
// paused page and the idle engine find the site from it, and not the site's own.
func TestFindSiteByHost_resolvesAnInstanceWorkerSubdomain(t *testing.T) {
	setConfigDir(t)
	dir := t.TempDir()
	proj := &ProjectConfig{Framework: "laravel", Workers: []string{"ws"}, Instances: Instances{"us": {Workers: &[]string{"ws"}}, "eu": {Domains: []string{"europe"}, Workers: &[]string{"ws"}}},
		CustomWorkers: map[string]FrameworkWorker{"ws": {Command: "php artisan ws:serve", Proxy: &WorkerProxy{Subdomain: "ws"}}}}
	if err := SaveProjectConfig(dir, proj); err != nil {
		t.Fatal(err)
	}
	if err := AddSite(Site{Name: "app", Domains: []string{"app.test"}, Path: dir, Framework: "laravel"}); err != nil {
		t.Fatal(err)
	}
	for _, host := range []string{"ws.us.app.test", "ws.europe.test"} {
		if s, err := FindSiteByHost(host); err != nil || s.Name != "app" {
			t.Errorf("FindSiteByHost(%q) = %v, %v, want site app", host, s, err)
		}
	}
	if s, err := FindSiteByHost("ws.app.test"); err == nil {
		t.Errorf("FindSiteByHost(ws.app.test) = %s, want not found, since ws runs per instance", s.Name)
	}
}

// An instance's worker listens on the port its own values name, else the
// checkout's, else the definition's default.
func TestSiteWorkerProxyPort_readsTheInstancesValues(t *testing.T) {
	setConfigDir(t)
	dir := t.TempDir()
	writeProjectFile(t, dir, ".env", "WS_PORT=6005\n")
	site := Site{Name: "app", Domains: []string{"app.test"}, Path: dir}
	np := NamedProxy{Worker: "ws", Proxy: &WorkerProxy{PortEnvKey: "WS_PORT", DefaultPort: 6001}}
	eu := Instance{Name: "eu", Domains: []string{"eu.app.test"}, EnvOverrides: map[string]string{"WS_PORT": "6002"}}
	us := Instance{Name: "us", Domains: []string{"us.app.test"}}
	for name, c := range map[string]struct {
		inst *Instance
		want int
	}{"site": {nil, 6005}, "eu": {&eu, 6002}, "us": {&us, 6005}} {
		if got := site.WorkerProxyPort(np, c.inst); got != c.want {
			t.Errorf("%s: port = %d, want %d", name, got, c.want)
		}
	}
}

// An instance on a database server gets a database of its own, named by its
// db.database or after the site and instance; on SQLite its own file decides.
func TestSiteInstanceValues_nameTheInstancesDatabase(t *testing.T) {
	setConfigDir(t)
	installStoreFramework(t, acmeWithSQLite())
	dir := t.TempDir()
	writeProjectFile(t, dir, "acme.lock", "")
	writeProjectFile(t, dir, ".env", "DB_CONNECTION=mysql\nDB_HOST=lerd-mysql\nDB_DATABASE=acme\n")
	writeProjectFile(t, dir, ".lerd.yaml", "instances:\n  eu: {}\n  us:\n    db: {database: shop_us}\n")
	site := Site{Name: "acme-shop", Domains: []string{"acme.test"}, Path: dir}
	for name, want := range map[string]string{"eu": "acme_shop_eu", "us": "shop_us"} {
		inst, err := site.Instance(name)
		if err != nil {
			t.Fatal(err)
		}
		if got := site.InstanceValues(inst)["DB_DATABASE"]; got != want {
			t.Errorf("%s: DB_DATABASE = %q, want %q", name, got, want)
		}
	}

	writeProjectFile(t, dir, ".env", "DB_CONNECTION=sqlite\n")
	writeProjectFile(t, dir, ".lerd.yaml", "instances:\n  eu:\n    env_overrides: {DB_DATABASE: database/eu.sqlite}\n")
	inst, err := site.Instance("eu")
	if err != nil {
		t.Fatal(err)
	}
	if got := site.InstanceValues(inst)["DB_DATABASE"]; got != "database/eu.sqlite" {
		t.Errorf("sqlite: DB_DATABASE = %q, want the instance's own file", got)
	}
}

// An instance's explicit workers: [] and a left-out list both run no worker,
// and a save keeps each as written.
func TestSiteInstances_emptyWorkersListRunsNone(t *testing.T) {
	setConfigDir(t)
	dir := t.TempDir()
	writeProjectFile(t, dir, ".lerd.yaml", "workers: [queue]\ninstances:\n  eu:\n    workers: []\n  us: {}\n")
	site := Site{Name: "acme", Domains: []string{"acme.test"}, Path: dir}
	check := func(when string) {
		t.Helper()
		for name, want := range map[string][]string{"eu": {}, "us": {}} {
			inst, err := site.Instance(name)
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(inst.Workers, want) {
				t.Errorf("%s: %s workers = %v, want %v", when, name, inst.Workers, want)
			}
		}
	}
	check("loaded")
	if err := site.AddInstance("ap", InstanceConfig{}); err != nil {
		t.Fatal(err)
	}
	check("saved")
}

// A framework that addresses its database by one URL, as Symfony's DATABASE_URL
// does, gets that URL with the instance's database in it.
func TestSiteInstanceValues_nameTheInstancesDatabaseInTheURL(t *testing.T) {
	site, inst := urlInstanceSite(t)
	if got, want := site.InstanceValues(inst)["DATABASE_URL"], "mysql://root:lerd@lerd-mysql:3306/acme_eu"; got != want {
		t.Errorf("DATABASE_URL = %q, want %q", got, want)
	}
}

// A worktree whose own DATABASE_URL carries other credentials keeps them in its
// instance values, and only the database name changes.
func TestSiteWorktreeInstanceValues_keepTheWorktreesConnection(t *testing.T) {
	site, inst := urlInstanceSite(t)
	wt := t.TempDir()
	writeProjectFile(t, wt, ".env", "DATABASE_URL=mysql://feat:secret@lerd-mysql:3306/acme_feat?charset=utf8mb4\n")
	if got, want := site.WorktreeInstanceValues(inst, "feat", wt)["DATABASE_URL"], "mysql://feat:secret@lerd-mysql:3306/acme_eu?charset=utf8mb4"; got != want {
		t.Errorf("DATABASE_URL = %q, want %q", got, want)
	}
}

// urlInstanceSite is acme, which addresses its database by DATABASE_URL as
// Symfony does, with the instance eu.
func urlInstanceSite(t *testing.T) (Site, Instance) {
	t.Helper()
	setConfigDir(t)
	installStoreFramework(t, &Framework{
		Name:   "acme",
		Detect: []FrameworkRule{{File: "acme.lock"}},
		Env: FrameworkEnvConf{File: ".env", Services: map[string]FrameworkServiceDef{
			"mysql": {Detect: []FrameworkServiceDetect{{Key: "DATABASE_URL"}}, Vars: []string{"DATABASE_URL=mysql://root:lerd@lerd-mysql:3306/{{site}}"}},
		}},
	})
	dir := t.TempDir()
	writeProjectFile(t, dir, "acme.lock", "")
	writeProjectFile(t, dir, ".env", "DATABASE_URL=mysql://root:lerd@lerd-mysql:3306/acme\n")
	writeProjectFile(t, dir, ".lerd.yaml", "instances:\n  eu: {}\n")
	site := Site{Name: "acme", Domains: []string{"acme.test"}, Path: dir}
	inst, err := site.Instance("eu")
	if err != nil {
		t.Fatal(err)
	}
	return site, inst
}

// A db command in a worktree of an app with instances acts as the main checkout
// does: without -i it keeps the database the checkout names, and -i reaches that instance's database as the
// worktree serves it, its isolated copy when the worktree has a database.
func TestInstanceDatabaseFor_worktreeActsAsTheCheckout(t *testing.T) {
	setConfigDir(t)
	installStoreFramework(t, acmeWithSQLite())
	main, wt := t.TempDir(), t.TempDir()
	for _, dir := range []string{main, wt} {
		writeProjectFile(t, dir, "acme.lock", "")
		writeProjectFile(t, dir, ".env", "DB_CONNECTION=mysql\nDB_HOST=lerd-mysql\nDB_DATABASE=acme\n")
		writeProjectFile(t, dir, ".lerd.yaml", "instances:\n  eu: {}\n  us: {}\n")
	}
	site := Site{Name: "acme", Domains: []string{"acme.test"}, Path: main}
	if err := AddSite(site); err != nil {
		t.Fatal(err)
	}
	prev := WorktreeOf
	WorktreeOf = func(dir string) (*Site, string, bool) { return &site, "feat", SamePath(dir, wt) }
	t.Cleanup(func() { WorktreeOf = prev })

	if db, err := InstanceDatabaseFor(wt, "", ""); err != nil || db != "" {
		t.Errorf("no -i = %q, %v; want the checkout's own database", db, err)
	}
	if db, err := InstanceDatabaseFor(wt, "eu", ""); err != nil || db != "acme_eu" {
		t.Errorf("shared = %q, %v; want acme_eu", db, err)
	}
	if err := AddWorktreeDB(WorktreeDBEntry{Site: "acme", Branch: "feat", Service: "mysql", DBName: "acme_feat"}); err != nil {
		t.Fatal(err)
	}
	if db, err := InstanceDatabaseFor(wt, "eu", ""); err != nil || db != "acme_eu_feat" {
		t.Errorf("isolated = %q, %v; want acme_eu_feat", db, err)
	}
	if db, err := InstanceDatabaseFor(main, "eu", ""); err != nil || db != "acme_eu" {
		t.Errorf("main = %q, %v; want acme_eu", db, err)
	}
}

// An instance that sets nothing is written as its bare name, with no {}, the
// block style the rest of .lerd.yaml uses, and still reads back as declared.
func TestSiteAddInstance_writesAnEmptyInstanceBare(t *testing.T) {
	setConfigDir(t)
	dir := t.TempDir()
	writeProjectFile(t, dir, ".lerd.yaml", "framework: laravel\n")
	site := Site{Name: "acme", Domains: []string{"acme.test"}, Path: dir}

	if err := site.AddInstance("test", InstanceConfig{}); err != nil {
		t.Fatal(err)
	}
	committed := readProjectFile(t, dir, ".lerd.yaml")
	if !strings.Contains(committed, "instances:\n    test:\n") && !strings.Contains(committed, "instances:\n  test:\n") || strings.Contains(committed, "{}") {
		t.Errorf("committed .lerd.yaml = %q, want test: with no {}", committed)
	}
	if names := instanceNamesOf(t, &site); !reflect.DeepEqual(names, []string{"test"}) {
		t.Errorf("instances = %v, want test", names)
	}
}
