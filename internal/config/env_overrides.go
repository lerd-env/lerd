package config

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/geodro/lerd/internal/envfile"
)

// EnvWriteTarget resolves the env file and format lerd writes for the project
// at path, through the framework definition the Env tab, doctor and env wiring
// use too. ok is false for a file outside the checkout.
func EnvWriteTarget(path string) (envFile, format string, fw *Framework, ok bool) {
	envFile, format = ".env", envfile.FormatDotenv
	if name, found := DetectFrameworkForDir(path); found {
		if f, found := GetFrameworkForDir(name, path); found {
			file, ff := f.Env.ResolveWrite(path)
			if !filepath.IsLocal(file) {
				return "", "", nil, false
			}
			envFile, format, fw = file, ff, f
		}
	}
	return envFile, format, fw, true
}

// EnvTemplate expands the env_overrides placeholders for a checkout of the site
// at sitePath served at domain. {{site}} is the legacy slug of the full domain
// (feat_a_acme_test), {{branch}} its first label (feat-a), {{parent}} the site's.
func EnvTemplate(sitePath, domain, scheme string) *strings.Replacer {
	branch := domain
	if i := strings.IndexByte(domain, '.'); i > 0 {
		branch = domain[:i]
	}
	parent := ""
	if s, err := FindSiteByPath(sitePath); err == nil && s != nil {
		parent = SiteSlug(s.Name)
	}
	return strings.NewReplacer(
		"{{domain}}", domain,
		"{{scheme}}", scheme,
		"{{site}}", SiteSlug(domain),
		"{{branch}}", branch,
		"{{parent}}", parent,
	)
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
// checkout for its domain and scheme. The database key waits for lerd env, which
// creates what it names; .env.lerd_override keys stay the user's.
func syncMainEnvOverrides(projectPath, domain, scheme string) error {
	if _, err := FindSiteByPath(projectPath); err != nil {
		return nil
	}
	file, format, _, ok := EnvWriteTarget(projectPath)
	if !ok || format != envfile.FormatDotenv {
		return nil
	}
	path := filepath.Join(projectPath, file)
	if _, err := os.Stat(path); err != nil {
		return nil
	}
	updates := EnvOverrides(projectPath, domain, scheme, false)
	personal, _ := envfile.ReadOverride(projectPath)
	binding := DBEnvBindingFor(projectPath)
	for k := range updates {
		if _, pinned := personal[k]; pinned || binding.NamesDatabase(k) {
			delete(updates, k)
		}
	}
	if len(updates) == 0 {
		return nil
	}
	return envfile.ApplyUpdatesIn(path, format, updates)
}
