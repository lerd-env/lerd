package cli

import (
	"fmt"
	"strings"

	"github.com/geodro/lerd/internal/config"
	"github.com/geodro/lerd/internal/feedback"
	"github.com/geodro/lerd/internal/grouping"
	"github.com/geodro/lerd/internal/linker"
	"github.com/spf13/cobra"
)

// NewInstanceCmd returns the instance command with add and list subcommands.
func NewInstanceCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "instance",
		Short: "Manage the instances the current site runs as",
	}
	cmd.AddCommand(newInstanceAddCmd())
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
	// The primary domain is unchanged, so this rewrites the vhosts, reissues a
	// secured site's certificate with the new domains, and reloads nginx.
	warnings, err := grouping.ApplyDomainChange(site, site.PrimaryDomain())
	if err != nil {
		return err
	}
	for _, w := range warnings {
		feedback.Warn("%v", w)
	}
	added, err := site.Instance(name)
	if err != nil {
		return err
	}
	feedback.Begin()
	feedback.Done("added instance " + feedback.Val(name) + " to " + site.Name + " at " + feedback.Val(added.PrimaryDomain()))
	return nil
}
