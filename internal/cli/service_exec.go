package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"

	"github.com/geodro/lerd/internal/config"
	"github.com/geodro/lerd/internal/execguard"
	"github.com/geodro/lerd/internal/podman"
	"github.com/geodro/lerd/internal/serviceops"
	"github.com/spf13/cobra"
)

// Seams so the refusals are tested without a podman.
var (
	serviceExecInstalled = serviceops.ServiceInstalled
	serviceExecRunning   = podman.ContainerRunning
)

func newServiceExecCmd() *cobra.Command {
	var user string
	cmd := &cobra.Command{
		Use:          "exec <service> [--user <user>] -- <command...>",
		Short:        "Run a command in a service's container",
		Example:      "  lerd service exec mysql -- mysql -uroot -plerd -e 'SHOW DATABASES'\n  lerd service exec redis --user redis -- redis-cli INFO",
		SilenceUsage: true,
		RunE: func(c *cobra.Command, args []string) error {
			name, command, err := splitServiceExecArgs(args, c.ArgsLenAtDash())
			if err != nil {
				return err
			}
			code, err := runServiceExec(name, user, command)
			if err != nil {
				return err
			}
			if code != 0 {
				os.Exit(code)
			}
			return nil
		},
	}
	cmd.Flags().StringVarP(&user, "user", "u", "", "user to run the command as inside the container")
	return cmd
}

// splitServiceExecArgs takes the service name and the command after it; dash is
// cobra's ArgsLenAtDash, -1 when no `--` was given.
func splitServiceExecArgs(args []string, dash int) (string, []string, error) {
	if dash == 0 || len(args) == 0 {
		return "", nil, errors.New("name the service before --, as in: lerd service exec <service> -- <command...>")
	}
	if len(args) < 2 {
		return "", nil, fmt.Errorf("no command given, as in: lerd service exec %s -- <command...>", args[0])
	}
	return args[0], args[1:], nil
}

func serviceExecArgs(name, user string, tty bool, command []string) []string {
	args := []string{"exec", "-i"}
	if tty {
		args = append(args, "-t")
	}
	if user != "" {
		args = append(args, "--user", user)
	}
	args = append(args, "lerd-"+name)
	return append(args, command...)
}

// checkServiceExecTarget refuses a service whose container is not there to run in.
func checkServiceExecTarget(name string) error {
	if !serviceExecInstalled(name) {
		return fmt.Errorf("unknown service %q, `lerd service list` shows the installed ones", name)
	}
	if svc, err := config.LoadCustomService(name); err == nil && svc.External != nil {
		return fmt.Errorf("%s is an external server, lerd runs no container for it", name)
	}
	// Auto-stop parks the VM only once no container runs, so the service is down too.
	asleep := podman.MachineAsleep != nil && podman.MachineAsleep()
	if !asleep {
		if err := podman.EnsureMachineResponsive(); err != nil {
			return err
		}
	}
	if running, _ := serviceExecRunning("lerd-" + name); asleep || !running {
		return fmt.Errorf("lerd-%s is not running, start it with `lerd service start %s`", name, name)
	}
	return nil
}

// runServiceExec returns the command's exit code apart from a setup error.
func runServiceExec(name, user string, command []string) (int, error) {
	if err := checkServiceExecTarget(name); err != nil {
		return 0, err
	}
	cmd := podman.Cmd(serviceExecArgs(name, user, containerTTY(), command)...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	// execguard kills the command in the container when lerd is cancelled; in an
	// image with no shell its kill finds nothing and only the podman client ends.
	if err := execguard.Run(context.Background(), cmd, "lerd-"+name); err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			return exit.ExitCode(), nil
		}
		return 0, err
	}
	return 0, nil
}
