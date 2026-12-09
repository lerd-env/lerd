package cli

import (
	"cmp"
	"fmt"
	"os"

	"github.com/geodro/lerd/internal/config"
	"github.com/geodro/lerd/internal/feedback"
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
