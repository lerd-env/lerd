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

// SyncSiteURL rewrites the framework's base URL key and Vite/Reverb keys for the
// domain and TLS state, then, in a main checkout, the keys env_overrides owns.
// Securing or renaming a site goes through this, never envfile directly.
func SyncSiteURL(projectPath, domain string, secured bool) error {
	file, key := URLTargetFor(projectPath)
	if err := envfile.SyncPrimaryDomain(projectPath, file, key, domain, secured, PublicPort(secured)); err != nil {
		return err
	}
	scheme := "http"
	if secured {
		scheme = "https"
	}
	return syncMainEnvOverrides(projectPath, domain, scheme)
}
