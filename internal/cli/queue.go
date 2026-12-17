package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/geodro/lerd/internal/config"
	"github.com/geodro/lerd/internal/podman"
	"github.com/geodro/lerd/internal/siteops"
)

func queueSiteName(cwd string) (string, error) {
	reg, err := config.LoadSites()
	if err != nil {
		return "", err
	}
	for _, s := range reg.Sites {
		if config.SamePath(s.Path, cwd) {
			return s.Name, nil
		}
	}
	// Fall back to directory name.
	name, _ := siteops.SiteNameAndDomain(filepath.Base(cwd), "test")
	return name, nil
}

// QueueRestartForSite gracefully restarts the queue worker by running the
// framework's RestartCommand in the FPM container. No-op when the site has no
// queue unit or the framework declares no restart command (e.g. CodeIgniter).
func QueueRestartForSite(siteName, sitePath, phpVersion string) error {
	unitFile := filepath.Join(config.SystemdUserDir(), "lerd-queue-"+siteName+".service")
	if _, err := os.Stat(unitFile); os.IsNotExist(err) {
		return nil
	}
	fw, ok := config.GetFrameworkForDir(siteFrameworkName(siteName), sitePath)
	if !ok {
		return nil
	}
	worker, ok := fw.Workers["queue"]
	if !ok || worker.RestartCommand == "" {
		return nil
	}
	// Heal legacy units: a graceful restart exits cleanly (code 0), which
	// Restart=on-failure would not respawn. Upgrade them to Restart=always.
	if data, err := os.ReadFile(unitFile); err == nil {
		if healed := strings.ReplaceAll(string(data), "Restart=on-failure", "Restart=always"); healed != string(data) {
			if err := os.WriteFile(unitFile, []byte(healed), 0644); err == nil {
				_ = podman.DaemonReloadFn()
			}
		}
	}
	if phpVersion == "" {
		cfg, _ := config.LoadGlobal()
		phpVersion = cfg.PHP.DefaultVersion
	}
	container := resolveWorkerFPMUnit(siteName, phpVersion)
	if container == "" {
		container = "lerd-php" + strings.ReplaceAll(phpVersion, ".", "") + "-fpm"
	}
	if running, _ := podman.ContainerRunning(container); !running {
		return nil
	}
	// The restart command leaves its note where the new .env points, such as
	// another cache, while the running worker still reads the old place. So
	// the worker itself is asked, and the command is for one that can't be.
	if asked, err := podman.Run("exec", container, "sh", "-c", gracefulStopSnippet("lerd-queue-"+siteName)); err != nil || asked == "" {
		args := append([]string{"exec", "-w", sitePath, "--env", "LERD_SITE=" + siteName, container}, strings.Fields(worker.RestartCommand)...)
		if _, err := podman.Run(args...); err != nil {
			return fmt.Errorf("queue restart for %s: %w", siteName, err)
		}
	}
	fmt.Printf("Queue worker signaled to restart for %s\n", siteName)
	return nil
}
