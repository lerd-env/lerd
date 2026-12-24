package cli

import (
	"cmp"
	"fmt"
	"os"

	"github.com/geodro/lerd/internal/config"
	"github.com/geodro/lerd/internal/feedback"
	"github.com/geodro/lerd/internal/serviceops"
	"github.com/spf13/cobra"
)

func newServiceUseCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "use <name>",
		Short: "Point this project at an external server you added, in place of the service filling its role",
		Args:  cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			cwd, err := os.Getwd()
			if err != nil {
				return err
			}
			if err := useService(cwd, args[0]); err != nil {
				return err
			}
			feedback.Done("This project now uses " + args[0])
			return nil
		},
	}
}

// useService records the server in .lerd.yaml in place of whatever filled its
// role, a database the way db:use does, then has lerd env wire it.
func useService(cwd, name string) error {
	svc, err := config.LoadCustomService(name)
	if err != nil || svc.External == nil {
		return fmt.Errorf("%s is not an external server you added; add one with lerd service external %s --engine <engine>", name, name)
	}
	if err := refuseOutOfReach(cwd, svc); err != nil {
		return err
	}
	if config.IsDBServiceName(name) {
		err = config.ReplaceProjectDBService(cwd, name)
	} else {
		err = config.ReplaceProjectRoleService(cwd, name, cmp.Or(config.EnvRoleOf(svc), config.FamilyOf(svc)))
	}
	if err != nil {
		return err
	}
	return NewEnvCmd().RunE(nil, nil)
}

// Seams for tests.
var (
	externalOutOfReachFn   = serviceops.ExternalOutOfReach
	externalLoginRefusedFn = serviceops.ExternalLoginRefused
)

// refuseOutOfReach stops a project being pointed at a server its PHP cannot
// connect or log in to, which would only show as an error page. PHP on the host can.
func refuseOutOfReach(dir string, svc *config.CustomService) error {
	site, ok := siteForCheckout(dir)
	if !ok || svc.External == nil || usesLoopbackServices(site) {
		return nil
	}
	if err := externalOutOfReachFn(svc); err != nil {
		return err
	}
	version, err := phpVersionForDir(dir)
	if err != nil {
		return nil // no PHP to log in from
	}
	return externalLoginRefusedFn(svc, fpmContainerForDir(dir, version), externalSiteDB(site, svc.Name, dir, projectDBName(dir)))
}
