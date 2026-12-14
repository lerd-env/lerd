// Package sitedoctor runs app-level health checks for a single site. It pairs a
// universal baseline every framework gets (env file present, .env drift,
// dependency install + lock, security audits, PHP version range) with the
// framework's own declarative checks from the store (config.FrameworkDoctor), so
// the web dashboard, TUI, and CLI all share one framework-agnostic engine.
package sitedoctor

import (
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/geodro/lerd/internal/config"
	"github.com/geodro/lerd/internal/envfile"
	gitpkg "github.com/geodro/lerd/internal/git"
	"github.com/geodro/lerd/internal/node"
	phpkg "github.com/geodro/lerd/internal/php"
	"github.com/geodro/lerd/internal/podman"
	"github.com/geodro/lerd/internal/serviceops"
)

// Check statuses, mirroring the MCP doctor's check shape so the diagnostics
// read consistently. "unknown" covers a check lerd couldn't run (e.g. the app
// is down), which is distinct from a genuine pass or failure.
const (
	StatusOK      = "ok"
	StatusWarn    = "warn"
	StatusFail    = "fail"
	StatusUnknown = "unknown"
)

// Universal doctor fix keys. A Check.Fix set to one of these names a package
// manager command the UI runs through the doctor fix endpoint, distinct from a
// framework command from the site's own command set.
const (
	FixComposerInstall = "composer_install"
	FixComposerUpdate  = "composer_update"
	FixNpmInstall      = "npm_install"
	FixNpmAuditFix     = "npm_audit_fix"
	// FixVhostRegenerate is not a container command like the others: it rewrites
	// the site's vhost on the host and reloads nginx, so the fix endpoint runs it
	// through FixVhost rather than through the container shell.
	FixVhostRegenerate = "vhost_regenerate"
	// FixEnvDuplicates is resolved by the user rather than by lerd: only the
	// project knows which of two values it meant, so the dashboard opens the env
	// editor's resolver on it instead of running anything.
	FixEnvDuplicates = "env_duplicates_resolve"
	// FixInstallServices installs the services a site declares and the machine
	// has never had, on the host like the vhost fix rather than in the site
	// container, since installing a service is not something a site can do from
	// the inside.
	FixInstallServices = "services_install"
	// FixStartServices starts the services a site declares that are installed
	// and stopped, the same host-side shape as installing them.
	FixStartServices = "services_start"
	// FixEnvSync writes the connection values for the services a project picks
	// into the env file its framework declares, which is what `lerd env` does
	// and what resolves a service picked but not wired.
	FixEnvSync = "env_sync"
	// FixCreateDatabase creates the databases a site points at that its engine
	// does not hold, a host action like the service fixes since a site cannot
	// create its own schema from inside its container.
	FixCreateDatabase = "database_create"
	// FixCreateBucket creates the entities a site claims on a service that does
	// not hold them, buckets today. A host action for the same reason the schema
	// one is: the create runs against the service, not the site's container.
	FixCreateBucket = "bucket_create"
	// FixStaleWorkers disables and deletes the unit files left behind for
	// workers the site no longer declares, a host action for the same reason the
	// vhost fix is one: the units live outside the container.
	FixStaleWorkers = "stale_workers_remove"
	// FixWorkerEnv sets the .env value a listed worker is gated on and starts
	// it, offered only when that value points at a service the site declares.
	FixWorkerEnv = "worker_env_set"
)

// DoctorFixCommands maps each universal fix key to the shell command run in the
// site container. The fix endpoint only runs commands from this allowlist, so a
// client can never drive arbitrary shell through it.
var DoctorFixCommands = map[string]string{
	FixComposerInstall: "composer install",
	FixComposerUpdate:  "composer update",
	FixNpmInstall:      "npm install",
	FixNpmAuditFix:     "npm audit fix",
	// Not a package manager, but the same shape: a command run in the project
	// directory with lerd's own bin dir on PATH, streaming what it did.
	FixEnvSync: "lerd env",
}

// commandTimeout bounds each container exec a check makes (declared command
// checks plus the composer/npm audits). A wedged app, unreachable DB, or slow
// network degrades the check to "unknown" rather than hanging the panel.
const commandTimeout = 25 * time.Second

// Check is one app-level health finding for a site. Fix, when set, names a
// command from the site's command set that a UI can run to resolve the finding,
// so the doctor never grows its own mutation endpoints.
type Check struct {
	Name   string `json:"name"`
	Label  string `json:"label,omitempty"`
	Status string `json:"status"`
	Detail string `json:"detail,omitempty"`
	Fix    string `json:"fix,omitempty"`
}

// Response is the full doctor report for a site.
type Response struct {
	Checks   []Check `json:"checks"`
	Failures int     `json:"failures"`
	Warnings int     `json:"warnings"`
}

func (d *Response) add(c Check) {
	switch c.Status {
	case StatusFail:
		d.Failures++
	case StatusWarn:
		d.Warnings++
	}
	d.Checks = append(d.Checks, c)
}

// RunForPath resolves the framework definition for a project path and runs the
// doctor, so the CLI, MCP, and Web UI share one path -> framework -> Run chain.
// fwName is the site's recorded framework; pass "" to detect it from the path.
func RunForPath(ctx context.Context, path, fwName string) Response {
	return runForPath(ctx, path, fwName, Options{})
}

// RunForPathWith is RunForPath honouring opts.
func RunForPathWith(ctx context.Context, path, fwName string, opts Options) Response {
	return runForPath(ctx, path, fwName, opts)
}

func runForPath(ctx context.Context, path, fwName string, opts Options) Response {
	if fwName == "" {
		fwName, _ = config.DetectFrameworkForDir(path)
	}
	fw, _ := config.GetFrameworkForDir(fwName, path)
	return RunWith(ctx, path, fw, opts)
}

// AppliesForPath reports whether the doctor has any check to run for the project
// at path, resolving the framework the same way RunForPath does so the dashboard,
// CLI, and MCP share one applicability answer.
func AppliesForPath(path, fwName string) bool {
	if fwName == "" {
		fwName, _ = config.DetectFrameworkForDir(path)
	}
	fw, _ := config.GetFrameworkForDir(fwName, path)
	return Applies(path, fw)
}

// Applies reports whether Run would have anything to check, without touching the
// container. It mirrors Run's gating from the cheap, config-and-manifest signals
// so a site the report would leave empty (a host-proxy Python, Ruby, or Go dev
// server: no framework, no composer.json, no package.json) can hide the doctor
// button instead of opening a modal that finds nothing. A Node host-proxy keeps
// it, since its package.json still drives the node checks.
func Applies(path string, fw *config.Framework) bool {
	if fw != nil {
		if len(fw.Requires) > 0 || fw.HasEnvConfig() || len(frameworkChecks(fw, path)) > 0 {
			return true
		}
		if fw.PHP.Min != "" || fw.PHP.Max != "" {
			return true
		}
	}
	if fileExists(filepath.Join(path, "composer.json")) && !composerDisabled(fw) {
		return true
	}
	if fileExists(filepath.Join(path, "package.json")) {
		return true
	}
	// A .lerd.yaml is itself something to validate, so a project carrying one
	// always has a report worth opening.
	if fileExists(filepath.Join(path, projectConfigFile)) {
		return true
	}
	// A committed dotenv example drives the env_drift check even with no framework,
	// so a bare proxy carrying one still has something to report.
	if _, format, exampleFile := envSetup(fw, path); format == "dotenv" && fileExists(filepath.Join(path, exampleFile)) {
		return true
	}
	return false
}

// Options tunes how much of the report Run produces.
type Options struct {
	// Quick drops the checks that shell into the site container (the framework
	// command checks, composer validate, the composer and npm audits) and the
	// request-timing lookup, leaving the file-and-config ones.
	Quick bool
	// OnCheck, when set, receives each check as soon as it finishes, labelled,
	// so a caller can show findings before the slowest container exec returns.
	OnCheck func(Check)
	// Instance checks that instance of an app with instances; empty is the main.
	Instance string
}

// notifier wraps OnCheck so it sees each check labelled and is never called
// from two check goroutines at once, and is a no-op when nobody asked.
func (o Options) notifier() func(Check) {
	if o.OnCheck == nil {
		return func(Check) {}
	}
	var mu sync.Mutex
	return func(c Check) {
		labelCheck(&c)
		mu.Lock()
		defer mu.Unlock()
		o.OnCheck(c)
	}
}

// Run builds the doctor report for the project at path using fw to drive both
// the universal baseline and the framework's declarative checks. fw may be nil
// (an unknown framework), and then only the file/dependency baseline runs.
func Run(ctx context.Context, path string, fw *config.Framework) Response {
	return RunWith(ctx, path, fw, Options{})
}

// RunWith is Run honouring opts, so a caller can ask for the cheap checks only.
func RunWith(ctx context.Context, path string, fw *config.Framework, opts Options) Response {
	resp := Response{Checks: []Check{}}
	notify := opts.notifier()
	add := func(c Check) {
		resp.add(c)
		notify(c)
	}
	inst, err := resolveInstance(path, opts.Instance)
	if err != nil {
		add(Check{Name: "instance", Status: StatusFail, Detail: err.Error()})
		return resp
	}
	if c, ok := checkProjectConfig(path, fw); ok {
		add(c)
	}
	envFile, envFormat, exampleFile := envSetup(fw, path)
	envPath := filepath.Join(path, envFile)

	if c, ok := checkRequiredServices(path, fw); ok {
		add(c)
	}
	if hasEnvConfig(fw) {
		// The file that has to exist is the one lerd writes, not whichever one it
		// can currently read: a Drupal project with no .env is read through the
		// settings.php its installer wrote, and reporting that as the env file
		// present would hide the missing one lerd and drush both need.
		writeFile, _ := fw.Env.ResolveWrite(path)
		if c, ok := checkEnvPresent(path, writeFile, fwExampleFile(fw), writeFile == fw.Env.AppFile); ok {
			add(c)
		}
		if c, ok := checkServiceWiring(path, envFile, fw); ok {
			add(c)
		}
	}
	// The env drift and app-key checks parse the file as dotenv, so skip them for
	// frameworks that store config another way (WordPress's wp-config.php, etc.).
	dbBroken := false
	// The SQLite check reads whichever keys the framework declares, in whatever
	// format it declares them, so a project configured through a PHP settings
	// file is checked like any other.
	if c, ok := checkSQLiteDatabase(path, envPath, envFormat, fw); ok {
		add(c)
		dbBroken = c.Status == StatusFail
	}
	// The app-key and drift checks parse the file as dotenv (one diffs it against
	// a committed example), so they stay for the frameworks that keep one.
	if c, ok := checkEnvDuplicates(path, envFile, envFormat); ok {
		add(c)
	}
	// Whether the site's database exists is answered through the framework
	// declaration, so it is asked of every format, not only dotenv.
	if c, ok := checkServerDatabase(path); ok {
		add(c)
		dbBroken = dbBroken || c.Status == StatusFail
	}
	// Same shape one layer over: the service preset names the env key holding
	// the entity a site owns, so this is asked of every format too.
	if c, ok := checkServerBucket(path); ok {
		add(c)
	}
	if envFormat == "dotenv" {
		if c, ok := checkAppKey(envPath, fw); ok {
			add(c)
		}
		proj, err := config.LoadProjectConfig(path)
		provided := err == nil && proj != nil && proj.EnvProvider != ""
		if c, ok := checkEnvDrift(path, envPath, filepath.Join(path, exampleFile), provided); ok {
			add(c)
		}
	}

	// The root request can take seconds on a cold app, so it starts now and
	// overlaps the container-exec checks below rather than queueing behind them.
	var webTasks []func() (Check, bool)
	if !opts.Quick {
		webTasks = []func() (Check, bool){
			func() (Check, bool) { return checkHTTPResponseAt(path, inst.domain) },
			func() (Check, bool) { return checkSlowRoutesFor(path, opts.Instance) },
		}
	}
	webChecks := startChecks(webTasks, notify)

	// The framework command checks and the composer/node dependency + audit checks
	// each block on an independent container-exec timeout. Run them concurrently
	// (results collected in order) so a down app caps the panel at roughly one
	// timeout instead of the sum of them all.
	var tasks []func() (Check, bool)
	for _, spec := range frameworkChecks(fw, path) {
		spec := spec
		// A command check is an exec into the site's container, which is what the
		// quick pass exists to avoid.
		if opts.Quick && spec.Type == "command" {
			continue
		}
		// A known-broken database turns a migration check into "couldn't run" noise
		// that just repeats the database finding's remedy, so skip a command check
		// whose fix is the same migrate command; unrelated command checks still run.
		if dbBroken && spec.Type == "command" && spec.Fix != "" && spec.Fix == migrateFix(fw) {
			continue
		}
		tasks = append(tasks, func() (Check, bool) { return runDeclaredCheck(ctx, path, envPath, envFormat, spec, inst) })
	}
	tasks = append(tasks, dependencyCheckTasks(ctx, path, fw, opts)...)
	for _, c := range startChecks(tasks, notify)() {
		resp.add(c)
	}
	if c, ok := checkPHPVersion(path, fw); ok {
		add(c)
	}
	if cs, ok := checkNativeRuntime(path); ok {
		for _, c := range cs {
			add(c)
		}
	}
	if c, ok := checkRuntime(path, fw); ok {
		add(c)
	}
	if c, ok := checkDevServerPort(path, fw); ok {
		add(c)
	}
	for _, c := range checkBuildTools(path, fw) {
		add(c)
	}
	if c, ok := checkVhost(path); ok {
		add(c)
	}
	if c, ok := checkStaleWorkers(path, fw); ok {
		add(c)
	}
	if c, ok := checkWorkerEnv(path, fw); ok {
		add(c)
	}
	if c, ok := checkProtectedPath(path); ok {
		add(c)
	}
	for _, c := range webChecks() {
		resp.add(c)
	}
	applyLabels(&resp)
	return resp
}

// envSetup resolves the env file, its format, and the example file for the
// framework. It honours the framework's fallback (WordPress resolves to
// wp-config.php), defaulting to .env / dotenv / .env.example when fw is nil.
func envSetup(fw *config.Framework, path string) (envFile, format, exampleFile string) {
	envFile, format, exampleFile = ".env", "dotenv", ".env.example"
	if fw != nil {
		envFile, format = fw.Env.Resolve(path)
		if fw.Env.ExampleFile != "" {
			exampleFile = fw.Env.ExampleFile
		}
	}
	return envFile, format, exampleFile
}

// hasEnvConfig reports whether the framework uses an env file at all, so a plain
// site with no framework isn't flagged for a missing .env it never needed.
func hasEnvConfig(fw *config.Framework) bool { return fw.HasEnvConfig() }

// fwExampleFile returns the framework's declared example file, or "" when it has
// none (Magento's env.php is generated, never copied from a template).
func fwExampleFile(fw *config.Framework) string {
	if fw == nil {
		return ""
	}
	return fw.Env.ExampleFile
}

// Seams so the required-service check can be tested without podman.
var (
	unitStatusFn = podman.UnitStatus
	// serviceInstalledFn answers "does lerd have this service", which is not
	// the same question as "is there a quadlet for it": a removed custom
	// service can leave the unit file behind, and starting that fails with an
	// unknown service. It is what decides install versus start.
	serviceInstalledFn = serviceops.ServiceInstalled
)

// declaredServices is everything a site says it needs: what its framework
// requires and what its own .lerd.yaml picks. A project naming a service is as
// good a declaration as a framework requiring one, and until now only the
// second was checked, so a project picking redis on a machine that never
// installed it produced no finding at all.
//
// SQLite is excluded because it is a file the project owns rather than
// something lerd runs, and so is anything the project names in
// LERD_EXTERNAL_SERVICES: that is the developer saying they run it themselves,
// which the wiring check and `lerd env` already respect. Reporting one of those
// missing would offer to install a second copy alongside the real one.
func declaredServices(path string, fw *config.Framework) []string {
	seen := map[string]bool{"sqlite": true}
	if _, external := envfile.ReadOverride(path); external != nil {
		for name := range external {
			seen[strings.ToLower(strings.TrimSpace(name))] = true
		}
	}
	var out []string
	add := func(name string) {
		name = strings.ToLower(strings.TrimSpace(name))
		if name == "" || seen[name] {
			return
		}
		seen[name] = true
		out = append(out, name)
	}
	if fw != nil {
		for _, name := range fw.Requires {
			add(name)
		}
	}
	if proj, err := config.LoadProjectConfig(path); err == nil && proj != nil {
		for _, name := range pickedServices(proj) {
			add(name)
		}
	}
	sort.Strings(out)
	return out
}

// MissingDeclaredServices returns the services a site declares that this
// machine has never installed, in the order the fix would install them. It is
// exported because the fix has to work out the same set the check reported.
func MissingDeclaredServices(path string, fw *config.Framework) []string {
	var missing []string
	for _, name := range declaredServices(path, fw) {
		if !serviceInstalledFn(name) {
			missing = append(missing, name)
		}
	}
	return missing
}

// StoppedDeclaredServices returns the services a site declares that are
// installed but not running. Exported for the same reason as the missing set:
// the fix has to arrive at what the check reported.
func StoppedDeclaredServices(path string, fw *config.Framework) []string {
	var stopped []string
	for _, name := range declaredServices(path, fw) {
		if !serviceInstalledFn(name) {
			continue
		}
		if serviceDown(name) {
			stopped = append(stopped, name)
		}
	}
	return stopped
}

// idleAsleepFn is the seam serviceDown asks whether idle-suspend holds a
// service asleep.
var idleAsleepFn = config.ServiceIsIdleSuspended

// serviceDown reports a declared service that is not running and will not come
// back on its own. One idle-suspend put to sleep is healthy: the site's next
// request wakes it.
func serviceDown(name string) bool {
	if status, _ := unitStatusFn("lerd-" + name); status == "active" {
		return false
	}
	return !idleAsleepFn(name)
}

// checkRequiredServices reports the services a site declares that are absent or
// stopped. Absent is a failure, since the app cannot boot without them, and it
// carries a fix that installs them; stopped is a warning, since starting one is
// a single command.
func checkRequiredServices(path string, fw *config.Framework) (Check, bool) {
	declared := declaredServices(path, fw)
	if len(declared) == 0 {
		return Check{}, false
	}
	var missing, stopped []string
	for _, name := range declared {
		if !serviceInstalledFn(name) {
			missing = append(missing, name)
			continue
		}
		if serviceDown(name) {
			stopped = append(stopped, name)
		}
	}
	switch {
	case len(missing) > 0:
		return Check{
			Name:   "required_services",
			Status: StatusFail,
			Fix:    FixInstallServices,
			Detail: fmt.Sprintf("%s needs %s, which %s not installed. Install %s with %s.",
				frameworkLabel(fw), strings.Join(missing, ", "), Plural(len(missing), "is", "are"),
				Plural(len(missing), "it", "them"),
				serviceCommands("lerd service preset", missing)),
		}, true
	case len(stopped) > 0:
		return Check{
			Name:   "required_services",
			Status: StatusWarn,
			Fix:    FixStartServices,
			Detail: fmt.Sprintf("%s %s required but not running. Start %s with %s.",
				strings.Join(stopped, ", "), Plural(len(stopped), "is", "are"),
				Plural(len(stopped), "it", "them"),
				serviceCommands("lerd service start", stopped)),
		}, true
	}
	return Check{Name: "required_services", Status: StatusOK}, true
}

// serviceCommands renders the command to run for every named service, not just
// the first: the suggested fix has to actually resolve the check.
func serviceCommands(base string, names []string) string {
	quoted := make([]string, 0, len(names))
	for _, n := range names {
		quoted = append(quoted, "'"+base+" "+n+"'")
	}
	return strings.Join(quoted, " and ")
}

// frameworkLabel prefers the display label, falling back to the slug.
func frameworkLabel(fw *config.Framework) string {
	if fw.Label != "" {
		return fw.Label
	}
	return fw.Name
}

// frameworkChecks returns the framework's declarative doctor checks, dropping
// any whose gate does not hold for this project, or nil.
func frameworkChecks(fw *config.Framework, projectDir string) []config.DoctorCheck {
	if fw == nil || fw.Doctor == nil {
		return nil
	}
	var out []config.DoctorCheck
	for _, c := range fw.Doctor.Checks {
		if c.Check != nil && !config.MatchesRule(projectDir, *c.Check) {
			continue
		}
		out = append(out, c)
	}
	return out
}

// runDeclaredCheck dispatches one store-declared check to its typed evaluator,
// stamping the spec's label. An unknown type is skipped (ok=false) so a newer
// store never errors an older binary.
func runDeclaredCheck(ctx context.Context, path, envPath, envFormat string, spec config.DoctorCheck, inst instanceRun) (Check, bool) {
	// The declared env checks must read the file in the framework's own format,
	// or a php-const / php-array config silently reads as an empty dotenv.
	read := inst.overlay(envfile.Reader(envPath, envFormat))
	var c Check
	var ok bool
	switch spec.Type {
	case "env_key_set":
		c, ok = checkEnvKeySet(read, spec), true
	case "env_combo":
		c, ok = checkEnvCombo(read, spec), true
	case "symlink":
		c, ok = checkSymlink(path, spec)
	case "command":
		c, ok = checkCommand(ctx, path, spec, inst.env...), true
	default:
		return Check{}, false
	}
	if ok {
		c.Label = spec.Label
	}
	return c, ok
}

// universalLabels maps the built-in check names to their display labels. The
// declared framework checks carry their own labels from the store.
var universalLabels = map[string]string{
	"project_config":    "Project Config",
	"required_services": "Required Services",
	"env_present":       "Env File",
	"service_wiring":    "Service Wiring",
	"app_key":           "App Key",
	"env_drift":         "Env Drift",
	"env_duplicates":    "Env Keys",
	"sqlite_database":   "Database",
	"server_database":   "Database",
	"server_bucket":     "Bucket",
	"composer_deps":     "Composer Dependencies",
	"composer_audit":    "Composer Audit",
	"node_deps":         "Node Dependencies",
	"node_audit":        "Node Audit",
	"php_version":       "PHP Version",
	"vhost":             "Nginx Vhost",
	"dev_server_port":   "Dev Server Port",
	"slow_routes":       "Response Time",
	"stale_workers":     "Worker Units",
	"worker_env":        "Worker Env",
}

// humanize turns a snake_case check name into a Title Case fallback label.
func humanize(name string) string {
	words := strings.Split(name, "_")
	for i, w := range words {
		if w != "" {
			words[i] = strings.ToUpper(w[:1]) + w[1:]
		}
	}
	return strings.Join(words, " ")
}

// applyLabels fills any check whose Label is still empty, preferring the
// universal label table and falling back to a humanized name.
func applyLabels(resp *Response) {
	for i := range resp.Checks {
		labelCheck(&resp.Checks[i])
	}
}

func labelCheck(c *Check) {
	if c.Label != "" {
		return
	}
	if l, ok := universalLabels[c.Name]; ok {
		c.Label = l
	} else {
		c.Label = humanize(c.Name)
	}
}

// checkEnvPresent fails when the framework's env file is missing — every other
// env-driven check would otherwise read an empty file and misreport.
// envMissingDetail names the remedy rather than the symptom. `lerd env` is what
// creates the file, copying the framework's example when it declares one and
// seeding an empty one when it does not, and then writes the connection values
// for the services the project picks. Leaving the finding at "it is missing"
// hands the user a question lerd already knows the answer to.
func envMissingDetail(envFile, exampleFile string, appWritten bool) string {
	if exampleFile != "" {
		return fmt.Sprintf("%s is missing, run `lerd env` to create it from %s and wire the services this project picks.", envFile, exampleFile)
	}
	// With nothing to seed from, a file the application writes during its own
	// install must not be created by hand: an empty one reads to the framework as
	// "already configured" and breaks a project that was merely waiting to be
	// installed (#1563). Name the installer instead of a command that would make
	// things worse.
	if appWritten {
		return fmt.Sprintf("%s is missing, so this project has not been installed yet. Run the framework's own install (`lerd run setup` where it offers one), which writes it.", envFile)
	}
	return fmt.Sprintf("%s is missing, run `lerd env` to create it and wire the services this project picks.", envFile)
}

func checkEnvPresent(path, envFile, exampleFile string, appWritten bool) (Check, bool) {
	if _, err := os.Stat(filepath.Join(path, envFile)); err != nil {
		return Check{
			Name:   "env_present",
			Status: StatusFail,
			Detail: envMissingDetail(envFile, exampleFile, appWritten),
		}, true
	}
	return Check{Name: "env_present", Status: StatusOK}, true
}

// checkAppKey fails when the framework's app key (env.key_generation) is unset,
// which breaks encryption, signed URLs, and session cookies. Skipped for
// frameworks that declare no key generation.
func checkAppKey(envPath string, fw *config.Framework) (Check, bool) {
	if fw == nil || fw.Env.KeyGeneration == nil || fw.Env.KeyGeneration.EnvKey == "" {
		return Check{}, false
	}
	kg := fw.Env.KeyGeneration
	// An empty app key breaks encryption, signed URLs and sessions, so this one
	// fails rather than taking the declared-check default of warn.
	spec := config.DoctorCheck{
		Name: "app_key", EnvKey: kg.EnvKey, Fix: kg.Command, Severity: StatusFail,
		Detail: fmt.Sprintf("%s is empty, so encryption, signed URLs, and sessions won't work until it's set.", kg.EnvKey),
	}
	return checkEnvKeySet(envfile.Reader(envPath, "dotenv"), spec), true
}

// checkSQLiteDatabase fails when the env file selects the sqlite driver but the
// database file is missing or empty. Without it the app 500s on the first query
// ("no such table"), which migrate:status can't surface: it reports the missing
// migrations table, so the remedy would point at migrate rather than the absent
// file. Skipped unless DB_CONNECTION is sqlite; an in-memory database has none.
func checkSQLiteDatabase(path, envPath, envFormat string, fw *config.Framework) (Check, bool) {
	dbFile, ok := declaredSQLiteFile(envPath, envFormat, fw)
	if !ok || dbFile == ":memory:" {
		return Check{}, false
	}
	fix := migrateFix(fw)
	var empty bool
	for _, abs := range sqliteFilePaths(path, publicDirOf(fw), dbFile) {
		info, err := os.Stat(abs)
		switch {
		case os.IsNotExist(err):
			continue // not here; the next candidate root may have it
		case err != nil:
			// A permission error, a flaky mount, a symlink loop: the file may be
			// there and healthy. Saying it is missing would offer to migrate over
			// a database this cannot even see.
			return Check{}, false
		case info.Size() == 0:
			empty = true
		default:
			return Check{Name: "sqlite_database", Status: StatusOK}, true
		}
	}
	if empty {
		return Check{Name: "sqlite_database", Status: StatusFail, Fix: fix,
			Detail: fmt.Sprintf("SQLite database at %s is empty — run migrations to create the schema.", dbFile)}, true
	}
	return Check{Name: "sqlite_database", Status: StatusFail, Fix: fix,
		Detail: fmt.Sprintf("SQLite database file is missing at %s — create it and run migrations.", dbFile)}, true
}

// publicDirOf is the document root a framework declares, the second place a
// relative database path can be rooted.
func publicDirOf(fw *config.Framework) string {
	if fw == nil {
		return ""
	}
	return fw.PublicDir
}

// migrateFix returns the framework command the doctor offers to populate an
// empty or missing database, which is whichever of its own commands the
// definition declares as the one that applies the schema. Laravel calls it
// "migrate", Symfony "doctrine:migrations:migrate", Drupal "updb", so nothing
// but the definition can say. A framework declaring none, or naming a command
// it does not have, gets no fix rather than a button that maps to nothing.
func migrateFix(fw *config.Framework) string {
	if fw == nil || fw.Doctor == nil || fw.Doctor.MigrateCommand == "" {
		return ""
	}
	if !frameworkHasCommand(fw, fw.Doctor.MigrateCommand) {
		return ""
	}
	return fw.Doctor.MigrateCommand
}

// frameworkHasCommand reports whether fw declares a command of the given name, so
// a doctor fix only points at something the site can actually run.
func frameworkHasCommand(fw *config.Framework, name string) bool {
	if fw == nil {
		return false
	}
	for _, c := range fw.Commands {
		if c.Name == name {
			return true
		}
	}
	return false
}

// checkEnvKeySet warns when key is empty in the env file. A check that considers
// the key mandatory escalates with severity: fail.
func checkEnvKeySet(read func(string) string, spec config.DoctorCheck) Check {
	if strings.TrimSpace(read(spec.EnvKey)) == "" {
		detail := spec.Detail
		if detail == "" {
			detail = fmt.Sprintf("%s is empty.", spec.EnvKey)
		}
		return Check{Name: spec.Name, Status: triggeredStatus(spec, StatusWarn), Detail: detail, Fix: spec.Fix}
	}
	return Check{Name: spec.Name, Status: StatusOK}
}

// checkEnvDrift warns, naming keys and never values, when .env lacks keys the
// .env.example declares. It is skipped with no example, or when provided says an
// env_provider supplies values .env is meant to lack.
func checkEnvDrift(path, envPath, examplePath string, provided bool) (Check, bool) {
	if provided {
		return Check{}, false
	}
	if _, err := os.Stat(examplePath); err != nil {
		return Check{}, false
	}
	missing, ok := missingExampleKeys(examplePath, envPath)
	if !ok {
		return Check{}, false
	}
	if len(missing) == 0 {
		return Check{Name: "env_drift", Status: StatusOK}, true
	}
	// Not every missing key matters: Laravel only breaks on keys read with no
	// default (env('KEY') vs env('KEY', 'fallback')). Split on that signal so
	// the warning fires only for keys the app genuinely needs.
	required, optional := classifyMissingEnvKeys(path, missing)
	if len(required) == 0 {
		return Check{
			Name:   "env_drift",
			Status: StatusOK,
			Detail: fmt.Sprintf("%d key(s) in .env.example aren't set, but the app reads them with defaults, so this is fine.", len(optional)),
		}, true
	}
	detail := fmt.Sprintf("%d required key(s) missing from .env: %s", len(required), summariseKeys(required, 12))
	if len(optional) > 0 {
		detail += fmt.Sprintf(" (%d more have code defaults and were skipped)", len(optional))
	}
	return Check{
		Name:   "env_drift",
		Status: StatusWarn,
		Detail: detail,
	}, true
}

// missingExampleKeys returns the example keys absent from the env file, in
// example order. ok is false only when the example itself can't be read; a
// missing env file yields every example key as missing. Shared by the env_drift
// check and ProposeEnvMerge so both see the same key set.
func missingExampleKeys(examplePath, envPath string) (missing []string, ok bool) {
	exampleKeys, err := envfile.ReadKeys(examplePath)
	if err != nil {
		return nil, false
	}
	have := map[string]bool{}
	if envKeys, err := envfile.ReadKeys(envPath); err == nil {
		for _, k := range envKeys {
			have[k] = true
		}
	}
	for _, k := range exampleKeys {
		if !have[k] {
			missing = append(missing, k)
		}
	}
	return missing, true
}

// EnvMergeProposal carries the raw example and env file contents plus the
// missing keys, classified the same way the env_drift check splits them:
// Required keys the app reads with no default, Optional keys code has a fallback
// for. A caller pairs this with envfile.MergeMissing to build the proposed .env.
type EnvMergeProposal struct {
	EnvFile        string
	ExampleContent string
	EnvContent     string
	Required       []string
	Optional       []string
}

// ProposeEnvMerge resolves the env and example files for the framework rooted at
// path and returns its classified missing keys. ok is false when the framework
// has no dotenv example to compare against (php-const frameworks, or no example
// file on disk), so the caller can skip offering an insert.
func ProposeEnvMerge(path string, fw *config.Framework) (EnvMergeProposal, bool) {
	envFile, format, exampleFile := envSetup(fw, path)
	if format != "dotenv" {
		return EnvMergeProposal{}, false
	}
	examplePath := filepath.Join(path, exampleFile)
	exampleContent, err := os.ReadFile(examplePath)
	if err != nil {
		return EnvMergeProposal{}, false
	}
	envPath := filepath.Join(path, envFile)
	missing, ok := missingExampleKeys(examplePath, envPath)
	if !ok {
		return EnvMergeProposal{}, false
	}
	required, optional := classifyMissingEnvKeys(path, missing)
	envContent, _ := os.ReadFile(envPath) // absent env => empty, MergeMissing handles it
	return EnvMergeProposal{
		EnvFile:        envFile,
		ExampleContent: string(exampleContent),
		EnvContent:     string(envContent),
		Required:       required,
		Optional:       optional,
	}, true
}

// envCallRe matches a Laravel env('KEY'...) read, capturing the key and the
// char after it: ',' means a default follows (optional), ')' means none does
// (required). The \b stops getenv( and app_env( from matching.
var envCallRe = regexp.MustCompile(`\benv\(\s*['"]([A-Za-z0-9_]+)['"]\s*([,)])`)

// envKeyUsage records how the project's code reads one env key: whether it's
// ever read without a default (so a missing value really breaks something).
type envKeyUsage struct {
	noDefault bool
}

// projectSkipDirs are directories the doctor's source scans never descend into.
var projectSkipDirs = map[string]bool{"vendor": true, "node_modules": true, ".git": true, "storage": true}

// walkProjectSource walks path and invokes onFile with the contents of every
// file whose lowercased extension (without the dot) is in exts, skipping the
// vendor/build/VCS dirs plus any names in extraSkip. Best-effort: walk and
// per-file read errors are ignored.
func walkProjectSource(path string, exts map[string]bool, extraSkip map[string]bool, onFile func(data []byte)) {
	filepath.WalkDir(path, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			if projectSkipDirs[d.Name()] || extraSkip[d.Name()] {
				return filepath.SkipDir
			}
			return nil
		}
		ext := strings.TrimPrefix(strings.ToLower(filepath.Ext(d.Name())), ".")
		if !exts[ext] {
			return nil
		}
		if data, err := os.ReadFile(p); err == nil {
			onFile(data)
		}
		return nil
	})
}

// scanEnvUsage walks the project's PHP for env() reads (skipping vendor and
// build dirs) and returns per-key usage plus the total calls found, so the
// caller can fall back to warning on everything when the scan finds nothing.
func scanEnvUsage(path string) (map[string]envKeyUsage, int) {
	usage := map[string]envKeyUsage{}
	total := 0
	walkProjectSource(path, map[string]bool{"php": true}, nil, func(data []byte) {
		for _, m := range envCallRe.FindAllStringSubmatch(string(data), -1) {
			total++
			u := usage[m[1]]
			if m[2] == ")" {
				u.noDefault = true
			}
			usage[m[1]] = u
		}
	})
	return usage, total
}

// classifyMissingEnvKeys splits missing keys into required (read with no
// default, or a VITE_ key the frontend actually references) and optional (read
// only with defaults, unreferenced, or a VITE_ key nothing in the JS uses). A
// VITE_ key is primarily judged by the frontend scan (Vite reads it via
// import.meta.env), but a VITE_ key also read by PHP env() without a default
// still counts as required; non-VITE keys fall back to "all required" when no
// env() call is found at all.
func classifyMissingEnvKeys(path string, missing []string) (required, optional []string) {
	usage, total := scanEnvUsage(path)
	var viteRefs map[string]bool
	for _, k := range missing {
		switch {
		case strings.HasPrefix(k, "VITE_"):
			if viteRefs == nil {
				viteRefs = scanViteEnvRefs(path)
			}
			// A VITE_ key is usually consumed by the JS bundler (import.meta.env),
			// but it can also be read by PHP via env('VITE_…'); treat a JS source
			// reference or a no-default PHP read as required, otherwise optional
			// (e.g. only present in a compiled public/ bundle).
			if viteRefs[k] || usage[k].noDefault {
				required = append(required, k)
			} else {
				optional = append(optional, k)
			}
		case total == 0:
			required = append(required, k)
		case usage[k].noDefault:
			required = append(required, k)
		default:
			optional = append(optional, k)
		}
	}
	return required, optional
}

// viteKeyRe matches a VITE_-prefixed env identifier referenced in frontend code.
var viteKeyRe = regexp.MustCompile(`VITE_[A-Za-z0-9_]+`)

// viteSourceExts are the frontend file types that can reference import.meta.env.
var viteSourceExts = map[string]bool{
	"js": true, "mjs": true, "cjs": true, "ts": true,
	"jsx": true, "tsx": true, "vue": true, "svelte": true,
}

// scanViteEnvRefs walks the project's frontend source and returns the set of
// VITE_ env keys it references. VITE_ vars are read in JS through
// import.meta.env, never PHP env(), so a missing VITE_ key only matters when the
// frontend uses it — this stops the doctor flagging a stale VITE_ entry in
// .env.example that nothing reads.
func scanViteEnvRefs(path string) map[string]bool {
	refs := map[string]bool{}
	// Skip public/: Vite compiles bundles there with VITE_* literals inlined, so a
	// genuinely stale key would look referenced and defeat the env-drift refinement.
	walkProjectSource(path, viteSourceExts, map[string]bool{"public": true}, func(data []byte) {
		for _, m := range viteKeyRe.FindAllString(string(data), -1) {
			refs[m] = true
		}
	})
	return refs
}

// summariseKeys joins keys for a detail line, capping the list so a project
// with dozens of missing keys doesn't produce a runaway message.
func summariseKeys(keys []string, max int) string {
	if len(keys) <= max {
		return strings.Join(keys, ", ")
	}
	return strings.Join(keys[:max], ", ") + fmt.Sprintf(", +%d more", len(keys)-max)
}

// triggeredStatus returns the status a triggered check reports, honouring a
// per-check Severity override and falling back to def.
func triggeredStatus(spec config.DoctorCheck, def string) string {
	switch strings.ToLower(spec.Severity) {
	case StatusWarn, StatusFail:
		return strings.ToLower(spec.Severity)
	default:
		return def
	}
}

// valueMatches compares an env value to an expected value, treating true/false
// truthily (so APP_DEBUG=1/on/yes all match "true") and everything else as a
// case-insensitive string equality.
func valueMatches(actual, expected string) bool {
	a := strings.ToLower(strings.TrimSpace(actual))
	switch strings.ToLower(strings.TrimSpace(expected)) {
	case "true":
		return a == "true" || a == "1" || a == "on" || a == "yes"
	case "false":
		return a == "false" || a == "0" || a == "off" || a == "no" || a == ""
	default:
		return a == strings.ToLower(strings.TrimSpace(expected))
	}
}

// checkEnvCombo warns (the production footgun pattern) when every key in When
// matches and every key in WarnIf matches — e.g. APP_ENV=production with
// APP_DEBUG on. Any mismatch passes quietly.
func checkEnvCombo(read func(string) string, spec config.DoctorCheck) Check {
	for k, v := range spec.When {
		if !valueMatches(read(k), v) {
			return Check{Name: spec.Name, Status: StatusOK}
		}
	}
	for k, v := range spec.WarnIf {
		if !valueMatches(read(k), v) {
			return Check{Name: spec.Name, Status: StatusOK}
		}
	}
	return Check{Name: spec.Name, Status: triggeredStatus(spec, StatusWarn), Detail: spec.Detail, Fix: spec.Fix}
}

// checkSymlink warns when Link isn't a symlink while Target and RequiresDir both
// exist (Laravel's public/storage link). Skipped when the target/dir is absent,
// where the link is irrelevant.
func checkSymlink(path string, spec config.DoctorCheck) (Check, bool) {
	if fi, err := os.Lstat(filepath.Join(path, spec.Link)); err == nil && fi.Mode()&os.ModeSymlink != 0 {
		return Check{Name: spec.Name, Status: StatusOK}, true
	}
	if info, err := os.Stat(filepath.Join(path, spec.Target)); err != nil || !info.IsDir() {
		return Check{}, false
	}
	if spec.RequiresDir != "" {
		if info, err := os.Stat(filepath.Join(path, spec.RequiresDir)); err != nil || !info.IsDir() {
			return Check{}, false
		}
	}
	return Check{Name: spec.Name, Status: triggeredStatus(spec, StatusWarn), Detail: spec.Detail, Fix: spec.Fix}, true
}

// checkCommand execs a console command in the site's container and fails when
// the output contains FailIfOutputContains (pending migrations). A non-zero exit
// whose output contains FailIfErrorContains is still a real finding; anything
// else degrades to "unknown" if UnknownOnError is set, so a wedged app never
// turns the whole panel into an error.
func checkCommand(ctx context.Context, path string, spec config.DoctorCheck, env ...string) Check {
	timeout := commandTimeout
	if spec.TimeoutSeconds > 0 {
		timeout = time.Duration(spec.TimeoutSeconds) * time.Second
	}
	cctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	out, exit, err := runCapture(cctx, path, spec.Command, env...)
	if err != nil || exit != 0 {
		// A named error string means the command ran and reported the condition
		// this check exists to catch, e.g. Laravel exits non-zero with "Migration
		// table not found" on a database that has never been migrated.
		if spec.FailIfErrorContains != "" && strings.Contains(out, spec.FailIfErrorContains) {
			return Check{Name: spec.Name, Status: triggeredStatus(spec, StatusFail), Detail: spec.Detail, Fix: spec.Fix}
		}
		if spec.UnknownOnError {
			return Check{Name: spec.Name, Status: StatusUnknown, Detail: "Couldn't run the check, the app may be down or a dependency unreachable."}
		}
		return Check{Name: spec.Name, Status: triggeredStatus(spec, StatusFail), Detail: spec.Detail, Fix: spec.Fix}
	}
	if spec.FailIfOutputContains != "" && strings.Contains(out, spec.FailIfOutputContains) {
		return Check{Name: spec.Name, Status: triggeredStatus(spec, StatusFail), Detail: spec.Detail, Fix: spec.Fix}
	}
	return Check{Name: spec.Name, Status: StatusOK}
}

// maxDoctorConcurrency bounds how many checks (mostly container execs) run at
// once, so the panel's latency is capped near a single timeout without spawning
// an unbounded number of concurrent podman execs.
const maxDoctorConcurrency = 6

// startChecks runs the tasks concurrently, bounded by maxDoctorConcurrency, and
// hands each fired check to notify as it lands. The returned func waits for the
// rest and returns them in task order.
func startChecks(tasks []func() (Check, bool), notify func(Check)) func() []Check {
	results := make([]struct {
		c  Check
		ok bool
	}, len(tasks))
	sem := make(chan struct{}, maxDoctorConcurrency)
	var wg sync.WaitGroup
	for i, t := range tasks {
		wg.Add(1)
		go func(i int, t func() (Check, bool)) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			results[i].c, results[i].ok = t()
			if results[i].ok {
				notify(results[i].c)
			}
		}(i, t)
	}
	return func() []Check {
		wg.Wait()
		var out []Check
		for _, r := range results {
			if r.ok {
				out = append(out, r.c)
			}
		}
		return out
	}
}

// dependencyCheckTasks builds the universal package-manager checks (composer and
// node dependency install + lock state, plus their security audits) as deferred
// tasks. Each is skipped when its manifest is absent, and the composer audit is
// skipped when vendor/ is missing (checkComposerDeps already flags that, and the
// audit can only degrade to "unknown" without installed packages).
func dependencyCheckTasks(ctx context.Context, path string, fw *config.Framework, opts Options) []func() (Check, bool) {
	var tasks []func() (Check, bool)
	if fileExists(filepath.Join(path, "composer.json")) && !composerDisabled(fw) {
		if opts.Quick {
			tasks = append(tasks, func() (Check, bool) { return checkComposerDepsFiles(path), true })
		} else {
			tasks = append(tasks, func() (Check, bool) { return checkComposerDeps(ctx, path), true })
			if dirExists(filepath.Join(path, "vendor")) {
				tasks = append(tasks, func() (Check, bool) { return checkComposerAudit(ctx, path), true })
			}
		}
	}
	if fileExists(filepath.Join(path, "package.json")) {
		tasks = append(tasks, func() (Check, bool) { return checkNodeDeps(path), true })
		if !opts.Quick {
			tasks = append(tasks, func() (Check, bool) { return checkNodeAudit(ctx, path), true })
		}
	}
	return tasks
}

// composerDisabled reports whether the framework explicitly opts out of composer
// handling (composer: false in the store).
func composerDisabled(fw *config.Framework) bool {
	return fw != nil && strings.EqualFold(fw.Composer, "false")
}

// checkComposerDeps warns when composer dependencies aren't installed or the
// lock file has drifted from composer.json. Degrades to "unknown" when composer
// can't run.
func checkComposerDeps(ctx context.Context, path string) Check {
	if c := checkComposerDepsFiles(path); c.Status != StatusOK {
		return c
	}
	cctx, cancel := context.WithTimeout(ctx, commandTimeout)
	defer cancel()
	out, exit, err := runCapture(cctx, path, "composer validate --no-check-all --no-check-publish")
	if err != nil || exit < 0 {
		return Check{Name: "composer_deps", Status: StatusUnknown, Detail: "Couldn't validate composer state."}
	}
	if composerLockStale(out) {
		return Check{Name: "composer_deps", Status: StatusWarn, Detail: "composer.lock is out of date with composer.json, run composer update.", Fix: FixComposerUpdate}
	}
	return Check{Name: "composer_deps", Status: StatusOK}
}

// checkComposerDepsFiles is the part of the composer check that reads files
// only. Its OK is "nothing visibly wrong here", which the full check then puts
// to composer itself.
func checkComposerDepsFiles(path string) Check {
	if !dirExists(filepath.Join(path, "vendor")) {
		return Check{Name: "composer_deps", Status: StatusWarn, Detail: "Composer dependencies aren't installed, run composer install.", Fix: FixComposerInstall}
	}
	if !fileExists(filepath.Join(path, "composer.lock")) {
		return Check{Name: "composer_deps", Status: StatusWarn, Detail: "No composer.lock is committed, run composer install to create one.", Fix: FixComposerInstall}
	}
	return Check{Name: "composer_deps", Status: StatusOK}
}

// composerLockStale reports whether `composer validate` flagged the lock file as
// out of date with composer.json.
func composerLockStale(output string) bool {
	o := strings.ToLower(output)
	return strings.Contains(o, "lock file is not up to date") || strings.Contains(o, "lock file is out of date")
}

// checkComposerAudit warns when `composer audit` reports advisories against the
// installed packages. Network-dependent, so it degrades to "unknown" offline.
func checkComposerAudit(ctx context.Context, path string) Check {
	cctx, cancel := context.WithTimeout(ctx, commandTimeout)
	defer cancel()
	out, exit, err := runCapture(cctx, path, "composer audit --format=json --no-interaction")
	if err != nil || exit < 0 {
		return Check{Name: "composer_audit", Status: StatusUnknown, Detail: "Couldn't run composer audit, packages may not be installed or the network is unreachable."}
	}
	n := parseComposerAudit(out)
	if n < 0 {
		return Check{Name: "composer_audit", Status: StatusUnknown, Detail: "Couldn't read composer audit output."}
	}
	if n > 0 {
		return Check{Name: "composer_audit", Status: StatusWarn, Detail: fmt.Sprintf("%d known security advisor%s in composer packages, run composer update.", n, Plural(n, "y", "ies")), Fix: FixComposerUpdate}
	}
	return Check{Name: "composer_audit", Status: StatusOK}
}

// parseComposerAudit returns the total advisory count in `composer audit
// --format=json` output, or -1 when the JSON can't be read. The advisories field
// is an object keyed by package when present but an empty array when there are
// none, so both shapes are handled.
func parseComposerAudit(output string) int {
	start := strings.IndexByte(output, '{')
	if start < 0 {
		return -1
	}
	var parsed struct {
		Advisories json.RawMessage `json:"advisories"`
	}
	// Decode only the first JSON object: composer can print warning/deprecation
	// lines after the payload, which json.Unmarshal rejects as trailing data and
	// would otherwise degrade a real advisory count to "unknown".
	if err := json.NewDecoder(strings.NewReader(output[start:])).Decode(&parsed); err != nil {
		return -1
	}
	if len(parsed.Advisories) == 0 {
		return 0
	}
	var byPackage map[string][]json.RawMessage
	if json.Unmarshal(parsed.Advisories, &byPackage) == nil {
		total := 0
		for _, advs := range byPackage {
			total += len(advs)
		}
		return total
	}
	var empty []json.RawMessage
	if json.Unmarshal(parsed.Advisories, &empty) == nil {
		return len(empty)
	}
	return -1
}

// checkNodeDeps warns when node dependencies aren't installed or no lockfile is
// committed (npm, pnpm, yarn, or bun).
func checkNodeDeps(path string) Check {
	if !dirExists(filepath.Join(path, "node_modules")) {
		return Check{Name: "node_deps", Status: StatusWarn, Detail: "Node dependencies aren't installed, run npm install.", Fix: FixNpmInstall}
	}
	for _, lock := range []string{"package-lock.json", "npm-shrinkwrap.json", "pnpm-lock.yaml", "yarn.lock", "bun.lock", "bun.lockb"} {
		if fileExists(filepath.Join(path, lock)) {
			return Check{Name: "node_deps", Status: StatusOK}
		}
	}
	return Check{Name: "node_deps", Status: StatusWarn, Detail: "No lockfile is committed, installs won't be reproducible."}
}

// checkNodeAudit warns when `npm audit`, or bun's on a bun project, reports
// vulnerabilities. Network- and lock-dependent, so it degrades to "unknown"
// when it can't run.
func checkNodeAudit(ctx context.Context, path string) Check {
	if a := nodeAuditorFor(path); a.tool != "" {
		return checkManagerAudit(ctx, path, a)
	}
	cctx, cancel := context.WithTimeout(ctx, commandTimeout)
	defer cancel()
	out, exit, err := runCapture(cctx, path, "npm audit --json")
	if err != nil || exit < 0 {
		return Check{Name: "node_audit", Status: StatusUnknown, Detail: "Couldn't run npm audit, dependencies may not be installed or the network is unreachable."}
	}
	n := parseNpmAudit(out)
	if n < 0 {
		return Check{Name: "node_audit", Status: StatusUnknown, Detail: "Couldn't read npm audit output."}
	}
	if n > 0 {
		return Check{Name: "node_audit", Status: StatusWarn, Detail: fmt.Sprintf("%d known vulnerabilit%s in node packages, run npm audit fix.", n, Plural(n, "y", "ies")), Fix: FixNpmAuditFix}
	}
	return Check{Name: "node_audit", Status: StatusOK}
}

// nodeAuditor is how a package manager other than npm audits a project: npm
// audit needs a package-lock.json the others never write. None of them has an
// audit fix lerd can run, so a finding names the update command instead.
type nodeAuditor struct {
	tool, args, update string
	parse              func(output string, exit int) int
}

// nodeAuditorFor picks the manager lerd installs the project with, or a zero
// auditor for npm. bun also honours js_runtime and a packageManager field.
func nodeAuditorFor(path string) nodeAuditor {
	if node.UsesBun(path) {
		return nodeAuditor{"bun", "audit --json", "bun update", func(o string, _ int) int { return parseBunAudit(o) }}
	}
	switch node.PackageManager(path) {
	case "pnpm":
		return nodeAuditor{"pnpm", "audit --json", "pnpm update", parsePnpmAudit}
	case "yarn":
		if yarnBerry(path) {
			return nodeAuditor{"yarn", "npm audit --all --recursive --json", "yarn up", parseYarnBerryAudit}
		}
		return nodeAuditor{"yarn", "audit --json", "yarn upgrade", parseYarnClassicAudit}
	}
	return nodeAuditor{}
}

// yarnBerry reports whether yarn.lock was written by yarn 2 or later, which
// audits through `yarn npm audit` instead of yarn 1's `yarn audit`.
func yarnBerry(path string) bool {
	data, err := os.ReadFile(filepath.Join(path, "yarn.lock"))
	return err == nil && strings.Contains(string(data), "__metadata:")
}

// lookJSBin and activeNode are indirected so tests can take the corepack route.
var (
	lookJSBin  = gitpkg.LookJSBin
	activeNode = node.Active
)

// managerAuditCommand runs the manager's own binary when there is one, else
// pnpm or yarn through corepack under the project's Node, the way lerd installs
// those projects. bun is never served by corepack.
func managerAuditCommand(a nodeAuditor, path string) (string, bool) {
	if bin, ok := lookJSBin(a.tool); ok {
		return "'" + strings.ReplaceAll(bin, "'", `'\''`) + "' " + a.args, true
	}
	mgr := activeNode()
	if a.tool == "bun" || !mgr.Available() {
		return "", false
	}
	version, _ := node.DetectVersion(path)
	if version == "" {
		version = "default"
	}
	return "COREPACK_ENABLE_DOWNLOAD_PROMPT=0 " + mgr.ExecPrefix(version) + " corepack " + a.tool + " " + a.args, true
}

func checkManagerAudit(ctx context.Context, path string, a nodeAuditor) Check {
	command, ok := managerAuditCommand(a, path)
	if !ok {
		return Check{Name: "node_audit", Status: StatusUnknown, Detail: fmt.Sprintf("This project uses %s, which isn't installed, so its packages couldn't be audited.", a.tool)}
	}
	cctx, cancel := context.WithTimeout(ctx, commandTimeout)
	defer cancel()
	out, exit, err := runCapture(cctx, path, command)
	if err != nil || exit < 0 {
		return Check{Name: "node_audit", Status: StatusUnknown, Detail: fmt.Sprintf("Couldn't run %s audit, dependencies may not be installed or the network is unreachable.", a.tool)}
	}
	n := a.parse(out, exit)
	if n < 0 {
		return Check{Name: "node_audit", Status: StatusUnknown, Detail: fmt.Sprintf("Couldn't read %s audit output.", a.tool)}
	}
	if n > 0 {
		return Check{Name: "node_audit", Status: StatusWarn, Detail: fmt.Sprintf("%d node package%s with known vulnerabilities, run %s.", n, Plural(n, "", "s"), a.update)}
	}
	return Check{Name: "node_audit", Status: StatusOK}
}

// parseBunAudit returns how many packages `bun audit --json` lists advisories
// for, or -1 when there is no JSON, as when bun finds no lockfile.
func parseBunAudit(output string) int {
	start := strings.IndexByte(output, '{')
	if start < 0 {
		return -1
	}
	var parsed map[string][]json.RawMessage
	if err := json.NewDecoder(strings.NewReader(output[start:])).Decode(&parsed); err != nil {
		return -1
	}
	n := 0
	for _, advisories := range parsed {
		if len(advisories) > 0 {
			n++
		}
	}
	return n
}

// parsePnpmAudit counts the packages pnpm's advisories name, or -1 when its
// answer has no metadata block, which is how it reports an audit that never ran.
func parsePnpmAudit(output string, _ int) int {
	start := strings.IndexByte(output, '{')
	if start < 0 {
		return -1
	}
	var parsed struct {
		Advisories map[string]struct {
			Module string `json:"module_name"`
		} `json:"advisories"`
		Metadata json.RawMessage `json:"metadata"`
	}
	if err := json.NewDecoder(strings.NewReader(output[start:])).Decode(&parsed); err != nil || len(parsed.Metadata) == 0 {
		return -1
	}
	pkgs := map[string]bool{}
	for _, a := range parsed.Advisories {
		pkgs[a.Module] = true
	}
	return len(pkgs)
}

// parseYarnClassicAudit counts the packages yarn 1's advisory lines name, or -1
// when its closing summary line is missing and the audit did not finish.
func parseYarnClassicAudit(output string, _ int) int {
	pkgs := map[string]bool{}
	summary := false
	for _, line := range strings.Split(output, "\n") {
		var ev struct {
			Type string `json:"type"`
			Data struct {
				Advisory struct {
					Module string `json:"module_name"`
				} `json:"advisory"`
			} `json:"data"`
		}
		if json.Unmarshal([]byte(strings.TrimSpace(line)), &ev) != nil {
			continue
		}
		switch ev.Type {
		case "auditAdvisory":
			pkgs[ev.Data.Advisory.Module] = true
		case "auditSummary":
			summary = true
		}
	}
	if !summary {
		return -1
	}
	return len(pkgs)
}

// parseYarnBerryAudit counts the packages yarn 2+'s advisory lines name. It
// prints nothing when clean, so an empty answer only counts after a clean exit.
func parseYarnBerryAudit(output string, exit int) int {
	pkgs := map[string]bool{}
	for _, line := range strings.Split(output, "\n") {
		var ev struct {
			Value string `json:"value"`
		}
		if json.Unmarshal([]byte(strings.TrimSpace(line)), &ev) == nil && ev.Value != "" {
			pkgs[ev.Value] = true
		}
	}
	if len(pkgs) == 0 && exit != 0 {
		return -1
	}
	return len(pkgs)
}

// parseNpmAudit returns the total vulnerability count in `npm audit --json`
// output, or -1 when the audit couldn't actually run or its JSON can't be read.
func parseNpmAudit(output string) int {
	start := strings.IndexByte(output, '{')
	if start < 0 {
		return -1
	}
	var parsed struct {
		Error    json.RawMessage `json:"error"`
		Metadata struct {
			Vulnerabilities struct {
				Total int `json:"total"`
			} `json:"vulnerabilities"`
		} `json:"metadata"`
	}
	// Decode only the first JSON object: npm can print warning lines after the
	// payload, which json.Unmarshal rejects as trailing data.
	if err := json.NewDecoder(strings.NewReader(output[start:])).Decode(&parsed); err != nil {
		return -1
	}
	// On a pnpm/yarn/bun project (no package-lock.json) npm audit errors with
	// {"error":{"code":"ENOLOCK",...}} and no metadata block. Total would default
	// to 0, falsely reporting a clean audit, so report "unknown" instead.
	if len(parsed.Error) > 0 {
		return -1
	}
	return parsed.Metadata.Vulnerabilities.Total
}

// checkPHPVersion warns when the project's resolved PHP version falls outside the
// framework's supported range. Skipped when fw declares no range.
func checkPHPVersion(path string, fw *config.Framework) (Check, bool) {
	if fw == nil || (fw.PHP.Min == "" && fw.PHP.Max == "") {
		return Check{}, false
	}
	v, err := phpkg.DetectVersion(path)
	if err != nil || v == "" {
		return Check{}, false
	}
	if fw.PHP.Min != "" && phpkg.CompareMajorMinor(v, fw.PHP.Min) < 0 {
		return Check{Name: "php_version", Status: StatusWarn, Detail: fmt.Sprintf("PHP %s is below %s's minimum %s.", v, fw.Label, fw.PHP.Min)}, true
	}
	if fw.PHP.Max != "" && phpkg.CompareMajorMinor(v, fw.PHP.Max) > 0 {
		return Check{Name: "php_version", Status: StatusWarn, Detail: fmt.Sprintf("PHP %s is above %s's tested maximum %s.", v, fw.Label, fw.PHP.Max)}, true
	}
	return Check{Name: "php_version", Status: StatusOK}, true
}

func fileExists(p string) bool {
	info, err := os.Stat(p)
	return err == nil && !info.IsDir()
}

func dirExists(p string) bool {
	info, err := os.Stat(p)
	return err == nil && info.IsDir()
}

// Plural picks the singular or plural word for n. Exported so the doctor's site
// sweep counts read the way the per-site report already does.
func Plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

// runCapture runs a shell command in cwd with lerd's bin shims on PATH (so php,
// composer, and npm resolve to the container shims under launchd's restricted
// PATH), mirroring the command runner. Returns combined output and the exit
// code; a non-ExitError (couldn't even start) comes back as exit -1.
func runCapture(ctx context.Context, cwd, command string, env ...string) (string, int, error) {
	cmd := exec.CommandContext(ctx, "sh", "-c", command)
	cmd.Dir = cwd
	cmd.Env = append(os.Environ(), "PATH="+strings.Join(append([]string{config.PathWithBinDir()}, ToolDirs(cwd)...), string(os.PathListSeparator)))
	cmd.Env = append(cmd.Env, env...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		if ee, ok := err.(*exec.ExitError); ok {
			return string(out), ee.ExitCode(), nil
		}
		return string(out), -1, err
	}
	return string(out), 0, nil
}
