package config

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/geodro/lerd/internal/envfile"
)

// EnvTemplate expands the env_overrides placeholders for a checkout of the site
// at sitePath served at domain. {{site}} is the legacy slug of the full domain
// (feat_a_acme_test), {{branch}} its first label (feat-a), {{parent}} the site's.
func EnvTemplate(sitePath, domain, scheme string) Template {
	branch := domain
	if i := strings.IndexByte(domain, '.'); i > 0 {
		branch = domain[:i]
	}
	parent := ""
	if s, err := FindSiteByPath(sitePath); err == nil && s != nil {
		parent = SiteSlug(s.Name)
	}
	return Template{scheme: scheme, values: strings.NewReplacer(
		"{{domain}}", domain,
		"{{scheme}}", scheme,
		"{{site}}", SiteSlug(domain),
		"{{branch}}", branch,
		"{{parent}}", parent,
	)}
}

// Template is a set of placeholder values for one checkout.
type Template struct {
	scheme string
	values *strings.Replacer
}

// Replace expands the placeholders in v.
func (t Template) Replace(v string) string {
	return t.values.Replace(AddURLPort(v, t.scheme))
}

var urlTemplate = regexp.MustCompile(`(\{\{scheme\}\}://[^/\s:"']*\{\{domain\}\})(:?)`)

// AddURLPort names the port in a {{scheme}}://{{domain}} address, or a subdomain
// of it, when nginx is off the scheme's own. One naming its own port keeps it.
func AddURLPort(v, scheme string) string {
	port := strings.TrimPrefix(SiteURL("", scheme == "https"), scheme+"://")
	if port == "" {
		return v
	}
	return urlTemplate.ReplaceAllStringFunc(v, func(m string) string {
		if strings.HasSuffix(m, ":") {
			return m
		}
		return m + port
	})
}

// UnknownPlaceholder names the first {{...}} an expanded store value still
// holds, a placeholder this lerd does not know, or "" when there is none.
func UnknownPlaceholder(resolved string) string {
	i := strings.Index(resolved, "{{")
	if i < 0 {
		return ""
	}
	if end := strings.Index(resolved[i:], "}}"); end >= 0 {
		return resolved[i : i+end+2]
	}
	return resolved[i:]
}

// EnvOverrides resolves the env_overrides of the site at sitePath for one of its
// checkouts, served at domain. The main checkout leaves out a value naming
// {{branch}} or {{site}}: both identify a worktree.
func EnvOverrides(sitePath, domain, scheme string, worktree bool) map[string]string {
	cfg, _ := LoadProjectConfig(sitePath)
	if cfg == nil || len(cfg.EnvOverrides) == 0 {
		return nil
	}
	tmpl := EnvTemplate(sitePath, domain, scheme)
	resolved := map[string]string{}
	for k, v := range cfg.EnvOverrides {
		if !worktree && (strings.Contains(v, "{{branch}}") || strings.Contains(v, "{{site}}")) {
			continue
		}
		resolved[k] = tmpl.Replace(v)
	}
	return resolved
}

// syncMainEnvOverrides rewrites the keys env_overrides owns in a site's main
// checkout for its domain and scheme. The map never sets the main checkout's
// database connection, and .env.lerd_override keys stay the user's.
func syncMainEnvOverrides(projectPath, domain, scheme string) error {
	site, err := FindSiteByPath(projectPath)
	if err != nil {
		return nil
	}
	// The framework lerd env writes for, so the map lands where it does or nowhere.
	name := site.Framework
	if name == "" {
		name, _ = DetectFrameworkForDir(projectPath)
	}
	fw, found := GetFrameworkForDir(name, projectPath)
	if !found || !fw.WritesEnv() {
		return nil
	}
	file, format := fw.Env.ResolveWrite(projectPath)
	if !filepath.IsLocal(file) || format != envfile.FormatDotenv {
		return nil
	}
	path := filepath.Join(projectPath, file)
	if _, err := os.Stat(path); err != nil {
		return nil
	}
	updates := EnvOverrides(projectPath, domain, scheme, false)
	DropDBConnectionKeys(fw, DBEnvBindingFor(projectPath), updates)
	personal, _ := envfile.ReadOverride(projectPath)
	for k := range personal {
		delete(updates, k)
	}
	if len(updates) == 0 {
		return nil
	}
	return envfile.ApplyUpdatesIn(path, format, updates)
}
