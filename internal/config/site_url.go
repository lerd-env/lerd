package config

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/geodro/lerd/internal/envfile"
)

// PublicPort is the host port nginx serves a site on.
func PublicPort(secured bool) int {
	httpPort, httpsPort := NginxPorts()
	if secured {
		return httpsPort
	}
	return httpPort
}

// SiteURL is the address domain answers on in the browser, with the port when
// nginx is not on the scheme's default one. Every address lerd writes or shows
// for a site comes from here.
func SiteURL(domain string, secured bool) string {
	return siteURLOn(domain, secured, PublicPort(secured))
}

func siteURLOn(domain string, secured bool, port int) string {
	scheme, standard := "http", 80
	if secured {
		scheme, standard = "https", 443
	}
	if port == standard {
		return scheme + "://" + domain
	}
	return scheme + "://" + domain + ":" + strconv.Itoa(port)
}

// MoveSiteURL points the address keys of a checkout's env at nginx's current port
// when they still name the site on oldPort. An address the user chose, or one the
// checkout's .env.lerd_override sets, stays as it is. env_overrides come last.
func MoveSiteURL(projectPath, domain string, secured bool, oldPort int) error {
	path, format, keys, err := siteEnvFile(projectPath)
	if path == "" || err != nil {
		return err
	}
	values := envfile.Unquoted(envfile.Values(path, format))
	old, now := siteURLOn(domain, secured, oldPort), SiteURL(domain, secured)
	updates := map[string]string{}
	for _, k := range keys {
		if rest, ok := strings.CutPrefix(values[k], old); ok && (rest == "" || rest[0] == '/') {
			updates[k] = now + rest
		}
	}
	if values["VITE_REVERB_HOST"] == domain && values["VITE_REVERB_PORT"] == strconv.Itoa(oldPort) {
		updates["VITE_REVERB_PORT"] = strconv.Itoa(PublicPort(secured))
	}
	personal, _ := envfile.ReadOverride(projectPath)
	for k := range personal {
		delete(updates, k)
	}
	if len(updates) > 0 {
		if err := envfile.ApplyUpdatesIn(path, format, updates); err != nil {
			return err
		}
	}
	scheme := "http"
	if secured {
		scheme = "https"
	}
	return syncMainEnvOverrides(projectPath, domain, scheme)
}

// siteEnvFile is the env file a checkout's addresses live in and the keys that
// hold them, with an empty path when it has none.
func siteEnvFile(projectPath string) (path, format string, keys []string, err error) {
	file, urlKey := URLTargetFor(projectPath)
	keys = []string{urlKey}
	if name, ok := DetectFrameworkForDir(projectPath); ok {
		if fw, ok := GetFrameworkForDir(name, projectPath); ok && fw != nil {
			// WordPress keeps its address in wp-config.php, not a dotenv file.
			file, format = fw.Env.ResolveWrite(projectPath)
			keys = append(keys, fw.Env.WorktreeURLKeys...)
		}
	}
	if !filepath.IsLocal(file) {
		return "", "", nil, nil
	}
	path = filepath.Join(projectPath, file)
	if _, err := os.Stat(path); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", "", nil, nil
		}
		return "", "", nil, err
	}
	return path, format, keys, nil
}
