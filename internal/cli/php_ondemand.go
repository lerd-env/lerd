package cli

import (
	"errors"
	"fmt"

	"github.com/geodro/lerd/internal/config"
	"github.com/geodro/lerd/internal/feedback"
	"github.com/geodro/lerd/internal/phpini"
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
			"not using gives its memory back. Switching restarts every PHP-FPM container,\n" +
			"and the workers running in them. Without an argument it prints the setting.",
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

// SetFPMOnDemand saves the pool setting and restarts every FPM container onto
// it. A value that is already set restarts nothing. Shared by the CLI and the
// dashboard so both apply it the same way.
func SetFPMOnDemand(on bool) error {
	cfg, err := config.LoadGlobal()
	if err != nil {
		return err
	}
	if on && cfg.PHPRuntimeMode() == config.PHPRuntimeNative {
		return errors.New("the native runtime's PHP-FPM pools are already ondemand")
	}
	if cfg.PHP.FPMOnDemand == on {
		return nil
	}
	if err := config.UpdateGlobal(func(c *config.GlobalConfig) { c.PHP.FPMOnDemand = on }); err != nil {
		return fmt.Errorf("saving config: %w", err)
	}
	// A custom-FPM site carries the mount in its own quadlet, which the shared
	// restart below does not rewrite.
	if reg, err := config.LoadSites(); err == nil {
		for _, s := range reg.Sites {
			if s.Paused || s.Ignored || !s.IsCustomFPM() {
				continue
			}
			if err := podman.WriteCustomFPMQuadlet(s.Name, s.PHPVersion); err != nil {
				return fmt.Errorf("updating the quadlet for %s: %w", s.Name, err)
			}
		}
	}
	if err := phpini.Restart(phpini.SharedScope); err != nil {
		return fmt.Errorf("restarting PHP-FPM containers: %w", err)
	}
	return nil
}
