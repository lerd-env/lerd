package siteops

import (
	"fmt"
	"os"
	"strings"

	"github.com/geodro/lerd/internal/config"
	gitpkg "github.com/geodro/lerd/internal/git"
)

// WorktreeDomain is the domain of the site, or of its worktree on branch: the one
// place "branch -> {label}.{primary}" is resolved, so the CLI and MCP cannot
// drift from where the daemon serves it.
func WorktreeDomain(site *config.Site, branch string) (string, error) {
	if branch == "" {
		return site.PrimaryDomain(), nil
	}
	wts, err := gitpkg.DetectWorktrees(site.Path, site.PrimaryDomain())
	if err != nil {
		return "", fmt.Errorf("detecting worktrees: %w", err)
	}
	for _, wt := range wts {
		if wt.Branch == branch {
			return wt.Domain, nil
		}
	}
	return "", fmt.Errorf("no worktree for branch %q on %s", branch, site.Name)
}

// WorktreeDomainOr is WorktreeDomain, or the branch's own subdomain for a
// worktree git does not list.
func WorktreeDomainOr(site *config.Site, branch string) string {
	if d, err := WorktreeDomain(site, branch); err == nil {
		return d
	}
	return branch + "." + site.PrimaryDomain()
}

// RealignWorktreeDomains follows the worktrees whose address an instance took
// or gave back: it drops the old vhost and moves the nginx override and env URL.
func RealignWorktreeDomains(site *config.Site) []string {
	wts, _ := gitpkg.DetectWorktrees(site.Path, site.PrimaryDomain())
	entries, err := os.ReadDir(config.NginxConfD())
	if len(wts) == 0 || err != nil {
		return nil
	}
	served := map[string]bool{}
	for _, e := range entries {
		served[e.Name()] = true
	}
	var keep []string
	var moved []gitpkg.Worktree
	for _, wt := range wts {
		keep = append(keep, wt.Domain)
		// A worktree without a vhost yet is a new one or one that moved here.
		if !served[wt.Domain+".conf"] {
			moved = append(moved, wt)
		}
	}
	if len(moved) == 0 {
		return nil
	}
	removed := RemoveWorktreeVhosts(site.PrimaryDomain(), keep...)
	var warnings []string
	for _, wt := range moved {
		for _, old := range removed {
			label := strings.TrimSuffix(old, "."+site.PrimaryDomain())
			if label != wt.Branch && !strings.HasPrefix(label, wt.Branch+"-wt") {
				continue
			}
			for _, scope := range nginxScopes {
				if err := moveFile(CustomNginxPath(old, scope), CustomNginxPath(wt.Domain, scope), false); err != nil {
					warnings = append(warnings, fmt.Sprintf("worktree %s: moving its nginx override: %v", wt.Branch, err))
				}
			}
			warnings = append(warnings, fmt.Sprintf("worktree %s now answers on %s, no longer on %s", wt.Branch, wt.Domain, old))
		}
		if err := gitpkg.SyncWorktreeURL(site.Path, wt.Path, wt.Domain, site.Secured); err != nil {
			warnings = append(warnings, fmt.Sprintf("worktree %s: updating its env: %v", wt.Branch, err))
		}
	}
	return warnings
}

// CheckoutDomain is WorktreeDomain for a config.CheckoutKey, which may name an
// instance: its own domain, or the one it answers on in the worktree.
func CheckoutDomain(site *config.Site, key string) (string, error) {
	branch, instance := config.SplitCheckoutKey(key)
	domain, err := WorktreeDomain(site, branch)
	if err != nil || instance == "" {
		return domain, err
	}
	inst, err := site.Instance(instance)
	if err != nil {
		return "", err
	}
	if branch != "" {
		inst = site.WorktreeInstance(inst, branch)
	}
	return inst.PrimaryDomain(), nil
}

// SiteForDomain resolves a domain to the site that owns it, accepting both a
// registered domain (primary/alias) and a worktree's subdomain. Worktree
// overrides are keyed by the worktree's full domain (custom.d/{wt}.conf), so
// the per-site nginx endpoints must recognise those too; the worktree is
// confirmed against live git detection so an arbitrary subdomain can't be used
// to reach outside custom.d.
func SiteForDomain(domain string) (*config.Site, error) {
	if site, err := config.FindSiteByDomain(domain); err == nil {
		return site, nil
	}
	reg, err := config.LoadSites()
	if err != nil {
		return nil, err
	}
	for i := range reg.Sites {
		s := &reg.Sites[i]
		primary := s.PrimaryDomain()
		if !strings.HasSuffix(domain, "."+primary) {
			continue
		}
		wts, err := gitpkg.DetectWorktrees(s.Path, primary)
		if err != nil {
			continue
		}
		for _, wt := range wts {
			if wt.Domain == domain {
				return s, nil
			}
		}
	}
	return nil, fmt.Errorf("site with domain %q not found", domain)
}
