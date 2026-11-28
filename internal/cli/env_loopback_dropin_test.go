package cli

import (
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
