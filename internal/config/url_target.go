package config

import (
	"strings"

	"github.com/geodro/lerd/internal/envfile"
)

// URLTargetFor resolves where a project's base URL lives: the env file and the
// key inside it, both declared by the framework definition. Laravel's APP_URL in
// .env is only the default; Symfony keeps DEFAULT_URI in .env.local, and a
// definition can opt out entirely with url_key: none (Magento stores its base
// URL in the database). Callers that write the URL must go through this so the
// behaviour stays in the store rather than in Go.
//
// A returned key of "" means the framework has no env-held URL to write.
func URLTargetFor(path string) (envFile, urlKey string) {
	envFile, urlKey = ".env", "APP_URL"
	name, ok := DetectFrameworkForDir(path)
	if !ok {
		return envFile, urlKey
	}
	fw, ok := GetFrameworkForDir(name, path)
	if !ok || fw == nil {
		return envFile, urlKey
	}
	if fw.Env.File != "" {
		envFile = fw.Env.File
	}
	if fw.Env.URLKey != "" {
		urlKey = fw.Env.URLKey
	}
	if strings.EqualFold(urlKey, "none") {
		return envFile, ""
	}
	return envFile, urlKey
}

// SyncSiteURL rewrites the framework's base URL key and Vite/Reverb keys in a
// site's main checkout for the domain and TLS state, then the keys env_overrides
// owns. Securing or renaming a site goes through this, never envfile directly.
func SyncSiteURL(projectPath, domain string, secured bool) error {
	return syncCheckoutURL(projectPath, domain, secured, func(scheme string) map[string]string {
		return EnvOverrides(projectPath, domain, scheme, false)
	})
}

// SyncWorktreeURL is SyncSiteURL for a worktree of the site at sitePath, whose
// env_overrides keys take the values the worktree's watcher pass resolves.
func SyncWorktreeURL(sitePath, worktreePath, domain string, secured bool) error {
	return syncCheckoutURL(worktreePath, domain, secured, func(scheme string) map[string]string {
		return WorktreeEnvOverrides(sitePath, worktreePath, domain, scheme)
	})
}

// syncCheckoutURL writes the URL keys first so that the env_overrides values,
// resolved by overrides for the scheme, win where both name a key.
func syncCheckoutURL(checkoutPath, domain string, secured bool, overrides func(scheme string) map[string]string) error {
	file, key := URLTargetFor(checkoutPath)
	if err := envfile.SyncPrimaryDomain(checkoutPath, file, key, domain, secured); err != nil {
		return err
	}
	scheme := "http"
	if secured {
		scheme = "https"
	}
	return syncEnvOverrides(checkoutPath, overrides(scheme))
}
