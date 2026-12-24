package cli

import (
	"fmt"
	"net"
	"os"
	"path/filepath"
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
		"lerd env:restore && lerd service external my-mysql --engine mysql --host 127.0.0.1 --port " + port + " --user app && lerd db:use my-mysql",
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
	got := keepServerCommand(config.ForeignDB{Host: "127.0.0.1", Port: "3306", Engine: "mysql", User: "a; rm -rf ~"}, false)
	if !strings.Contains(got, "--user 'a; rm -rf ~'") || strings.Contains(got, "env:restore") {
		t.Errorf("command = %s", got)
	}
}
