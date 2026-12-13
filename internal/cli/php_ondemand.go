package cli

import (
	"errors"
	"fmt"

	"github.com/geodro/lerd/internal/config"
	"github.com/geodro/lerd/internal/feedback"
	phpDet "github.com/geodro/lerd/internal/php"
	"github.com/geodro/lerd/internal/podman"
	"github.com/spf13/cobra"
)

// NewPhpOnDemandCmd returns php:ondemand, which switches every FPM container's
// pool between the image's pm = dynamic and pm = ondemand.
func NewPhpOnDemandCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "php:ondemand [on|off]",
		Short: "Let idle PHP-FPM pools drop their children (pm = ondemand)",
		Long: "With ondemand on, a PHP-FPM container forks a child per request and lets it\n" +
			"exit once the idle-suspend timeout passes without one, so a version you are\n" +
			"not using gives its memory back. Switching restarts the running PHP-FPM\n" +
			"containers and brings their workers back. Without an argument it prints the setting.",
		Args:      cobra.MaximumNArgs(1),
		ValidArgs: []string{"on", "off"},
		RunE: func(_ *cobra.Command, args []string) error {
			if len(args) == 0 {
				cfg, err := config.LoadGlobal()
				if err != nil {
					return err
				}
				fmt.Println("PHP-FPM ondemand pools: " + onOff(cfg.PHP.FPMOnDemand))
				fmt.Println("Idle children exit after the idle-suspend timeout: " + compactDuration(cfg.IdleSuspendTimeout()))
				return nil
			}
			var on bool
			switch args[0] {
			case "on":
				on = true
			case "off":
			default:
				return fmt.Errorf("unknown value %q, use on or off", args[0])
			}
			feedback.Begin()
			feedback.Line("restarting PHP-FPM containers")
			if err := SetFPMOnDemand(on); err != nil {
				return err
			}
			feedback.Done("PHP-FPM ondemand pools " + onOff(on))
			return nil
		},
	}
	return cmd
}

// SetFPMOnDemand saves the pool setting and restarts the running FPM
// containers onto it. The current value re-applies, so a retry finishes a
// failed switch. Shared by the CLI and the dashboard.
func SetFPMOnDemand(on bool) error {
	cfg, err := config.LoadGlobal()
	if err != nil {
		return err
	}
	if on && cfg.PHPRuntimeMode() == config.PHPRuntimeNative {
		return errors.New("the native runtime's PHP-FPM pools are already ondemand")
	}
	if err := config.UpdateGlobal(func(c *config.GlobalConfig) { c.PHP.FPMOnDemand = on }); err != nil {
		return fmt.Errorf("saving config: %w", err)
	}
	return applyFPMPoolMode()
}

// Seams so a test drives the switch without podman or systemd.
var (
	ondemandVersions       = func() []string { v, _ := phpDet.ListInstalled(); return v }
	ondemandRunning        = podman.ContainerRunningQuiet
	ondemandWriteQuadlet   = podman.WriteFPMQuadlet
	ondemandWriteCustom    = podman.WriteCustomFPMQuadlet
	ondemandRestart        = podman.RestartUnit
	ondemandWorkers        = runningInContainerWorkers
	ondemandRestoreWorkers = restartInContainerWorkers
)

// applyFPMPoolMode rewrites every FPM quadlet, shared and custom, and restarts
// the ones running; a stopped version takes the pool when it next starts.
// FrankenPHP sites mount no FPM pool, so they are left running.
func applyFPMPoolMode() error {
	phpRestartMu.Lock()
	defer phpRestartMu.Unlock()
	// BindsTo stops the in-container workers with their FPM container and
	// nothing starts them again, so the ones up now come back even on failure.
	running := ondemandWorkers()
	defer ondemandRestoreWorkers(running)

	var units []string
	for _, v := range ondemandVersions() {
		if err := ondemandWriteQuadlet(v); err != nil {
			return fmt.Errorf("updating the PHP %s quadlet: %w", v, err)
		}
		units = append(units, podman.SharedFPMContainerName(v))
	}
	if reg, err := config.LoadSites(); err == nil {
		for _, s := range reg.Sites {
			if s.Paused || s.Ignored || !s.IsCustomFPM() {
				continue
			}
			if err := ondemandWriteCustom(s.Name, s.PHPVersion); err != nil {
				return fmt.Errorf("updating the quadlet for %s: %w", s.Name, err)
			}
			units = append(units, podman.CustomFPMContainerName(s.Name))
		}
	}
	for _, u := range units {
		if !ondemandRunning(u) {
			continue
		}
		if err := ondemandRestart(u); err != nil {
			return fmt.Errorf("restarting %s: %w", u, err)
		}
	}
	return nil
}
