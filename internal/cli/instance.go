package cli

import (
	"fmt"
	"strings"

	"github.com/geodro/lerd/internal/certs"
	"github.com/geodro/lerd/internal/config"
	"github.com/geodro/lerd/internal/feedback"
	"github.com/geodro/lerd/internal/grouping"
	"github.com/geodro/lerd/internal/linker"
	"github.com/geodro/lerd/internal/podman"
	"github.com/geodro/lerd/internal/services"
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
	tld := config.EffectiveTLD()
	for _, d := range inst.Domains {
		if linker.IsReservedDomain(config.ProjectDomainKey(d, tld) + "." + tld) {
			return fmt.Errorf("domain %q is reserved for internal Lerd use", d)
		}
	}
	if err := site.AddInstance(name, inst); err != nil {
		return err
	}
	if err := refreshProvidedEnv(*site, false); err != nil {
		feedback.Warn("%v", err)
	}
	if err := applyInstanceChange(site); err != nil {
		return err
	}
	added, err := site.Instance(name)
	if err != nil {
		return err
	}
	if db, service := instanceServerDatabase(site, name); db != "" {
		createInstanceDatabase(service, db)
	}
	feedback.Begin()
	feedback.Done("added instance " + feedback.Val(name) + " to " + site.Name + " at " + feedback.Val(added.PrimaryDomain()))
	return nil
}

func runInstanceRemove(name string) error {
	site, err := resolveSiteForCwd()
	if err != nil {
		return err
	}
	db, service := instanceServerDatabase(site, name)
	if err := removeInstance(site, name); err != nil {
		return err
	}
	if err := applyInstanceChange(site); err != nil {
		return err
	}
	feedback.Begin()
	feedback.Done("removed instance " + feedback.Val(name) + " from " + site.Name)
	if db == "" {
		return nil
	}
	return promptDropInstanceDB(name, db, service)
}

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
// so the instance answers at once; a failure leaves lerd env to retry it.
func createInstanceDatabase(service, db string) {
	if err := ensureServiceRunning(service); err != nil {
		feedback.Warn("%s did not start, so database %q was not created: %v", service, db, err)
		return
	}
	if created, err := createDatabase(service, db); err != nil {
		feedback.Warn("database %q: %v", db, err)
	} else if created {
		feedback.Note("created database " + db)
	}
}

// instanceDBPromptPlan is worktreeDBPromptPlan for a removed instance: without
// a terminal the database is kept, and the reader is told how to drop it.
func instanceDBPromptPlan(interactive bool, instance, db, service string) (string, bool) {
	if interactive {
		return "", true
	}
	return fmt.Sprintf("no terminal to ask on, keeping instance %s's database %q in %q. Drop it with DROP DATABASE %s in 'lerd db:shell' when you no longer need it", instance, db, service, db), false
}

// promptDropInstanceDB asks whether to drop a removed instance's database, as
// lerd worktree remove asks for a worktree's, keeping it by default.
func promptDropInstanceDB(instance, db, service string) error {
	if msg, ask := instanceDBPromptPlan(promptableTTY(), instance, db, service); !ask {
		feedback.Note(msg)
		return nil
	}
	drop, err := askDropDatabase(fmt.Sprintf("Delete instance %s's database %q in service %q?", instance, db, service),
		"Skipping keeps the database, so adding the instance again reuses the same data.", db)
	if err != nil || !drop {
		return err
	}
	if _, err := DropDatabase(service, db); err != nil {
		return fmt.Errorf("dropping %q: %w", db, err)
	}
	feedback.Note("dropped database " + db)
	return nil
}

// removeInstance takes the instance out of .lerd.yaml and tears down what lerd
// keeps for it beside the vhosts, which applyInstanceChange rewrites.
func removeInstance(site *config.Site, name string) error {
	if err := site.RemoveInstance(name); err != nil {
		return err
	}
	remaining, _ := site.Instances()
	keep := make([]string, len(remaining))
	for i, inst := range remaining {
		keep[i] = config.ProvidedEnvKey(site.Name, inst.Name)
	}
	dropInstanceEnv(site.Name, keep)
	stopInstanceWorkers(site.Name, name)
	return nil
}

// stopInstanceWorkers stops and removes every worker unit the instance ran,
// found by its files, so a worker the definition has since dropped goes too.
func stopInstanceWorkers(siteName, instance string) {
	removed := false
	for _, unit := range services.Mgr.ListServiceUnits(config.InstanceWorkerUnit("*", siteName, instance)) {
		worker, _, ok := config.SplitInstanceWorkerUnit(strings.TrimPrefix(unit, "lerd-"), siteName, []string{instance})
		if !ok {
			continue
		}
		if step, err := removeWorkerUnit(unit, worker); err == nil {
			step.OK("")
			removed = true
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
