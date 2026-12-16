package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/geodro/lerd/internal/certs"
	"github.com/geodro/lerd/internal/config"
	"github.com/geodro/lerd/internal/feedback"
	gitpkg "github.com/geodro/lerd/internal/git"
	"github.com/geodro/lerd/internal/siteops"
	"github.com/geodro/lerd/internal/webserver"
)

// sitesWithTLD returns the names of registered sites that have at least one
// domain ending in "."+oldTLD, in registry order. Used to drive the install
// migration prompt when the user flips dns.enabled or otherwise picks a new
// TLD: only sites whose stored domains still carry the previous TLD are
// candidates for rewrite.
func sitesWithTLD(oldTLD string) []string {
	suffix := "." + oldTLD
	reg, err := config.LoadSites()
	if err != nil || reg == nil {
		return nil
	}
	var names []string
	for _, s := range reg.Sites {
		for _, d := range s.Domains {
			if strings.HasSuffix(d, suffix) {
				names = append(names, s.Name)
				break
			}
		}
	}
	return names
}

// projectWantsHTTPS reports whether the site's committed .lerd.yaml records
// HTTPS intent. It is the record the DNS re-enable migration restores from; a
// missing or unreadable file means no intent, so the site stays plain HTTP.
func projectWantsHTTPS(dir string) bool {
	cfg, err := config.LoadProjectConfig(dir)
	if err != nil || cfg == nil {
		return false
	}
	return cfg.Secured
}

// migrateSiteTLD rewrites every site's domain suffix from oldTLD to newTLD,
// removes stale nginx vhost confs at the previous primary-domain paths, and
// updates each site's .env APP_URL (plus Vite/Reverb keys) via
// config.SyncSiteURL. When forceUnsecure is true (DNS being disabled,
// so HTTPS is unavailable) the site's registry Secured flag is flipped off so
// the regen pass writes plain HTTP vhosts, but the project's committed HTTPS
// intent in .lerd.yaml is left intact. When forceUnsecure is false (DNS being
// enabled) each site's Secured flag is restored from that intent, so a
// disable/enable round trip returns previously secured sites to https.
//
// Returns the list of sites that were actually mutated. Errors on individual
// sites are printed but do not stop the migration: a partial rename is still
// preferable to leaving the user halfway between two TLDs.
func migrateSiteTLD(oldTLD, newTLD string, forceUnsecure bool) []string {
	if oldTLD == "" || newTLD == "" || oldTLD == newTLD {
		return nil
	}
	oldSuffix := "." + oldTLD
	newSuffix := "." + newTLD
	// An instance's declared domains take the configured TLD, so it moves first
	// for the certificates and vhosts below; the caller saves it again.
	if cfg, err := config.LoadGlobal(); err == nil {
		cfg.DNS.TLD = newTLD
		if err := config.SaveGlobal(cfg); err != nil {
			fmt.Printf("    WARN: saving TLD .%s: %v\n", newTLD, err)
		}
	}

	reg, err := config.LoadSites()
	if err != nil || reg == nil {
		return nil
	}

	var changed []string
	for _, s := range reg.Sites {
		oldPrimary := s.PrimaryDomain()
		rewrote := false
		newDomains := make([]string, len(s.Domains))
		for i, d := range s.Domains {
			if strings.HasSuffix(d, oldSuffix) {
				newDomains[i] = strings.TrimSuffix(d, oldSuffix) + newSuffix
				rewrote = true
			} else {
				newDomains[i] = d
			}
		}
		if !rewrote {
			continue
		}

		// Capture worktrees against the OLD primary so we can identify
		// their stale conf files before mutating the site.
		worktrees, _ := gitpkg.DetectWorktrees(s.Path, oldPrimary)

		s.Domains = newDomains
		// Registry flag off while DNS is down; on re-enable restore HTTPS from
		// the committed .lerd.yaml intent, or the registry-recorded pre-disable
		// state for a site with no .lerd.yaml, so the round trip is lossless.
		if forceUnsecure {
			s.SecuredBeforeDNSOff = s.Secured
			s.Secured = false
		} else {
			s.Secured = projectWantsHTTPS(s.Path) || s.SecuredBeforeDNSOff
			s.SecuredBeforeDNSOff = false
		}
		if err := config.AddSite(s); err != nil {
			fmt.Printf("    WARN: %s: persist domains: %v\n", s.Name, err)
			continue
		}

		removeStaleVhosts(oldPrimary)
		newPrimary := s.PrimaryDomain()
		// The hand-authored override is keyed by primary domain, so a TLD
		// rewrite would orphan it just like a UI domain rename does.
		if oldPrimary != newPrimary {
			if err := siteops.MoveCustomNginxConfig(oldPrimary, newPrimary); err != nil {
				fmt.Printf("    WARN: %s: migrate custom nginx override: %v\n", s.Name, err)
			}
		}
		// Only mirror a proxy config for sites the registry records as
		// host-proxy; a PHP site with a stray proxy block in .lerd.yaml must
		// still get PHP worktree vhosts, not reverse-proxy ones.
		var wtProxy *config.ProxyConfig
		if s.IsHostProxy() {
			wtProxy = parentProxyConfig(s)
		}
		migrateWorktreeVhosts(s.Path, worktrees, newPrimary, s.PHPVersion, s.Name, s.Secured, wtProxy)

		// Reissue the parent cert under the NEW primary so wildcard SANs
		// cover the renamed worktree subdomains. Without this, SSL
		// handshakes to branch.<newPrimary> fail because the old cert's
		// SANs still reference the old TLD. Skip when forceUnsecure flips
		// the site to plain HTTP — old certs go through removeStaleCerts.
		if s.Secured {
			if err := certs.ReissueCertForWorktree(s); err != nil {
				fmt.Printf("    WARN: %s: reissue cert: %v\n", s.Name, err)
			}
		}
		// Clean up the old cert files at the previous primary so the
		// certs dir doesn't accumulate stale entries. Mirrors the
		// nginx-vhost removeStaleVhosts path above.
		if forceUnsecure || oldPrimary != newPrimary {
			removeStaleCerts(oldPrimary)
		}

		scheme := "http"
		if s.Secured {
			scheme = "https"
		}
		if err := config.SyncSiteURL(s.Path, newPrimary, s.Secured); err != nil {
			fmt.Printf("    WARN: %s: update .env: %v\n", s.Name, err)
		}
		_ = config.SyncProjectDomains(s.Path, s.Domains, newTLD)
		RefreshInstanceValues(&s)

		feedback.Note(fmt.Sprintf("%s: %s → %s://%s", s.Name, oldPrimary, scheme, newPrimary))
		changed = append(changed, s.Name)
	}
	return changed
}

// adjustSitesSecuredForDNS tracks DNS availability for sites on a preserved
// (custom) TLD without renaming: disabling drops to http (certs and worktree
// vhosts follow), enabling restores HTTPS from .lerd.yaml or the recorded state.
func adjustSitesSecuredForDNS(tld string, enabling bool) {
	reg, err := config.LoadSites()
	if err != nil || reg == nil {
		return
	}
	// regenWorktrees rewrites a site's worktree vhosts at the unchanged primary
	// with the site's current secured state (http vs ssl), so a worktree tracks
	// the parent's HTTPS flip instead of pointing at a removed wildcard cert.
	regenWorktrees := func(s config.Site) {
		worktrees, _ := gitpkg.DetectWorktrees(s.Path, s.PrimaryDomain())
		if len(worktrees) == 0 {
			return
		}
		var wtProxy *config.ProxyConfig
		if s.IsHostProxy() {
			wtProxy = parentProxyConfig(s)
		}
		migrateWorktreeVhosts(s.Path, worktrees, s.PrimaryDomain(), s.PHPVersion, s.Name, s.Secured, wtProxy)
	}
	suffix := "." + tld
	for _, s := range reg.Sites {
		onTLD := false
		for _, d := range s.Domains {
			if strings.HasSuffix(d, suffix) {
				onTLD = true
				break
			}
		}
		if !onTLD {
			continue
		}
		if enabling {
			if s.Secured || !(projectWantsHTTPS(s.Path) || s.SecuredBeforeDNSOff) {
				if s.SecuredBeforeDNSOff {
					s.SecuredBeforeDNSOff = false
					_ = config.AddSite(s)
				}
				continue
			}
			s.Secured = true
			s.SecuredBeforeDNSOff = false
			if err := config.AddSite(s); err != nil {
				fmt.Printf("    WARN: %s: restore HTTPS: %v\n", s.Name, err)
				continue
			}
			if err := certs.ReissueCertForWorktree(s); err != nil {
				fmt.Printf("    WARN: %s: reissue cert: %v\n", s.Name, err)
			}
			_ = config.SyncSiteURL(s.Path, s.PrimaryDomain(), true)
			config.RefreshInstanceValues(&s)
			regenWorktrees(s)
			feedback.Note(fmt.Sprintf("%s: restored %s", s.Name, config.SiteURL(s.PrimaryDomain(), true)))
		} else {
			if !s.Secured {
				continue
			}
			s.SecuredBeforeDNSOff = true
			s.Secured = false
			if err := config.AddSite(s); err != nil {
				fmt.Printf("    WARN: %s: drop HTTPS: %v\n", s.Name, err)
				continue
			}
			removeStaleCerts(s.PrimaryDomain())
			_ = config.SyncSiteURL(s.Path, s.PrimaryDomain(), false)
			config.RefreshInstanceValues(&s)
			regenWorktrees(s)
			feedback.Note(fmt.Sprintf("%s: dropped to %s (HTTPS unavailable with DNS off)", s.Name, config.SiteURL(s.PrimaryDomain(), false)))
		}
	}
}

// migrateWorktreeVhosts removes each worktree's stale vhost confs (built from
// its old <branch>.<oldPrimary> domain), regenerates a fresh vhost at the new
// <branch>.<newPrimary> domain, and rewrites the worktree's .env APP_URL.
// Worktree errors are warnings, not fatal; the parent site rename has already
// landed and partial worktree state is preferable to abandoning the migration.
func migrateWorktreeVhosts(sitePath string, worktrees []gitpkg.Worktree, newPrimary, phpVersion, siteName string, secured bool, proxy *config.ProxyConfig) {
	for _, wt := range worktrees {
		removeStaleVhosts(wt.Domain)
		newWTDomain := wt.Label + "." + newPrimary
		// Host-proxy worktrees keep their dev server (the unit is keyed by site
		// and branch, not domain); only the proxy vhost domain changes. Mirror
		// the parent's proxy config rather than the worktree's .lerd.yaml, which
		// the worktree checkout often doesn't have.
		if proxy != nil {
			port := WorktreeHostPort(siteName, proxy.Port, wt.Path, hostProxyPortEnvKey(proxy))
			if err := webserver.ApplyHostProxyWorktree(newWTDomain, wt.Path, newPrimary, port, proxy.SSL, secured); err != nil {
				fmt.Printf("    WARN: worktree %s: regenerate vhost: %v\n", wt.Branch, err)
			}
			if err := gitpkg.SyncWorktreeURL(sitePath, wt.Path, newWTDomain, secured); err != nil {
				fmt.Printf("    WARN: worktree %s: update .env: %v\n", wt.Branch, err)
			}
			continue
		}
		effectivePHP := config.WorktreePHPVersion(wt.Path, phpVersion)
		err := webserver.ApplyWorktree(newWTDomain, wt.Path, effectivePHP, newPrimary, siteName, wt.Branch, secured)
		if err != nil {
			fmt.Printf("    WARN: worktree %s: regenerate vhost: %v\n", wt.Branch, err)
		}
		if err := gitpkg.SyncWorktreeURL(sitePath, wt.Path, newWTDomain, secured); err != nil {
			fmt.Printf("    WARN: worktree %s: update .env: %v\n", wt.Branch, err)
		}
	}
}

// removeStaleVhosts deletes every vhost of the old domain, worker subdomains
// included, so the next regen pass has no two vhosts competing for the same
// upstream. Errors are swallowed: missing files are the common case.
func removeStaleVhosts(oldDomain string) {
	if oldDomain == "" {
		return
	}
	_ = webserver.RemoveSite(oldDomain)
}

// removeStaleCerts deletes the .crt and .key for a site whose TLS state was
// flipped off as part of the migration (HTTPS unavailable in disabled-DNS
// mode). Mirrors the cleanup UnsecureSite does but for the OLD primary so we
// do not leave dead cert files under the previous TLD on disk.
func removeStaleCerts(oldDomain string) {
	if oldDomain == "" {
		return
	}
	dir := filepath.Join(config.CertsDir(), "sites")
	for _, ext := range []string{".crt", ".key"} {
		_ = os.Remove(filepath.Join(dir, oldDomain+ext))
	}
}
