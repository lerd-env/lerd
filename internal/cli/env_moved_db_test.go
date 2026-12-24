package cli

import (
	"fmt"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/geodro/lerd/internal/config"
)

// listeningPort is a port on 127.0.0.1 something answers on, until stop.
func listeningPort(t *testing.T) (port string, stop func()) {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	return fmt.Sprint(l.Addr().(*net.TCPAddr).Port), func() { l.Close() }
}

func ownServerEnv(port, user string) string {
	return "APP_KEY=base64:x\nDB_CONNECTION=mysql\nDB_HOST=127.0.0.1\nDB_PORT=" + port + "\nDB_DATABASE=my_real_data\nDB_USERNAME=" + user + "\nDB_PASSWORD=pw\n"
}

// Moving a working site to lerd's empty database looks like lost data, so the run
// says where the data is and how to go either way.
func TestRunEnv_SaysWhenItMovesASiteOffItsOwnDatabase(t *testing.T) {
	port, _ := listeningPort(t)
	dir, _ := foreignDBSite(t, ownServerEnv(port, "app"))
	out := captureStdout(t, func() {
		if err := runEnv(nil, nil); err != nil {
			t.Fatal(err)
		}
	})
	for _, want := range []string{
		"127.0.0.1:" + port, "Nothing was copied",
		"https://lerd.sh/getting-started/moving-databases",
		"lerd service external my-mysql --engine mysql --host 127.0.0.1 --port " + port + " --user app && lerd db:use my-mysql --database my_real_data",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(envOf(t, dir), "DB_USERNAME=app") {
		t.Error("the site was not moved, so this proves nothing")
	}
	again := captureStdout(t, func() { _ = runEnv(nil, nil) })
	if strings.Contains(again, "Nothing was copied") {
		t.Errorf("said it again on a site already on lerd:\n%s", again)
	}
}

func TestRunEnv_SaysNothingWhenNoDatabaseIsLeftBehind(t *testing.T) {
	quiet := func(t *testing.T) {
		t.Helper()
		if out := captureStdout(t, func() { _ = runEnv(nil, nil) }); strings.Contains(out, "Nothing was copied") {
			t.Errorf("claimed a database was left behind:\n%s", out)
		}
	}
	t.Run("nothing answers, as with a stock env", func(t *testing.T) {
		port, stop := listeningPort(t)
		stop()
		foreignDBSite(t, ownServerEnv(port, "root"))
		quiet(t)
	})
	t.Run("an automatic run keeps the connection", func(t *testing.T) {
		port, _ := listeningPort(t)
		foreignDBSite(t, ownServerEnv(port, "app"))
		envKeepForeignDB = true
		quiet(t)
	})
	t.Run("a fresh clone has only the example", func(t *testing.T) {
		port, _ := listeningPort(t)
		dir, _ := foreignDBSite(t, ownServerEnv(port, "root"))
		if err := os.Rename(filepath.Join(dir, ".env"), filepath.Join(dir, ".env.example")); err != nil {
			t.Fatal(err)
		}
		quiet(t)
	})
	t.Run("the answer comes from lerd's own service", func(t *testing.T) {
		port, _ := listeningPort(t)
		foreignDBSite(t, ownServerEnv(port, "root"))
		prev := lerdRunsOnPort
		lerdRunsOnPort = func(string) bool { return true }
		t.Cleanup(func() { lerdRunsOnPort = prev })
		quiet(t)
	})
	t.Run("a server the user added to lerd is left on purpose", func(t *testing.T) {
		port, _ := listeningPort(t)
		foreignDBSite(t, ownServerEnv(port, "app"))
		n, _ := strconv.Atoi(port)
		saveExternal(t, &config.CustomService{Name: "dbngin", Family: "mysql",
			External: &config.ExternalDB{Host: "host.containers.internal", Port: n, User: "app"}}, "pw")
		quiet(t)
	})
	t.Run("the override file keeps the site there", func(t *testing.T) {
		port, _ := listeningPort(t)
		dir, _ := foreignDBSite(t, ownServerEnv(port, "app"))
		override := "DB_HOST=127.0.0.1\nDB_PORT=" + port + "\nDB_USERNAME=app\nDB_PASSWORD=pw\nLERD_EXTERNAL_SERVICES=mysql\n"
		if err := os.WriteFile(filepath.Join(dir, ".env.lerd_override"), []byte(override), 0o600); err != nil {
			t.Fatal(err)
		}
		quiet(t)
	})
}

// The values come from a project's own env file, so a hostile one must not put a
// command of its own into the line people copy.
func TestKeepServerCommand_QuotesWhatTheEnvSays(t *testing.T) {
	got := keepServerCommand(config.ForeignDB{Host: "127.0.0.1", Port: "3306", Engine: "mysql", User: "a; rm -rf ~", Database: "$(id)"})
	if !strings.Contains(got, "--user 'a; rm -rf ~'") || !strings.Contains(got, "--database '$(id)'") {
		t.Errorf("command = %s", got)
	}
}

// The database keeps its own name on the way back, a default one like laravel
// included, and later runs leave the site on it.
func TestDbUse_PutsTheSiteBackOnTheDatabaseItNames(t *testing.T) {
	for _, name := range []string{"shop_prod", "laravel", "shop.prod"} {
		t.Run(name, func(t *testing.T) {
			dir, calls := foreignDBSite(t, "APP_NAME=lerd-demo\nAPP_KEY=base64:x\nDB_CONNECTION=mysql\nDB_HOST=lerd-mysql\nDB_PORT=3306\nDB_DATABASE=shop\nDB_USERNAME=root\nDB_PASSWORD=lerd\n")
			saveExternal(t, &config.CustomService{Name: "own", Family: "mysql",
				EnvVars:  []string{"DB_HOST=lerd-mysql", "DB_PORT=3306", "DB_USERNAME=root", "DB_PASSWORD=lerd"},
				External: &config.ExternalDB{Host: "host.containers.internal", Port: 3306, User: "app"}}, "pw")
			cmd := NewDbUseCmd()
			cmd.SetArgs([]string{"own", "--database", name})
			if err := cmd.Execute(); err != nil {
				t.Fatal(err)
			}
			if got := envOf(t, dir); !strings.Contains(got, "DB_DATABASE="+name+"\n") {
				t.Errorf("not on %s:\n%s", name, got)
			}
			if want := "own/" + name; !slices.Contains(calls.databases, want) || len(calls.databases) != 1 {
				t.Errorf("databases = %v, want only %s", calls.databases, want)
			}
			dbUseDatabase = "" // a later run is a process of its own, without the flag
			if err := runEnv(nil, nil); err != nil {
				t.Fatal(err)
			}
			if got := envOf(t, dir); !strings.Contains(got, "DB_DATABASE="+name+"\n") {
				t.Errorf("a later run moved it off %s:\n%s", name, got)
			}
		})
	}
}

// A file is no database on a server, and a dot in a name does not make it one.
func TestExternalSiteDB(t *testing.T) {
	site := &config.Site{Name: "shop", WiredServices: []string{"own"}}
	for current, want := range map[string]struct{ first, later string }{
		"shop_prod":                {"shop_prod", "shop_prod"},
		"shop.prod":                {"shop.prod", "shop.prod"},
		"laravel":                  {"shop", "laravel"},
		"":                         {"shop", "shop"},
		"database.sqlite":          {"shop", "database.sqlite"},
		"/srv/shop/database/db.sq": {"shop", "shop"},
	} {
		dir, _ := foreignDBSite(t, "DB_CONNECTION=mysql\nDB_HOST=127.0.0.1\nDB_DATABASE="+current+"\n")
		if got := externalSiteDB(&config.Site{Name: "shop"}, "own", dir, "shop"); got != want.first {
			t.Errorf("%q, pointed there for the first time: %q, want %q", current, got, want.first)
		}
		if got := externalSiteDB(site, "own", dir, "shop"); got != want.later {
			t.Errorf("%q, already there: %q, want %q", current, got, want.later)
		}
	}
	for _, file := range []string{"database.sqlite", "local.db"} {
		dir, _ := foreignDBSite(t, "DB_CONNECTION=sqlite\nDB_DATABASE="+file+"\n")
		for _, s := range []*config.Site{{Name: "shop"}, site} {
			if got := externalSiteDB(s, "own", dir, "shop"); got != "shop" {
				t.Errorf("from SQLite file %q, wired %v: %q, want shop", file, s.WiredServices, got)
			}
		}
	}
}

func TestDbUse_RefusesABadDatabaseNameBeforeWriting(t *testing.T) {
	dir, _ := foreignDBSite(t, dbnginEnv)
	saveExternal(t, &config.CustomService{Name: "own", Family: "mysql",
		External: &config.ExternalDB{Host: "host.containers.internal", Port: 3307, User: "app"}}, "pw")
	cmd := NewDbUseCmd()
	cmd.SetArgs([]string{"own", "--database", "shop/prod"})
	cmd.SilenceUsage, cmd.SilenceErrors = true, true
	if err := cmd.Execute(); err == nil || !strings.Contains(err.Error(), "invalid database name") {
		t.Fatalf("err = %v, want the name refused", err)
	}
	if _, err := os.Stat(filepath.Join(dir, ".lerd.yaml")); err == nil || envOf(t, dir) != dbnginEnv {
		t.Error("a refused name was written")
	}
}
