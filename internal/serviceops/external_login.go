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

// loginScript logs in the way the app will. A postgres server without a postgres
// database has still accepted the login.
const loginScript = `$c = json_decode(stream_get_contents(STDIN));
if (!extension_loaded($c->driver)) exit(42);
try { new PDO($c->dsn, $c->user, $c->password, [PDO::ATTR_TIMEOUT => 5]); }
catch (PDOException $e) {
    if (str_contains($e->getMessage(), 'database "postgres" does not exist')) exit(0);
    echo $e->getMessage(); exit(41);
}`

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
func ExternalLoginRefused(svc *config.CustomService, container string) error {
	family := config.ExternalDBFamily(svc.Family)
	if family == "" {
		return nil
	}
	password, err := os.ReadFile(config.ExternalDBPasswordFile(svc.Name))
	if err != nil {
		return fmt.Errorf("reading the password of %s: %w", svc.Name, err)
	}
	e := *svc.External
	driver, dsn := "pdo_mysql", fmt.Sprintf("mysql:host=%s;port=%d", e.Host, e.Port)
	fix := fmt.Sprintf("Its grants are per address, and a site does not connect from localhost: on the server, run CREATE USER '%s'@'%%' with its password and grant it the database", e.User)
	if family == "postgres" {
		driver, dsn = "pdo_pgsql", fmt.Sprintf("pgsql:host=%s;port=%d;dbname=postgres", e.Host, e.Port)
		fix = "Allow the address it names in pg_hba.conf, then reload the server"
	}
	stdin, err := json.Marshal(map[string]string{"driver": driver, "dsn": dsn, "user": e.User, "password": string(password)})
	if err != nil {
		return err
	}
	out, code, err := phpInContainer(container, loginScript, string(stdin))
	if err != nil || code != loginRefusedCode {
		return nil
	}
	return fmt.Errorf("%s accepts lerd but turns away the site's PHP, which runs in a container: %s. %s", svc.Name, out, fix)
}
