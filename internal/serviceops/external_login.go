package serviceops

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/geodro/lerd/internal/config"
	"github.com/geodro/lerd/internal/podman"
)

// Exit codes of loginScript, clear of the ones PHP and podman use themselves.
const (
	loginRefusedCode = 41
	loginUnknownCode = 42
)

// loginScript logs in the way the app will, on any PHP lerd runs, so nothing newer
// than 7.4. A postgres database lerd has yet to create is no refusal; a server that
// says so in another language is asked again on the postgres one.
const loginScript = `$c = json_decode(stream_get_contents(STDIN));
if (!extension_loaded($c->driver)) exit(42);
$try = function ($dsn) use ($c) {
    try { new PDO($dsn, $c->user, $c->password, [PDO::ATTR_TIMEOUT => 5]); return ''; }
    catch (PDOException $e) { return $e->getMessage() ?: 'no reason given'; }
};
$why = $try($c->dsn);
if ($why === '' || strpos($why, "database \"$c->database\" does not exist") !== false) exit(0);
if ($c->fallback && strpos($why, 'pg_hba') === false && $try($c->fallback) === '') exit(0);
echo $why; exit(41);`

// loginInput is what loginScript reads: the login, and for postgres, which allows
// connections per database, the one the site will use.
func loginInput(driver string, e config.ExternalDB, password, database string) string {
	in := map[string]string{"driver": driver, "user": e.User, "password": password, "database": database, "fallback": ""}
	if driver == "pdo_pgsql" {
		server := fmt.Sprintf("pgsql:host=%s;port=%d;dbname=", e.Host, e.Port)
		in["dsn"] = server + "'" + strings.NewReplacer(`\`, `\\`, `'`, `\'`).Replace(database) + "'"
		in["fallback"] = server + "'postgres'"
	} else {
		in["dsn"] = fmt.Sprintf("mysql:host=%s;port=%d", e.Host, e.Port)
	}
	out, _ := json.Marshal(in)
	return string(out)
}

// phpInContainer runs PHP code in a container with stdin; a seam for tests.
var phpInContainer = func(container, code, stdin string) (string, int, error) {
	if !podman.ContainerRunningQuiet(container) {
		return "", -1, errors.New("container is not running")
	}
	ctx, cancel := context.WithTimeout(context.Background(), externalProbeTimeout)
	defer cancel()
	cmd := podman.CmdContext(ctx, "exec", "-i", container, "php", "-d", "display_errors=0", "-r", code)
	cmd.WaitDelay = time.Second
	cmd.Stdin = strings.NewReader(stdin)
	var out bytes.Buffer
	cmd.Stdout = &out
	err := cmd.Run()
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		err = nil
	}
	return strings.TrimSpace(out.String()), cmd.ProcessState.ExitCode(), err
}

// ExternalLoginRefused logs in to a database server from a site's PHP container
// and says why the server turned it away, or nil. MySQL grants per address, so a
// login lerd itself made proves nothing here. Without a PHP to ask it stays silent.
func ExternalLoginRefused(svc *config.CustomService, container, database string) error {
	family := config.ExternalDBFamily(svc.Family)
	if family == "" {
		return nil
	}
	password, err := os.ReadFile(config.ExternalDBPasswordFile(svc.Name))
	if err != nil {
		return fmt.Errorf("reading the password of %s: %w", svc.Name, err)
	}
	e := *svc.External
	driver := "pdo_mysql"
	fix := fmt.Sprintf("Its grants are per address, and a site does not connect from localhost: on the server, run CREATE USER '%s'@'%%' with its password and grant it the database", e.User)
	if family == "postgres" {
		driver = "pdo_pgsql"
		fix = "Allow the address it names in pg_hba.conf, then reload the server"
	}
	out, code, err := phpInContainer(container, loginScript, loginInput(driver, e, string(password), database))
	if err != nil || code != loginRefusedCode {
		return nil
	}
	return fmt.Errorf("%s accepts lerd but turns away the site's PHP, which runs in a container: %s. %s", svc.Name, out, fix)
}
