package cli

import (
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/geodro/lerd/internal/certs"
	"github.com/geodro/lerd/internal/config"
	"github.com/geodro/lerd/internal/feedback"
	gitpkg "github.com/geodro/lerd/internal/git"
	"github.com/geodro/lerd/internal/grouping"
	"github.com/geodro/lerd/internal/linker"
	"github.com/geodro/lerd/internal/podman"
	"github.com/geodro/lerd/internal/serviceops"
	"github.com/geodro/lerd/internal/services"
	"github.com/geodro/lerd/internal/siteops"
	"github.com/geodro/lerd/internal/sitetpl"
	"github.com/geodro/lerd/internal/webserver"
	"github.com/spf13/cobra"
)

// NewInstanceCmd returns the instance command with add/remove/list subcommands.
func NewInstanceCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "instance",
		Short: "Manage the instances the current site runs as",
	}
	cmd.AddCommand(newInstanceAddCmd())
	cmd.AddCommand(newInstanceRemoveCmd())
	cmd.AddCommand(newInstanceListCmd())
	return cmd
}

func newInstanceAddCmd() *cobra.Command {
	var domains, env []string
	var database, db string
	cmd := &cobra.Command{
		Use:   "add <name>",
		Short: "Add an instance to the current site's .lerd.yaml and serve it",
		Args:  cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			inst := config.InstanceConfig{Domains: domains, DB: config.ProjectDB{Database: database}}
			for _, kv := range env {
				k, v, ok := strings.Cut(kv, "=")
				if !ok {
					return fmt.Errorf("--env %q is not KEY=VALUE", kv)
				}
				if inst.EnvOverrides == nil {
					inst.EnvOverrides = map[string]string{}
				}
				inst.EnvOverrides[k] = v
			}
			return runInstanceAdd(args[0], inst, db)
		},
	}
	cmd.Flags().StringArrayVar(&domains, "domain", nil, "a domain of the instance, without the TLD (repeatable; default <name>.<site domain>)")
	cmd.Flags().StringVar(&database, "database", "", "the instance's database name")
	cmd.Flags().StringVar(&db, "db", "empty", "empty, migrated by the setup, or clone-main, a copy of the main's database")
	cmd.Flags().StringArrayVar(&env, "env", nil, "a value for the instance's env_overrides, as KEY=VALUE (repeatable)")
	return cmd
}

func newInstanceRemoveCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "remove <name>",
		Short: "Remove an instance from the current site's .lerd.yaml and stop serving it",
		Args:  cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			return runInstanceRemove(args[0])
		},
	}
}

func newInstanceListCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "list",
		Short: "List the instances of the current site",
		Args:  cobra.NoArgs,
		RunE: func(_ *cobra.Command, _ []string) error {
			site, err := resolveSiteForCwd()
			if err != nil {
				return err
			}
			all, err := site.Instances()
			if err != nil {
				return err
			}
			for _, inst := range all {
				fmt.Printf("  %s  %s\n", inst.Name, strings.Join(inst.Domains, ", "))
			}
			return nil
		},
	}
}

func runInstanceAdd(name string, inst config.InstanceConfig, db string) error {
	site, err := resolveSiteForCwd()
	if err != nil {
		return err
	}
	_, err = AddInstance(site, name, inst, db, os.Stdout)
	return err
}

// AddInstance declares the instance in the site's .lerd.yaml, serves it, sets it
// up and starts its workers: lerd instance add, for the dashboard too. A failed
// setup warns to log and keeps the instance; the "[WARN]" lines are returned.
func AddInstance(site *config.Site, name string, inst config.InstanceConfig, db string, log io.Writer) ([]string, error) {
	capturer := &warningCapturingWriter{w: log}
	log = capturer
	switch db {
	case "", "empty", "clone-main":
	default:
		return capturer.warnings, fmt.Errorf("unknown database choice %q: use empty or clone-main", db)
	}
	if _, onServer := config.DBTargetFor(site.Path); db == "clone-main" && !onServer {
		return capturer.warnings, errors.New("clone-main copies the main's database on a database server, and this site has none")
	}
	tld := config.EffectiveTLD()
	for _, d := range inst.Domains {
		if linker.IsReservedDomain(config.ProjectDomainKey(d, tld) + "." + tld) {
			return capturer.warnings, fmt.Errorf("domain %q is reserved for internal Lerd use", d)
		}
	}
	if err := worktreeAddressFree(site, name, inst); err != nil {
		return capturer.warnings, err
	}
	undoCopy := func() {}
	if db == "clone-main" {
		drop, err := cloneMainDatabase(site, name, inst, log)
		if err != nil {
			return capturer.warnings, err
		}
		undoCopy = drop
	}
	if err := site.AddInstance(name, inst); err != nil {
		undoCopy()
		return capturer.warnings, err
	}
	if err := refreshProvidedEnv(*site, false); err != nil {
		feedback.Warn("%v", err)
	}
	instanceAdded(site, name)
	if err := applyInstanceChangeFn(site); err != nil {
		return capturer.warnings, err
	}
	// Its schema before its workers, so a queue never starts on empty tables.
	if err := instanceSetupFn(site, name); err != nil {
		logf(log, "[WARN] setup failed: %v", err)
		logf(log, "Fix the failure, then rerun 'lerd setup' to set up instance %s.", name)
	}
	if site.InstanceDatabaseUnknown() {
		logf(log, "[WARN] lerd cannot tell where %s keeps its database, so %s may use the main's database.", site.Name, name)
		logf(log, "To give it its own, have the app pick the database by the LERD_INSTANCE variable, which is %q on its requests.", name)
	}
	fillInstanceWorktrees(site)
	added, err := site.Instance(name)
	if err != nil {
		return capturer.warnings, err
	}
	startInstanceWorkers(site, name)
	feedback.Begin()
	feedback.Done("added instance " + feedback.Val(name) + " to " + site.Name + " at " + feedback.Val(added.PrimaryDomain()))
	return capturer.warnings, nil
}

// worktreeAddressFree refuses an instance on the name or the address of a worktree.
// One that arrives in .lerd.yaml by a pull takes it, and the worktree moves.
func worktreeAddressFree(site *config.Site, name string, inst config.InstanceConfig) error {
	domains := []string{name + "." + site.PrimaryDomain()}
	tld := config.EffectiveTLD()
	for _, d := range inst.Domains {
		domains = append(domains, config.ProjectDomainKey(d, tld)+"."+tld)
	}
	wts, _ := gitpkg.DetectWorktrees(site.Path, site.PrimaryDomain())
	for _, wt := range wts {
		if slices.Contains(domains, wt.Domain) {
			return fmt.Errorf("worktree %s already answers on %s, so instance %s cannot take it: pick another", wt.Branch, wt.Domain, name)
		}
	}
	return nil
}

func runInstanceRemove(name string) error {
	site, err := resolveSiteForCwd()
	if err != nil {
		return err
	}
	return RemoveInstance(site, name)
}

// RemoveInstance takes the instance out of .lerd.yaml and stops serving it:
// lerd instance remove. Without a terminal its databases are kept.
func RemoveInstance(site *config.Site, name string) error {
	db, service := instanceServerDatabase(site, name)
	dbs := removedInstanceDBs(site.Name, name, service, db)
	if err := removeInstance(site, name); err != nil {
		return err
	}
	if err := applyInstanceChangeFn(site); err != nil {
		return err
	}
	feedback.Begin()
	feedback.Done("removed instance " + feedback.Val(name) + " from " + site.Name)
	if db == "" {
		return nil
	}
	return promptDropInstanceDB(site.Name, name, dbs)
}

// StartInstanceWorker starts one instance's copy of a worker on the checkout
// at sitePath, the site's or a worktree's: lerd worker start <name> -i <instance>.
// tuned carries the tune_command values the user overrode, nil when none were.
func StartInstanceWorker(site *config.Site, sitePath, instance, name string, tuned map[string]string) error {
	w, phpVersion, err := instanceWorkerToStart(site, sitePath, instance, name)
	if err != nil {
		return err
	}
	if err := persistWorkerOptions(sitePath, name, w, tuned); err != nil {
		return err
	}
	if err := recordInstanceWorker(site, sitePath, instance, name, true); err != nil {
		return err
	}
	return startWorkerAs(site.Name, sitePath, instance, phpVersion, name, w, false)
}

// CheckInstanceWorkerStart refuses what StartInstanceWorker would refuse, for
// the dashboard, which answers before it starts the worker in the background.
func CheckInstanceWorkerStart(site *config.Site, sitePath, instance, name string) error {
	_, _, err := instanceWorkerToStart(site, sitePath, instance, name)
	return err
}

// instanceWorkerToStart resolves the worker one instance's start runs, and the
// checkout's PHP version, or refuses the start.
func instanceWorkerToStart(site *config.Site, sitePath, instance, name string) (config.FrameworkWorker, string, error) {
	_, fw, phpVersion, err := resolveSiteAndFramework(sitePath)
	if err != nil {
		return config.FrameworkWorker{}, "", err
	}
	w, err := frameworkWorkerFrom(fw, name)
	if err != nil {
		return config.FrameworkWorker{}, "", err
	}
	if err := checkWorkerInstance(site, sitePath, name, w, instance); err != nil {
		return config.FrameworkWorker{}, "", err
	}
	return w, phpVersion, nil
}

// StopInstanceWorker stops one instance's copy of a worker on the checkout at
// sitePath: lerd worker stop <name> -i <instance>.
func StopInstanceWorker(site *config.Site, sitePath, instance, name string) error {
	_, fw, _, err := resolveSiteAndFramework(sitePath)
	if err != nil {
		return err
	}
	if err := checkWorkerInstance(site, sitePath, name, fw.Workers[name], instance); err != nil {
		return err
	}
	if err := recordInstanceWorker(site, sitePath, instance, name, false); err != nil {
		return err
	}
	unit, _ := instanceWorkerNames(site.Name, sitePath, instance, name)
	return stopWorkerUnit(unit, instanceWorkerLabel(name, instance), site.Name)
}

// recordInstanceWorker keeps one instance's start or stop in its local
// worker_overrides, so lerd start honours it; instance "" is the main's, kept
// in the site's own. A worktree runs its list as is.
func recordInstanceWorker(site *config.Site, sitePath, instance, name string, wanted bool) error {
	if !config.SamePath(site.Path, sitePath) {
		return nil
	}
	if err := ensureLocalOverrideExcluded(sitePath); err != nil {
		return err
	}
	if instance == "" {
		return recordMainWorker(site, name, wanted)
	}
	return config.SetInstanceWorkerWanted(sitePath, instance, name, wanted)
}

// recordMainWorker keeps the main's own start or stop. Instances without a
// list inherit the site's, so each whose worker that would flip is pinned to
// what it ran before, and the choice reaches the main alone.
func recordMainWorker(site *config.Site, name string, wanted bool) error {
	before, _ := site.Instances()
	if err := config.SetProjectWorkerWanted(site.Path, name, wanted); err != nil {
		return err
	}
	after, _ := site.Instances()
	var errs []error
	for i, inst := range after {
		if i < len(before) && before[i].Name == inst.Name && before[i].RunsWorker(name) != inst.RunsWorker(name) {
			errs = append(errs, config.SetInstanceWorkerWanted(site.Path, inst.Name, name, before[i].RunsWorker(name)))
		}
	}
	return errors.Join(errs...)
}

// instanceSQLiteFiles are the database files the site's instances name, none on
// a database server.
func instanceSQLiteFiles(site *config.Site) []string {
	all, _ := site.Instances()
	var files []string
	for _, inst := range all {
		if f := site.InstanceSQLiteFile(inst); f != "" {
			files = append(files, f)
		}
	}
	return files
}

// instanceSQLiteFilesIn are those files relative to the checkout at dir. One
// outside it is the user's own to manage, so it is left out.
func instanceSQLiteFilesIn(site *config.Site, dir string) []string {
	var files []string
	for _, file := range instanceSQLiteFiles(site) {
		if filepath.IsAbs(file) {
			rel, err := filepath.Rel(dir, file)
			if err != nil {
				continue
			}
			file = rel
		}
		if filepath.IsLocal(file) {
			files = append(files, file)
		}
	}
	return files
}

// instanceWorktrees are the checkouts of the site's worktrees that serve its
// instances on SQLite, none on a database server.
func instanceWorktrees(site *config.Site) []string {
	if len(instanceSQLiteFiles(site)) == 0 {
		return nil
	}
	wts, _ := gitpkg.DetectWorktrees(site.Path, site.PrimaryDomain())
	var dirs []string
	for _, wt := range wts {
		if !site.WorktreeInstanceClash(wt.Path).Taken() {
			dirs = append(dirs, wt.Path)
		}
	}
	return dirs
}

// fillInstanceWorktrees copies the instances' SQLite files into the worktrees
// that have none or an empty one. It runs after setup, which makes the tables.
func fillInstanceWorktrees(site *config.Site) {
	for _, wt := range instanceWorktrees(site) {
		if _, err := seedInstanceSQLite(site, wt); err != nil {
			feedback.Warn("%v", err)
		}
	}
}

// instanceAdded creates a newly declared instance's database, and each
// worktree's copy of it, so the instance answers at once. On SQLite the copies
// start empty: its setup may still be writing the file they would come from.
func instanceAdded(site *config.Site, name string) {
	for _, dir := range append([]string{site.Path}, instanceWorktrees(site)...) {
		for _, err := range createInstanceSQLiteFiles(site, dir) {
			feedback.Warn("%v", err)
		}
	}
	if db, service := instanceServerDatabase(site, name); db != "" {
		if err := createInstanceDatabase(service, db); err != nil {
			feedback.Warn("%v", err)
		}
		ensureWorktreeInstanceDBs(site)
	}
}

// runInstanceSetup runs the framework's per_instance setup steps that are on
// by default, such as a migration, as the new instance.
func runInstanceSetup(site *config.Site, name string) error {
	tplCtx := sitetpl.ForSite(site)
	for _, sc := range frameworkForSetup(site, site.Path).SetupSteps(site.Path, config.SetupNewInstance) {
		feedback.Line(sc.Label)
		if err := runSetupStepAs(site.Path, sitetpl.Apply(sc.Command, tplCtx), name); err != nil {
			return fmt.Errorf("%s: %w", sc.Label, err)
		}
	}
	return nil
}

// instanceSetupFn is runInstanceSetup; a seam so tests run no container.
var instanceSetupFn = runInstanceSetup

// startInstanceWorkers starts the new instance's copy of each worker it runs,
// as lerd start would: its workers: list, its own values and its conflicts.
func startInstanceWorkers(site *config.Site, name string) {
	if site.Paused {
		return
	}
	fw := frameworkForSetup(site, site.Path)
	for _, wn := range slices.Sorted(maps.Keys(fw.Workers)) {
		w := fw.Workers[wn]
		insts, _ := site.InstancesRunningWorker(wn, w)
		if !slices.ContainsFunc(insts, func(i config.Instance) bool { return i.Name == name }) {
			continue
		}
		if err := startInstanceWorkerFn(site.Name, site.Path, name, site.PHPVersion, wn, w, false); err != nil {
			feedback.Warn("starting worker %s: %v", wn, err)
		}
	}
	startInstanceWorktreeWorkers(site, name, fw)
}

// startInstanceWorktreeWorkers starts the new instance's copy of each worker its
// list names that a worktree already runs for the other instances; one without
// a list starts none there, as on the main checkout.
func startInstanceWorktreeWorkers(site *config.Site, name string, fw *config.Framework) {
	inst, err := site.Instance(name)
	if err != nil {
		return
	}
	wts, _ := gitpkg.DetectWorktrees(site.Path, site.PrimaryDomain())
	for _, wt := range wts {
		for _, wn := range slices.Sorted(maps.Keys(fw.Workers)) {
			w := fw.Workers[wn]
			if !inst.RunsWorker(wn) {
				continue
			}
			running := runningInstanceWorkers(site.Name, wt.Path, wn)
			if len(running) == 0 || slices.Contains(running, name) || !slices.Contains(workerInstances(site.Name, wt.Path, wn, w), name) {
				continue
			}
			php := config.WorktreePHPVersion(wt.Path, site.PHPVersion)
			if err := startInstanceWorkerFn(site.Name, wt.Path, name, php, wn, w, false); err != nil {
				feedback.Warn("starting worker %s in worktree %s: %v", wn, wt.Branch, err)
			}
		}
	}
}

// startInstanceWorkerFn is startWorkerAs; a seam so tests start no unit.
var startInstanceWorkerFn = startWorkerAs

// instanceServerDatabase names an instance's database and the service holding
// it, read before the instance is gone, or nothing for one on SQLite.
func instanceServerDatabase(site *config.Site, name string) (db, service string) {
	inst, err := site.Instance(name)
	if err != nil {
		return "", ""
	}
	target, onServer := config.DBTargetFor(site.Path)
	if !onServer {
		return "", ""
	}
	return site.InstanceDatabase(inst), target.Service
}

var cloneDatabaseFn = CloneDatabase

// cloneMainDatabase copies the main's database for the new instance before it is
// declared, so a failed copy leaves nothing behind. It never copies over one
// already there, such as a removed instance's; drop takes the copy back.
func cloneMainDatabase(site *config.Site, name string, inst config.InstanceConfig, log io.Writer) (drop func(), err error) {
	if err := site.CheckNewInstance(name, inst); err != nil {
		return nil, err
	}
	main, _ := config.DBTargetFor(site.Path)
	db := site.InstanceDatabase(config.Instance{Name: name, DB: inst.DB})
	if err := ensureServiceRunning(main.Service); err != nil {
		return nil, fmt.Errorf("%s did not start, so the main's database was not copied: %w", main.Service, err)
	}
	created, err := createDatabase(main.Service, db)
	if err != nil {
		return nil, fmt.Errorf("database %q: %w", db, err)
	}
	if !created {
		return nil, fmt.Errorf("database %s already exists, so the main's was not copied over it: add the instance without clone-main to use it, or drop it first", db)
	}
	drop = func() {
		if _, err := dropDatabaseFn(main.Service, db); err != nil {
			feedback.Warn("dropping %s: %v", db, err)
		}
	}
	logf(log, "Copying the main's database %s into %s.", main.Database, db)
	if err := cloneDatabaseFn(main.Service, main.Database, db); err != nil {
		drop()
		return nil, fmt.Errorf("copying database %q into %q: %w", main.Database, db, err)
	}
	return drop, nil
}

// createInstanceDatabase creates a new instance's database, as lerd env does,
// so the instance answers at once; on a failure lerd env retries it.
func createInstanceDatabase(service, db string) error {
	if err := ensureServiceRunning(service); err != nil {
		return fmt.Errorf("%s did not start, so database %q was not created: %w", service, db, err)
	}
	created, err := createDatabase(service, db)
	if err != nil {
		return fmt.Errorf("database %q: %w", db, err)
	}
	if created {
		feedback.Note("created database " + db)
	}
	return nil
}

// fillServiceUp reports whether the fill may create a database on service now,
// so it never starts one the user stopped; a server lerd does not run is up.
var fillServiceUp = func(service string) bool {
	if svc, err := config.LoadCustomService(service); err == nil && svc.External != nil {
		return true
	}
	return serviceRunning(service)
}

// ensureWorktreeInstanceDBs gives each worktree with databases of its own the
// copy of each instance's its registry entry does not record, as isolating it
// gave the instances it had then. The registry is the signal; no server is asked.
func ensureWorktreeInstanceDBs(site *config.Site) {
	type instanceDB struct{ db, service string }
	var dbs []instanceDB
	for _, name := range config.DeclaredInstanceNames(site.Path) {
		if db, service := instanceServerDatabase(site, name); db != "" {
			dbs = append(dbs, instanceDB{db, service})
		}
	}
	entries, _ := config.WorktreeDBsForSite(site.Name)
	if len(dbs) == 0 || len(entries) == 0 {
		return
	}
	// A worktree left out of the instances runs none, so it gets no copy.
	leftOut := map[string]bool{}
	wts, _ := gitpkg.DetectWorktrees(site.Path, site.PrimaryDomain())
	for _, wt := range wts {
		leftOut[wt.Branch] = site.WorktreeInstanceClash(wt.Path).Taken()
	}
	for _, e := range entries {
		if e.Provider != "" || e.Leftover || leftOut[e.Branch] {
			continue
		}
		for _, d := range dbs {
			copyDB := config.WorktreeDBName(d.db, e.Branch)
			if slices.Contains(e.InstanceDBs, copyDB) {
				continue
			}
			// The entry's service holds its copies, and remove drops them there.
			if d.service != e.Service {
				feedback.Warn("worktree %s keeps its databases on %s, so it gets no copy of %q, which is on %s", e.Branch, e.Service, d.db, d.service)
				continue
			}
			// A copy whose service is down, or whose create fails, waits for a later pass.
			if !fillServiceUp(d.service) {
				continue
			}
			if err := createInstanceDatabase(d.service, copyDB); err != nil {
				feedback.Warn("worktree %s: %v", e.Branch, err)
				continue
			}
			if err := config.AddWorktreeInstanceDB(site.Name, e.Branch, copyDB); err != nil {
				feedback.Warn("recording database %q of worktree %s: %v", copyDB, e.Branch, err)
			}
		}
	}
}

// instanceDBPromptPlan is worktreeDBPromptPlan for a removed instance's
// databases, its own then its worktrees' copies: without a terminal they are
// kept, and the reader is told how to drop them.
func instanceDBPromptPlan(interactive bool, instance string, dbs []config.DatabaseOwner) (string, bool) {
	if interactive {
		return "", true
	}
	drops := make([]string, len(dbs))
	for i, db := range dbs {
		drops[i] = "DROP DATABASE " + db.Database
	}
	return fmt.Sprintf("no terminal to ask on, keeping instance %s's databases %s. Drop them with %s in 'lerd db:shell' when you no longer need them", instance, inServices(dbs), strings.Join(drops, "; ")), false
}

// inServices quotes each database, naming after each run of them the service
// they live in, since a worktree's copies live on its own entry's service.
func inServices(dbs []config.DatabaseOwner) string {
	var parts, run []string
	for i, db := range dbs {
		run = append(run, strconv.Quote(db.Database))
		if i == len(dbs)-1 || dbs[i+1].Service != db.Service {
			parts = append(parts, fmt.Sprintf("%s in %q", strings.Join(run, ", "), db.Service))
			run = nil
		}
	}
	return strings.Join(parts, " and ")
}

// promptDropInstanceDB asks whether to drop a removed instance's databases, as
// lerd worktree remove asks for a worktree's, keeping them by default.
func promptDropInstanceDB(siteName, instance string, dbs []config.DatabaseOwner) error {
	if msg, ask := instanceDBPromptPlan(promptableTTY(), instance, dbs); !ask {
		feedback.Note(msg)
		return nil
	}
	names := make([]string, len(dbs))
	for i, db := range dbs {
		names[i] = db.Database
	}
	drop, err := askDropDatabase(fmt.Sprintf("Delete instance %s's databases %s?", instance, inServices(dbs)),
		"Skipping keeps them, so adding the instance again reuses the same data.", strings.Join(names, ", "))
	if err != nil || !drop {
		return err
	}
	return dropInstanceDBs(siteName, dbs)
}

// removedInstanceDBs are the databases a removed instance leaves: its own on
// service, then each copy a worktree made of it, on its worktree's service.
func removedInstanceDBs(siteName, instance, service, db string) []config.DatabaseOwner {
	copies, _ := config.WorktreeInstanceCopies(siteName, instance, db)
	return append([]config.DatabaseOwner{{Service: service, Database: db, Instance: instance}}, copies...)
}

// dropInstanceDBs drops a removed instance's databases, each on its service as
// dropWorktreeDB does, and takes each copy out of its worktree's record.
func dropInstanceDBs(siteName string, dbs []config.DatabaseOwner) error {
	var errs []error
	for _, db := range dbs {
		if err := serviceops.EnsureFamilyPreset(db.Service); err != nil {
			errs = append(errs, err)
			continue
		}
		if !serviceops.DatabaseActionDeclared(db.Service, "drop") {
			errs = append(errs, fmt.Errorf("%s declares no way to drop a database, so %q is still there; drop it with DROP DATABASE in 'lerd db:shell'", db.Service, db.Database))
			continue
		}
		if _, err := dropDatabaseFn(db.Service, db.Database); err != nil {
			errs = append(errs, fmt.Errorf("dropping %q: %w", db.Database, err))
			continue
		}
		feedback.Note("dropped database " + db.Database)
		if db.Branch != "" {
			errs = append(errs, config.ForgetWorktreeInstanceDB(siteName, db.Branch, db.Database))
		}
	}
	return errors.Join(errs...)
}

// dropDatabaseFn drops a database in a lerd service; a seam for tests.
var dropDatabaseFn = DropDatabase

// removeInstance takes the instance out of .lerd.yaml and tears down what lerd
// keeps for it beside the vhosts, which applyInstanceChange rewrites.
func removeInstance(site *config.Site, name string) error {
	inst, _ := site.Instance(name)
	if err := site.RemoveInstance(name); err != nil {
		return err
	}
	instanceRemoved(site, name, inst.Workers)
	return nil
}

// instanceRemoved drops what lerd keeps for an instance .lerd.yaml no longer
// declares, its values files and its worker units; listed are its workers.
func instanceRemoved(site *config.Site, name string, listed []string) {
	remaining, _ := site.Instances()
	var keep []string
	for _, c := range siteCheckouts(*site) {
		for _, inst := range remaining {
			keep = append(keep, config.ProvidedEnvKey(site.Name, inst.Name, c.Branch))
		}
	}
	dropInstanceEnv(site.Name, keep)
	stopInstanceWorkers(site, name, listed)
}

// stopInstanceWorkers stops and removes the instance's unit of every worker
// the site declares, runs or the instance listed, by exact name, since a glob
// would also match another site's units, shop-acme's lerd-queue-shop-acme-eu.
func stopInstanceWorkers(site *config.Site, instance string, listed []string) {
	fw, _ := config.GetFrameworkForDir(siteFrameworkName(site.Name), site.Path)
	names, _ := config.DeclaredWorkerNames(*site, fw)
	if names == nil {
		names = map[string]bool{}
	}
	if proj, err := config.LoadProjectConfig(site.Path); err == nil {
		listed = append(listed, proj.RunWorkers()...)
	}
	for _, w := range listed {
		names[w] = true
	}
	// A worktree left out of the instances runs no copy, and its name may be another's.
	var wts []gitpkg.Worktree
	all, _ := gitpkg.DetectWorktrees(site.Path, site.PrimaryDomain())
	for _, wt := range all {
		if !site.WorktreeInstanceClash(wt.Path).Taken() {
			wts = append(wts, wt)
		}
	}
	removed := false
	for _, worker := range slices.Sorted(maps.Keys(names)) {
		units := []string{config.InstanceWorkerUnit(worker, site.Name, instance)}
		for _, wt := range wts {
			units = append(units, config.WorktreeInstanceWorkerUnit(worker, site.Name, instance, filepath.Base(wt.Path)))
		}
		for _, unit := range units {
			if len(services.Mgr.ListServiceUnits(unit)) == 0 {
				continue
			}
			if step, err := removeWorkerUnit(unit, instanceWorkerLabel(worker, instance)); err == nil {
				step.OK("")
				removed = true
			}
		}
	}
	if err := podman.DaemonReloadIfNeeded(removed); err != nil {
		feedback.Warn("daemon-reload: %v", err)
	}
}

// applyInstanceChange brings lerd in line with the site's declared instances.
// The primary domain is unchanged, so this rewrites the vhosts, reissues a
// secured site's certificate for the instances' domains, and reloads nginx.
func applyInstanceChange(site *config.Site) error {
	// Once the domains moved: a removed instance is no longer shared, and one
	// whose domain changed is shared on the new one.
	defer pruneInstanceSharesFn(site)
	// The apps of its project that name an instance take its new address.
	defer RefreshProjectValues(site)
	for _, w := range siteops.RealignWorktreeDomains(site) {
		feedback.Warn("%s", w)
	}
	if site.Paused {
		return applyPausedInstanceChange(site)
	}
	// Ahead of the change's reload: each worktree serves every instance too.
	for _, w := range siteops.ApplyWorktreeVhosts(*site) {
		feedback.Warn("%s", w)
	}
	warnings, err := instanceDomainChangeFn(site, site.PrimaryDomain())
	if err != nil {
		return err
	}
	for _, w := range warnings {
		feedback.Warn("%v", w)
	}
	return nil
}

// Seams for applyInstanceChange, so tests write no vhost and reload no nginx.
var (
	instanceDomainChangeFn = grouping.ApplyDomainChange
	applyPausedSiteFn      = webserver.ApplyPausedSite
	instanceCertFn         = certs.ReissueCertForWorktree
	instanceHostsFn        = podman.WriteContainerHosts
	instanceReloadFn       = webserver.ReloadAndSettle
	pruneInstanceSharesFn  = pruneInstanceSharesInDaemon
)

// pruneInstanceSharesInDaemon has the dashboard, which holds the listeners,
// prune the site's instance shares, or clears their records when it is down.
func pruneInstanceSharesInDaemon(site *config.Site) {
	if err := notifyDaemon(site.PrimaryDomain(), "share:prune"); err != nil {
		PruneInstanceShares(site.Name)
	}
}

// applyPausedInstanceChange keeps a paused site and its worktrees on the paused
// page, which lists every instance domain, until the site is resumed.
func applyPausedInstanceChange(site *config.Site) error {
	if site.Secured {
		if err := instanceCertFn(*site); err != nil {
			feedback.Warn("reissuing certificate: %v", err)
		}
	}
	if err := applyPausedSiteFn(*site); err != nil {
		return err
	}
	rewriteUnmovedWorktrees(*site)
	// Resume rewrites the vhosts but not the containers' hosts file.
	if err := instanceHostsFn(); err != nil {
		feedback.Warn("updating container hosts file: %v", err)
	}
	if err := instanceReloadFn(); err != nil {
		feedback.Warn("reloading nginx: %v", err)
	}
	return nil
}

// InstanceWatch remembers each site's instances as lerd last applied them, so
// the watcher applies an edit lerd did not make, such as a pull, as lerd
// instance add and remove would.
type InstanceWatch struct {
	mu   sync.Mutex
	seen map[string][]config.Instance
}

// Seed records a site's instances, unless they already are, without applying them.
func (w *InstanceWatch) Seed(site config.Site) {
	w.swap(&site, false)
}

// Apply brings lerd in line with the site's instances when they changed since
// they were recorded, and reports whether they had. A refused set is left to
// the refusal, so lerd keeps serving what it served.
func (w *InstanceWatch) Apply(site *config.Site) (bool, error) {
	was, now, changed := w.swap(site, true)
	// A copy a worktree missed, such as one its service was down for, is made now.
	ensureWorktreeInstanceDBs(site)
	if !changed {
		// The values carry the checkout's .env, such as its DATABASE_URL, and
		// the watcher restarts the workers next.
		RefreshInstanceValues(site)
		return false, nil
	}
	for _, inst := range was {
		if !slices.ContainsFunc(now, func(i config.Instance) bool { return i.Name == inst.Name }) {
			instanceRemoved(site, inst.Name, inst.Workers)
			if err := config.ForgetInstanceWorkerOverrides(site.Path, inst.Name); err != nil {
				feedback.Warn("%v", err)
			}
		}
	}
	if err := refreshProvidedEnv(*site, false); err != nil {
		feedback.Warn("%v", err)
	}
	// A database db.database now names is created as a new instance's is,
	// before its domain serves and a request can wake its workers.
	for _, inst := range now {
		i := slices.IndexFunc(was, func(i config.Instance) bool { return i.Name == inst.Name })
		if i < 0 || site.InstanceDatabase(was[i]) != site.InstanceDatabase(inst) {
			instanceAdded(site, inst.Name)
		}
	}
	if err := applyInstanceChangeFn(site); err != nil {
		// The old set stays recorded, so the next pass applies the change again.
		w.mu.Lock()
		w.seen[site.Name] = was
		w.mu.Unlock()
		return true, err
	}
	return true, nil
}

// swap records the site's instances and returns them beside the ones held
// before; changed is false for a first sight, or when only workers moved.
func (w *InstanceWatch) swap(site *config.Site, replace bool) (was, now []config.Instance, changed bool) {
	now, err := site.Instances()
	if err != nil {
		return nil, nil, false
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	was, seen := w.seen[site.Name]
	if seen && !replace {
		return nil, nil, false
	}
	if w.seen == nil {
		w.seen = map[string][]config.Instance{}
	}
	w.seen[site.Name] = now
	if seen {
		was = servedOf(site, was, now)
	}
	return was, now, seen && !slices.EqualFunc(was, now, sameServedInstance)
}

// servedOf corrects the instances recorded for a site by what is served, since
// lerd instance add or remove changes that before an undone edit hides it.
func servedOf(site *config.Site, recorded, now []config.Instance) []config.Instance {
	missing, stale := webserver.InstanceVhostsOutOfStep(*site)
	served := slices.DeleteFunc(slices.Clone(recorded), func(i config.Instance) bool { return slices.Contains(missing, i.Name) })
	for _, name := range stale {
		if !slices.ContainsFunc(slices.Concat(served, now), func(i config.Instance) bool { return i.Name == name }) {
			served = append(served, config.Instance{Name: name})
		}
	}
	return served
}

// sameServedInstance compares what add and remove apply, leaving out workers,
// which a worker start or stop changes and lerd start brings in line.
func sameServedInstance(a, b config.Instance) bool {
	a.Workers, b.Workers = nil, nil
	return reflect.DeepEqual(a, b)
}

// applyInstanceChangeFn is applyInstanceChange; a seam so tests skip nginx.
var applyInstanceChangeFn = applyInstanceChange
