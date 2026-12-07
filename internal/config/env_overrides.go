package config

import (
	"maps"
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

// WorktreeEnvOverrides resolves the env_overrides of the site at sitePath for its
// worktree at worktreePath. An isolated worktree's database key belongs to
// SetWorktreeDBIsolated, so the map's value for it is left out.
func WorktreeEnvOverrides(sitePath, worktreePath, domain, scheme string) map[string]string {
	overrides := EnvOverrides(sitePath, domain, scheme, true)
	if len(overrides) > 0 && WorktreeDBIsolated(worktreePath) {
		binding := DBEnvBindingFor(sitePath)
		maps.DeleteFunc(overrides, func(k, _ string) bool { return binding.NamesDatabase(k) })
	}
	return overrides
}

// syncEnvOverrides writes the env_overrides values resolved for a checkout into
// its env file, less the keys its .env.lerd_override sets and the database key,
// which waits for lerd env or the watcher pass to move it.
func syncEnvOverrides(checkoutPath string, updates map[string]string) error {
	file, format, _, ok := EnvWriteTarget(checkoutPath)
	if !ok || format != envfile.FormatDotenv {
		return nil
	}
	path := filepath.Join(checkoutPath, file)
	if _, err := os.Stat(path); err != nil {
		return nil
	}
	envfile.DeleteOverridden(checkoutPath, updates)
	binding := DBEnvBindingFor(checkoutPath)
	maps.DeleteFunc(updates, func(k, _ string) bool { return binding.NamesDatabase(k) })
	if len(updates) == 0 {
		return nil
	}
	return envfile.ApplyUpdatesIn(path, format, updates)
}
