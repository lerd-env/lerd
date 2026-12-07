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
	feedback.Begin()
	feedback.Done("added instance " + feedback.Val(name) + " to " + site.Name + " at " + feedback.Val(added.PrimaryDomain()))
	return nil
}

func runInstanceRemove(name string) error {
	site, err := resolveSiteForCwd()
	if err != nil {
		return err
	}
	if err := removeInstance(site, name); err != nil {
		return err
	}
	if err := applyInstanceChange(site); err != nil {
		return err
	}
	feedback.Begin()
	feedback.Done("removed instance " + feedback.Val(name) + " from " + site.Name)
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
