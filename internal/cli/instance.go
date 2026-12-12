package cli

import (
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/geodro/lerd/internal/activityping"
	"github.com/geodro/lerd/internal/certs"
	"github.com/geodro/lerd/internal/config"
	"github.com/geodro/lerd/internal/feedback"
	gitpkg "github.com/geodro/lerd/internal/git"
	"github.com/geodro/lerd/internal/grouping"
	"github.com/geodro/lerd/internal/linker"
	"github.com/geodro/lerd/internal/podman"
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
	var database string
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
			return runInstanceAdd(args[0], inst)
		},
	}
	cmd.Flags().StringArrayVar(&domains, "domain", nil, "a domain of the instance, without the TLD (repeatable; default <name>.<site domain>)")
	cmd.Flags().StringVar(&database, "database", "", "the instance's database name")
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

func runInstanceAdd(name string, inst config.InstanceConfig) error {
	site, err := resolveSiteForCwd()
	if err != nil {
		return err
	}
	return AddInstance(site, name, inst)
}

// AddInstance declares the instance in the site's .lerd.yaml, sets it up,
// serves it and starts its workers: lerd instance add, for the dashboard too.
func AddInstance(site *config.Site, name string, inst config.InstanceConfig) error {
	tld := config.EffectiveTLD()
	for _, d := range inst.Domains {
		if linker.IsReservedDomain(config.ProjectDomainKey(d, tld) + "." + tld) {
			return fmt.Errorf("domain %q is reserved for internal Lerd use", d)
		}
	}
	if err := site.AddInstance(name, inst); err != nil {
		return err
	}
	// The watcher would serve the new instance at once, before its setup.
	instancesAppliedFn(site.Name, name)
	if err := refreshProvidedEnv(*site, false); err != nil {
		feedback.Warn("%v", err)
	}
	// Its database and schema first, so its workers never start on empty tables.
	instanceAdded(site, name)
	if err := instanceSetupFn(site, name); err != nil {
		return fmt.Errorf("instance %s is in .lerd.yaml, but its setup failed, so lerd neither serves it nor starts its workers; fix the failure and run 'lerd setup', which sets it up, serves it and starts its workers: %w", name, err)
	}
	if err := applyInstanceChangeFn(site); err != nil {
		return err
	}
	added, err := site.Instance(name)
	if err != nil {
		return err
	}
	startInstanceWorkers(site, name)
	feedback.Begin()
	feedback.Done("added instance " + feedback.Val(name) + " to " + site.Name + " at " + feedback.Val(added.PrimaryDomain()))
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
	dbs := removedInstanceDBs(site.Name, db)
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
	return promptDropInstanceDB(site.Name, name, service, dbs)
}

// StartInstanceWorker starts one instance's copy of a worker on the checkout
// at sitePath, the site's or a worktree's: lerd worker start <name> -i <instance>.
// tuned carries the tune_command values the user overrode, nil when none were.
func StartInstanceWorker(site *config.Site, sitePath, instance, name string, tuned map[string]string) error {
	_, fw, phpVersion, err := resolveSiteAndFramework(sitePath)
	if err != nil {
		return err
	}
	w, err := frameworkWorkerFrom(fw, name)
	if err != nil {
		return err
	}
	if err := checkWorkerInstance(site, sitePath, name, w, instance); err != nil {
		return err
	}
	if err := persistWorkerOptions(sitePath, name, w, tuned); err != nil {
		return err
	}
	// Not recorded: the instance's list already runs it, and recording would
	// make it the site's, run by every instance without a list.
	return startWorkerAs(site.Name, sitePath, instance, phpVersion, name, w, false)
}

// StopInstanceWorker stops one instance's copy of a worker on the checkout at
// sitePath: lerd worker stop <name> -i <instance>. Not recorded, as lerd start
// reruns it.
func StopInstanceWorker(site *config.Site, sitePath, instance, name string) error {
	_, fw, _, err := resolveSiteAndFramework(sitePath)
	if err != nil {
		return err
	}
	if err := checkWorkerInstance(site, sitePath, name, fw.Workers[name], instance); err != nil {
		return err
	}
	unit, _ := instanceWorkerNames(site.Name, sitePath, instance, name)
	return stopWorkerUnit(unit, instanceWorkerLabel(name, instance), site.Name)
}

// instanceAdded creates a newly declared instance's database on a database
// server, and each worktree's copy of it, so the instance answers at once.
func instanceAdded(site *config.Site, name string) {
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

// instancesAppliedFn is activityping.InstancesApplied; a seam for tests.
var instancesAppliedFn = activityping.InstancesApplied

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

// startInstanceWorktreeWorkers starts the new instance's copy of each worker a
// worktree already runs for the other instances, as that worktree's start would.
func startInstanceWorktreeWorkers(site *config.Site, name string, fw *config.Framework) {
	wts, _ := gitpkg.DetectWorktrees(site.Path, site.PrimaryDomain())
	for _, wt := range wts {
		for _, wn := range slices.Sorted(maps.Keys(fw.Workers)) {
			w := fw.Workers[wn]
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
func instanceDBPromptPlan(interactive bool, instance, service string, dbs []string) (string, bool) {
	if interactive {
		return "", true
	}
	drops := make([]string, len(dbs))
	for i, db := range dbs {
		drops[i] = "DROP DATABASE " + db
	}
	return fmt.Sprintf("no terminal to ask on, keeping instance %s's databases %s in %q. Drop them with %s in 'lerd db:shell' when you no longer need them", instance, quotedList(dbs), service, strings.Join(drops, "; ")), false
}

// promptDropInstanceDB asks whether to drop a removed instance's databases, as
// lerd worktree remove asks for a worktree's, keeping them by default.
func promptDropInstanceDB(siteName, instance, service string, dbs []string) error {
	if msg, ask := instanceDBPromptPlan(promptableTTY(), instance, service, dbs); !ask {
		feedback.Note(msg)
		return nil
	}
	drop, err := askDropDatabase(fmt.Sprintf("Delete instance %s's databases %s in service %q?", instance, quotedList(dbs), service),
		"Skipping keeps them, so adding the instance again reuses the same data.", strings.Join(dbs, ", "))
	if err != nil || !drop {
		return err
	}
	return dropInstanceDBs(siteName, service, dbs)
}

// removedInstanceDBs are the databases a removed instance leaves: its own,
// then each copy a worktree made of it.
func removedInstanceDBs(siteName, db string) []string {
	copies, _ := config.WorktreeInstanceCopies(siteName, db)
	return append([]string{db}, copies...)
}

// dropInstanceDBs drops a removed instance's databases, its own first, and
// takes each worktree's copy out of the record of the worktree that made it.
func dropInstanceDBs(siteName, service string, dbs []string) error {
	var errs []error
	for i, db := range dbs {
		if _, err := dropDatabaseFn(service, db); err != nil {
			errs = append(errs, fmt.Errorf("dropping %q: %w", db, err))
			continue
		}
		feedback.Note("dropped database " + db)
		if i > 0 {
			errs = append(errs, config.ForgetWorktreeInstanceDB(siteName, db))
		}
	}
	return errors.Join(errs...)
}

// dropDatabaseFn drops a database in a lerd service; a seam for tests.
var dropDatabaseFn = DropDatabase

// quotedList quotes each name and joins them with commas.
func quotedList(names []string) string {
	quoted := make([]string, len(names))
	for i, n := range names {
		quoted[i] = strconv.Quote(n)
	}
	return strings.Join(quoted, ", ")
}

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
)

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

// Adopt records the site's named instance as applied without applying it, for
// an edit lerd made and applies itself, as lerd instance add does. Any other
// change to the site's instances is still applied.
func (w *InstanceWatch) Adopt(siteName, name string) {
	site, err := config.FindSite(siteName)
	if err != nil {
		return
	}
	now, err := site.Instances()
	if err != nil {
		return
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	was, seen := w.seen[site.Name]
	if !seen {
		return
	}
	rec := slices.DeleteFunc(slices.Clone(was), func(i config.Instance) bool { return i.Name == name })
	if i := slices.IndexFunc(now, func(i config.Instance) bool { return i.Name == name }); i >= 0 {
		rec = append(rec, now[i])
		slices.SortFunc(rec, func(a, b config.Instance) int { return strings.Compare(a.Name, b.Name) })
	}
	w.seen[site.Name] = rec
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
	return was, now, seen && !slices.EqualFunc(was, now, sameServedInstance)
}

// sameServedInstance compares what add and remove apply, leaving out workers,
// which a worker start or stop changes and lerd start brings in line.
func sameServedInstance(a, b config.Instance) bool {
	a.Workers, b.Workers = nil, nil
	return reflect.DeepEqual(a, b)
}

// applyInstanceChangeFn is applyInstanceChange; a seam so tests skip nginx.
var applyInstanceChangeFn = applyInstanceChange
