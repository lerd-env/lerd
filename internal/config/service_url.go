package config

import (
	"regexp"
	"strconv"
	"strings"

	"github.com/geodro/lerd/internal/envfile"
)

// serviceURLRe matches the https address of a service's domain, with the port in
// group 1. What follows may not go on naming a host, so s3.test is left alone in
// s3.test.example.com.
func serviceURLRe(domain string) *regexp.Regexp {
	return regexp.MustCompile(`https://` + regexp.QuoteMeta(domain) + `(:[0-9]+)?([^a-zA-Z0-9.:-]|$)`)
}

// SetServiceURLPort gives every address of domain in value the port nginx serves
// it on, in place of any it has.
func SetServiceURLPort(value, domain string) string {
	return serviceURLRe(domain).ReplaceAllStringFunc(value, func(m string) string {
		sub := serviceURLRe(domain).FindStringSubmatch(m)
		return SiteURL(domain, true) + sub[2]
	})
}

// MoveServiceURLs points a checkout's env at nginx's current HTTPS port wherever
// it names a service's domain on oldPort. A URL on any other port, or one the
// checkout's .env.lerd_override sets, stays as it is.
func MoveServiceURLs(projectPath string, oldPort int) error {
	path, format, _, err := siteEnvFile(projectPath)
	if path == "" || err != nil {
		return err
	}
	old := ""
	if oldPort != 443 {
		old = ":" + strconv.Itoa(oldPort)
	}
	personal, _ := envfile.ReadOverride(projectPath)
	updates := map[string]string{}
	for key, value := range envfile.Unquoted(envfile.Values(path, format)) {
		if _, own := personal[key]; own || !strings.Contains(value, "https://") {
			continue
		}
		moved := value
		for _, domain := range ServiceDomains() {
			moved = serviceURLRe(domain).ReplaceAllStringFunc(moved, func(m string) string {
				if sub := serviceURLRe(domain).FindStringSubmatch(m); sub[1] == old {
					return SiteURL(domain, true) + sub[2]
				}
				return m
			})
		}
		if moved != value {
			updates[key] = moved
		}
	}
	if len(updates) == 0 {
		return nil
	}
	return envfile.ApplyUpdatesIn(path, format, updates)
}
