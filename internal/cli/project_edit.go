package cli

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"charm.land/huh/v2"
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
// project: lerd project add. A site in no project starts one, as its entry,
// named project, or after the site when project is empty.
func AddAppToProject(site *config.Site, name, path, project string) (string, error) {
	if site.Project != "" {
		return EditProject(site, AddProjectApp(name, path))
	}
	dir := ProjectRootDirFor(site.Path)
	if root, err := projectRootAt(dir); err != nil {
		return "", err
	} else if root != nil {
		return dir, editProjectAt(dir, root.Project, AddProjectApp(name, path))
	}
	return dir, startProject(dir, site, name, path, project)
}

// ProjectNameSuggestion is the name offered for a project started from the
// site at path: the folder of the repository it would have its root at.
func ProjectNameSuggestion(path string) string {
	return gitpkg.SanitizeBranch(filepath.Base(ProjectRootDirFor(path)))
}

// askNewProjectName asks on a terminal what to call the project an add to site
// starts, offering the repository's folder, unless --project named it.
func askNewProjectName(site *config.Site, name *string) error {
	if *name != "" || site.Project != "" || !isInteractive() {
		return nil
	}
	if root, err := projectRootAt(ProjectRootDirFor(site.Path)); err != nil || root != nil {
		return err
	}
	*name = ProjectNameSuggestion(site.Path)
	keep := config.ProjectDomainKey(site.PrimaryDomain(), config.EffectiveTLD())
	return huh.NewInput().
		Title("Project name").
		Description("The project answers on <name>." + config.EffectiveTLD() + ". Name it " + keep + " to keep " + site.PrimaryDomain() + " where it is.").
		Value(name).
		Run()
}

// ProjectRootDirFor is where a project started from the site at path has its
// root: the top of the site's git repository, else the site's own directory.
func ProjectRootDirFor(path string) string {
	if top, ok := gitpkg.EnclosingRepo(path); ok {
		return config.CanonicalPath(top)
	}
	return config.CanonicalPath(path)
}

// startProject writes a root .lerd.yaml at dir for a project named project, or
// after site on the domain it has, with site its entry and the app name at path.
func startProject(dir string, site *config.Site, name, path, project string) error {
	rel, err := filepath.Rel(dir, config.CanonicalPath(site.Path))
	if err != nil {
		return err
	}
	entry := gitpkg.SanitizeBranch(filepath.Base(site.Path))
	picked := project != ""
	if !picked {
		project = gitpkg.SanitizeBranch(site.Name)
	}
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
	// Named after the site, the entry keeps the domain it has; a name picked is the domain.
	if key := config.ProjectDomainKey(site.PrimaryDomain(), cfg.DNS.TLD); !picked && key != project {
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
	var projectName string
	var addYes bool
	add := &cobra.Command{
		Use:   "add <app> <path>",
		Short: "Add an app at a path from the project's root, starting a project with the current site as its entry",
		Args:  cobra.ExactArgs(2),
		RunE: func(_ *cobra.Command, args []string) error {
			name, path := args[0], args[1]
			linkAssumeYes = linkAssumeYes || addYes
			return runProjectEdit(AddProjectApp(name, path), func(site *config.Site) (string, error) {
				if err := askNewProjectName(site, &projectName); err != nil {
					return "", err
				}
				return AddAppToProject(site, name, path, projectName)
			})
		},
	}
	add.Flags().BoolVar(&addYes, "yes", false, "Approve the app's host-proxy dev command as lerd link --yes does")
	add.Flags().StringVar(&projectName, "project", "", "Name of the project this add starts, which is its domain (asked on a terminal, the site's name otherwise)")
	cmd.AddCommand(add)
	cmd.AddCommand(&cobra.Command{
		Use:   "remove <app>",
		Short: "Take an app out of the current site's project, back to a domain of its own",
		Args:  cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			edit := RemoveProjectApp(args[0])
			return runProjectEdit(edit, func(site *config.Site) (string, error) { return EditProject(site, edit) })
		},
	})
	cmd.AddCommand(&cobra.Command{
		Use:   "list",
		Short: "List the apps of the current site's project, their paths and domains",
		Args:  cobra.NoArgs,
		RunE: func(_ *cobra.Command, _ []string) error {
			dir, err := projectDirForCwd()
			if err != nil {
				return err
			}
			root, err := projectRootAt(dir)
			if err != nil {
				return err
			}
			fmt.Print(projectAppList(dir, root, config.EffectiveTLD()))
			return nil
		},
	})
	cmd.AddCommand(&cobra.Command{
		Use:   "values <app> [KEY=VALUE ...]",
		Short: "List or set the values the project's root writes into an app's env; KEY= drops one",
		Args:  cobra.MinimumNArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			dir, err := projectDirForCwd()
			if err != nil {
				return err
			}
			app, pairs := args[0], args[1:]
			committed, err := config.CommittedProjectApps(dir)
			if err != nil {
				return err
			}
			current, ok := committed[app]
			if !ok {
				return fmt.Errorf("the project has no app %s", app)
			}
			if len(pairs) == 0 {
				for _, k := range slices.Sorted(maps.Keys(current.EnvOverrides)) {
					fmt.Printf("%s=%s\n", k, current.EnvOverrides[k])
				}
				return nil
			}
			values, err := mergeProjectValues(current.EnvOverrides, pairs)
			if err != nil {
				return err
			}
			edit := SetProjectAppValues(app, values)
			return runProjectEdit(edit, func(site *config.Site) (string, error) { return EditProject(site, edit) })
		},
	})
	var yes bool
	entry := &cobra.Command{
		Use:   "entry <app>",
		Short: "Make an app the entry of the project, linking its apps again on their new addresses",
		Args:  cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			dir, err := projectDirForCwd()
			if err != nil {
				return err
			}
			linkAssumeYes = linkAssumeYes || yes
			return SwitchProjectEntry(dir, args[0], func(msg string) bool {
				return yes || !isInteractive() || feedback.Confirm(msg, false)
			})
		},
	}
	entry.Flags().BoolVar(&yes, "yes", false, "Switch without asking, and approve a host-proxy dev command as lerd link --yes does")
	cmd.AddCommand(entry)
	return cmd
}

// projectDirForCwd is the root of the project the current directory is the
// root of, or else of the current site's project.
func projectDirForCwd() (string, error) {
	cwd, err := os.Getwd()
	if err != nil {
		return "", err
	}
	if root, err := projectRootAt(cwd); err != nil || root != nil {
		return cwd, err
	}
	site, err := resolveSiteForCwd()
	if err != nil {
		return "", err
	}
	dir, root := config.FindProjectRoot(site.Path, site.Project)
	if site.Project == "" || root == nil {
		return "", fmt.Errorf("site %s is not an app of a project", site.Name)
	}
	return dir, nil
}

// SwitchProjectEntry makes app the entry of the project at dir. A linked
// project's old entry holds its domain, so once confirm agrees its apps are
// unlinked at the root, the entry written and the apps linked again, as by hand.
func SwitchProjectEntry(dir, app string, confirm func(msg string) bool) error {
	root, err := projectRootAt(dir)
	if err != nil {
		return err
	}
	if root == nil {
		return fmt.Errorf("%s declares no project", dir)
	}
	if root.Entry() == app {
		return fmt.Errorf("app %s is already the entry of project %q", app, root.Project)
	}
	// Everything the switch would refuse is refused before any app is unlinked.
	apps, err := config.CommittedProjectApps(dir)
	if err != nil {
		return err
	}
	if config.LocalProjectApp(dir, app) || config.LocalProjectApp(dir, root.Entry()) {
		return fmt.Errorf("the entry of project %q is set in %s too; change it there", root.Project, config.LocalOverrideFile)
	}
	if err := SetProjectEntry(app)(dir, root.Project, apps); err != nil {
		return err
	}
	next, err := config.ProjectRootWithApps(dir, apps)
	if err != nil {
		return err
	}
	if err := next.Validate(dir); err != nil {
		return err
	}
	if err := checkProjectLayout(dir, next, config.EffectiveTLD(), true); err != nil {
		return err
	}
	var linked bool
	for _, s := range projectSites(root.Project) {
		linked = linked || config.SamePath(dir, s.Path) || config.InsideDir(dir, s.Path)
	}
	if linked {
		if !confirm(fmt.Sprintf("%s takes %s and the other apps move under it, so the project's addresses change. Unlink and link its apps again?", app, next.PrimaryDomain(config.EffectiveTLD()))) {
			return errors.New("the entry stays " + root.Entry())
		}
		feedback.Begin()
		relinkApprovedCommands = projectDevCommands(dir, root.Project)
		defer func() { relinkApprovedCommands = nil }()
		if err := eachProjectSite(dir, root, unlinkProjectAppFn); err != nil {
			return err
		}
	}
	if err := editProjectAt(dir, root.Project, SetProjectEntry(app)); err != nil {
		return err
	}
	feedback.Begin()
	return projectLinkFn(dir, next)
}

// projectDevCommands maps each linked app under dir to the dev command it runs.
func projectDevCommands(dir, project string) map[string]string {
	out := map[string]string{}
	for _, s := range projectSites(project) {
		if s.HostCommand != "" && (config.SamePath(dir, s.Path) || config.InsideDir(dir, s.Path)) {
			out[s.Path] = s.HostCommand
		}
	}
	return out
}

// unlinkProjectAppFn is UnlinkSite; a seam so tests unlink nothing.
var unlinkProjectAppFn = UnlinkSite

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

// projectAppList is lerd project list: each app, the entry first, with its path
// from the root and the domain lerd serves it on, or the one it would take
// and that it is not linked.
func projectAppList(dir string, root *config.ProjectRoot, tld string) string {
	domains := projectAppDomains(root, tld)
	var b strings.Builder
	for _, app := range root.AppNames() {
		domain := domains[app] + " (not linked)"
		if site, err := config.FindSiteByPath(root.AppDir(dir, app)); err == nil {
			domain = site.PrimaryDomain()
		}
		mark := ""
		if app == root.Entry() {
			mark = "  entry"
		}
		fmt.Fprintf(&b, "  %s  %s  %s%s\n", app, filepath.Clean(root.Apps[app].Path), domain, mark)
	}
	return b.String()
}

// mergeProjectValues sets each KEY=VALUE pair on a copy of current; KEY= drops the key.
func mergeProjectValues(current map[string]string, pairs []string) (map[string]string, error) {
	out := maps.Clone(current)
	if out == nil {
		out = map[string]string{}
	}
	for _, p := range pairs {
		key, value, ok := strings.Cut(p, "=")
		if !ok || !config.ValidEnvKey(key) {
			return nil, fmt.Errorf("%q is not KEY=VALUE", p)
		}
		if value == "" {
			delete(out, key)
			continue
		}
		out[key] = value
	}
	return out, nil
}
