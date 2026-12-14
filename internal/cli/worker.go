package cli

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/geodro/lerd/internal/config"
	"github.com/geodro/lerd/internal/feedback"
	gitpkg "github.com/geodro/lerd/internal/git"
	"github.com/geodro/lerd/internal/lifecycle"
	phpDet "github.com/geodro/lerd/internal/php"
	"github.com/geodro/lerd/internal/plugins"
	"github.com/geodro/lerd/internal/podman"
	"github.com/geodro/lerd/internal/services"
	lerdSystemd "github.com/geodro/lerd/internal/systemd"
	"github.com/spf13/cobra"
)

// NewWorkerCmd returns the worker parent command with start/stop/list subcommands.
func NewWorkerCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "worker",
		Short: "Manage framework-defined workers for the current site",
	}
	cmd.AddCommand(newWorkerStartCmd())
	cmd.AddCommand(newWorkerStopCmd())
	cmd.AddCommand(newWorkerListCmd())
	cmd.AddCommand(newWorkerAddCmd())
	cmd.AddCommand(newWorkerRemoveCmd())
	cmd.AddCommand(newWorkerHealCmd())
	return cmd
}

func newWorkerStartCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "start <name>",
		Short: "Start a framework worker as a systemd service",
		Args:  cobra.ExactArgs(1),
	}
	target := addWorkerInstanceFlag(cmd)
	cmd.RunE = func(_ *cobra.Command, args []string) error { return runWorkerStart(args[0], *target, nil) }
	return cmd
}

func newWorkerStopCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "stop <name>",
		Short: "Stop a framework worker",
		Args:  cobra.ExactArgs(1),
	}
	target := addWorkerInstanceFlag(cmd)
	cmd.RunE = func(_ *cobra.Command, args []string) error { return runWorkerStop(args[0], *target) }
	return cmd
}

// workerTarget is the copy of a worker a start or stop acts on: one instance,
// the main checkout's own unit alone, or with neither every copy.
type workerTarget struct {
	instance string
	main     bool
}

// one reports whether the target names a single copy, an instance or the main.
func (t workerTarget) one() bool { return t.instance != "" || t.main }

// addWorkerInstanceFlag gives a worker command -i and --main, unless the
// definition took a name for a tune flag, since a store must never make cobra panic.
func addWorkerInstanceFlag(cmd *cobra.Command) *workerTarget {
	t := new(workerTarget)
	if cmd.Flags().Lookup("instance") == nil {
		cmd.Flags().StringVarP(&t.instance, "instance", "i", "", "act on one instance of an app with instances, instead of all of them")
	}
	if cmd.Flags().Lookup("main") == nil {
		cmd.Flags().BoolVar(&t.main, "main", false, "act on the main checkout's own copy alone, on an app with instances")
	}
	return t
}

// checkWorkerInstance refuses an instance -i names that does not run the
// worker on this checkout, so a start or stop never misses quietly.
func checkWorkerInstance(site *config.Site, cwd, name string, w config.FrameworkWorker, instance string) error {
	// No instance is the main checkout's own unit, which every worker has.
	if instance == "" {
		return nil
	}
	if !w.IsPerInstance() {
		return fmt.Errorf("%s runs once for %s, so it takes no -i", name, site.Name)
	}
	if _, ok, err := site.ResolveInstance(instance); !ok {
		return err
	}
	// On the main checkout any instance may start its own copy, which records it;
	// a worktree runs only what its instances list.
	insts := workerInstances(site.Name, cwd, name, w)
	if cwd == "" || config.SamePath(site.Path, cwd) {
		offered, _ := site.InstancesOfferingWorker(name, w)
		insts = config.InstanceNames(offered)
	}
	if !slices.Contains(insts, instance) {
		return fmt.Errorf("instance %s does not run %s, its workers: list, or the site's when it has none, leaves it out", instance, name)
	}
	return nil
}

func newWorkerListCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "list",
		Short: "List workers defined for the current site's framework",
		RunE: func(_ *cobra.Command, _ []string) error {
			cwd, err := os.Getwd()
			if err != nil {
				return err
			}
			site, fw, _, err := resolveSiteAndFramework(cwd)
			if err != nil {
				return err
			}
			known := make(map[string]bool)
			if len(fw.Workers) == 0 {
				fmt.Printf("Framework %q has no workers defined.\n", fw.Label)
			} else {
				names := make([]string, 0, len(fw.Workers))
				for n, wDef := range fw.Workers {
					if wDef.Check != nil && !config.MatchesRule(cwd, *wDef.Check) {
						continue
					}
					names = append(names, n)
				}
				sort.Strings(names)
				fmt.Printf("Workers for %s:\n", fw.Label)
				for _, name := range names {
					known[name] = true
					w := fw.Workers[name]
					label := w.Label
					if label == "" {
						label = name
					}
					fmt.Printf("  %-15s %s\n", name, label)
					fmt.Printf("  %-15s command: %s\n", "", w.Command)
				}
			}

			// Detect orphaned workers — running units with no definition.
			orphans := findOrphanedWorkers(site.Name, known)
			if len(orphans) > 0 {
				fmt.Println("\nOrphaned workers (running but not defined):")
				for _, name := range orphans {
					fmt.Printf("  %-15s (stop with: lerd worker stop %s)\n", name, name)
				}
			}
			return nil
		},
	}
}

// resolveSiteAndFramework finds the registered site and its framework for cwd.
// Falls back to framework detection if the site has no Framework set.
// For custom container sites without a framework, a synthetic framework is
// returned that contains only the custom_workers from .lerd.yaml.
func resolveSiteAndFramework(cwd string) (*config.Site, *config.Framework, string, error) {
	site, err := config.FindSiteByPath(cwd)
	if err != nil {
		if parent, ok := config.ParentSiteForWorktreeDir(cwd); ok {
			site = parent
		} else {
			site, err = ensureSiteForCwd()
			if err != nil {
				return nil, nil, "", err
			}
		}
	}

	// Custom container sites may not have a framework. Build a synthetic
	// framework from .lerd.yaml custom_workers so the worker commands work.
	if site.IsCustomContainer() && site.Framework == "" {
		fw := &config.Framework{Name: "custom", Label: "custom container"}
		if proj, _ := config.LoadProjectConfig(cwd); proj != nil && len(proj.CustomWorkers) > 0 {
			fw.Workers = proj.CustomWorkers
		}
		return site, fw, "", nil
	}

	fwName := site.Framework
	if fwName == "" {
		return nil, nil, "", fmt.Errorf("site %q has no framework assigned — run 'lerd link' first", site.Name)
	}

	fw, ok := config.GetFrameworkForDir(fwName, cwd)
	if !ok {
		return nil, nil, "", fmt.Errorf("site %q has no framework assigned — run 'lerd link' or 'lerd framework add'", site.Name)
	}

	phpVersion := site.PHPVersion
	if phpVersion == "" {
		phpVersion, err = phpDet.DetectVersion(cwd)
		if err != nil {
			cfg, _ := config.LoadGlobal()
			phpVersion = cfg.PHP.DefaultVersion
		}
	}

	return site, fw, phpVersion, nil
}

// resolveWorkerCommand returns the command to run for a worker, substituting
// the options the project persisted for the worker's tune_command placeholders
// and the worker's reload variant (restart on file changes) when the project
// opted the worker into reload mode and the framework declares the variant.
// Every start path lands here, so a project that committed its own queues gets
// them from the dashboard toggle and the post-reinstall restore too. The variant
// text comes from the framework definition (FrameworkWorker.ReloadCommand), so
// the store stays the single source of truth and core never rewrites command
// strings.
//
// The polling flag is appended where the watcher can't see host filesystem
// events. lerd runs workers inside a container; on macOS that container lives
// in the podman virtual machine while the project is shared in from the host,
// so inotify events raised on the host never reach the watcher in the VM. Under
// WSL2 the same gap exists for projects on 9p (/mnt) mounts, where inotify is
// not delivered across the boundary. On native Linux the container shares the
// host filesystem directly and inotify works, so polling is left off to avoid
// the wasted CPU. See watcherNeedsPolling.
//
// The reload command's watcher shells out to node and resolves the chokidar npm
// package from the project's node_modules; when chokidar is missing we keep the
// standard command and tell the user how to enable the watcher rather than
// letting the worker fail to boot. Enabling reload from the CLI or UI refuses
// up front when chokidar is absent (see ApplyWorkerReload), so this fallback
// only bites if the package is removed after the fact.
func resolveWorkerCommand(sitePath, workerName string, w config.FrameworkWorker) string {
	// A worker execs its command straight from its unit, so the framework's
	// cli_ini has to be folded in here too. Magento cannot even bootstrap at
	// PHP's 128M default, so a worker without it simply crash-loops.
	ini := config.CLIIniArgsForDir(sitePath)
	w.Command = projectTunedCommand(sitePath, workerName, w)
	if w.ReloadCommand == "" || !config.ProjectReloadsWorker(sitePath, workerName) {
		return injectPHPIniIntoCommand(w.Command, ini)
	}
	if !projectHasChokidar(sitePath) {
		feedback.Warn("%s auto-reload is on but chokidar is not installed in %s, running the standard command. Install it with: npm install -D chokidar", workerName, sitePath)
		return injectPHPIniIntoCommand(w.Command, ini)
	}
	command := w.ReloadCommand
	if watcherNeedsPolling(sitePath) {
		command += " --poll"
	}
	return injectPHPIniIntoCommand(command, ini)
}

// watcherNeedsPolling reports whether the reload watcher has to poll because
// host filesystem events don't reach it. Delegates to config.WatcherNeedsPolling
// (the canonical predicate, shared with the Octane reload path).
func watcherNeedsPolling(sitePath string) bool {
	return config.WatcherNeedsPolling(sitePath)
}

// workerExecEnvArgs returns the `--env=` flags a worker's `podman exec` needs.
// Currently that is the reload watcher's poll interval, which only applies where
// the watcher has to poll; everywhere else this is empty and the command is
// unchanged. Setting it unconditionally on the polling hosts is harmless for
// workers that run no watcher, since nothing else reads the variable.
func workerExecEnvArgs(sitePath string) []string {
	env := config.WatcherPollEnv(sitePath)
	if env == "" {
		return nil
	}
	return []string{"--env=" + env}
}

// instanceEnvArgs hands an instance's worker its name, and in a worktree its
// branch, as LERD_SITE hands it the site, so the prepend loads its values.
func instanceEnvArgs(sitePath, instance string) []string {
	if instance == "" {
		return nil
	}
	args := []string{"--env=LERD_INSTANCE=" + instance}
	if _, branch, ok := FindParentSiteForWorktree(sitePath); ok {
		args = append(args, "--env=LERD_BRANCH="+branch)
	}
	return args
}

// instanceEnvFlag is instanceEnvArgs spliced into a unit's command.
func instanceEnvFlag(sitePath, instance string) string {
	args := instanceEnvArgs(sitePath, instance)
	if len(args) == 0 {
		return ""
	}
	return " " + strings.Join(args, " ")
}

// workerExecEnvFlags is workerExecEnvArgs rendered for the unit templates, with
// a leading space so it can be interpolated straight into the command. Mirrors
// workerColorArgs, which splices the same way for the colour flags.
func workerExecEnvFlags(sitePath string) string {
	args := workerExecEnvArgs(sitePath)
	if len(args) == 0 {
		return ""
	}
	return " " + strings.Join(args, " ")
}

// projectHasChokidar reports whether the chokidar package, required by the
// reload command's file watcher, is installed in the project. Delegates to
// config.ProjectHasChokidar.
func projectHasChokidar(sitePath string) bool {
	return config.ProjectHasChokidar(sitePath)
}

// ProjectHasChokidar is the exported view of projectHasChokidar, for the UI
// snapshot to report whether Horizon auto-reload can be enabled for a site.
func ProjectHasChokidar(sitePath string) bool {
	return projectHasChokidar(sitePath)
}

// InstallChokidar runs `npm install --save-dev chokidar` in the project (via
// runNpmCaptured, the shared fnm helper) so Horizon's horizon:listen watcher
// can resolve chokidar (Vite 8 no longer ships it transitively). Output is
// folded into the error on failure so the UI can show why it failed.
func InstallChokidar(sitePath string) error {
	out, err := runNpmCaptured(sitePath, "install", "--save-dev", "chokidar")
	if err != nil {
		msg := strings.TrimSpace(out)
		if msg == "" {
			msg = err.Error()
		}
		return fmt.Errorf("npm install --save-dev chokidar failed: %s", msg)
	}
	return nil
}

// WorkerStartForSite writes and starts a worker's unit, one per instance for a
// per-instance worker on an app with instances. persist false keeps it out of
// .lerd.yaml, so auto-started worktree workers never read as the user's choice.
func WorkerStartForSite(siteName, sitePath, phpVersion, workerName string, w config.FrameworkWorker, persist bool) error {
	if warnLeftOutWorktree(siteName, sitePath, workerName, w) {
		return nil
	}
	insts := workerInstances(siteName, sitePath, workerName, w)
	if persist && !slices.Contains(insts, "") {
		// The start makes it the site's worker, which instances without a
		// workers: list run too, so it is recorded before they are chosen.
		recordProjectWorker(sitePath, workerName, nil)
		insts = workerInstances(siteName, sitePath, workerName, w)
	}
	retireStrayWorkerUnits(siteName, sitePath, workerName, insts)
	// Each instance is tried, so one whose rules fail does not leave the rest down.
	var errs []error
	for _, inst := range insts {
		if err := startWorkerAs(siteName, sitePath, inst, phpVersion, workerName, w, persist); err != nil {
			errs = append(errs, instanceErr(inst, err))
		}
	}
	return errors.Join(errs...)
}

// instanceErr names the instance an error came from, none for the site's own.
func instanceErr(instance string, err error) error {
	if instance == "" {
		return err
	}
	return fmt.Errorf("instance %s: %w", instance, err)
}

// restoreWorker writes a worker's units for lerd start, one per instance for a
// per-instance worker, as WorkerStartForSite starts them.
func restoreWorker(siteName, sitePath, phpVersion, workerName string, w config.FrameworkWorker) {
	if warnLeftOutWorktree(siteName, sitePath, workerName, w) {
		return
	}
	insts := workerInstances(siteName, sitePath, workerName, w)
	retireStrayWorkerUnits(siteName, sitePath, workerName, insts)
	for _, inst := range insts {
		restoreWorkerAs(siteName, sitePath, inst, phpVersion, workerName, w)
	}
}

// retireStrayWorkerUnits removes the units of a worker that insts no longer
// run it as: the checkout's own once its list dropped it, and those of
// instances whose workers: list dropped it.
func retireStrayWorkerUnits(siteName, sitePath, workerName string, insts []string) {
	// A left-out worktree's own unit name is an instance's, which is not its to stop.
	if leftOutWorktree(siteName, sitePath).Taken() {
		return
	}
	for _, inst := range append([]string{""}, checkoutInstanceNames(siteName, sitePath)...) {
		if slices.Contains(insts, inst) {
			continue
		}
		unit, _ := instanceWorkerNames(siteName, sitePath, inst, workerName)
		if len(services.Mgr.ListServiceUnits(unit)) > 0 {
			_ = stopWorkerUnit(unit, instanceWorkerLabel(workerName, inst), siteName)
		}
	}
}

// workerInstances lists the instances a worker runs as on the checkout at
// sitePath, the site's own or a worktree's, with an empty name for the
// checkout itself, which keeps running as no instance beside them.
func workerInstances(siteName, sitePath, workerName string, w config.FrameworkWorker) []string {
	site, _ := config.FindSite(siteName)
	if site == nil {
		return []string{""}
	}
	var insts []config.Instance
	ok, own := false, true
	switch {
	case sitePath == "" || config.SamePath(site.Path, sitePath):
		insts, ok = site.WorkerInstances(workerName, w)
		own = site.MainRunsWorker(workerName)
	case isWorktreeOf(siteName, sitePath):
		if c := leftOutWorktree(siteName, sitePath); c.OwnUnits || (c.Taken() && w.IsPerInstance()) {
			return nil
		}
		insts, ok = site.WorktreeWorkerInstances(workerName, w)
	}
	if !ok {
		return []string{""}
	}
	names := config.InstanceNames(insts)
	if own {
		names = append([]string{""}, names...)
	}
	return names
}

// isWorktreeOf reports whether dir is a worktree checkout of the named site.
func isWorktreeOf(siteName, dir string) bool {
	parent, _, ok := FindParentSiteForWorktree(dir)
	return ok && parent.Name == siteName
}

// leftOutWorktree is the clash that leaves the checkout at dir, a worktree of
// the app, out of its instances, or zero for every other checkout.
func leftOutWorktree(siteName, dir string) config.WorktreeClash {
	if !isWorktreeOf(siteName, dir) {
		return config.WorktreeClash{}
	}
	site, err := config.FindSite(siteName)
	if err != nil {
		return config.WorktreeClash{}
	}
	return site.WorktreeInstanceClash(dir)
}

// warnLeftOutWorktree says a worker does not run in a worktree left out of the
// instances, and why, reporting whether it is: none when its own units are taken.
func warnLeftOutWorktree(siteName, dir, workerName string, w config.FrameworkWorker) bool {
	c := leftOutWorktree(siteName, dir)
	if !c.OwnUnits && !(c.Taken() && w.IsPerInstance()) {
		return false
	}
	feedback.Warn("worktree %s is left out of the instances, so %s does not run there: %s", filepath.Base(dir), workerName, c)
	return true
}

// checkoutInstanceNames lists the instances the site declares when sitePath is
// one of its checkouts, its own or a worktree's, else none.
func checkoutInstanceNames(siteName, sitePath string) []string {
	site, _ := config.FindSite(siteName)
	if site == nil {
		return nil
	}
	if sitePath != "" && !config.SamePath(site.Path, sitePath) && (!isWorktreeOf(siteName, sitePath) || site.WorktreeInstanceClash(sitePath).Taken()) {
		return nil
	}
	return config.DeclaredInstanceNames(site.Path)
}

// startWorkerAs starts one unit of a worker, the instance's when one is named.
func startWorkerAs(siteName, sitePath, instance, phpVersion, workerName string, w config.FrameworkWorker, persist bool) error {
	l, err := prepareWorkerStart(siteName, sitePath, instance, phpVersion, workerName, w)
	if err != nil || l == nil {
		return err
	}
	if l.reload {
		// A rewritten unit (e.g. a runtime switch re-pointed the worker at a
		// different container) only takes effect once systemd re-reads it;
		// without this, Enable/Start act on the stale cached unit.
		if err := podman.DaemonReloadFn(); err != nil {
			feedback.Warn("daemon-reload: %v", err)
		}
	}
	return launchWorker(l, persist)
}

// workerLaunch is a worker whose unit is written and that waits to be started.
type workerLaunch struct {
	siteName, sitePath, workerName   string
	unitName, label, lifecycleTarget string
	w                                config.FrameworkWorker
	// changed is the worker's own unit; reload also covers a conflict torn down.
	changed, reload bool
}

// prepareWorkerStart writes a worker's unit without reloading or starting it,
// so a batch of workers can share one daemon-reload. Nil means the platform
// cannot run this worker and there is nothing to start.
func prepareWorkerStart(siteName, sitePath, instance, phpVersion, workerName string, w config.FrameworkWorker) (*workerLaunch, error) {
	values := instanceEnv(siteName, sitePath, instance)
	if err := workerStartPreflight(sitePath, values, workerName, w); err != nil {
		return nil, err
	}

	// Skip lifecycle for worker shapes the current platform can't run.
	// Without this gate macOS hosts proceed past writeWorkerUnitFile (which
	// returns (false, nil) and prints a WARN) into podman.StartUnit on a
	// unit that was never written, surfacing a confusing podman error
	// behind the original WARN.
	if ok, reason := workerSupportedOnPlatform(w); !ok {
		feedback.Warn("worker %s skipped: %s", workerName, reason)
		return nil, nil
	}

	if msg := noContainerForWorkerMsg(siteName, workerName, w); msg != "" {
		return nil, errors.New(msg)
	}
	if err := worktreeWorkerBlock(siteName, sitePath, workerName, w); err != nil {
		return nil, err
	}
	// Checked before env changes or conflicting workers stop; the writer checks again.
	if unit, _ := workerNames(siteName, sitePath, workerName); unit != "" {
		if err := refusePluginProcessUnit(unit); err != nil {
			return nil, err
		}
	}
	// Before the unit exists, or the worker boots on the parent's queue and
	// takes its jobs.
	if err := applyWorktreeWorkerEnv(siteName, sitePath, workerName); err != nil {
		return nil, fmt.Errorf("worker %s: %w", workerName, err)
	}

	command := resolveWorkerCommand(sitePath, workerName, w)

	// A host worker from an untrusted project .lerd.yaml (custom_workers) runs its
	// command on the host, so require consent before starting it. Consent is keyed
	// on the resolved command actually executed (the reload variant when the
	// project opts in), not w.Command, so a reload_command can't run unshown behind
	// an approved plain command. Trusted workers (store/built-in/overlay) and
	// in-container workers are unaffected.
	if w.Host && w.ProjectOrigin {
		if err := approveHostCommand(siteName, command, fmt.Sprintf("worker %q", workerName)); err != nil {
			return nil, err
		}
	}

	// An instance's port is settled before any conflict is torn down, so a
	// refused start stops nothing.
	if instance != "" {
		var err error
		if command, err = withInstanceProxyPort(siteName, instance, workerName, w, command); err != nil {
			return nil, err
		}
	}

	// Stop conflicting workers before starting. Match the new worker's
	// path so a per-worktree start tears down only the same worktree's
	// conflicting unit and doesn't touch the parent's.
	conflictRemoved := false
	for _, conflict := range w.ConflictsWith {
		conflictRemoved = tearDownWorker(siteName, sitePath, instance, conflict) || conflictRemoved
		// Replaced rather than put to sleep, so waking the site must not bring it back.
		ClearIdleSuspendOnStart(siteName, sitePath, conflict)
	}

	// Handle proxy port assignment and command augmentation.
	if instance == "" {
		command = withWorkerProxyPort(siteName, sitePath, workerName, w, command)
	}

	// A host worker that starts a known dev server is pinned to a port and
	// pointed at a generated config, so it answers on the site's own domain.
	command = devServerCommand(siteName, sitePath, workerName, command, w)

	// Workers exec into the container that hosts the site's runtime —
	// custom container, FrankenPHP, or shared FPM. resolveWorkerFPMUnit
	// owns the per-runtime mapping; restoreWorker / writeWorkerExecUnit
	// share the same helper.
	fpmUnit := resolveWorkerFPMUnit(siteName, phpVersion)
	unitName, unitSiteName := instanceWorkerNames(siteName, sitePath, instance, workerName)

	restart := w.Restart
	if restart == "" {
		restart = "always"
	}
	label := w.Label
	if label == "" {
		label = workerName
	}

	changed, err := writeWorkerUnitFile(unitName, label, unitSiteName, sitePath, instance, phpVersion, command, restart, w.Schedule, fpmUnit, requiredServiceUnit(sitePath, values, w), w.Host)
	if err != nil {
		return nil, fmt.Errorf("writing worker unit: %w", err)
	}

	// Scheduled workers run via a sibling .timer that systemd starts on
	// the configured cadence; the .service is a Type=oneshot triggered by
	// the timer, so we enable and start the .timer rather than the
	// .service. The non-scheduled (daemon) path keeps the original
	// .service-based lifecycle.
	lifecycleTarget := unitName
	if w.Schedule != "" {
		lifecycleTarget = unitName + ".timer"
	}

	return &workerLaunch{
		siteName: siteName, sitePath: sitePath, workerName: workerName,
		unitName: unitName, label: label, lifecycleTarget: lifecycleTarget,
		w: w, changed: changed, reload: changed || conflictRemoved,
	}, nil
}

// launchWorker starts a worker prepareWorkerStart wrote, once the caller has
// reloaded systemd for a changed unit.
func launchWorker(l *workerLaunch, persist bool) error {
	siteName, sitePath, workerName, unitName, label, lifecycleTarget, w, changed := l.siteName, l.sitePath, l.workerName, l.unitName, l.label, l.lifecycleTarget, l.w, l.changed
	if changed {
		if err := syncWorkerBootArming(lifecycleTarget); err != nil {
			feedback.Warn("enable: %v", err)
		}
	}

	// Route through podman.StartUnit/RestartUnit (not services.Mgr directly) so
	// AfterUnitChange fires the dashboard cache invalidate + WS push. On Linux
	// the systemd DBus subscription catches direct services.Mgr calls as a
	// fallback; macOS has no equivalent, so a direct call leaves the UI stale
	// until the next 15s cache poll.
	//
	// When the unit changed and is already active, restart it instead of
	// starting: a start is a no-op on an active unit, so the old process would
	// keep running while every status surface reports the new one. Same trap
	// ensureFPMQuadletTo and rebindHostProxyDevServer already handle.
	startStep := feedback.Start("starting " + label)
	if changed && isServiceActiveOrRestarting(lifecycleTarget) {
		if err := podman.RestartUnit(lifecycleTarget); err != nil {
			startStep.Fail(err)
			return fmt.Errorf("restarting %s worker: %w", workerName, err)
		}
	} else {
		if err := podman.StartUnit(lifecycleTarget); err != nil {
			startStep.Fail(err)
			return fmt.Errorf("starting %s worker: %w", workerName, err)
		}
	}
	startStep.OK("")
	feedback.Note("logs: " + workerLogHint(unitName, w.Host))

	// A running worker can't be idle-suspended: clear any stale entry so the idle
	// engine doesn't boot believing this site (or worktree) is still asleep.
	ClearIdleSuspendOnStart(siteName, sitePath, workerName)

	// Regenerate nginx vhost if the worker has proxy config.
	if w.Proxy != nil {
		regenNginxVhost(siteName, sitePath)
	}

	// Persist this worker to .lerd.yaml so lerd install can restore it.
	// Additive: other workers already in the list are not removed. Skipped
	// when persist is false (auto-start path) so worktree workers don't
	// appear as user-opted entries.
	if persist {
		recordProjectWorker(sitePath, workerName, w.ConflictsWith)
	}

	return nil
}

func newWorkerAddCmd() *cobra.Command {
	var (
		command       string
		label         string
		restart       string
		checkFile     string
		checkComposer string
		conflictsWith []string
		proxyPath     string
		proxyPortKey  string
		proxyDefPort  int
		global        bool
	)

	cmd := &cobra.Command{
		Use:   "add <name>",
		Short: "Add a custom worker to this project or global framework overlay",
		Args:  cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			name := args[0]
			cwd, err := os.Getwd()
			if err != nil {
				return err
			}

			site, err := ensureSiteForCwd()
			if err != nil {
				return err
			}

			w := config.FrameworkWorker{
				Label:         label,
				Command:       command,
				Restart:       restart,
				ConflictsWith: conflictsWith,
			}
			if checkFile != "" || checkComposer != "" {
				w.Check = &config.FrameworkRule{File: checkFile, Composer: checkComposer}
			}
			if proxyPath != "" {
				w.Proxy = &config.WorkerProxy{
					Path:        proxyPath,
					PortEnvKey:  proxyPortKey,
					DefaultPort: proxyDefPort,
				}
			}

			action := "added"
			if global {
				fwName := site.Framework
				if fwName == "" {
					return fmt.Errorf("site %q has no framework assigned", site.Name)
				}
				fw := config.LoadUserFramework(fwName)
				if fw == nil {
					fw = &config.Framework{Name: fwName}
				}
				if fw.Workers == nil {
					fw.Workers = make(map[string]config.FrameworkWorker)
				}
				if _, exists := fw.Workers[name]; exists {
					action = "updated"
				}
				fw.Workers[name] = w
				if err := config.SaveFramework(fw); err != nil {
					return fmt.Errorf("saving framework overlay: %w", err)
				}
				fmt.Printf("Custom worker %q %s in global %s overlay\n", name, action, fwName)
			} else {
				if proj, _ := config.LoadProjectConfig(cwd); proj.CustomWorkers != nil {
					if _, exists := proj.CustomWorkers[name]; exists {
						action = "updated"
					}
				}
				if err := config.SetProjectCustomWorker(cwd, name, w); err != nil {
					return fmt.Errorf("saving .lerd.yaml: %w", err)
				}
				fmt.Printf("Custom worker %q %s in .lerd.yaml\n", name, action)
			}
			fmt.Printf("Start it with: lerd worker start %s\n", name)
			return nil
		},
	}

	cmd.Flags().StringVar(&command, "command", "", "Command to run (required)")
	cmd.Flags().StringVar(&label, "label", "", "Human-readable label")
	cmd.Flags().StringVar(&restart, "restart", "", "Restart policy: always or on-failure")
	cmd.Flags().StringVar(&checkFile, "check-file", "", "Only show worker when this file exists")
	cmd.Flags().StringVar(&checkComposer, "check-composer", "", "Only show worker when this Composer package is installed")
	cmd.Flags().StringSliceVar(&conflictsWith, "conflicts-with", nil, "Workers to stop before starting this one")
	cmd.Flags().StringVar(&proxyPath, "proxy-path", "", "URL path to proxy (e.g. /app)")
	cmd.Flags().StringVar(&proxyPortKey, "proxy-port-env-key", "", "Env key holding the worker port")
	cmd.Flags().IntVar(&proxyDefPort, "proxy-default-port", 0, "Default port if env key is missing")
	cmd.Flags().BoolVar(&global, "global", false, "Save to global framework overlay instead of .lerd.yaml")
	_ = cmd.MarkFlagRequired("command")

	return cmd
}

func newWorkerRemoveCmd() *cobra.Command {
	var global bool

	cmd := &cobra.Command{
		Use:   "remove <name>",
		Short: "Remove a custom worker from .lerd.yaml or global framework overlay",
		Args:  cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			name := args[0]
			cwd, err := os.Getwd()
			if err != nil {
				return err
			}

			site, err := ensureSiteForCwd()
			if err != nil {
				return err
			}

			// Stop the worker if running — on the parent and on every
			// worktree. Without the worktree pass, per-worktree units
			// (lerd-<name>-<site>-<wt>) keep running against a
			// definition that's about to be deleted from .lerd.yaml.
			paths := []string{site.Path}
			if worktrees, err := gitpkg.DetectWorktrees(site.Path, site.PrimaryDomain()); err == nil {
				for _, wt := range worktrees {
					paths = append(paths, wt.Path)
				}
			}
			for _, p := range paths {
				unit := WorkerUnitName(site.Name, p, name)
				if isServiceActiveOrRestarting(unit) {
					_ = WorkerStopForSite(site.Name, p, name)
				}
			}

			if global {
				fwName := site.Framework
				if fwName == "" {
					return fmt.Errorf("site %q has no framework assigned", site.Name)
				}
				fw := config.LoadUserFramework(fwName)
				if fw == nil || fw.Workers == nil {
					return fmt.Errorf("no global overlay for framework %q", fwName)
				}
				if _, exists := fw.Workers[name]; !exists {
					return fmt.Errorf("worker %q not found in global %s overlay", name, fwName)
				}
				delete(fw.Workers, name)
				if len(fw.Workers) == 0 {
					fw.Workers = nil
				}
				if err := config.SaveFramework(fw); err != nil {
					return fmt.Errorf("saving framework overlay: %w", err)
				}
				fmt.Printf("Custom worker %q removed from global %s overlay\n", name, fwName)
			} else {
				if err := config.RemoveProjectCustomWorker(cwd, name); err != nil {
					return err
				}
				fmt.Printf("Custom worker %q removed from .lerd.yaml\n", name)
			}
			return nil
		},
	}

	cmd.Flags().BoolVar(&global, "global", false, "Remove from global framework overlay instead of .lerd.yaml")
	return cmd
}

// siteFrameworkName returns the saved framework name for the given site, or "".
// Does not auto-detect — framework should already be set at link time.
func siteFrameworkName(siteName string) string {
	site, err := config.FindSite(siteName)
	if err != nil {
		return ""
	}
	return site.Framework
}

// workerNames returns the systemd unit name and the human-readable display
// site for the given (siteName, sitePath, workerName). When sitePath is a
// worktree under the parent site, both values carry a "-<wtBase>" /
// "/<wtBase>" suffix so per-worktree units don't collide with the parent's
// and CLI output can tell them apart. Single config.FindSite call serves
// both shapes — formerly two helpers each looked up independently.
func workerNames(siteName, sitePath, workerName string) (unit, display string) {
	unit = config.WorkerUnit(workerName, siteName, "")
	display = siteName
	if siteName == "" || workerName == "" || sitePath == "" {
		return unit, display
	}
	s, _ := config.FindSite(siteName)
	if s == nil || s.Path == "" || config.SamePath(s.Path, sitePath) {
		return unit, display
	}
	wtBase := filepath.Base(sitePath)
	return config.WorkerUnit(workerName, siteName, wtBase), display + "/" + wtBase
}

// instanceWorkerNames is workerNames for one instance's unit, whose display
// site stays the site's own, since the unit hands it to PHP as LERD_SITE.
func instanceWorkerNames(siteName, sitePath, instance, workerName string) (unit, display string) {
	if instance == "" {
		return workerNames(siteName, sitePath, workerName)
	}
	if isWorktreeOf(siteName, sitePath) {
		return config.WorktreeInstanceWorkerUnit(workerName, siteName, instance, filepath.Base(sitePath)), siteName
	}
	return config.InstanceWorkerUnit(workerName, siteName, instance), siteName
}

// instanceEnv is the values an instance's worker reads before the checkout's
// .env, as the checkout at sitePath serves it, or none for a checkout's own worker.
func instanceEnv(siteName, sitePath, instance string) map[string]string {
	if instance == "" {
		return nil
	}
	site, err := config.FindSite(siteName)
	if err != nil {
		return nil
	}
	inst, err := site.Instance(instance)
	if err != nil {
		return nil
	}
	if _, branch, ok := FindParentSiteForWorktree(sitePath); ok {
		return site.WorktreeInstanceValues(inst, branch, sitePath)
	}
	return site.InstanceValues(inst)
}

// WorkerUnitName is a thin wrapper around workerNames for callers that only
// need the unit name, including callers outside this package, so the naming
// rule (and its worktree suffix) is never re-spelled by hand.
func WorkerUnitName(siteName, sitePath, workerName string) string {
	unit, _ := workerNames(siteName, sitePath, workerName)
	return unit
}

// noContainerForWorkerMsg says why a worker has nowhere to run: a host-proxy
// site has no container, so only a host worker can start on it.
func noContainerForWorkerMsg(siteName, workerName string, w config.FrameworkWorker) string {
	if w.Host {
		return ""
	}
	if site, _ := config.FindSite(siteName); site == nil || !site.IsHostProxy() {
		return ""
	}
	return fmt.Sprintf("worker %q runs in a container and %s is served from the host, so it has none. Set host: true on the worker to run it on the host", workerName, siteName)
}

// resolveWorkerFPMUnit returns the container name that workers for siteName
// should `podman exec` into. Three cases:
//
//   - custom container site → its own dedicated container
//   - FrankenPHP site       → its dunglas/frankenphp container
//   - everything else       → shared lerd-php<v>-fpm
//
// Centralised here because restoreWorker (linux + darwin) and the macOS
// writeWorker* helpers used to repeat the resolution and missed the
// FrankenPHP branch — workers on FrankenPHP sites ended up exec'ing into
// the shared FPM container that doesn't run their PHP at all.
func resolveWorkerFPMUnit(siteName, phpVersion string) string {
	if site, _ := config.FindSite(siteName); site != nil {
		switch {
		case site.IsHostProxy():
			// Host-proxy sites run their dev server on the host and have no FPM
			// container, so there is nothing to depend on or exec into. Returning
			// "" lets writeHostWorkerUnitFile skip the FPM ordering block.
			return ""
		case site.IsCustomContainer():
			return podman.CustomContainerName(siteName)
		case site.IsFrankenPHP():
			return podman.FrankenPHPContainerName(siteName)
		case site.IsCustomFPM():
			return podman.CustomFPMContainerName(siteName)
		}
	}
	return "lerd-php" + strings.ReplaceAll(phpVersion, ".", "") + "-fpm"
}

// WorkerStopForSite stops and removes the named worker unit for the given site.
// When sitePath is a path under a worktree (i.e. differs from the registered
// site path), the per-worktree unit is targeted instead of the parent's.
// Pass site.Path (or any path on the parent site) to stop the parent unit.
func WorkerStopForSite(siteName, sitePath, workerName string) error {
	unitName, displaySite := workerNames(siteName, sitePath, workerName)
	var err error
	// A left-out worktree's own unit name is an instance's, which it never stops.
	if !leftOutWorktree(siteName, sitePath).OwnUnits {
		err = stopWorkerUnit(unitName, workerName, displaySite)
	}
	for _, inst := range runningInstanceWorkers(siteName, sitePath, workerName) {
		unit, _ := instanceWorkerNames(siteName, sitePath, inst, workerName)
		err = errors.Join(err, stopWorkerUnit(unit, instanceWorkerLabel(workerName, inst), siteName))
	}
	// The unit is down, so whatever is still running in the container is a
	// leftover rather than a worker anything supervises.
	killWorkerInContainer(siteName, sitePath, workerName)
	ClearStoppedWorkerURLFile(siteName, sitePath, workerName)
	return err
}

// instanceWorkerUnits lists the units the site's instances run a worker as on
// the checkout at sitePath, by the files written, so a stop needs no definition.
func instanceWorkerUnits(siteName, sitePath, workerName string) []string {
	var units []string
	for _, inst := range runningInstanceWorkers(siteName, sitePath, workerName) {
		unit, _ := instanceWorkerNames(siteName, sitePath, inst, workerName)
		units = append(units, unit)
	}
	return units
}

// workerUnitRef is one unit a worker runs as, with the label its feedback reads.
type workerUnitRef struct{ unit, label string }

// checkoutWorkerUnits lists the units a worker runs as on the checkout at
// sitePath: the checkout's own, unless only instances' units are written, and
// one per instance whose unit is.
func checkoutWorkerUnits(siteName, sitePath, workerName string) []workerUnitRef {
	var refs []workerUnitRef
	for _, inst := range runningInstanceWorkers(siteName, sitePath, workerName) {
		unit, _ := instanceWorkerNames(siteName, sitePath, inst, workerName)
		refs = append(refs, workerUnitRef{unit, instanceWorkerLabel(workerName, inst)})
	}
	own, _ := workerNames(siteName, sitePath, workerName)
	if len(refs) == 0 || len(services.Mgr.ListServiceUnits(own)) > 0 {
		refs = append([]workerUnitRef{{own, workerName}}, refs...)
	}
	return refs
}

// runningInstanceWorkers names the instances whose unit of a worker is written
// on the checkout at sitePath.
func runningInstanceWorkers(siteName, sitePath, workerName string) []string {
	var insts []string
	for _, inst := range checkoutInstanceNames(siteName, sitePath) {
		unit, _ := instanceWorkerNames(siteName, sitePath, inst, workerName)
		if len(services.Mgr.ListServiceUnits(unit)) > 0 {
			insts = append(insts, inst)
		}
	}
	return insts
}

// instanceWorkerLabel names an instance's unit after its worker and instance,
// queue (eu), so stopping every instance reads as more than one worker.
func instanceWorkerLabel(workerName, instance string) string {
	if instance == "" {
		return workerName
	}
	return workerName + " (" + instance + ")"
}

// ClearStoppedWorkerURLFile removes the file a stopped worker's server advertised
// its URL in, so pages fall back to the build (vite's public/hot) instead of a
// dead proxy. dir is the checkout the worker ran in, empty for the site's own.
func ClearStoppedWorkerURLFile(siteName, dir, workerName string) {
	s, _ := config.FindSite(siteName)
	if dir == "" && s != nil {
		dir = s.Path
	}
	// No framework to ask: its workers are .lerd.yaml's, as resolveSiteAndFramework reads them.
	if s != nil && s.IsCustomContainer() && s.Framework == "" {
		if proj, _ := config.LoadProjectConfig(dir); proj != nil {
			clearWorkerURLFile(dir, proj.CustomWorkers[workerName].Health)
		}
		return
	}
	if fw, ok := config.GetFrameworkForDir(siteFrameworkName(siteName), dir); ok {
		clearWorkerURLFile(dir, fw.Workers[workerName].Health)
	}
}

// The path may come from a project's own .lerd.yaml, so the removal goes through
// an os.Root, which refuses anything resolving outside the checkout, symlinks too.
func clearWorkerURLFile(dir string, h *config.WorkerHealth) {
	if h == nil || h.URLFile == "" || dir == "" {
		return
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return
	}
	defer root.Close()
	_ = root.Remove(h.URLFile)
}

// StopWorkerUnit tears down a worker unit the caller has already resolved to a
// full unit name. The health detector names failing units directly, worktree
// ones included, so telling one to stay down does not have to rediscover which
// checkout it belongs to.
func StopWorkerUnit(unit, label string) error {
	return stopWorkerUnit(unit, label, "")
}

// stopWorkerUnit tears down a fully-qualified unit name. Used by both the
// per-site stop entry point and the worktree-removal cleanup pass. Disable
// + Stop + RemoveTimerUnit + RemoveServiceUnit are run unconditionally so
// the call works regardless of whether the worker was scheduled (.timer +
// oneshot .service) or a long-running daemon (.service alone). Missing
// units are no-ops at this layer.
func stopWorkerUnit(unitName, label, _ string) error {
	step, err := removeWorkerUnit(unitName, label)
	if err != nil {
		return err
	}
	finalizeStopStep(step, podman.DaemonReloadFn())
	return nil
}

// removeWorkerUnit is stopWorkerUnit without the daemon-reload, so a caller
// tearing down several workers can reload once for all of them. The returned
// step is still open on success.
func removeWorkerUnit(unitName, label string) (*feedback.Step, error) {
	if label == "" {
		label = unitName
	}
	step := feedback.Start("stopping " + label)
	_ = services.Mgr.Disable(unitName + ".timer")
	podman.StopUnit(unitName + ".timer") //nolint:errcheck
	_ = services.Mgr.Disable(unitName)
	podman.StopUnit(unitName) //nolint:errcheck

	if err := services.Mgr.RemoveTimerUnit(unitName); err != nil {
		step.Fail(err)
		return nil, fmt.Errorf("removing timer unit file: %w", err)
	}
	if err := services.Mgr.RemoveServiceUnit(unitName); err != nil {
		step.Fail(err)
		return nil, fmt.Errorf("removing unit file: %w", err)
	}
	// Drop the macOS exec-mode guard script + pid file (no-op on Linux).
	// Without this they linger in ~/.local/share/lerd/run/workers after
	// a normal stop and confuse later mode-migration discovery.
	removeWorkerExecArtifacts(unitName)
	return step, nil
}

// tearDownWorker stops and removes a worker's unit, or with no instance named
// every instance's too, without the daemon-reload, which the caller owes
// systemd. Reports whether they went.
func tearDownWorker(siteName, sitePath, instance, workerName string) bool {
	insts := []string{instance}
	if instance == "" {
		insts = append(insts, runningInstanceWorkers(siteName, sitePath, workerName)...)
	}
	var err error
	for _, inst := range insts {
		unit, _ := instanceWorkerNames(siteName, sitePath, inst, workerName)
		step, uerr := removeWorkerUnit(unit, instanceWorkerLabel(workerName, inst))
		if uerr == nil {
			step.OK("")
		}
		err = errors.Join(err, uerr)
	}
	killWorkerInContainer(siteName, sitePath, workerName)
	return err == nil
}

// finalizeStopStep closes the worker-stop step and only then surfaces a
// non-fatal daemon-reload error, so the warning lands on its own line instead
// of being overwritten by the live spinner's in-place redraw.
func finalizeStopStep(step *feedback.Step, reloadErr error) {
	step.OK("")
	if reloadErr != nil {
		feedback.Warn("daemon-reload: %v", reloadErr)
	}
}

// StopAllWorkersForWorktree stops every per-worktree worker unit attached
// to the given (site, worktree) pair. Called from `lerd worktree remove`
// and from the watcher's onRemoved hook so units don't restart-loop
// against a deleted WorkingDirectory after the user tears down a worktree.
// Returns the first underlying error so the caller can log it; siblings
// keep being torn down regardless.
func StopAllWorkersForWorktree(siteName, wtBase string) error {
	slug := config.WorktreeUnitSlug(wtBase)
	displaySite := siteName + "/" + slug
	var insts []string
	if site, err := config.FindSite(siteName); err == nil {
		insts = config.DeclaredInstanceNames(site.Path)
	}
	var firstErr error
	for _, unit := range lifecycle.WorktreeWorkerUnits(siteName, wtBase) {
		body := strings.TrimSuffix(strings.TrimPrefix(unit, "lerd-"), "-"+slug)
		label := strings.TrimSuffix(body, "-"+siteName)
		if w, inst, ok := config.SplitInstanceWorkerUnit(body, siteName, insts); ok {
			label = instanceWorkerLabel(w, inst)
		}
		if err := stopWorkerUnit(unit, label, displaySite); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

// workerNameForSiteUnit parses a worker unit name shaped lerd-<worker>-<site> or
// lerd-<worker>-<site>-<slug> and returns <worker>. ok is false when the unit
// is not a worker unit for siteName.
func workerNameForSiteUnit(unit, siteName string) (string, bool) {
	rem, ok := strings.CutPrefix(unit, "lerd-")
	if !ok || plugins.IsProcessUnit(unit) {
		return "", false
	}
	marker := "-" + siteName
	for idx := strings.Index(rem, marker); idx > 0; {
		after := rem[idx+len(marker):]
		if after == "" || strings.HasPrefix(after, "-") {
			return rem[:idx], true
		}
		next := strings.Index(rem[idx+1:], marker)
		if next < 0 {
			break
		}
		idx += 1 + next
	}
	return "", false
}

// siteOwnsWorkerUnit reports whether unit unambiguously belongs to siteName: the
// name must parse as siteName's worker unit AND no other registered site parse
// it too. Worker-unit names are ambiguous (lerd-horizon-web-feat is both web's
// "feat" worktree horizon unit and a "feat" site's "horizon-web" worker), so
// when another registered site also matches we decline rather than risk tearing
// down the wrong site's unit; the cost is at most leaving one unit behind.
func siteOwnsWorkerUnit(unit, siteName string, others []string) (string, bool) {
	worker, ok := workerNameForSiteUnit(unit, siteName)
	if !ok {
		return "", false
	}
	for _, o := range others {
		if o == siteName {
			continue
		}
		if _, also := workerNameForSiteUnit(unit, o); also {
			return "", false
		}
	}
	return worker, true
}

// stopAllSiteWorkerUnits stops and removes every worker unit for a site, parent
// and per-worktree, by listing units rather than walking git, so it works even
// after the site path is deleted (watcher prune) when worktree detection can't
// run. Only units siteOwnsWorkerUnit confirms are unambiguously this site's are
// torn down.
func stopAllSiteWorkerUnits(site *config.Site) {
	var others []string
	if reg, err := config.LoadSites(); err == nil {
		for _, s := range reg.Sites {
			if s.Name != "" && s.Name != site.Name {
				others = append(others, s.Name)
			}
		}
	}
	seen := map[string]bool{}
	for _, glob := range []string{"lerd-*-" + site.Name, "lerd-*-" + site.Name + "-*"} {
		for _, unit := range services.Mgr.ListServiceUnits(glob) {
			if seen[unit] {
				continue
			}
			worker, ok := siteOwnsWorkerUnit(unit, site.Name, others)
			if !ok {
				continue
			}
			seen[unit] = true
			_ = stopWorkerUnit(unit, worker, site.Name)
		}
	}
}

// isServiceActiveOrRestarting returns true if the unit is active or activating.
func isServiceActiveOrRestarting(name string) bool {
	status, _ := podman.UnitStatus(name)
	return status == "active" || status == "activating"
}

// approveHostCommand gates running a project-supplied command on the host for a
// site: it proceeds when the global switch allows it or the user already approved
// the exact command, prompts and persists the approval interactively, and refuses
// non-interactively when unapproved. what labels the thing being run for messages
// (e.g. `worker "vite"`). Empty command is a no-op.
func approveHostCommand(siteName, command, what string) error {
	if command == "" {
		return nil
	}
	allowed, disabled := config.HostCommandAllowed(siteName, command)
	if disabled {
		return fmt.Errorf("%s: project-supplied host commands are disabled (set host_commands.disabled: false to allow)", what)
	}
	if allowed {
		return nil
	}
	if !isInteractive() {
		hint := "run it once interactively to confirm"
		if what == "env_provider" {
			hint += ", run `lerd env --yes`"
		}
		return fmt.Errorf("%s: not approved; %s, or set host_commands.skip_confirmation: true", what, hint)
	}
	fmt.Printf("\nlerd will run this on your host, outside any container:\n\n  %s\n", command)
	if !promptConfirm(fmt.Sprintf("Run it for %s?", siteName)) {
		return fmt.Errorf("%s declined for %s", what, siteName)
	}
	return config.ApproveSiteCommand(siteName, command)
}

// findOrphanedWorkers returns worker names that are running but not in the known set.
func findOrphanedWorkers(siteName string, known map[string]bool) []string {
	suffix := "-" + siteName
	prefix := "lerd-"
	units := services.Mgr.ListServiceUnits("lerd-*-" + siteName)
	var sites []config.Site
	if reg, err := config.LoadSites(); err == nil {
		sites = reg.Sites
	}
	// A host-proxy site's dev server (lerd-app-<site>) is the main process, not
	// an orphan; handled here so callers don't each special-case it.
	hostProxySite := false
	for _, s := range sites {
		if s.Name == siteName && s.IsHostProxy() {
			hostProxySite = true
			break
		}
	}
	var orphans []string
	for _, unit := range units {
		workerName := strings.TrimPrefix(unit, prefix)
		workerName = strings.TrimSuffix(workerName, suffix)
		if workerName == "" || known[workerName] || plugins.IsProcessUnit(unit) {
			continue
		}
		if hostProxySite && workerName == config.HostProxyWorkerName {
			continue
		}
		switch workerName {
		case "php84-fpm", "php83-fpm", "php82-fpm", "php81-fpm", "php80-fpm",
			"nginx", "dns", "dns-forwarder", "watcher", "ui", "stripe":
			continue
		}
		if lerdSystemd.UnitBelongsToOtherSiteWorktree(workerName, siteName, sites) {
			continue
		}
		if isServiceActiveOrRestarting(unit) {
			orphans = append(orphans, workerName)
		}
	}
	return orphans
}

// recordProjectWorker keeps a started worker so lerd install can restore it. A
// worktree records it in its git-excluded local override: the committed
// .lerd.yaml is the branch's, and git refuses to remove a tree it modified.
func recordProjectWorker(dir, name string, conflicts []string) {
	if parent, ok := config.ParentSiteForWorktreeDir(dir); ok {
		if err := ensureLocalOverrideExcluded(parent.Path); err == nil {
			_ = config.AddWorktreeWorker(dir, name)
		}
		return
	}
	// The workers the start replaced are kept down with it; where the choice
	// lands, team list or local file, is SetProjectWorkerWanted's call.
	if err := ensureLocalOverrideExcluded(dir); err != nil {
		return
	}
	_ = config.SetProjectWorkerWanted(dir, name, true)
	for _, c := range conflicts {
		// The choice is the site's, so one instance's start never turns off a
		// worker another instance still runs.
		if !instanceRunsWorker(dir, c) {
			_ = config.SetProjectWorkerWanted(dir, c, false)
		}
	}
}

// instanceRunsWorker reports whether an instance of the site checked out at dir
// runs the named worker, by its workers: list and its own values.
func instanceRunsWorker(dir, name string) bool {
	site, err := config.FindSiteByPath(dir)
	if err != nil || site == nil {
		return false
	}
	fw, ok := config.GetFrameworkForDir(site.Framework, site.Path)
	if !ok {
		return false
	}
	insts, _ := site.InstancesRunningWorker(name, fw.Workers[name])
	return len(insts) > 0
}

// RecordWorkerStopped keeps a worker the user stopped from coming back on the
// next lerd start. Skipped for a paused site, whose stops are not a choice.
func RecordWorkerStopped(site *config.Site, name string) {
	if site.Paused || ensureLocalOverrideExcluded(site.Path) != nil {
		return
	}
	_ = config.SetProjectWorkerWanted(site.Path, name, false)
	ResetInstanceWorkerChoices(site, name)
}

// ResetInstanceWorkerChoices drops each instance's own start or stop of the
// worker, for a start or stop the user asks of the whole site. A restore, such
// as after a PHP runtime switch, keeps them.
func ResetInstanceWorkerChoices(site *config.Site, name string) {
	if ensureLocalOverrideExcluded(site.Path) == nil {
		_ = config.ClearInstanceWorkerOverrides(site.Path, name)
	}
}

// recordWorkerStopAt records a stop run from dir, unless dir is a worktree,
// whose stop touched only its own unit and not the parent's.
func recordWorkerStopAt(site *config.Site, dir, name string) {
	if _, ok := config.ParentSiteForWorktreeDir(dir); ok {
		return
	}
	RecordWorkerStopped(site, name)
}
