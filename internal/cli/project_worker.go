package cli

import (
	"errors"
	"fmt"
	"regexp"
	"strings"

	"github.com/geodro/lerd/internal/config"
	gitpkg "github.com/geodro/lerd/internal/git"
)

// projectWorkerName keeps a name usable in a systemd unit and a dashboard
// action path. plugin- is refused because those units belong to plugins.
var projectWorkerName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]*$`)

// AddProjectWorker adds a worker the project defines itself to .lerd.yaml.
// Unlike lerd worker add it never replaces one, so an Add form cannot
// silently override the framework's queue or an earlier custom worker.
func AddProjectWorker(siteName, sitePath, name, label, command string) error {
	command = strings.TrimSpace(command)
	if !projectWorkerName.MatchString(name) || strings.HasPrefix(name, "plugin-") {
		return fmt.Errorf("worker name %q: use letters, digits, - and _, not starting with plugin-", name)
	}
	if command == "" {
		return errors.New("command is required")
	}
	if fw, ok := config.GetFrameworkForDir(siteFrameworkName(siteName), sitePath); ok {
		if _, taken := fw.Workers[name]; taken {
			return fmt.Errorf("site %s already has a worker named %q", siteName, name)
		}
	}
	if _, taken := projectCustomWorker(sitePath, name); taken {
		return fmt.Errorf("site %s already has a worker named %q", siteName, name)
	}
	return config.SetProjectCustomWorker(sitePath, name, config.FrameworkWorker{
		Label:   strings.TrimSpace(label),
		Command: command,
	})
}

// UpdateProjectWorker changes the label and command of a worker the project
// added, keeping its other keys, and restarts it when it runs so the new
// command takes effect.
func UpdateProjectWorker(siteName, sitePath, phpVersion, name, label, command string) error {
	command = strings.TrimSpace(command)
	if command == "" {
		return errors.New("command is required")
	}
	w, ok := projectCustomWorker(sitePath, name)
	if !ok {
		return &config.WorkerNotFoundError{Name: name}
	}
	w.Label = strings.TrimSpace(label)
	w.Command = command
	if err := config.SetProjectCustomWorker(sitePath, name, w); err != nil {
		return err
	}
	if !workerRunningForSite(siteName, name) {
		return nil
	}
	if err := StopFrameworkWorker(siteName, name); err != nil {
		return fmt.Errorf("stop %s: %w", name, err)
	}
	if err := StartFrameworkWorker(siteName, sitePath, phpVersion, name); err != nil {
		return fmt.Errorf("restart %s: %w", name, err)
	}
	return nil
}

// RemoveProjectWorker stops a worker the project added, on the site and on
// every worktree, then drops it from .lerd.yaml.
func RemoveProjectWorker(site *config.Site, name string) error {
	if _, ok := projectCustomWorker(site.Path, name); !ok {
		return &config.WorkerNotFoundError{Name: name}
	}
	stopWorkerEverywhere(site, name)
	return config.RemoveProjectCustomWorker(site.Path, name)
}

// stopWorkerEverywhere stops the worker on the site and on each worktree, so
// per-worktree units don't keep running a definition about to be deleted.
func stopWorkerEverywhere(site *config.Site, name string) {
	paths := []string{site.Path}
	if worktrees, err := gitpkg.DetectWorktrees(site.Path, site.PrimaryDomain()); err == nil {
		for _, wt := range worktrees {
			paths = append(paths, wt.Path)
		}
	}
	for _, p := range paths {
		if isServiceActiveOrRestarting(WorkerUnitName(site.Name, p, name)) {
			_ = WorkerStopForSite(site.Name, p, name)
		}
	}
}

func projectCustomWorker(sitePath, name string) (config.FrameworkWorker, bool) {
	proj, err := config.LoadProjectConfig(sitePath)
	if err != nil || proj == nil {
		return config.FrameworkWorker{}, false
	}
	w, ok := proj.CustomWorkers[name]
	return w, ok
}
