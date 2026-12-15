package config

import (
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
	paths := map[string]string{}
	for _, name := range slices.Sorted(maps.Keys(r.Apps)) {
		app := r.Apps[name]
		if !InstanceNamePattern.MatchString(name) {
			return fmt.Errorf("apps.%s: the name is not a valid host label (use lowercase letters, digits and hyphens)", name)
		}
		clean := filepath.Clean(app.Path)
		if app.Path == "" || !filepath.IsLocal(clean) || clean == "." {
			return fmt.Errorf("apps.%s: path %q must name a directory inside the project", name, app.Path)
		}
		resolved := CanonicalPath(filepath.Join(dir, clean))
		if other, ok := paths[resolved]; ok {
			return fmt.Errorf("apps.%s and apps.%s both name %s", other, name, clean)
		}
		paths[resolved] = name
		if info, err := os.Stat(filepath.Join(dir, clean)); err != nil || !info.IsDir() {
			return fmt.Errorf("apps.%s: %s is not a directory", name, clean)
		}
		if !InsideDir(dir, filepath.Join(dir, clean)) {
			return fmt.Errorf("apps.%s: path %q must name a directory inside the project", name, app.Path)
		}
		if app.Entry {
			entries = append(entries, name)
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

// SiteName is the name lerd registers an app under.
func (r *ProjectRoot) SiteName(app string) string {
	return r.Project + "-" + app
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

// FindProjectRoot walks up from an app's directory to the root that declares
// project, returning "" when there is none.
func FindProjectRoot(appPath, project string) (string, *ProjectRoot) {
	for dir := filepath.Dir(appPath); ; dir = filepath.Dir(dir) {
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
