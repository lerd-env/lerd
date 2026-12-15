package cli

import (
	"fmt"
	"maps"

	"github.com/geodro/lerd/internal/config"
)

// ProjectEdit changes the apps a project's committed root .lerd.yaml lists.
type ProjectEdit func(dir, project string, apps config.ProjectApps) error

// EditProject applies edit to the apps the root .lerd.yaml of site's project
// lists and writes it, after refusing what lerd link at the root would, so
// nothing is written that the link then refuses. It returns the root.
func EditProject(site *config.Site, edit ProjectEdit) (string, error) {
	dir, root := config.FindProjectRoot(site.Path, site.Project)
	if root == nil {
		return "", fmt.Errorf("site %s is not an app of a project", site.Name)
	}
	apps, err := config.CommittedProjectApps(dir)
	if err != nil {
		return "", err
	}
	if apps == nil {
		apps = config.ProjectApps{}
	}
	if err := edit(dir, root.Project, apps); err != nil {
		return "", err
	}
	next, err := config.ProjectRootWithApps(dir, apps)
	if err != nil {
		return "", err
	}
	if err := next.Validate(dir); err != nil {
		return "", err
	}
	cfg, err := config.LoadGlobal()
	if err != nil {
		return "", err
	}
	if err := checkProject(dir, next, cfg.DNS.TLD); err != nil {
		return "", err
	}
	return dir, config.SaveProjectApps(dir, apps)
}

// AddProjectApp lists a new app at path, relative to the root.
func AddProjectApp(name, path string) ProjectEdit {
	return func(_, project string, apps config.ProjectApps) error {
		if _, ok := apps[name]; ok {
			return fmt.Errorf("project %q already has an app %s", project, name)
		}
		apps[name] = config.ProjectApp{Path: path}
		return nil
	}
}

// RemoveProjectApp takes an app out of the project. The entry is refused, as
// the project needs one, and so is an app .lerd.local.yaml sets values for.
func RemoveProjectApp(name string) ProjectEdit {
	return func(dir, project string, apps config.ProjectApps) error {
		if err := committedApp(dir, project, apps, name); err != nil {
			return err
		}
		if apps[name].Entry {
			return fmt.Errorf("app %s is the entry of project %q; make another app the entry first", name, project)
		}
		delete(apps, name)
		return nil
	}
}

// SetProjectEntry makes name the app that answers the project's domain.
func SetProjectEntry(name string) ProjectEdit {
	return func(dir, project string, apps config.ProjectApps) error {
		if _, ok := apps[name]; !ok {
			return fmt.Errorf("project %q has no app %s", project, name)
		}
		for app, cfg := range apps {
			cfg.Entry = app == name
			apps[app] = cfg
		}
		return nil
	}
}

// SetProjectAppValues replaces the env_overrides the root declares for app.
func SetProjectAppValues(name string, values map[string]string) ProjectEdit {
	return func(dir, project string, apps config.ProjectApps) error {
		if err := committedApp(dir, project, apps, name); err != nil {
			return err
		}
		app := apps[name]
		app.EnvOverrides = nil
		if len(values) > 0 {
			app.EnvOverrides = maps.Clone(values)
		}
		apps[name] = app
		return nil
	}
}

// committedApp refuses an app the committed file does not list, or one that
// .lerd.local.yaml changes too, as an instance declared there is refused.
func committedApp(dir, project string, apps config.ProjectApps, name string) error {
	if _, ok := apps[name]; !ok {
		return fmt.Errorf("project %q has no app %s", project, name)
	}
	if config.LocalProjectApp(dir, name) {
		return fmt.Errorf("app %s is set in %s too; change it there", name, config.LocalOverrideFile)
	}
	return nil
}
