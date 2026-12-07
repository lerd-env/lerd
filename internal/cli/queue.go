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
// framework's RestartCommand in the FPM container, once per instance's queue on
// an app with instances. No-op for a queue without a unit or a restart command.
func QueueRestartForSite(siteName, sitePath, phpVersion string) error {
	fw, ok := config.GetFrameworkForDir(siteFrameworkName(siteName), sitePath)
	if !ok {
		return nil
	}
	worker, ok := fw.Workers["queue"]
	if !ok || worker.RestartCommand == "" {
		return nil
	}
	var running []string
	for _, inst := range workerInstances(siteName, sitePath, "queue", worker) {
		unit := config.WorkerUnit("queue", siteName, "")
		if inst != "" {
			unit = config.InstanceWorkerUnit("queue", siteName, inst)
		}
		unitFile := filepath.Join(config.SystemdUserDir(), unit+".service")
		data, err := os.ReadFile(unitFile)
		if err != nil {
			continue
		}
		// Heal legacy units: a graceful restart exits cleanly (code 0), which
		// Restart=on-failure would not respawn. Upgrade them to Restart=always.
		if healed := strings.ReplaceAll(string(data), "Restart=on-failure", "Restart=always"); healed != string(data) {
			if err := os.WriteFile(unitFile, []byte(healed), 0644); err == nil {
				_ = podman.DaemonReloadFn()
			}
		}
		running = append(running, inst)
	}
	if len(running) == 0 {
		return nil
	}
	if phpVersion == "" {
		cfg, _ := config.LoadGlobal()
		phpVersion = cfg.PHP.DefaultVersion
	}
	container := resolveWorkerFPMUnit(siteName, phpVersion)
	if container == "" {
		container = "lerd-php" + strings.ReplaceAll(phpVersion, ".", "") + "-fpm"
	}
	if up, _ := podman.ContainerRunning(container); !up {
		return nil
	}
	for _, inst := range running {
		args := []string{"exec", "-w", sitePath, "--env", "LERD_SITE=" + siteName}
		label := siteName
		if inst != "" {
			args = append(args, "--env", "LERD_INSTANCE="+inst)
			label += " (" + inst + ")"
		}
		args = append(append(args, container), strings.Fields(worker.RestartCommand)...)
		if _, err := podman.Run(args...); err != nil {
			return fmt.Errorf("queue restart for %s: %w", label, err)
		}
		fmt.Printf("Queue worker signaled to restart for %s\n", label)
	}
	return nil
}
