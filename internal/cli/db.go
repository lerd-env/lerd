package cli

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"

	"github.com/geodro/lerd/internal/config"
	"github.com/geodro/lerd/internal/feedback"
	"github.com/geodro/lerd/internal/podman"
	"github.com/geodro/lerd/internal/serviceops"
	"github.com/spf13/cobra"
)

// NewDbCmd returns the db parent command with import/export/create/shell subcommands.
func NewDbCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "db",
		Short: "Database shortcuts for the current site",
	}
	cmd.AddCommand(newDbImportCmd("import"))
	cmd.AddCommand(newDbExportCmd("export"))
	cmd.AddCommand(newDbCreateCmd("create"))
	cmd.AddCommand(newDbShellCmd("shell"))
	cmd.AddCommand(newDbSnapshotCmd("snapshot"))
	cmd.AddCommand(newDbSnapshotsCmd("snapshots"))
	cmd.AddCommand(newDbRestoreCmd("restore"))
	cmd.AddCommand(newDbSnapshotRmCmd("snapshot:rm"))
	cmd.AddCommand(newDbSnapshotKeepCmd("snapshot:keep"))
	cmd.AddCommand(newDbSnapshotAutoCmd("snapshot:auto"))
	cmd.AddCommand(newDbMoveCmd("move"))
	cmd.AddCommand(newDbExtensionCmd("extension"))
	return cmd
}

// NewDbImportCmd returns the standalone db:import command.
func NewDbImportCmd() *cobra.Command { return newDbImportCmd("db:import") }

// NewDbExportCmd returns the standalone db:export command.
func NewDbExportCmd() *cobra.Command { return newDbExportCmd("db:export") }

// NewDbCreateCmd returns the standalone db:create command.
func NewDbCreateCmd() *cobra.Command { return newDbCreateCmd("db:create") }

// NewDbShellCmd returns the standalone db:shell command.
func NewDbShellCmd() *cobra.Command { return newDbShellCmd("db:shell") }

func newDbImportCmd(use string) *cobra.Command {
	var database, service string
	var fresh bool
	cmd := &cobra.Command{
		Use:   use + " <file.sql>",
		Short: "Import a SQL dump into a database (default: site DB from .env)",
		Args:  cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			return runDbImport(args[0], service, database, fresh)
		},
	}
	cmd.Flags().BoolVar(&fresh, "fresh", false, "Empty the database before loading, so the dump replaces it")
	cmd.Flags().StringVarP(&database, "database", "d", "", "Database name (default: from .env or .lerd.yaml)")
	cmd.Flags().StringVarP(&service, "service", "s", "", "Lerd DB service to target (e.g. mysql, postgres)")
	addDBInstanceFlag(cmd, &database)
	return cmd
}

func newDbExportCmd(use string) *cobra.Command {
	var output, database, service string
	cmd := &cobra.Command{
		Use:   use,
		Short: "Export a database to a SQL dump (default: site DB from .env)",
		RunE: func(_ *cobra.Command, _ []string) error {
			return runDbExport(output, service, database)
		},
	}
	cmd.Flags().StringVarP(&output, "output", "o", "", "Output file (default: <database>.sql)")
	cmd.Flags().StringVarP(&database, "database", "d", "", "Database name (default: from .env or .lerd.yaml)")
	cmd.Flags().StringVarP(&service, "service", "s", "", "Lerd DB service to target (e.g. mysql, postgres)")
	addDBInstanceFlag(cmd, &database)
	return cmd
}

// addDBInstanceFlag gives a db command -i, which points it at an instance's
// database. On an app with instances one is required, as for the console, unless
// --database or an all-databases flag already says what to act on.
func addDBInstanceFlag(cmd *cobra.Command, database *string) {
	instance := cmd.Flags().StringP("instance", "i", "", "The instance whose database to use, on an app with instances")
	cmd.PreRunE = func(c *cobra.Command, _ []string) error {
		if *database != "" || c.Flags().Changed("all-databases") || c.Flags().Changed("all") {
			if *instance != "" {
				return fmt.Errorf("-i names the database, so it takes no --database or all-databases flag")
			}
			return nil
		}
		cwd, err := os.Getwd()
		if err != nil {
			return err
		}
		db, err := instanceDatabaseFor(cwd, *instance)
		if db != "" {
			*database = db
		}
		return err
	}
}

// instanceDatabaseFor names the database of the instance a db command runs as,
// or none for a checkout without instances on a database server.
func instanceDatabaseFor(cwd, name string) (string, error) {
	site, err := config.FindSiteByPath(cwd)
	if err != nil || site == nil || !config.SamePath(site.Path, cwd) {
		if name != "" {
			return "", fmt.Errorf("an instance was named, and %s is no app's own checkout", cwd)
		}
		return "", nil
	}
	if _, onServer := config.DBTargetFor(cwd); !onServer {
		if name != "" {
			return "", fmt.Errorf("%s keeps no database on a server, so it takes no -i", site.Name)
		}
		return "", nil
	}
	if name == "" {
		if all, _ := site.Instances(); len(all) > 0 {
			name = os.Getenv("LERD_INSTANCE")
		}
	}
	inst, ok, err := site.ResolveInstance(name)
	if !ok {
		return "", err
	}
	return site.InstanceDatabase(inst), nil
}

type dbEnv struct {
	service    string // lerd service name → container "lerd-<service>"
	connection string // dialect: "mysql"/"mariadb"/"pgsql"/"postgres"
	database   string
	username   string
	password   string
	// external marks a server lerd does not run, reached through the machine's clients.
	external bool
}

// externalDBEnv is the database of a project on an external server it chose,
// reached through that service's client.
func externalDBEnv(cwd string, svc *config.CustomService) *dbEnv {
	env := serviceToDBEnv(svc.Name)
	if config.ExternalDBFamily(svc.Family) == "postgres" {
		env.connection = "pgsql"
	}
	env.database = config.DBEndpointFor(cwd).Database
	env.username, env.password, env.external = svc.External.User, "", true
	return env
}

// serviceToDBEnv returns dialect and default credentials for a given lerd service name.
// The family is inferred from the service name prefix.
func serviceToDBEnv(name string) *dbEnv {
	lower := strings.ToLower(name)
	if strings.HasPrefix(lower, "postgres") || lower == "pgsql" {
		return &dbEnv{service: name, connection: "pgsql", username: "postgres", password: "lerd"}
	}
	// mysql, mariadb, mysql-5-7, etc.
	return &dbEnv{service: name, connection: "mysql", username: "root", password: "lerd"}
}

// lerdServiceFromHost returns the lerd service a DB host of the form
// "lerd-<service>" points at (e.g. "lerd-mariadb-11-8" -> "mariadb-11-8"), or ""
// when the host is not a lerd service container (an external host, or the
// loopback a host-proxy site uses). Lets the db commands target the exact
// service a site runs on instead of collapsing to the family's canonical
// service, so a mariadb- or postgres-18-backed site dumps the right server.
func lerdServiceFromHost(host string) string {
	svc, ok := strings.CutPrefix(strings.TrimSpace(host), "lerd-")
	if !ok || svc == "" {
		return ""
	}
	return svc
}

// resolveDB resolves database connection config using the following priority:
//  1. --service flag (flagService)
//  2. .lerd.yaml db: block (present even on unlinked sites)
//  3. Framework definition service detection (uses framework-specific env file + detect rules)
//  4. .env file with generic key inference (DB_CONNECTION, DB_TYPE, DATABASE_URL, DB_PORT…)
//  5. Error with instructions
//
// flagDatabase overrides the database name at any level.
func resolveDB(cwd, flagService, flagDatabase string) (*dbEnv, error) {
	var env *dbEnv

	switch {
	case flagService != "":
		env = serviceToDBEnv(flagService)

	default:
		if svc := config.ExternalDBServiceFor(cwd); svc != nil {
			env = externalDBEnv(cwd, svc)
			break
		}
		// Try .lerd.yaml db: block
		if pc, err := config.LoadProjectConfig(cwd); err == nil && pc.DB.Service != "" {
			env = serviceToDBEnv(pc.DB.Service)
			if pc.DB.Database != "" {
				env.database = pc.DB.Database
			}
			break
		}
		// Try framework definition (reads the framework's own env file with its detect rules)
		if env = resolveDBFromFramework(cwd); env != nil {
			if err := refuseExternalDB(cwd, env.service); err != nil {
				return nil, err
			}
			break
		}
		// Fall back to .env with generic key inference
		loaded, err := loadDBEnv(cwd)
		if err != nil {
			// A SQLite project already carries the reason; anything else really
			// is "nothing here told us which database to use".
			if errors.Is(err, errSQLiteProject) {
				return nil, err
			}
			return nil, fmt.Errorf(
				"no DB config found — use --service <name>, add a db: block to .lerd.yaml, or create a .env file with DB_CONNECTION and DB_DATABASE",
			)
		}
		if err := refuseExternalDB(cwd, loaded.service); err != nil {
			return nil, err
		}
		env = loaded
	}

	if flagDatabase != "" {
		env.database = flagDatabase
	}
	return env, nil
}

// resolveDBFromFramework resolves the site's database through its framework
// declaration: the env file the definition names, in the format it names, at the
// keys it names. Returns nil when no framework declares a database service the
// project's env file matches, leaving the caller to its own inference.
func resolveDBFromFramework(cwd string) *dbEnv {
	target, ok := config.DBTargetFor(cwd)
	if !ok {
		return nil
	}
	// serviceToDBEnv carries the container's admin credentials and dialect for
	// the exact service the site points at, an alternate like mariadb or
	// postgres-18 included.
	env := serviceToDBEnv(target.Service)
	env.database = target.Database
	return env
}

// refuseExternalDB stops a command read from the project's env from running in a
// lerd container when the database that env names is somewhere else: a dump would
// find nothing, or a same-named database, and a restore would overwrite that one.
func refuseExternalDB(cwd, service string) error {
	host, external := config.ExternalDBHost(cwd, service)
	if !external {
		return nil
	}
	return fmt.Errorf("this project's database is on %s, which lerd does not run, so lerd's database commands cannot reach it; to act on a lerd service instead, pass --service <name>", host)
}

// resolveDBLenient is like resolveDB but does not require a database name to be
// present (used by db:shell and db:create where it is optional).
func resolveDBLenient(cwd, flagService, flagDatabase string) (*dbEnv, error) {
	var env *dbEnv

	switch {
	case flagService != "":
		env = serviceToDBEnv(flagService)

	default:
		if svc := config.ExternalDBServiceFor(cwd); svc != nil {
			env = externalDBEnv(cwd, svc)
			break
		}
		if pc, err := config.LoadProjectConfig(cwd); err == nil && pc.DB.Service != "" {
			env = serviceToDBEnv(pc.DB.Service)
			if pc.DB.Database != "" {
				env.database = pc.DB.Database
			}
			break
		}
		if env = resolveDBFromFramework(cwd); env != nil {
			if err := refuseExternalDB(cwd, env.service); err != nil {
				return nil, err
			}
			break
		}
		loaded, err := loadDBEnvLenient(cwd)
		if errors.Is(err, errSQLiteProject) {
			return nil, err
		}
		if loaded != nil {
			if err := refuseExternalDB(cwd, loaded.service); err != nil {
				return nil, err
			}
			env = loaded
		} else {
			env = serviceToDBEnv("mysql") // default to mysql when nothing is configured
		}
	}

	if flagDatabase != "" {
		env.database = flagDatabase
	}
	return env, nil
}

// readDBEnvValues reads the site's .env into a plain key/value map, quotes
// stripped, for working out which database it talks to.
func readDBEnvValues(cwd string) (map[string]string, error) {
	envPath := filepath.Join(cwd, ".env")
	f, err := os.Open(envPath)
	if err != nil {
		return nil, fmt.Errorf("no .env found in %s", cwd)
	}
	defer f.Close()

	vals := map[string]string{}
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		line := scanner.Text()
		if strings.HasPrefix(line, "#") || !strings.Contains(line, "=") {
			continue
		}
		k, v, _ := strings.Cut(line, "=")
		vals[strings.TrimSpace(k)] = strings.Trim(strings.TrimSpace(v), `"'`)
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	return vals, nil
}

// containerDBEnv points at the lerd service a site's .env names, using the
// container's admin credentials rather than the app's DB_USERNAME/DB_PASSWORD,
// which may name a role the container does not have (root against pgsql).
func containerDBEnv(conn, db string, vals map[string]string) *dbEnv {
	svcDefaults := serviceToDBEnv(connToService(conn))
	service := connToService(conn)
	if s := lerdServiceFromHost(vals["DB_HOST"]); s != "" {
		service = s
	}
	return &dbEnv{
		service:    service,
		connection: conn,
		database:   db,
		username:   svcDefaults.username,
		password:   svcDefaults.password,
	}
}

func loadDBEnv(cwd string) (*dbEnv, error) {
	vals, err := readDBEnvValues(cwd)
	if err != nil {
		return nil, err
	}

	urlEnv := parseDBURL(vals["DATABASE_URL"])

	conn := inferDBConnection(vals)
	if err := errIfSQLite(conn, vals, urlEnv); err != nil {
		return nil, err
	}
	if conn == "" {
		return nil, fmt.Errorf("cannot determine DB type from .env — set DB_CONNECTION, DB_TYPE, TYPEORM_CONNECTION, DATABASE_URL, or DB_PORT")
	}

	db := vals["DB_DATABASE"]
	if db == "" {
		db = vals["TYPEORM_DATABASE"]
	}
	if db == "" && urlEnv != nil {
		db = urlEnv.database
	}
	if db == "" {
		return nil, fmt.Errorf("DB_DATABASE not set in .env")
	}

	return containerDBEnv(conn, db, vals), nil
}

func runDbImport(file, service, database string, fresh bool) error {
	cwd, err := os.Getwd()
	if err != nil {
		return err
	}
	env, err := resolveDB(cwd, service, database)
	if err != nil {
		return err
	}

	if err := ensureServiceRunning(env.service); err != nil {
		return fmt.Errorf("could not start %s: %w", env.service, err)
	}

	f, err := os.Open(file)
	if err != nil {
		return fmt.Errorf("opening %s: %w", file, err)
	}
	defer f.Close()

	cmd, err := dbImportCmd(env)
	if err != nil {
		return err
	}
	src, err := serviceops.DumpReader(f)
	if err != nil {
		return err
	}
	// The sanitizer reads SQL, so engines that exchange another dump format
	// stream their bytes untouched.
	notes := func() serviceops.ImportNotes { return serviceops.ImportNotes{} }
	if serviceops.DatabaseDumpFormat(env.service) == "sql" {
		src, notes = serviceops.SanitizeDump(serviceops.DumpTarget{
			Service: env.service, Family: config.FamilyOfName(env.service), Database: env.database,
			Extensions: serviceops.DeclaredExtensions(env.service),
		}, src)
	}
	// psql exits 0 even when every statement failed, so the output is tallied on
	// its way to the terminal and the result reported at the end.
	var tally serviceops.ImportTally
	tally.Expect(serviceops.ExpectedImportErrors(env.service, false))
	cmd.Stdin = src
	cmd.Stdout = io.MultiWriter(os.Stdout, tally.Stream())
	cmd.Stderr = io.MultiWriter(os.Stderr, tally.Stream())

	feedback.Begin()
	if fresh {
		feedback.Line("emptying " + feedback.Val(env.database) + " first")
		if err := serviceops.EmptyDatabase(env.service, env.database); err != nil {
			return err
		}
	}
	feedback.Line("importing " + file + " into " + feedback.Val(env.database) + " (" + env.connection + ")")
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("import failed: %w", err)
	}
	rep := tally.Report()
	n := notes()
	rep.Skipped, rep.Created = n.Skipped, n.Created
	for _, note := range []string{rep.CreatedSummary(), rep.SkippedSummary()} {
		if note != "" {
			feedback.Line(note)
		}
	}
	if rep.Errors > 0 {
		feedback.Warn("import finished but %s", rep.Summary())
		return nil
	}
	feedback.Done("import complete")
	return nil
}

func dbImportCmd(env *dbEnv) (*exec.Cmd, error) {
	shellCmd, err := serviceops.ImportShellCommand(env.service, env.database)
	if err != nil {
		return nil, err
	}
	return dbEntityCmd(env.service, shellCmd), nil
}

// dbEntityCmd wraps a declared in-container command in the podman exec the CLI
// streams through, carrying the fixed admin credentials in the env.
func dbEntityCmd(service, shellCmd string) *exec.Cmd {
	if svc, err := config.LoadCustomService(service); err == nil && svc.External != nil {
		return serviceops.ExternalShell(context.Background(), svc, shellCmd)
	}
	args := []string{"exec", "-i"}
	for _, kv := range serviceops.EntityExecEnv() {
		args = append(args, "-e", kv)
	}
	return podman.Cmd(append(args, "lerd-"+service, "sh", "-c", shellCmd)...)
}

func runDbExport(output, service, database string) error {
	cwd, err := os.Getwd()
	if err != nil {
		return err
	}
	env, err := resolveDB(cwd, service, database)
	if err != nil {
		return err
	}

	if err := ensureServiceRunning(env.service); err != nil {
		return fmt.Errorf("could not start %s: %w", env.service, err)
	}

	if output == "" {
		output = serviceops.ExportFilename(env.service, env.database)
	}

	f, err := os.Create(output)
	if err != nil {
		return fmt.Errorf("creating %s: %w", output, err)
	}
	defer f.Close()

	cmd, err := dbExportCmd(env)
	if err != nil {
		_ = os.Remove(output)
		return err
	}
	cmd.Stdout = f
	cmd.Stderr = os.Stderr

	feedback.Begin()
	feedback.Line("exporting " + feedback.Val(env.database) + " (" + env.connection + ") to " + output)
	if err := cmd.Run(); err != nil {
		_ = os.Remove(output)
		return fmt.Errorf("export failed: %w", err)
	}
	feedback.Done("export complete · " + output)
	return nil
}

func dbExportCmd(env *dbEnv) (*exec.Cmd, error) {
	shellCmd, err := serviceops.ExportShellCommand(env.service, env.database)
	if err != nil {
		return nil, err
	}
	return dbEntityCmd(env.service, shellCmd), nil
}

func newDbCreateCmd(use string) *cobra.Command {
	var service string
	cmd := &cobra.Command{
		Use:   use + " [name]",
		Short: "Create a database for the current project, and its testing database unless the tests run elsewhere",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			return runDbCreate(service, args)
		},
	}
	cmd.Flags().StringVarP(&service, "service", "s", "", "Lerd DB service to target (e.g. mysql, postgres)")
	return cmd
}

func runDbCreate(flagService string, args []string) error {
	cwd, err := os.Getwd()
	if err != nil {
		return err
	}

	env, err := resolveDBLenient(cwd, flagService, "")
	if err != nil {
		return err
	}

	var dbName string
	switch {
	case len(args) > 0:
		dbName = args[0]
	case env.database != "":
		dbName = env.database
	default:
		dbName = projectDBName(cwd)
	}

	if err := ensureServiceRunning(env.service); err != nil {
		return fmt.Errorf("could not start %s: %w", env.service, err)
	}

	feedback.Begin()
	for _, name := range config.DatabasesToCreate(cwd, dbName, nil) {
		created, err := createDatabase(env.service, name)
		if err != nil {
			return fmt.Errorf("creating %q: %w", name, err)
		}
		if created {
			feedback.Done("created database " + feedback.Val(name))
		} else {
			feedback.Line("database " + feedback.Val(name) + " already exists")
		}
	}
	return nil
}

func newDbShellCmd(use string) *cobra.Command {
	var service, database string
	cmd := &cobra.Command{
		Use:   use,
		Short: "Open an interactive database shell for the current project",
		RunE: func(_ *cobra.Command, _ []string) error {
			return runDbShell(service, database)
		},
	}
	cmd.Flags().StringVarP(&service, "service", "s", "", "Lerd DB service to target (e.g. mysql, postgres)")
	cmd.Flags().StringVarP(&database, "database", "d", "", "Database to connect to")
	addDBInstanceFlag(cmd, &database)
	return cmd
}

var (
	dbShellRun         = func(cmd *exec.Cmd) error { return cmd.Run() }
	dbShellInteractive = isInteractive
	dbShellConfirm     = feedback.Confirm
)

// openDbShell opens the client on env's database. Whether the database exists
// is not asked first: the client says so when it is missing, so only then is
// the user offered it, or told how to make it, and every other run saves a query.
func openDbShell(env *dbEnv) error {
	said, err := runDbShellOnce(env)
	if err == nil || env.database == "" || !saysDatabaseMissing(said, env.database) {
		return err
	}
	if !dbShellInteractive() {
		return fmt.Errorf("database %q does not exist in %s — run 'lerd db:create %s'", env.database, env.service, env.database)
	}
	if !dbShellConfirm(fmt.Sprintf("Database %q does not exist in %s. Create it?", env.database, env.service), true) {
		return fmt.Errorf("database %q does not exist", env.database)
	}
	if _, err := createDatabase(env.service, env.database); err != nil {
		return fmt.Errorf("creating database %q: %w", env.database, err)
	}
	feedback.Done("created database " + feedback.Val(env.database))
	_, err = runDbShellOnce(env)
	return err
}

// runDbShellOnce runs the client and returns the end of what it printed. Both
// streams are kept: under a pty the client's error comes back on stdout.
func runDbShellOnce(env *dbEnv) (string, error) {
	tail := &tailBuffer{max: 4096}
	cmd := dbShellCmd(env, dbShellInteractive())
	cmd.Stdin = os.Stdin
	cmd.Stdout = io.MultiWriter(os.Stdout, tail)
	cmd.Stderr = io.MultiWriter(os.Stderr, tail)
	err := dbShellRun(cmd)
	return tail.String(), err
}

// saysDatabaseMissing reports whether a client's output is MySQL's, MariaDB's
// or PostgreSQL's refusal of this very database for not existing.
func saysDatabaseMissing(out, name string) bool {
	return strings.Contains(out, "Unknown database '"+name+"'") ||
		strings.Contains(out, `database "`+name+`" does not exist`)
}

// tailBuffer keeps the last max bytes written to it. The client's stdout and
// stderr are copied on goroutines of their own, both into one tail.
type tailBuffer struct {
	mu  sync.Mutex
	max int
	buf []byte
}

func (t *tailBuffer) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.buf = append(t.buf, p...)
	if over := len(t.buf) - t.max; over > 0 {
		t.buf = t.buf[over:]
	}
	return len(p), nil
}

func (t *tailBuffer) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return string(t.buf)
}

func runDbShell(flagService, flagDatabase string) error {
	cwd, err := os.Getwd()
	if err != nil {
		return err
	}

	env, err := resolveDBLenient(cwd, flagService, flagDatabase)
	if err != nil {
		return err
	}

	if err := ensureServiceRunning(env.service); err != nil {
		return fmt.Errorf("could not start %s: %w", env.service, err)
	}

	return openDbShell(env)
}

// dbShellCmd opens the client: the machine's own for an external server, which
// reads its credentials from the client file, and the container's otherwise.
func dbShellCmd(env *dbEnv, tty bool) *exec.Cmd {
	svc, err := config.LoadCustomService(env.service)
	if err != nil || svc.External == nil {
		return podman.Cmd(dbShellArgs(env, serviceFamily(env.service), tty)...)
	}
	binaries := mysqlClientBinaries(serviceFamily(env.service))
	if config.ExternalDBFamily(svc.Family) == "postgres" {
		binaries = []string{"psql"}
	}
	var args []string
	if env.database != "" {
		args = []string{env.database}
	}
	return serviceops.ExternalShell(context.Background(), svc, execFirstCommand(binaries), args...)
}

// dbShellArgs builds the podman exec behind db:shell. The MySQL-family client
// is picked inside the container, and a pty is asked for only when stdin is a
// terminal: with one, piped SQL runs and then waits at a prompt forever.
func dbShellArgs(env *dbEnv, family string, tty bool) []string {
	args := []string{"exec", "-i"}
	if tty {
		args = append(args, "--tty")
	}
	args = append(args, "lerd-"+env.service)
	switch {
	case env.connection == "pgsql" || env.connection == "postgres":
		args = append(args, "psql", "-U", env.username)
	default:
		// Over TCP, like the preset's own commands: a server confined by a host
		// AppArmor profile listens on a socket its client does not look at.
		args = append(args, "sh", "-c", execFirstCommand(mysqlClientBinaries(family)), "sh",
			"-h", "127.0.0.1", "-u"+env.username, "-p"+env.password)
	}
	if env.database != "" {
		args = append(args, env.database)
	}
	return args
}

// serviceFamily is the engine family of a lerd service, or its own name when
// the family can't be inferred.
func serviceFamily(svc string) string {
	if inferred := config.FamilyOfName(svc); inferred != "" {
		return inferred
	}
	return svc
}

// mysqlClientBinaries orders the MySQL-family clients with the family's own
// first: MariaDB 11 images ship only mariadb, MySQL images only mysql.
// mysqlClientError names what the client printed last, which is the reason it
// failed; the password warning it always prints comes before it.
func mysqlClientError(err error) error {
	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) {
		return err
	}
	lines := strings.Split(strings.TrimSpace(string(exitErr.Stderr)), "\n")
	if last := strings.TrimSpace(lines[len(lines)-1]); last != "" {
		return fmt.Errorf("%s: %w", last, err)
	}
	return err
}

func mysqlClientBinaries(family string) []string {
	if family == "mariadb" {
		return []string{"mariadb", "mysql"}
	}
	return []string{"mysql", "mariadb"}
}

// escapeSQLLiteral makes name safe inside a '...' string literal. PostgreSQL
// keeps standard_conforming_strings on, so a backslash is an ordinary character
// there and doubling the quote is the whole job.
func escapeSQLLiteral(v string) string { return strings.ReplaceAll(v, "'", "''") }

// escapeMySQLLiteral is escapeSQLLiteral for MySQL and MariaDB, which treat a
// backslash as an escape unless NO_BACKSLASH_ESCAPES is set. The backslash is
// doubled first, so `\'` cannot escape the doubled quote and end the literal.
func escapeMySQLLiteral(v string) string {
	return strings.ReplaceAll(strings.ReplaceAll(v, `\`, `\\`), "'", "''")
}

// connToService maps a DB_CONNECTION value to the lerd service name.
func connToService(conn string) string {
	switch strings.ToLower(conn) {
	case "pgsql", "postgres":
		return "postgres"
	default:
		return "mysql"
	}
}

// inferDBConnection resolves the database dialect from a parsed .env map.
// Checks in priority order: DB_CONNECTION → DB_TYPE → TYPEORM_CONNECTION → DATABASE_URL → DB_PORT.
// errSQLiteProject marks the refusal a SQLite project gets, so the resolution
// chain can hand it straight to the user instead of replacing it with its own
// "no DB config found", which says nothing about why.
var errSQLiteProject = errors.New("this project uses SQLite")

// errIfSQLite stops a SQLite project before its DB_DATABASE is mistaken for a
// database name. Every lerd db command drives a database service container;
// SQLite is a file and has none, so the honest answer names SQLite rather than
// letting the file path reach the service layer's name validator, which used to
// reject "database/database.sqlite" as an invalid database name. Laravel
// defaults to SQLite, so this is the out-of-the-box path.
func errIfSQLite(conn string, vals map[string]string, urlEnv *dbEnv) error {
	// parseDBURL only knows the server dialects, so a sqlite DATABASE_URL leaves
	// conn empty and has to be recognised from the scheme itself.
	rawURL := strings.ToLower(strings.TrimSpace(vals["DATABASE_URL"]))
	viaURL := strings.HasPrefix(rawURL, "sqlite:") || strings.HasPrefix(rawURL, "sqlite3:")
	if !viaURL && !strings.EqualFold(conn, "sqlite") && !strings.EqualFold(conn, "sqlite3") {
		return nil
	}
	file := vals["DB_DATABASE"]
	if file == "" {
		file = vals["TYPEORM_DATABASE"]
	}
	if file == "" && urlEnv != nil {
		file = urlEnv.database
	}
	if file == "" && viaURL {
		_, path, _ := strings.Cut(vals["DATABASE_URL"], ":")
		file = strings.TrimLeft(path, "/")
	}
	where := ""
	if file != "" {
		where = fmt.Sprintf(" (%s)", file)
	}
	return fmt.Errorf("%w%s, which is a file rather than a database service, so lerd's database commands do not apply to it — "+
		"point the command at a service with --service <name>, or move the project onto one with 'lerd db:move'",
		errSQLiteProject, where,
	)
}

func inferDBConnection(vals map[string]string) string {
	for _, key := range []string{"DB_CONNECTION", "DB_TYPE", "TYPEORM_CONNECTION"} {
		if v := vals[key]; v != "" {
			return v
		}
	}
	if u := parseDBURL(vals["DATABASE_URL"]); u != nil {
		return u.connection
	}
	switch vals["DB_PORT"] {
	case "5432":
		return "pgsql"
	case "3306", "3307":
		return "mysql"
	}
	return ""
}

// parseDBURL parses a DATABASE_URL connection string and returns the dialect and
// database name. Supports postgresql://, postgres://, mysql://, mysql2://, mariadb://.
// Credentials from the URL are intentionally ignored — lerd always connects via
// podman exec using the container's fixed credentials.
func parseDBURL(rawURL string) *dbEnv {
	if rawURL == "" {
		return nil
	}
	u, err := url.Parse(rawURL)
	if err != nil || u.Host == "" {
		return nil
	}
	var conn string
	switch strings.ToLower(u.Scheme) {
	case "postgresql", "postgres":
		conn = "pgsql"
	case "mysql", "mysql2", "mariadb":
		conn = "mysql"
	default:
		return nil
	}
	db := strings.TrimPrefix(u.Path, "/")
	// Strip Prisma-style query params (e.g. ?schema=public)
	if i := strings.IndexByte(db, '?'); i >= 0 {
		db = db[:i]
	}
	return &dbEnv{
		service:    connToService(conn),
		connection: conn,
		database:   db,
	}
}

// loadDBEnvLenient reads DB connection info from .env without requiring DB_DATABASE.
func loadDBEnvLenient(cwd string) (*dbEnv, error) {
	vals, err := readDBEnvValues(cwd)
	if err != nil {
		return nil, err
	}

	urlEnv := parseDBURL(vals["DATABASE_URL"])

	conn := inferDBConnection(vals)
	if err := errIfSQLite(conn, vals, urlEnv); err != nil {
		return nil, err
	}

	db := vals["DB_DATABASE"]
	if db == "" {
		db = vals["TYPEORM_DATABASE"]
	}
	if db == "" && urlEnv != nil {
		db = urlEnv.database
	}

	return containerDBEnv(conn, db, vals), nil
}
