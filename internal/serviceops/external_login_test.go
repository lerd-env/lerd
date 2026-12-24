package serviceops

import (
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/geodro/lerd/internal/config"
)

func TestExternalLoginRefused(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	if err := os.MkdirAll(config.ServiceFilesDir("own"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(config.ExternalDBPasswordFile("own"), []byte("s3cret"), 0o600); err != nil {
		t.Fatal(err)
	}
	orig := phpInContainer
	t.Cleanup(func() { phpInContainer = orig })

	const denied = "SQLSTATE[HY000] [1045] Access denied for user 'app'@'192.168.1.5' (using password: YES)"
	const noHBA = `SQLSTATE[08006] [7] FATAL:  no pg_hba.conf entry for host "192.168.1.5", user "app"`
	for name, tc := range map[string]struct {
		family, out string
		err         error
		code        int
		want        []string
	}{
		"logs in":                     {family: "mysql"},
		"mysql grants only localhost": {family: "mysql", out: denied, code: loginRefusedCode, want: []string{"Access denied", "CREATE USER"}},
		"postgres has no hba line":    {family: "postgres", out: noHBA, code: loginRefusedCode, want: []string{"no pg_hba.conf entry", "pg_hba.conf"}},
		"no php in the container":     {family: "mysql", code: 127},
		"no driver":                   {family: "mysql", code: loginUnknownCode},
		"podman could not run":        {family: "mysql", err: errors.New("no podman"), code: -1},
	} {
		t.Run(name, func(t *testing.T) {
			var stdin, script string
			phpInContainer = func(_, code, in string) (string, int, error) {
				script, stdin = code, in
				return tc.out, tc.code, tc.err
			}
			err := ExternalLoginRefused(&config.CustomService{Name: "own", Family: tc.family, External: &config.ExternalDB{Host: "host.containers.internal", Port: 3306, User: "app"}}, "lerd-php85-fpm", "shop")
			if (err != nil) != (len(tc.want) > 0) {
				t.Fatalf("err = %v", err)
			}
			for _, w := range tc.want {
				if !strings.Contains(err.Error(), w) {
					t.Errorf("err = %v, want %q", err, w)
				}
			}
			if strings.Contains(script, "s3cret") || !strings.Contains(stdin, "s3cret") {
				t.Error("the password belongs on stdin, not in the process list")
			}
			if err != nil && strings.Contains(err.Error(), "s3cret") {
				t.Error("the error shows the password")
			}
		})
	}
	phpInContainer = func(_, _, _ string) (string, int, error) {
		t.Error("asked PHP to log in to a redis server")
		return "", 0, nil
	}
	if err := ExternalLoginRefused(&config.CustomService{Name: "own", Family: "redis", External: &config.ExternalDB{}}, "c", "shop"); err != nil {
		t.Error(err)
	}
}

// The script runs on whatever PHP a site has, back to 7.4, against the database
// the site will use. A fake PDO stands in for the server and says what it refuses.
func TestLoginScript(t *testing.T) {
	const noHBA = "FATAL: no pg_hba.conf entry"
	// Named out so a newer PHP running this still catches what 7.4 lacks.
	for _, fn := range []string{"str_contains", "str_starts_with", "str_ends_with", "match", "?->"} {
		if strings.Contains(loginScript, fn) {
			t.Errorf("%s needs PHP 8", fn)
		}
	}
	php, err := exec.LookPath("php")
	if err != nil || strings.Contains(php, "/lerd/bin/") {
		t.Skip("no php on this machine besides lerd's shim, which needs a running lerd")
	}
	for name, tc := range map[string]struct {
		driver string
		errs   map[string]string
		want   int
	}{
		"logs in":                          {"pdo_pgsql", nil, 0},
		"mysql refused":                    {"pdo_mysql", map[string]string{"": "Access denied"}, loginRefusedCode},
		"only the site's database allowed": {"pdo_pgsql", map[string]string{"postgres": noHBA}, 0},
		"not created yet":                  {"pdo_pgsql", map[string]string{"shop": `database "shop" does not exist`, "postgres": noHBA}, 0},
		"not created, server in German":    {"pdo_pgsql", map[string]string{"shop": "Datenbank »shop« existiert nicht"}, 0},
		"only postgres allowed":            {"pdo_pgsql", map[string]string{"shop": noHBA}, loginRefusedCode},
		"wrong password":                   {"pdo_pgsql", map[string]string{"shop": "password failed", "postgres": "password failed"}, loginRefusedCode},
	} {
		t.Run(name, func(t *testing.T) {
			errs, _ := json.Marshal(tc.errs)
			fake := `namespace t; const PROBE = 1;
class PDOException extends \Exception {}
class PDO { const ATTR_TIMEOUT = 2; function __construct($dsn) { $e = json_decode($GLOBALS['argv'][1], true) ?: [];
  $db = preg_match('/dbname=.(\w+)/', $dsn, $m) ? $m[1] : ''; if (isset($e[$db])) throw new PDOException($e[$db]); } }
function extension_loaded($d) { return true; }
`
			in := loginInput(tc.driver, config.ExternalDB{Host: "h", Port: 1, User: "app"}, "pw", "shop")
			cmd := exec.Command(php, "-r", fake+loginScript, "--", string(errs))
			cmd.Stdin = strings.NewReader(in)
			out, _ := cmd.CombinedOutput()
			if got := cmd.ProcessState.ExitCode(); got != tc.want {
				t.Errorf("exit %d, want %d: %s", got, tc.want, out)
			}
		})
	}
}
