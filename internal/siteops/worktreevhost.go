package siteops

import (
	"os"
	"slices"
	"strings"

	"github.com/geodro/lerd/internal/config"
	"github.com/geodro/lerd/internal/webserver"
)

// RemoveWorktreeVhosts removes a primary domain's worktree vhosts, except those
// in keep, and returns the domains removed. A registered site at a subdomain
// (admin.acme.test) is left alone, and so are its own worktrees.
func RemoveWorktreeVhosts(primaryDomain string, keep ...string) []string {
	confD := config.NginxConfD()
	entries, err := os.ReadDir(confD)
	if err != nil {
		return nil
	}
	suffix := "." + primaryDomain + ".conf"
	nested := nestedSiteDomains(primaryDomain)
	var removed []string
	for _, e := range entries {
		if !strings.HasSuffix(e.Name(), suffix) {
			continue
		}
		domain := strings.TrimSuffix(e.Name(), ".conf")
		if slices.Contains(keep, domain) || underAny(domain, nested) {
			continue
		}
		if _, err := config.FindSiteByDomain(domain); err == nil {
			continue
		}
		_ = webserver.RemoveSite(domain)
		removed = append(removed, domain)
	}
	return removed
}

// nestedSiteDomains lists the registered domains below primaryDomain, whose
// vhosts and worktree vhosts share its suffix but belong to another site.
func nestedSiteDomains(primaryDomain string) []string {
	reg, err := config.LoadSites()
	if err != nil {
		return nil
	}
	var nested []string
	for _, site := range reg.Sites {
		for _, d := range site.Domains {
			if strings.HasSuffix(d, "."+primaryDomain) {
				nested = append(nested, d)
			}
		}
	}
	return nested
}

// underAny reports whether domain is one of parents or a subdomain of one.
func underAny(domain string, parents []string) bool {
	for _, p := range parents {
		if domain == p || strings.HasSuffix(domain, "."+p) {
			return true
		}
	}
	return false
}
