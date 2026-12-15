// Package grouping manages site groups: a main site that owns a base domain and
// one or more secondary sites that each occupy a chosen subdomain label of that
// base domain (e.g. astrolov.test + admin.astrolov.test). A secondary is a fully
// independent site; grouping only computes its primary domain as
// <label>.<main-domain> and drives the same nginx/cert/env regeneration the
// domain commands use. nginx routes the exact subdomain to the secondary over
// the main's *.<domain> wildcard, the identical mechanism worktree subdomains
// rely on.
package grouping

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"

	"github.com/geodro/lerd/internal/certs"
	"github.com/geodro/lerd/internal/config"
	"github.com/geodro/lerd/internal/envfile"
	gitpkg "github.com/geodro/lerd/internal/git"
	"github.com/geodro/lerd/internal/podman"
	"github.com/geodro/lerd/internal/siteops"
	"github.com/geodro/lerd/internal/webserver"
)

// ComputeSecondaryDomain returns the domain a secondary occupies on the group
// main's base domain.
func ComputeSecondaryDomain(mainPrimary, label string) string {
	return label + "." + mainPrimary
}

// ValidateLabel checks that label is a non-empty, DNS-safe subdomain label in
// its canonical form (lowercase, no transformation needed). It reuses the same
// sanitiser worktree branches go through so a label can never collide with a
// reserved name or produce an invalid host.
func ValidateLabel(label string) error {
	if label == "" {
		return fmt.Errorf("subdomain label cannot be empty")
	}
	if gitpkg.SanitizeBranch(label) != label {
		return fmt.Errorf("subdomain label %q is not a valid host label (use lowercase letters, digits and hyphens)", label)
	}
	return nil
}

// RefuseProjectApp stops a group edit on a project's app, whose group and
// domain its project's root .lerd.yaml decides.
func RefuseProjectApp(sites ...*config.Site) error {
	for _, s := range sites {
		if s != nil && s.Project != "" {
			return fmt.Errorf("site %q is an app of project %q, whose root .lerd.yaml sets its domain; edit apps: there and run lerd link at the project's root", s.Name, s.Project)
		}
	}
	return nil
}

// AssignSecondary groups an existing site under main as a secondary occupying
// the given subdomain label. The secondary's old standalone domain is replaced
// by <label>.<main-primary>. main is promoted to a group main on first use.
// When shareDB is true the secondary's DB_DATABASE is pointed at the main's
// database instead of keeping its own. If regeneration fails the registry is
// rolled back so the site doesn't end up grouped with no serving vhost.
func AssignSecondary(main, secondary *config.Site, label string, shareDB bool) error {
	if main.Name == secondary.Name {
		return fmt.Errorf("a site cannot be grouped under itself")
	}
	if err := ValidateLabel(label); err != nil {
		return err
	}
	if main.IsGroupSecondary() {
		return fmt.Errorf("site %q is itself a secondary of group %q and cannot be a group main", main.Name, main.Group)
	}
	if secondary.IsGroupSecondary() {
		return fmt.Errorf("site %q is already grouped under %q", secondary.Name, secondary.Group)
	}

	reg, err := config.LoadSites()
	if err != nil {
		return err
	}
	if secondary.IsGroupMain() && groupHasSecondaries(reg, secondary.Name) {
		return fmt.Errorf("site %q is a group main with its own secondaries; groups are only one level deep", secondary.Name)
	}

	newDomain := ComputeSecondaryDomain(main.PrimaryDomain(), label)
	if owner := domainOwner(reg, newDomain); owner != nil && owner.Name != secondary.Name {
		return fmt.Errorf("domain %s is already used by site %q", newDomain, owner.Name)
	}
	if siblingLabelUsed(reg, main.Name, label, secondary.Name) {
		return fmt.Errorf("another secondary in group %q already uses the subdomain %q", main.Name, label)
	}
	if err := mainLabelFree(main, label); err != nil {
		return err
	}

	if shareDB {
		if err := sharableDatabases(main, secondary); err != nil {
			return err
		}
	}

	mainPromoted := false
	if main.Group == "" {
		main.Group = main.Name
		if err := config.AddSite(*main); err != nil {
			return fmt.Errorf("promoting %q to group main: %w", main.Name, err)
		}
		mainPromoted = true
	}

	orig := snapshot(secondary)
	oldPrimary := secondary.PrimaryDomain()
	secondary.Group = main.Group
	secondary.GroupSubdomain = label
	secondary.GroupSharedDB = shareDB
	secondary.Domains = []string{newDomain}
	// A secured main serves "<main> *.<main>", so an HTTP-only secondary would
	// have no 443 block and the wildcard would answer its subdomain instead.
	inheritedSecured := main.Secured && !secondary.Secured
	if inheritedSecured {
		secondary.Secured = true
	}
	if err := config.AddSite(*secondary); err != nil {
		return fmt.Errorf("updating site registry: %w", err)
	}
	if err := regenerateSecondary(secondary, oldPrimary); err != nil {
		rollbackSecondary(orig, newDomain)
		if mainPromoted {
			main.Group = ""
			_ = config.AddSite(*main)
		}
		return fmt.Errorf("grouping %q: %w", secondary.Name, err)
	}
	// Commit the inherited HTTPS intent so a dns disable/enable round trip
	// restores it from .lerd.yaml rather than relying on the repair pass.
	if inheritedSecured {
		_ = config.SetProjectSecured(secondary.Path, true)
	}
	if shareDB {
		applySharedDBEnv(secondary, MainDBName(main))
	}
	return nil
}

// SetSecondarySharedDB toggles whether a grouped secondary shares the group
// main's database. Turning it on rewrites the secondary's DB_DATABASE to the
// main's; turning it off restores the secondary's own database name.
func SetSecondarySharedDB(secondary *config.Site, shareDB bool) error {
	if !secondary.IsGroupSecondary() {
		return fmt.Errorf("site %q is not a grouped secondary", secondary.Name)
	}
	if secondary.GroupSharedDB == shareDB {
		return nil
	}
	reg, err := config.LoadSites()
	if err != nil {
		return err
	}
	main := findGroupMain(reg, secondary.Group)
	if main == nil {
		return fmt.Errorf("group %q has no main site", secondary.Group)
	}
	if shareDB {
		if err := sharableDatabases(main, secondary); err != nil {
			return err
		}
	}
	secondary.GroupSharedDB = shareDB
	if err := config.AddSite(*secondary); err != nil {
		return fmt.Errorf("updating site registry: %w", err)
	}
	if shareDB {
		applySharedDBEnv(secondary, MainDBName(main))
	} else {
		applySharedDBEnv(secondary, config.SiteSlug(secondary.Name))
	}
	return nil
}

// sharableDatabases refuses a share when either site keeps its database in a
// file: its DB_DATABASE is a path, so a schema name written there points the
// app at a file that does not exist.
func sharableDatabases(main, secondary *config.Site) error {
	for _, s := range []*config.Site{main, secondary} {
		if usesFileDatabase(s.Path) {
			return fmt.Errorf("site %q keeps its database in a file, so the group cannot share one database", s.Name)
		}
	}
	return nil
}

// usesFileDatabase reports whether the site's .env names a driver no database
// engine serves, SQLite being the one in practice.
func usesFileDatabase(path string) bool {
	v := envfile.ReadKey(filepath.Join(path, ".env"), "DB_CONNECTION")
	return v != "" && !config.IsServerDBDriver(v)
}

// MainDBName returns the database a shared-DB secondary should use: the one the
// main's env file names if it passes the name check (it reaches {{site}} in
// shell commands), else the main's db.database, else its slug.
func MainDBName(main *config.Site) string {
	binding := config.DBEnvBindingFor(main.Path)
	if db := binding.Database(envfile.Reader(filepath.Join(main.Path, binding.File), binding.Format)); config.ValidateDatabaseName(db) == nil {
		return db
	}
	if pc, err := config.LoadProjectConfig(main.Path); err == nil && pc.DB.Database != "" {
		return pc.DB.Database
	}
	return config.SiteSlug(main.Name)
}

// SharedDBNameFor returns the database name a site should use when it is a
// shared-DB group secondary, and whether that override applies. The env setup
// path consults this so it never resets a shared secondary back to its own DB.
func SharedDBNameFor(s *config.Site) (string, bool) {
	if s == nil || !s.IsGroupSecondary() || !s.GroupSharedDB {
		return "", false
	}
	reg, err := config.LoadSites()
	if err != nil {
		return "", false
	}
	main := findGroupMain(reg, s.Group)
	if main == nil {
		return "", false
	}
	return MainDBName(main), true
}

// applySharedDBEnv rewrites DB_DATABASE in the secondary's .env, but only when
// the file already declares it (a site with no database is left untouched).
// Its worktrees sharing that database follow; an isolated one keeps its own.
func applySharedDBEnv(secondary *config.Site, dbName string) {
	envPath := filepath.Join(secondary.Path, ".env")
	old := envfile.ReadKey(envPath, "DB_DATABASE")
	if old == "" || usesFileDatabase(secondary.Path) {
		return
	}
	change := map[string]string{"DB_DATABASE": dbName}
	if err := envfile.ApplyUpdates(envPath, change); err != nil {
		fmt.Fprintf(os.Stderr, "lerd: updating DB_DATABASE for %s: %v\n", secondary.Name, err)
		return
	}
	worktrees, _ := gitpkg.DetectWorktrees(secondary.Path, secondary.PrimaryDomain())
	for _, wt := range worktrees {
		wtEnv := filepath.Join(wt.Path, ".env")
		carried := envfile.CarriedValues(envfile.ReadValues(wtEnv), map[string]string{"DB_DATABASE": old}, change)
		if len(carried) == 0 {
			continue
		}
		if err := envfile.ApplyUpdates(wtEnv, carried); err != nil {
			fmt.Fprintf(os.Stderr, "lerd: updating DB_DATABASE for worktree %s of %s: %v\n", wt.Branch, secondary.Name, err)
		}
	}
}

// UnassignSecondary removes a secondary from its group, restoring a standalone
// domain derived from its directory name. When the group main is left with no
// secondaries its group key is cleared too.
func UnassignSecondary(secondary *config.Site) error {
	if !secondary.IsGroupSecondary() {
		return fmt.Errorf("site %q is not a grouped secondary", secondary.Name)
	}
	group := secondary.Group
	oldPrimary := secondary.PrimaryDomain()
	wasSharedDB := secondary.GroupSharedDB

	reg, err := config.LoadSites()
	if err != nil {
		return err
	}
	_, standalone := siteops.SiteNameAndDomain(filepath.Base(secondary.Path), config.EffectiveTLD())
	if owner := domainOwner(reg, standalone); owner != nil && owner.Name != secondary.Name {
		return fmt.Errorf("cannot restore standalone domain: %s is already used by site %q", standalone, owner.Name)
	}

	orig := snapshot(secondary)
	secondary.Group = ""
	secondary.GroupSubdomain = ""
	secondary.GroupSharedDB = false
	secondary.Domains = []string{standalone}
	if err := config.AddSite(*secondary); err != nil {
		return fmt.Errorf("updating site registry: %w", err)
	}
	if err := regenerateSecondary(secondary, oldPrimary); err != nil {
		rollbackSecondary(orig, standalone)
		return fmt.Errorf("ungrouping %q: %w", secondary.Name, err)
	}
	if wasSharedDB {
		applySharedDBEnv(secondary, config.SiteSlug(secondary.Name))
	}
	return clearMainIfEmpty(group)
}

// SetSecondaryLabel changes the subdomain a secondary occupies on its group
// main's base domain.
func SetSecondaryLabel(secondary *config.Site, newLabel string) error {
	if !secondary.IsGroupSecondary() {
		return fmt.Errorf("site %q is not a grouped secondary", secondary.Name)
	}
	if err := ValidateLabel(newLabel); err != nil {
		return err
	}
	if newLabel == secondary.GroupSubdomain {
		return nil
	}
	reg, err := config.LoadSites()
	if err != nil {
		return err
	}
	main := findGroupMain(reg, secondary.Group)
	if main == nil {
		return fmt.Errorf("group %q has no main site", secondary.Group)
	}
	newDomain := ComputeSecondaryDomain(main.PrimaryDomain(), newLabel)
	if owner := domainOwner(reg, newDomain); owner != nil && owner.Name != secondary.Name {
		return fmt.Errorf("domain %s is already used by site %q", newDomain, owner.Name)
	}
	if siblingLabelUsed(reg, secondary.Group, newLabel, secondary.Name) {
		return fmt.Errorf("another secondary in group %q already uses the subdomain %q", secondary.Group, newLabel)
	}
	if err := mainLabelFree(main, newLabel); err != nil {
		return err
	}

	orig := snapshot(secondary)
	oldPrimary := secondary.PrimaryDomain()
	secondary.GroupSubdomain = newLabel
	secondary.Domains = []string{newDomain}
	if err := config.AddSite(*secondary); err != nil {
		return fmt.Errorf("updating site registry: %w", err)
	}
	if err := regenerateSecondary(secondary, oldPrimary); err != nil {
		rollbackSecondary(orig, newDomain)
		return fmt.Errorf("relabelling %q: %w", secondary.Name, err)
	}
	return nil
}

// CascadeMainDomainChange recomputes every secondary's domain against the group
// main's current primary domain and regenerates each. Call it after the main's
// own domain has changed (e.g. via a domain edit) so the subdomains follow.
func CascadeMainDomainChange(main *config.Site) error {
	if !main.IsGroupMain() {
		return nil
	}
	reg, err := config.LoadSites()
	if err != nil {
		return err
	}
	mainPrimary := main.PrimaryDomain()
	var firstErr error
	for _, s := range reg.Sites {
		if s.Group != main.Group || !s.IsGroupSecondary() {
			continue
		}
		sec := s
		oldPrimary := sec.PrimaryDomain()
		newDomain := ComputeSecondaryDomain(mainPrimary, sec.GroupSubdomain)
		if newDomain == oldPrimary {
			continue
		}
		sec.Domains = []string{newDomain}
		if err := config.AddSite(sec); err != nil && firstErr == nil {
			firstErr = err
			continue
		}
		if err := regenerateSecondary(&sec, oldPrimary); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

// DissolveGroup ungroups every secondary in the group, restoring standalone
// domains, then clears the main's group key.
func DissolveGroup(group string) error {
	reg, err := config.LoadSites()
	if err != nil {
		return err
	}
	var firstErr error
	for _, s := range reg.Sites {
		if s.Group == group && s.IsGroupSecondary() {
			sec := s
			if err := UnassignSecondary(&sec); err != nil && firstErr == nil {
				firstErr = err
			}
		}
	}
	if err := clearMainIfEmpty(group); err != nil && firstErr == nil {
		firstErr = err
	}
	return firstErr
}

// mainLabelFree refuses a label the main site already serves on: a git
// worktree's subdomain or one of its workers' proxy subdomains.
func mainLabelFree(main *config.Site, label string) error {
	if taken, err := WorktreeLabelTaken(main, label); err != nil {
		return err
	} else if taken {
		return fmt.Errorf("the main site %q has a git worktree using the subdomain %q; pick another label", main.Name, label)
	}
	if slices.Contains(config.WorkerSubdomainHosts(*main), ComputeSecondaryDomain(main.PrimaryDomain(), label)) {
		return fmt.Errorf("the main site %q serves a worker on the subdomain %q; pick another label", main.Name, label)
	}
	if slices.Contains(main.DeclaredInstanceDomains(), ComputeSecondaryDomain(main.PrimaryDomain(), label)) {
		return fmt.Errorf("the main site %q has an instance on the subdomain %q; pick another label", main.Name, label)
	}
	return nil
}

// WorktreeLabelTaken reports whether the main site has an active git worktree
// whose subdomain would collide with the given label.
func WorktreeLabelTaken(main *config.Site, label string) (bool, error) {
	wts, err := gitpkg.DetectWorktrees(main.Path, main.PrimaryDomain())
	if err != nil {
		return false, err
	}
	newDomain := ComputeSecondaryDomain(main.PrimaryDomain(), label)
	for _, wt := range wts {
		if wt.Branch == label || wt.Domain == newDomain {
			return true, nil
		}
	}
	return false, nil
}

// Indirection points so the regeneration order can be asserted without mkcert
// or nginx on the box.
var (
	reissueCertFn     = certs.ReissueCertForWorktree
	regenerateVhostFn = siteops.RegenerateSiteVhost
)

// regenerateSecondary mirrors the proven domain-edit regeneration sequence:
// sync .lerd.yaml, issue the cert when secured, regenerate the vhost (renaming
// on primary change), rewrite container hosts, reload nginx and sync .env.
// It is a package var so tests can stub out the heavy filesystem/container side
// effects and assert on registry state alone.
var regenerateSecondary = func(secondary *config.Site, oldPrimary string) error {
	syncSecondaryProjectDomains(secondary, oldPrimary)
	// Before the vhost that references it: a secondary securing for the first
	// time has no cert, and an SSL vhost pointing at a missing file makes the
	// next nginx start fail for every site, not just this one.
	if secondary.Secured {
		if err := reissueCertFn(*secondary); err != nil {
			return fmt.Errorf("issuing certificate for %s: %w", secondary.PrimaryDomain(), err)
		}
	}
	if err := regenerateVhostFn(secondary, oldPrimary); err != nil {
		return err
	}
	_ = podman.WriteContainerHosts()
	if err := webserver.Reload(); err != nil && !errors.Is(err, webserver.ErrNotRunning) {
		fmt.Fprintf(os.Stderr, "lerd: reloading nginx: %v\n", err)
	}
	if err := siteops.SyncEnvIfPrimaryChanged(secondary, oldPrimary); err != nil {
		fmt.Fprintf(os.Stderr, "lerd: syncing .env to new primary domain: %v\n", err)
	}
	// The instances' values carry the domain and scheme, as the .env does.
	config.RefreshInstanceValues(secondary)
	return nil
}

// syncSecondaryProjectDomains mirrors the secondary's registry domains into its
// .lerd.yaml, dropping the old primary: grouping replaces the standalone domain
// rather than adding to it, so the replaced domain must not be left behind to
// re-register on a future link.
func syncSecondaryProjectDomains(secondary *config.Site, oldPrimary string) {
	_ = config.ReplaceProjectDomain(secondary.Path, secondary.Domains, oldPrimary, config.EffectiveTLD())
}

// snapshot deep-copies a site so it can be restored verbatim on rollback.
func snapshot(s *config.Site) config.Site {
	cp := *s
	cp.Domains = append([]string(nil), s.Domains...)
	return cp
}

// rollbackSecondary best-effort restores a secondary to orig after a failed
// regeneration: it re-persists the original record and regenerates the original
// vhost (failedPrimary is the half-applied domain whose vhost must be replaced).
func rollbackSecondary(orig config.Site, failedPrimary string) {
	s := orig
	if err := config.AddSite(s); err != nil {
		fmt.Fprintf(os.Stderr, "lerd: rolling back %s in registry: %v\n", orig.Name, err)
		return
	}
	if err := regenerateSecondary(&s, failedPrimary); err != nil {
		fmt.Fprintf(os.Stderr, "lerd: rolling back %s vhost: %v\n", orig.Name, err)
	}
}

// domainOwner returns the registered site that owns domain, or nil if free.
func domainOwner(reg *config.SiteRegistry, domain string) *config.Site {
	for i := range reg.Sites {
		if reg.Sites[i].HasDomain(domain) {
			s := reg.Sites[i]
			return &s
		}
	}
	return nil
}

func siblingLabelUsed(reg *config.SiteRegistry, group, label, exceptName string) bool {
	for _, s := range reg.Sites {
		if s.Name == exceptName {
			continue
		}
		if s.Group == group && s.IsGroupSecondary() && s.GroupSubdomain == label {
			return true
		}
	}
	return false
}

func groupHasSecondaries(reg *config.SiteRegistry, group string) bool {
	for _, s := range reg.Sites {
		if s.Group == group && s.IsGroupSecondary() {
			return true
		}
	}
	return false
}

func findGroupMain(reg *config.SiteRegistry, group string) *config.Site {
	for _, s := range reg.Sites {
		if s.Group == group && s.IsGroupMain() {
			m := s
			return &m
		}
	}
	return nil
}

// clearMainIfEmpty loads a fresh registry (it runs after mutations) and clears
// the main's group key when no secondaries remain in the group.
func clearMainIfEmpty(group string) error {
	if group == "" {
		return nil
	}
	reg, err := config.LoadSites()
	if err != nil {
		return err
	}
	var main *config.Site
	for _, s := range reg.Sites {
		if s.Group == group && s.IsGroupSecondary() {
			return nil // still has secondaries
		}
		if s.Group == group && s.IsGroupMain() {
			m := s
			main = &m
		}
	}
	if main == nil {
		return nil
	}
	main.Group = ""
	return config.AddSite(*main)
}
