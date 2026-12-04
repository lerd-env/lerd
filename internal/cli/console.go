package cli

import (
	"context"
	"os"
	"os/exec"

	"github.com/geodro/lerd/internal/config"
	"github.com/geodro/lerd/internal/envpass"
	"github.com/geodro/lerd/internal/execguard"
	phpDet "github.com/geodro/lerd/internal/php"
	"github.com/geodro/lerd/internal/podman"
	"github.com/spf13/cobra"
)

// NewConsoleCmd returns the console command — runs framework console in the project's container.
func NewConsoleCmd() *cobra.Command {
	return &cobra.Command{
		Use:                "console [args...]",
		Aliases:            []string{"artisan", "a"},
		Short:              "Run framework console command in the project's container",
		Example:            "  lerd console cache:clear\n  lerd console make:controller User",
		DisableFlagParsing: true,
		SilenceUsage:       true,
		RunE:               runConsole,
	}
}

// consoleCmdArgs builds the podman exec that runs a framework console command
// in the project's container, carrying the terminal's colour capability so
// styled console output keeps the fidelity it has on the host.
func consoleCmdArgs(cwd, container, consoleCmd string, tty bool, args []string) []string {
	execFlags := []string{"exec", "-i"}
	if tty {
		execFlags = append(execFlags, "-t")
	}
	cmdArgs := append(execFlags, terminalColorEnvArgs()...)
	cmdArgs = append(cmdArgs, envpass.Args(cwd, os.Environ())...)
	cmdArgs = append(cmdArgs, debugSiteEnvArgs(cwd)...)
	if path := phpDet.WithContainerNode(cwd, podman.ContainerPath); path != podman.ContainerPath {
		cmdArgs = append(cmdArgs, "--env", "PATH="+path)
	}
	cmdArgs = append(cmdArgs, "-w", cwd, container, "php", consoleCmd)
	return append(cmdArgs, args...)
}

func runConsole(_ *cobra.Command, args []string) error {
	cwd, err := os.Getwd()
	if err != nil {
		return err
	}

	// Get console command for current framework
	consoleCmd, err := config.GetConsoleCommand(cwd)
	if err != nil {
		return err
	}

	// Before any branch: the host and native paths reach the same services.
	ensureServicesForCwd(cwd)

	// `lerd artisan native:run` has to reach the same host binary `lerd php
	// artisan native:run` does, so the console name is put back in front of the
	// arguments and the declaration is matched on the command as typed.
	if code, took, err := runDeclaredHostCommand(cwd, append([]string{consoleCmd}, args...), nil); took {
		if err != nil {
			return err
		}
		if code != 0 {
			os.Exit(code)
		}
		return nil
	}

	version, err := phpVersionForDir(cwd)
	if err != nil {
		return err
	}

	// A native site has no FPM container to run the console in, and ensuring one
	// below would start the very container the runtime switch just stopped.
	if nv, ok := nativeRuntimeVersion(cwd); ok {
		code, runErr := runNativePHP(cwd, nv, append([]string{consoleCmd}, args...), nil)
		if runErr != nil {
			return runErr
		}
		if code != 0 {
			os.Exit(code)
		}
		return nil
	}

	container := fpmContainerForDir(cwd, version)

	version, container, err = ensureFPMRunning(cwd, version, container)
	if err != nil {
		return err
	}

	podman.EnsurePathMounted(cwd, version)
	ensureContainerBindings(cwd)
	warnImageNode(cwd)

	cmd := podman.Cmd(consoleCmdArgs(cwd, container, consoleCmd, containerTTY(), args)...)
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err := execguard.Run(context.Background(), cmd, container); err != nil {
		if exit, ok := err.(*exec.ExitError); ok {
			os.Exit(exit.ExitCode())
		}
		return err
	}
	return nil
}
