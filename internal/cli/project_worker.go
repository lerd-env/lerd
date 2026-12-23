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
	if config.IsBuiltinWorker(name) {
		return fmt.Errorf("%q is the unit lerd runs its own %s worker as, pick another name", name, name)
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
	w, err := ownedProjectWorker(sitePath, name)
	if err != nil {
		return err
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
	// persist false brings back only the copies the site wants, main or
	// instances, without recording a new choice; the definition is the
	// project's own, so a site without a framework restarts it too.
	if err := WorkerStartForSite(siteName, sitePath, phpVersion, name, w, false); err != nil {
		return fmt.Errorf("restart %s: %w", name, err)
	}
	return nil
}

// RemoveProjectWorker stops a worker the project added, on the site and on
// every worktree, then drops it from .lerd.yaml.
func RemoveProjectWorker(site *config.Site, name string) error {
	if _, err := ownedProjectWorker(site.Path, name); err != nil {
		return err
	}
	StopWorkerEverywhereFn(site, name)
	return config.RemoveProjectCustomWorker(site.Path, name)
}

// StopWorkerEverywhereFn is swapped by tests so a remove touches no real units.
var StopWorkerEverywhereFn = stopWorkerEverywhere

// stopWorkerEverywhere stops the worker on the site, its instances and each
// worktree, whatever the main unit's state: a timer between runs or an
// instance copy still runs while it is inactive.
func stopWorkerEverywhere(site *config.Site, name string) {
	_ = WorkerStopForSite(site.Name, "", name)
	if worktrees, err := gitpkg.DetectWorktrees(site.Path, site.PrimaryDomain()); err == nil {
		for _, wt := range worktrees {
			_ = WorkerStopForSite(site.Name, wt.Path, name)
		}
	}
}

// ownedProjectWorker returns a worker .lerd.yaml defines, refusing one the
// local file owns, since a save to .lerd.yaml would put that one back.
func ownedProjectWorker(sitePath, name string) (config.FrameworkWorker, error) {
	if config.LocalOwnsCustomWorker(sitePath, name) {
		return config.FrameworkWorker{}, fmt.Errorf("worker %q is defined in .lerd.local.yaml, change it there", name)
	}
	w, ok := projectCustomWorker(sitePath, name)
	if !ok {
		return config.FrameworkWorker{}, &config.WorkerNotFoundError{Name: name}
	}
	// As mergeProjectWorkers marks it, so a host: true command still asks first.
	w.ProjectOrigin = true
	return w, nil
}

func projectCustomWorker(sitePath, name string) (config.FrameworkWorker, bool) {
	proj, err := config.LoadProjectConfig(sitePath)
	if err != nil || proj == nil {
		return config.FrameworkWorker{}, false
	}
	w, ok := proj.CustomWorkers[name]
	return w, ok
}
