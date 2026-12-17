package config

import (
	"bytes"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"
)

// ProjectRoot is the .lerd.yaml at the root of a repository whose apps lerd
// links as one project: the entry app answers the project's domain and every
// other app sits under it, as a site group's secondaries do.
type ProjectRoot struct {
	Project string      `yaml:"project"`
	Domain  string      `yaml:"domain,omitempty"`
	Apps    ProjectApps `yaml:"apps,omitempty"`
}

// ProjectApps are a project's apps by name.
type ProjectApps map[string]ProjectApp

// UnmarshalYAML merges each app over the one already read, so .lerd.local.yaml
// can set one of its values without restating its path, as instances do.
func (m *ProjectApps) UnmarshalYAML(n *yaml.Node) error {
	if n.Kind != yaml.MappingNode {
		return fmt.Errorf("apps: expected a mapping of names, got %s", nodeKindName(n.Kind))
	}
	if *m == nil {
		*m = ProjectApps{}
	}
	for i := 0; i+1 < len(n.Content); i += 2 {
		name := n.Content[i].Value
		app := (*m)[name]
		app.EnvOverrides = maps.Clone(app.EnvOverrides)
		if err := n.Content[i+1].Decode(&app); err != nil {
			return fmt.Errorf("apps.%s: %w", name, err)
		}
		(*m)[name] = app
	}
	return nil
}

// ProjectApp is one app of a project: its directory, relative to the root, and
// whether it answers the project's own domain.
type ProjectApp struct {
	Path  string `yaml:"path"`
	Entry bool   `yaml:"entry,omitempty"`
	// Site is the name of a site the project took over, which a later link
	// registers the app under again rather than <project>-<app>.
	Site string `yaml:"site,omitempty"`
	// EnvOverrides are values written into the app's env file, which may name
	// another app or instance of the project, such as {{web.url}}.
	EnvOverrides map[string]string `yaml:"env_overrides,omitempty"`
}

// LoadProjectRoot reads the project declared in dir's .lerd.yaml, with
// .lerd.local.yaml over it, and returns nil when the file declares none.
func LoadProjectRoot(dir string) (*ProjectRoot, error) {
	var root ProjectRoot
	for _, p := range []string{filepath.Join(dir, ".lerd.yaml"), LocalOverridePath(dir)} {
		data, err := os.ReadFile(p)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if err := yaml.Unmarshal(data, &root); err != nil {
			return nil, fmt.Errorf("%s: %w", p, err)
		}
	}
	if root.Project == "" {
		return nil, nil
	}
	return &root, nil
}

// Validate refuses a project lerd cannot link, naming the key at fault.
func (r *ProjectRoot) Validate(dir string) error {
	if !InstanceNamePattern.MatchString(r.Project) {
		return fmt.Errorf("project %q is not a valid host label (use lowercase letters, digits and hyphens)", r.Project)
	}
	if d := r.Domain; d != "" && (strings.ContainsAny(d, domainForbidden) || strings.HasPrefix(d, ".") || strings.HasSuffix(d, ".")) {
		return fmt.Errorf("domain %q is not a valid domain", d)
	}
	if len(r.Apps) == 0 {
		return fmt.Errorf("project %q lists no apps", r.Project)
	}
	var entries []string
	paths, sites := map[string]string{}, map[string]string{}
	for _, name := range slices.Sorted(maps.Keys(r.Apps)) {
		app := r.Apps[name]
		if !InstanceNamePattern.MatchString(name) {
			return fmt.Errorf("apps.%s: the name is not a valid host label (use lowercase letters, digits and hyphens)", name)
		}
		clean := filepath.Clean(app.Path)
		if app.Path == "" || !filepath.IsLocal(clean) {
			return fmt.Errorf("apps.%s: path %q must name a directory inside the project", name, app.Path)
		}
		if clean == "." && !app.Entry {
			return fmt.Errorf("apps.%s: path %q is the project's root, which only the entry app can be", name, app.Path)
		}
		resolved := CanonicalPath(filepath.Join(dir, clean))
		if other, ok := paths[resolved]; ok {
			return fmt.Errorf("apps.%s and apps.%s both name %s", other, name, clean)
		}
		paths[resolved] = name
		if info, err := os.Stat(filepath.Join(dir, clean)); err != nil || !info.IsDir() {
			return fmt.Errorf("apps.%s: %s is not a directory", name, clean)
		}
		if clean != "." && !InsideDir(dir, filepath.Join(dir, clean)) {
			return fmt.Errorf("apps.%s: path %q must name a directory inside the project", name, app.Path)
		}
		if app.Entry {
			entries = append(entries, name)
		}
		if site := app.Site; site != "" {
			// The registry's own rule, as AddSite applies it, so any linked site's name passes.
			if ContainsUnitInjectionChars(site) || strings.ContainsRune(site, '/') {
				return fmt.Errorf("apps.%s: site %q is not a valid site name", name, site)
			}
			if other, ok := sites[site]; ok {
				return fmt.Errorf("apps.%s and apps.%s both name site %s", other, name, site)
			}
			sites[site] = name
		}
	}
	if len(entries) != 1 {
		return fmt.Errorf("project %q needs exactly one app with entry: true, found %d", r.Project, len(entries))
	}
	return r.validateValues(dir)
}

// Entry names the app that answers the project's domain.
func (r *ProjectRoot) Entry() string {
	for name, app := range r.Apps {
		if app.Entry {
			return name
		}
	}
	return ""
}

// AppNames lists the apps with the entry first, then the rest by name, the
// order a link takes so the group main exists before its secondaries.
func (r *ProjectRoot) AppNames() []string {
	entry := r.Entry()
	names := []string{entry}
	for _, name := range slices.Sorted(maps.Keys(r.Apps)) {
		if name != entry {
			names = append(names, name)
		}
	}
	return names
}

// SiteName is the name lerd registers a new app under.
func (r *ProjectRoot) SiteName(app string) string {
	return r.Project + "-" + app
}

// AppSiteName is the name the app at appDir has in the project: the site
// already registered there, which the project takes over as it is, else the
// site it took over before, else SiteName.
func (r *ProjectRoot) AppSiteName(appDir, app string) string {
	if s, err := FindSiteByPath(appDir); err == nil {
		return s.Name
	}
	if site := r.Apps[app].Site; site != "" {
		return site
	}
	return r.SiteName(app)
}

// RootIsEntry reports whether the entry app is the project's root directory.
func (r *ProjectRoot) RootIsEntry() bool {
	return filepath.Clean(r.Apps[r.Entry()].Path) == "."
}

// AppDir is the app's directory under the project root dir.
func (r *ProjectRoot) AppDir(dir, app string) string {
	return filepath.Join(dir, filepath.Clean(r.Apps[app].Path))
}

// PrimaryDomain is the project's domain under tld, the project name unless
// domain says otherwise.
func (r *ProjectRoot) PrimaryDomain(tld string) string {
	name := r.Domain
	if name == "" {
		name = r.Project
	}
	return strings.TrimSuffix(strings.ToLower(name), "."+tld) + "." + tld
}

// FindProjectRoot walks up from an app's directory, itself included for an
// entry at the root, to the root that declares project, or "" when none does.
func FindProjectRoot(appPath, project string) (string, *ProjectRoot) {
	for dir := appPath; ; dir = filepath.Dir(dir) {
		if root, err := LoadProjectRoot(dir); err == nil && root != nil && root.Project == project {
			return dir, root
		}
		if parent := filepath.Dir(dir); parent == dir {
			return "", nil
		}
	}
}

// InsideDir reports whether path lies under dir once symlinks in both are resolved.
func InsideDir(dir, path string) bool {
	rel, err := filepath.Rel(CanonicalPath(dir), CanonicalPath(path))
	return err == nil && rel != "." && filepath.IsLocal(rel)
}

// CommittedProjectApps are the apps dir's committed .lerd.yaml lists, without
// .lerd.local.yaml over them, as a change to the project writes them back.
func CommittedProjectApps(dir string) (ProjectApps, error) {
	var root ProjectRoot
	data, err := os.ReadFile(filepath.Join(dir, ".lerd.yaml"))
	if err != nil {
		return nil, err
	}
	if err := yaml.Unmarshal(data, &root); err != nil {
		return nil, err
	}
	if root.Project == "" {
		return nil, fmt.Errorf("%s declares no project", filepath.Join(dir, ".lerd.yaml"))
	}
	return root.Apps, nil
}

// ProjectRootWithApps is the project at dir as lerd would read it once its
// committed .lerd.yaml lists apps, with .lerd.local.yaml still over them.
func ProjectRootWithApps(dir string, apps ProjectApps) (*ProjectRoot, error) {
	var root ProjectRoot
	data, err := os.ReadFile(filepath.Join(dir, ".lerd.yaml"))
	if err != nil {
		return nil, err
	}
	if err := yaml.Unmarshal(data, &root); err != nil {
		return nil, err
	}
	root.Apps = ProjectApps{}
	for name, app := range apps {
		app.EnvOverrides = maps.Clone(app.EnvOverrides)
		root.Apps[name] = app
	}
	if data, err := os.ReadFile(LocalOverridePath(dir)); err == nil {
		if err := yaml.Unmarshal(data, &root); err != nil {
			return nil, err
		}
	}
	return &root, nil
}

// SaveProjectApps writes apps as the apps: of dir's committed .lerd.yaml,
// keeping its other keys as they were.
func SaveProjectApps(dir string, apps ProjectApps) error {
	path := filepath.Join(dir, ".lerd.yaml")
	root, err := loadMapping(path)
	if err != nil {
		return err
	}
	if root == nil {
		return fmt.Errorf("%s declares no project", path)
	}
	var node yaml.Node
	if err := node.Encode(apps); err != nil {
		return err
	}
	setMappingValue(root, "apps", &node)
	return saveProjectMapping(dir, root)
}

// SaveProjectRoot writes root's keys at the top of dir's .lerd.yaml, keeping
// the keys an entry app at the root has there, and creates the file if needed.
func SaveProjectRoot(dir string, root *ProjectRoot) error {
	m, err := loadMapping(filepath.Join(dir, ".lerd.yaml"))
	if err != nil {
		return err
	}
	if m == nil {
		m = &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
	}
	var node yaml.Node
	if err := node.Encode(root); err != nil {
		return err
	}
	for _, key := range projectRootKeys {
		deleteMappingKey(m, key)
	}
	m.Content = append(node.Content, m.Content...)
	return saveProjectMapping(dir, m)
}

func saveProjectMapping(dir string, m *yaml.Node) error {
	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(&yaml.Node{Kind: yaml.DocumentNode, Content: []*yaml.Node{m}}); err != nil {
		return err
	}
	if err := enc.Close(); err != nil {
		return err
	}
	if err := writeFileAtomic(filepath.Join(dir, ".lerd.yaml"), buf.Bytes(), 0o644); err != nil {
		return err
	}
	invalidateProjectConfigCache(dir)
	return nil
}

// LocalProjectApp reports whether dir's .lerd.local.yaml sets anything for app.
func LocalProjectApp(dir, app string) bool {
	local, _ := loadMapping(LocalOverridePath(dir))
	return mappingValue(mappingValue(local, "apps"), app) != nil
}
