package cli

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/geodro/lerd/internal/config"
)

// On loopback DB_HOST names no service, so a site lerd moved onto a drop-in's
// published port is recognised by that port, not handed to the framework's mysql.
func TestRunEnv_LoopbackSiteStaysOnItsDropIn(t *testing.T) {
	dir, calls := foreignDBSite(t, "APP_KEY=base64:x\nDB_CONNECTION=mysql\nDB_HOST=127.0.0.1\nDB_PORT=3307\nDB_DATABASE=legacy_shop\nDB_USERNAME=root\nDB_PASSWORD=lerd\n")
	svc := &config.CustomService{
		Name: "mariadb-10-11", Image: "docker.io/library/mariadb:10.11", Family: "mariadb", EnvRole: "mysql",
		Ports:   []string{"3307:3306"},
		EnvVars: []string{"DB_CONNECTION=mysql", "DB_HOST=lerd-mariadb-10-11", "DB_PORT=3306", "DB_DATABASE=lerd", "DB_USERNAME=root", "DB_PASSWORD=lerd"},
	}
	if err := config.SaveCustomService(svc); err != nil {
		t.Fatal(err)
	}
	envKeepForeignDB = true
	if err := runEnv(nil, nil); err != nil {
		t.Fatal(err)
	}
	got := envOf(t, dir)
	t.Logf("env after:\n%s\ncalls: %+v", got, calls)
	if !strings.Contains(got, "DB_PORT=3307\n") || slices.Contains(calls.started, "mysql") {
		t.Errorf("moved off mariadb-10-11:\n%s\n%+v", got, calls)
	}
	if !strings.Contains(got, "DB_DATABASE=legacy_shop\n") {
		t.Errorf("renamed the database:\n%s", got)
	}
}

// An external server on 3306 shares lerd mysql's container port, so a loopback
// site picking it must keep that port rather than take mysql's published one.
func TestRunEnv_LoopbackSiteKeepsTheExternalServersPort(t *testing.T) {
	dir, _ := foreignDBSite(t, "APP_KEY=base64:x\nDB_CONNECTION=mysql\nDB_HOST=127.0.0.1\nDB_PORT=3307\nDB_DATABASE=shop\nDB_USERNAME=root\nDB_PASSWORD=lerd\n")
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
	cfg, err := config.LoadGlobal()
	if err != nil {
		t.Fatal(err)
	}
	cfg.Services["mysql"] = config.ServiceConfig{PublishedPort: 3307}
	if err := config.SaveGlobal(cfg); err != nil {
		t.Fatal(err)
	}
	if err := config.ReplaceProjectDBService(dir, "dbngin80"); err != nil {
		t.Fatal(err)
	}
	if err := runEnv(nil, nil); err != nil {
		t.Fatal(err)
	}
	if got := envOf(t, dir); !strings.Contains(got, "DB_HOST=127.0.0.1\n") || !strings.Contains(got, "DB_PORT=3306\n") {
		t.Errorf("not on the external server's port:\n%s", got)
	}
}

// A run lerd starts on its own only moves the address, so a database named
// other than the site keeps its name; one the user asks for still renames it.
func TestRunEnv_AutomaticRunKeepsTheDatabaseName(t *testing.T) {
	for keep, want := range map[bool]string{true: "DB_DATABASE=legacy_shop\n", false: "DB_DATABASE=shop\n"} {
		dir, _ := foreignDBSite(t, "APP_KEY=base64:x\nDB_CONNECTION=mysql\nDB_HOST=lerd-mysql\nDB_PORT=3306\nDB_DATABASE=legacy_shop\nDB_USERNAME=root\nDB_PASSWORD=lerd\n")
		envKeepForeignDB = keep
		if err := runEnv(nil, nil); err != nil {
			t.Fatal(err)
		}
		if got := envOf(t, dir); !strings.Contains(got, want) {
			t.Errorf("keep=%v: want %q in\n%s", keep, want, got)
		}
	}
}

// A database picked in .lerd.yaml wins over the one the env still names, or
// db:use onto another server would end on the old one.
func TestRunEnv_APickedDatabaseWinsOverTheOneTheEnvNames(t *testing.T) {
	dir, calls := foreignDBSite(t, "APP_KEY=base64:x\nDB_CONNECTION=mysql\nDB_HOST=lerd-mariadb-10-11\nDB_PORT=3306\nDB_DATABASE=shop\nDB_USERNAME=root\nDB_PASSWORD=lerd\n")
	if err := config.SaveCustomService(&config.CustomService{
		Name: "mariadb-10-11", Image: "docker.io/library/mariadb:10.11", Family: "mariadb", EnvRole: "mysql",
		Ports:   []string{"3307:3306"},
		EnvVars: []string{"DB_CONNECTION=mysql", "DB_HOST=lerd-mariadb-10-11", "DB_PORT=3306", "DB_DATABASE=lerd", "DB_USERNAME=root", "DB_PASSWORD=lerd"},
	}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".lerd.yaml"), []byte("services:\n  - mysql\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := runEnv(nil, nil); err != nil {
		t.Fatal(err)
	}
	if slices.Contains(calls.started, "mariadb-10-11") || !slices.Contains(calls.started, "mysql") {
		t.Errorf("did not follow the pick:\n%s\n%+v", envOf(t, dir), calls)
	}
}

// A run lerd starts on its own only moves the address, so the driver a site
// picked stays, on lerd's mysql and on a drop-in alike, in both runtimes.
func TestRunEnv_AutomaticRunKeepsTheDriver(t *testing.T) {
	for _, host := range []string{"DB_HOST=lerd-mysql\nDB_PORT=3306", "DB_HOST=lerd-mariadb-10-11\nDB_PORT=3306", "DB_HOST=127.0.0.1\nDB_PORT=3307"} {
		dir, _ := foreignDBSite(t, "APP_KEY=base64:x\nDB_CONNECTION=mariadb\n"+host+"\nDB_DATABASE=shop\nDB_USERNAME=root\nDB_PASSWORD=lerd\n")
		if err := config.SaveCustomService(&config.CustomService{
			Name: "mariadb-10-11", Image: "docker.io/library/mariadb:10.11", Family: "mariadb", EnvRole: "mysql",
			Ports:   []string{"3307:3306"},
			EnvVars: []string{"DB_CONNECTION=mysql", "DB_HOST=lerd-mariadb-10-11", "DB_PORT=3306", "DB_DATABASE=lerd", "DB_USERNAME=root", "DB_PASSWORD=lerd"},
		}); err != nil {
			t.Fatal(err)
		}
		envKeepForeignDB = true
		if err := runEnv(nil, nil); err != nil {
			t.Fatal(err)
		}
		if got := envOf(t, dir); !strings.Contains(got, "DB_CONNECTION=mariadb\n") {
			t.Errorf("%s: driver changed:\n%s", host, got)
		}
	}
}

// A connection URL holds the address as well as the driver, so it still moves.
func TestKeepPickedDrivers_LeavesAConnectionURLToMove(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "symfony.lock"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := config.AddSite(config.Site{Name: "shop", Domains: []string{"shop.test"}, Path: dir, Framework: "symfony"}); err != nil {
		t.Fatal(err)
	}
	fw := &config.Framework{Env: config.FrameworkEnvConf{Services: map[string]config.FrameworkServiceDef{
		"mysql": {Detect: []config.FrameworkServiceDetect{{Key: "DATABASE_URL", ValuePrefix: "mysql"}}},
	}}}
	updates := map[string]string{"DATABASE_URL": "mysql://root:lerd@127.0.0.1:3306/shop"}
	keepPickedDrivers(fw, dir, map[string]string{"DATABASE_URL": "mysql://root:lerd@lerd-mysql:3306/shop"}, updates)
	if got := updates["DATABASE_URL"]; !strings.Contains(got, "@127.0.0.1:") {
		t.Errorf("DATABASE_URL = %q", got)
	}
}
