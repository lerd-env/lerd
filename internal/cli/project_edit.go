package cli

import (
	"fmt"
	"maps"
	"os"
	"path/filepath"

	"github.com/geodro/lerd/internal/config"
	"github.com/geodro/lerd/internal/feedback"
	gitpkg "github.com/geodro/lerd/internal/git"
	"github.com/spf13/cobra"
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
	return dir, editProjectAt(dir, root.Project, edit)
}

// AddAppToProject adds the app name at path, relative to the root, to site's
// project: lerd project add. A site in no project starts one, as its entry.
func AddAppToProject(site *config.Site, name, path string) (string, error) {
	if site.Project != "" {
		return EditProject(site, AddProjectApp(name, path))
	}
	dir := projectRootDirFor(site.Path)
	if root, err := projectRootAt(dir); err != nil {
		return "", err
	} else if root != nil {
		return dir, editProjectAt(dir, root.Project, AddProjectApp(name, path))
	}
	return dir, startProject(dir, site, name, path)
}

// projectRootDirFor is where a project started from the site at path has its
// root: the top of the site's git repository, else the site's own directory.
func projectRootDirFor(path string) string {
	if top, ok := gitpkg.EnclosingRepo(path); ok {
		return config.CanonicalPath(top)
	}
	return config.CanonicalPath(path)
}

// startProject writes a root .lerd.yaml at dir for a project named after site,
// which is its entry on the domain it has, and the app name at path.
func startProject(dir string, site *config.Site, name, path string) error {
	rel, err := filepath.Rel(dir, config.CanonicalPath(site.Path))
	if err != nil {
		return err
	}
	project, entry := gitpkg.SanitizeBranch(site.Name), gitpkg.SanitizeBranch(filepath.Base(site.Path))
	if entry == name {
		return fmt.Errorf("app %s is the name the entry, site %s, takes in the project; pick another", name, site.Name)
	}
	cfg, err := config.LoadGlobal()
	if err != nil {
		return err
	}
	root := &config.ProjectRoot{Project: project, Apps: config.ProjectApps{
		entry: {Path: rel, Entry: true},
		name:  {Path: path},
	}}
	if key := config.ProjectDomainKey(site.PrimaryDomain(), cfg.DNS.TLD); key != project {
		root.Domain = key
	}
	if err := root.Validate(dir); err != nil {
		return err
	}
	if err := checkProject(dir, root, cfg.DNS.TLD); err != nil {
		return err
	}
	return config.SaveProjectRoot(dir, root)
}

// editProjectAt is EditProject for the project declared at dir.
func editProjectAt(dir, project string, edit ProjectEdit) error {
	apps, err := config.CommittedProjectApps(dir)
	if err != nil {
		return err
	}
	if apps == nil {
		apps = config.ProjectApps{}
	}
	if err := edit(dir, project, apps); err != nil {
		return err
	}
	next, err := config.ProjectRootWithApps(dir, apps)
	if err != nil {
		return err
	}
	if err := next.Validate(dir); err != nil {
		return err
	}
	cfg, err := config.LoadGlobal()
	if err != nil {
		return err
	}
	if err := checkProject(dir, next, cfg.DNS.TLD); err != nil {
		return err
	}
	return config.SaveProjectApps(dir, apps)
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

// NewProjectCmd returns the project command, which changes the apps of the
// current site's project as an edit to its root .lerd.yaml would.
func NewProjectCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "project",
		Short: "Manage the apps of the current site's project",
	}
	cmd.AddCommand(&cobra.Command{
		Use:   "add <app> <path>",
		Short: "Add an app at a path from the project's root, starting a project with the current site as its entry",
		Args:  cobra.ExactArgs(2),
		RunE: func(_ *cobra.Command, args []string) error {
			name, path := args[0], args[1]
			return runProjectEdit(AddProjectApp(name, path), func(site *config.Site) (string, error) { return AddAppToProject(site, name, path) })
		},
	})
	cmd.AddCommand(&cobra.Command{
		Use:   "remove <app>",
		Short: "Take an app out of the current site's project, back to a domain of its own",
		Args:  cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			edit := RemoveProjectApp(args[0])
			return runProjectEdit(edit, func(site *config.Site) (string, error) { return EditProject(site, edit) })
		},
	})
	return cmd
}

// runProjectEdit applies edit to the project whose root is the current
// directory, else onSite to the current site, then links the project there.
func runProjectEdit(edit ProjectEdit, onSite func(*config.Site) (string, error)) error {
	cwd, err := os.Getwd()
	if err != nil {
		return err
	}
	dir := cwd
	if root, err := projectRootAt(cwd); err != nil {
		return err
	} else if root != nil {
		if err := editProjectAt(cwd, root.Project, edit); err != nil {
			return err
		}
	} else {
		site, err := resolveSiteForCwd()
		if err != nil {
			return err
		}
		if dir, err = onSite(site); err != nil {
			return err
		}
	}
	root, err := projectRootAt(dir)
	if err != nil {
		return err
	}
	feedback.Begin()
	return runProjectLink(dir, root)
}
