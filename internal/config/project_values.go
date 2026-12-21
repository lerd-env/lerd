package config

import (
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
)

// projectRefPattern matches a value naming another app of the project, or one
// of its instances: {{web.url}}, {{server.eu.domain}}.
var projectRefPattern = regexp.MustCompile(`\{\{([a-z0-9-]+)\.(?:([a-z0-9-]+)\.)?(url|domain)\}\}`)

// projectAppPlaceholders are the env_overrides placeholders a project's app
// takes on its main checkout, the only one it is served from.
var projectAppPlaceholders = strings.NewReplacer("{{domain}}", "", "{{scheme}}", "", "{{parent}}", "")

// validateValues refuses a value that names an app or instance the project
// does not have, or a placeholder an app of a project cannot take.
func (r *ProjectRoot) validateValues(dir string) error {
	for _, app := range slices.Sorted(maps.Keys(r.Apps)) {
		values := r.Apps[app].EnvOverrides
		for _, key := range slices.Sorted(maps.Keys(values)) {
			if !envKeyPattern.MatchString(key) {
				return fmt.Errorf("apps.%s.env_overrides: %q is not a variable name", app, key)
			}
			v := values[key]
			for _, m := range projectRefPattern.FindAllStringSubmatch(v, -1) {
				if _, ok := r.Apps[m[1]]; !ok {
					return fmt.Errorf("apps.%s.env_overrides.%s: %s names no app of project %q", app, key, m[0], r.Project)
				}
				if m[2] != "" && !slices.Contains(DeclaredInstanceNames(r.AppDir(dir, m[1])), m[2]) {
					return fmt.Errorf("apps.%s.env_overrides.%s: %s names no instance of app %s", app, key, m[0], m[1])
				}
			}
			rest := projectAppPlaceholders.Replace(projectRefPattern.ReplaceAllString(v, ""))
			if p := UnknownPlaceholder(rest); p != "" {
				return fmt.Errorf("apps.%s.env_overrides.%s: %s is not a placeholder an app of a project takes", app, key, p)
			}
		}
	}
	return nil
}

// ProjectAppValues resolves the values the project's root declares for site,
// naming the other apps by their URLs; known overrides the registry. A value
// naming an app or instance that is not linked is left out, the first reported.
func ProjectAppValues(site Site, known ...Site) (map[string]string, error) {
	if site.Project == "" {
		return nil, nil
	}
	dir, root := FindProjectRoot(site.Path, site.Project)
	if root == nil {
		return nil, nil
	}
	var values map[string]string
	for name := range root.Apps {
		if SamePath(root.AppDir(dir, name), site.Path) {
			values = root.Apps[name].EnvOverrides
		}
	}
	if len(values) == 0 {
		return nil, nil
	}
	// The database is the services list's to choose, as in an app's own env_overrides.
	values = maps.Clone(values)
	DropDBConnectionKeys(frameworkFor(site.Path), DBEnvBindingFor(site.Path), values)
	own := EnvTemplate(site.Path, site.PrimaryDomain(), siteScheme(site))
	out := make(map[string]string, len(values))
	var firstErr error
	for _, k := range slices.Sorted(maps.Keys(values)) {
		v, err := resolveProjectRefs(dir, root, values[k], known)
		if err != nil {
			if firstErr == nil {
				firstErr = fmt.Errorf("%s: %w", k, err)
			}
			continue
		}
		out[k] = own.Replace(v)
	}
	return out, firstErr
}

// resolveProjectRefs replaces each reference in v to an app or instance with
// its URL or domain, stopping at the first one that is not linked.
func resolveProjectRefs(dir string, root *ProjectRoot, v string, known []Site) (string, error) {
	for _, m := range projectRefPattern.FindAllStringSubmatch(v, -1) {
		appDir := root.AppDir(dir, m[1])
		app, err := FindSiteByPath(appDir)
		for i := range known {
			if SamePath(known[i].Path, appDir) {
				app, err = &known[i], nil
			}
		}
		if err != nil {
			return "", fmt.Errorf("%s: app %s is not linked", m[0], m[1])
		}
		domain := app.PrimaryDomain()
		if m[2] != "" {
			// Declared, not checked: Instances reads each SQLite instance's
			// values, which resolve these references, so checking would recurse.
			inst, err := app.DeclaredInstance(m[2])
			if err != nil {
				return "", fmt.Errorf("%s: %w", m[0], err)
			}
			domain = inst.PrimaryDomain()
		}
		if m[3] == "url" {
			domain = SiteURL(domain, app.Secured)
		}
		v = strings.Replace(v, m[0], domain, 1)
	}
	return v, nil
}

func siteScheme(s Site) string {
	if s.Secured {
		return "https"
	}
	return "http"
}
