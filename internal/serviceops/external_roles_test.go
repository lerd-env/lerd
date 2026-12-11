package serviceops

import (
	"bufio"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/geodro/lerd/internal/config"
)

func externalRoleFixture(t *testing.T) {
	t.Helper()
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	t.Setenv("PATH", t.TempDir())
	t.Setenv("SHELL", "")
}

// serve answers every connection on a free loopback port with handle.
func serve(t *testing.T, handle func(net.Conn)) int {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	go func() {
		for {
			conn, err := l.Accept()
			if err != nil {
				return
			}
			go func() { defer conn.Close(); handle(conn) }()
		}
	}()
	return l.Addr().(*net.TCPAddr).Port
}

// fakeRedis speaks enough RESP to answer AUTH, PING and INFO.
func fakeRedis(password string) func(net.Conn) { return fakeRedisACL("", password) }

// fakeRedisACL takes only AUTH user password when user is set, like an ACL server.
func fakeRedisACL(user, password string) func(net.Conn) {
	login := []string{"AUTH", password}
	if user != "" {
		login = []string{"AUTH", user, password}
	}
	return func(conn net.Conn) {
		r := bufio.NewReader(conn)
		authed := password == ""
		for {
			line, err := r.ReadString('\n')
			if err != nil {
				return
			}
			n, _ := strconv.Atoi(strings.TrimSpace(line[1:]))
			var args []string
			for range n {
				_, _ = r.ReadString('\n')
				arg, _ := r.ReadString('\n')
				args = append(args, strings.TrimSpace(arg))
			}
			switch {
			case slices.Equal(args, login):
				authed = true
				io.WriteString(conn, "+OK\r\n")
			case args[0] == "AUTH":
				io.WriteString(conn, "-WRONGPASS invalid username-password pair\r\n")
			case !authed:
				io.WriteString(conn, "-NOAUTH Authentication required.\r\n")
			case args[0] == "PING":
				io.WriteString(conn, "+PONG\r\n")
			case args[0] == "INFO":
				body := "# Server\r\nredis_version:7.2.4\r\n"
				fmt.Fprintf(conn, "$%d\r\n%s\r\n", len(body), body)
			}
		}
	}
}

func TestAddExternalDB_ARedisServerAnswersPingFirst(t *testing.T) {
	externalRoleFixture(t)
	port := serve(t, fakeRedis("pw"))
	svc, err := AddExternalDB(ExternalRequest{Name: "cache", Engine: "redis", Host: "127.0.0.1", Port: port, Password: "pw"})
	if err != nil {
		t.Fatal(err)
	}
	if svc.External.Version != "7.2.4" || svc.External.User != "" || svc.External.Tools != "" || svc.Introspect != nil {
		t.Errorf("external = %+v, introspect = %v", svc.External, svc.Introspect)
	}
	if raw, _ := os.ReadFile(config.ExternalDBPasswordFile("cache")); string(raw) != "pw" {
		t.Errorf("password file = %q", raw)
	}
	for _, client := range []string{".my.cnf", ".pgpass"} {
		if _, err := os.Stat(filepath.Join(config.ServiceFilesDir("cache"), client)); err == nil {
			t.Errorf("a cache has no database client to write %s for", client)
		}
	}
	if !strings.Contains(strings.Join(svc.EnvVars, " "), "REDIS_HOST=") {
		t.Errorf("env vars = %v, want the preset's", svc.EnvVars)
	}
}

func TestAddExternalDB_ARedisServerRefusingThePasswordSavesNothing(t *testing.T) {
	externalRoleFixture(t)
	port := serve(t, fakeRedis("pw"))
	_, err := AddExternalDB(ExternalRequest{Name: "cache", Engine: "redis", Host: "127.0.0.1", Port: port, Password: "typo"})
	if err == nil || !strings.Contains(err.Error(), "WRONGPASS") {
		t.Fatalf("got %v", err)
	}
	if config.CustomServiceExists("cache") {
		t.Error("nothing may be saved")
	}
}

func TestAddExternalDB_ARedisServerWithACLsTakesTheUser(t *testing.T) {
	externalRoleFixture(t)
	port := serve(t, fakeRedisACL("app", "pw"))
	svc, err := AddExternalDB(ExternalRequest{Name: "cache", Engine: "redis", Host: "127.0.0.1", Port: port, User: "app", Password: "pw"})
	if err != nil {
		t.Fatal(err)
	}
	if svc.External.User != "app" {
		t.Errorf("user = %q, want app", svc.External.User)
	}
}

// A URL keeps only its scheme, host and port, so a login, path or second port is refused unseen.
func TestAddExternalDB_RefusesWhatAURLWouldDrop(t *testing.T) {
	externalRoleFixture(t)
	var dialed atomic.Bool
	port := strconv.Itoa(serve(t, func(c net.Conn) { dialed.Store(true); c.Close() }))
	for _, req := range []ExternalRequest{
		{Name: "db", Engine: "mysql", Host: "mysql://app:secret@127.0.0.1:" + port},
		{Name: "search", Engine: "meilisearch", Host: "http://127.0.0.1:" + port + "/meili"},
		{Name: "search", Engine: "meilisearch", Host: "http://127.0.0.1:" + port, Port: 7700},
	} {
		if _, err := AddExternalDB(req); err == nil {
			t.Errorf("%s was accepted", req.Host)
		}
	}
	if dialed.Load() {
		t.Error("a server was dialled before its URL was refused")
	}
}

func TestAddExternalDB_AMeilisearchServerAnswersHealthAndTakesTheKey(t *testing.T) {
	externalRoleFixture(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/health":
			io.WriteString(w, `{"status":"available"}`)
		case r.Header.Get("Authorization") != "Bearer masterKey":
			w.WriteHeader(http.StatusForbidden)
		case r.URL.Path == "/version":
			io.WriteString(w, `{"pkgVersion":"1.12.3"}`)
		}
	}))
	t.Cleanup(srv.Close)

	if _, err := AddExternalDB(ExternalRequest{Name: "search", Engine: "meilisearch", Host: srv.URL, Password: "wrong"}); err == nil || !strings.Contains(err.Error(), "403") {
		t.Fatalf("a wrong key: %v", err)
	}
	svc, err := AddExternalDB(ExternalRequest{Name: "search", Engine: "meilisearch", Host: srv.URL, Password: "masterKey"})
	if err != nil {
		t.Fatal(err)
	}
	_, port, _ := net.SplitHostPort(strings.TrimPrefix(srv.URL, "http://"))
	if e := svc.External; e.Scheme != "http" || e.Host != "host.containers.internal" || strconv.Itoa(e.Port) != port || e.Version != "1.12.3" {
		t.Errorf("external = %+v", e)
	}
}

// A redirect would take the key with it, so the probe stops at it instead.
func TestAddExternalDB_AMeilisearchRedirectKeepsTheKey(t *testing.T) {
	externalRoleFixture(t)
	leaked := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/health":
			io.WriteString(w, `{"status":"available"}`)
		case "/version":
			http.Redirect(w, r, "/elsewhere", http.StatusFound)
		case "/elsewhere":
			leaked = r.Header.Get("Authorization") != ""
			io.WriteString(w, `{"pkgVersion":"1.12.3"}`)
		}
	}))
	t.Cleanup(srv.Close)

	_, err := AddExternalDB(ExternalRequest{Name: "search", Engine: "meilisearch", Host: srv.URL, Password: "masterKey"})
	if err == nil || !strings.Contains(err.Error(), "/elsewhere") {
		t.Errorf("a redirect must fail the probe and name the target: %v", err)
	}
	if leaked {
		t.Error("the key followed the redirect")
	}
}

func TestAddExternalDB_AMailServerGreetsFirst(t *testing.T) {
	externalRoleFixture(t)
	smtp := serve(t, func(c net.Conn) { io.WriteString(c, "220 mail ESMTP ready\r\n") })
	if _, err := AddExternalDB(ExternalRequest{Name: "mail", Engine: "mailpit", Host: "127.0.0.1", Port: smtp}); err != nil {
		t.Fatal(err)
	}
	web := serve(t, func(c net.Conn) { io.WriteString(c, "HTTP/1.1 400 Bad Request\r\n\r\n") })
	if _, err := AddExternalDB(ExternalRequest{Name: "web", Engine: "mailpit", Host: "127.0.0.1", Port: web}); err == nil {
		t.Error("a server that does not greet like SMTP must be refused")
	}
}

// Left out, the port is the one the preset's container listens on.
func TestAddExternalDB_DefaultsToThePresetsPort(t *testing.T) {
	req := externalFixture(t, "7.2.4", nil)
	req.Engine, req.Port, req.User, req.Tools = "redis", 0, "", ""
	svc, err := AddExternalDB(req)
	if err != nil {
		t.Fatal(err)
	}
	if svc.External.Port != 6379 {
		t.Errorf("port = %d", svc.External.Port)
	}
}

// The engines named in the refusal come from what lerd can probe.
func TestAddExternalDB_NamesTheEnginesItCanConnectTo(t *testing.T) {
	externalRoleFixture(t)
	_, err := AddExternalDB(ExternalRequest{Name: "files", Engine: "rustfs", Host: "127.0.0.1", Port: 9000})
	if err == nil {
		t.Fatal("rustfs is not a server lerd can connect to")
	}
	for role := range externalProbes {
		if !strings.Contains(err.Error(), role) {
			t.Errorf("%v does not name %s", err, role)
		}
	}
	if !strings.Contains(err.Error(), "lerd service external files --engine") {
		t.Errorf("%v gives no command to run", err)
	}
}

func TestUpdateExternalDB_AServerWithoutClientsTakesNoToolsFolder(t *testing.T) {
	req := externalFixture(t, "7.2.4", nil)
	req.Engine, req.User, req.Tools = "redis", "", ""
	if _, err := AddExternalDB(req); err != nil {
		t.Fatal(err)
	}
	if err := UpdateExternalDB("dbngin", "n3w", ""); err != nil {
		t.Fatal(err)
	}
	if err := UpdateExternalDB("dbngin", "", t.TempDir()); err == nil || !strings.Contains(err.Error(), "--tools") {
		t.Errorf("got %v", err)
	}
}

// A scheme the role cannot be reached over is refused before anything connects,
// so a rediss:// password never goes out over plain TCP.
func TestAddExternalDB_RefusesASchemeTheRoleCannotUse(t *testing.T) {
	externalRoleFixture(t)
	var dialed atomic.Bool
	port := serve(t, func(c net.Conn) { dialed.Store(true); c.Close() })
	_, err := AddExternalDB(ExternalRequest{Name: "cache", Engine: "redis", Host: "rediss://127.0.0.1:" + strconv.Itoa(port), Password: "pw"})
	if err == nil || !strings.Contains(err.Error(), "rediss://") {
		t.Fatalf("err = %v, want rediss refused", err)
	}
	if dialed.Load() {
		t.Error("the server was dialled before the scheme was refused")
	}
	if _, err := os.Stat(config.ExternalDBPasswordFile("cache")); err == nil {
		t.Error("a refused server saved its password")
	}
}

// Schemes follow the protocol a role speaks, so a valkey drop-in still takes redis://.
func TestExternalSchemes_FollowTheRolesProtocol(t *testing.T) {
	for role, want := range map[string]string{"redis": "redis", "mailpit": "smtp", "meilisearch": "http,https", "mysql": "mysql", "mariadb": "mariadb,mysql", "postgres": "postgres,postgresql"} {
		if got := strings.Join(externalSchemes(role), ","); got != want {
			t.Errorf("%s: schemes = %s, want %s", role, got, want)
		}
	}
}
