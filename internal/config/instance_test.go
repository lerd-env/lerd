package config

import (
	"errors"
	"reflect"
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
	writeLocalFixture(t, dir, "instances:\n  EU: {}\n  us:\n    db: {database: \"a;b\"}\n  ap:\n    env_overrides: {\"A B\": x}\n  ok: {}\n", "")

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

func TestSiteInstances_sqliteNeedsAFileEach(t *testing.T) {
	setConfigDir(t)
	installStoreFramework(t, acmeWithSQLite())
	cases := []struct {
		name, yaml, wantErr string
	}{
		{"no file named", "instances:\n  eu: {}\n", "names no database file"},
		{"one file for two", "instances:\n  eu:\n    env_overrides: {DB_DATABASE: database/one.sqlite}\n  us:\n    env_overrides: {DB_DATABASE: database/one.sqlite}\n", "the same database file"},
		{"a file each", "instances:\n  eu:\n    env_overrides: {DB_DATABASE: database/eu.sqlite}\n  us:\n    env_overrides: {DB_DATABASE: database/us.sqlite}\n", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			writeProjectFile(t, dir, "acme.lock", "")
			writeProjectFile(t, dir, ".env", "DB_CONNECTION=sqlite\n")
			writeProjectFile(t, dir, ".lerd.yaml", tc.yaml)
			site := Site{Name: "acme", Domains: []string{"acme.test"}, Path: dir}
			_, err := site.Instances()
			if tc.wantErr == "" && err != nil || tc.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tc.wantErr)) {
				t.Errorf("err = %v, want %q", err, tc.wantErr)
			}
		})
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
