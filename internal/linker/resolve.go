package linker

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/geodro/lerd/internal/config"
	gitpkg "github.com/geodro/lerd/internal/git"
	phpDet "github.com/geodro/lerd/internal/php"
	"github.com/geodro/lerd/internal/podman"
	"github.com/geodro/lerd/internal/siteops"
	"github.com/geodro/lerd/internal/store"
)

// Resolve decides everything about linking dir as a site without changing
// anything. It reads the directory, the project's .lerd.yaml and the site
// registry, and returns the plan Apply carries out. A plan whose Skip is set
// registers nothing.
func Resolve(dir string, cfg *config.GlobalConfig, p Policy) (*Plan, error) {
	plan := &Plan{Dir: dir}

	if parent, branch, ok := OwningWorktree(dir); ok {
		plan.Skip = SkipWorktree
		plan.WorktreeParent, plan.WorktreeBranch = parent, branch
		plan.SkipDetail = "the " + branch + " worktree of site " + parent.Name +
			"; worktrees inherit the parent's registration"
		return plan, nil
	}

	if p.SkipRegistered {
		if existing, err := config.FindSiteByPath(dir); err == nil && existing != nil {
			plan.Skip = SkipRegistered
			plan.SkipDetail = "already registered as " + existing.Name
			return plan, nil
		}
	}

	// A .lerd.yaml that does not parse used to be discarded whole and the link
	// carried on reporting success, with none of the project's declarations
	// applied and nothing said about why.
	proj, err := config.LoadProjectConfig(dir)
	if err != nil {
		return nil, fmt.Errorf("reading the project config: %w", err)
	}
	plan.Project = proj

	rawName := filepath.Base(dir)
	if p.Name != "" {
		rawName = p.Name
	} else if p.SiteName != "" {
		rawName = p.SiteName
	}
	baseName, _ := siteops.SiteNameAndDomain(rawName, cfg.DNS.TLD)
	name := FreeSiteName(baseName, dir)

	// One directory is one site. FreeSiteName already folds a re-link back onto
	// its own name, so a different name here means a second registration for a
	// path that already has one, which serves the project twice with duplicate
	// vhosts and workers. Symlinked spellings (/home vs /var/home on ostree
	// hosts) reach this the same way, since the lookup is canonical.
	if existing, err := config.FindSiteByPath(dir); err == nil && existing != nil && existing.Name != name {
		return nil, fmt.Errorf("this directory is already linked as %q — unlink it first to link it under another name", existing.Name)
	}

	kept, removed := ResolveDomains(desiredDomains(proj, p.Name, name, cfg.DNS.TLD), baseName, dir, cfg.DNS.TLD)
	plan.DroppedDomains = removed

	secured := false
	if p.Certs {
		secured = siteops.ResolveSecured(relinkSecured(dir), proj, cfg)
	}

	// A project in its own container or on a host dev server is proxied: no PHP and
	// no runtime to pick. Only a framework with a definition counts, as in lerd
	// start, so an unknown name cannot hide a container's custom_workers.
	proxy := config.ProjectProxyForLink(dir, proj)
	proxied := proj != nil && proj.Container != nil && proj.Container.Port > 0 || proxy != nil && proxy.Port > 0
	proxiedFramework := ""
	if proxied {
		proxiedFramework, _ = config.DetectFrameworkForDir(dir)
	}
	if proj != nil && proj.Container != nil && proj.Container.Port > 0 {
		plan.Mode = ModeCustomContainer
		plan.Site = keepRegistryState(dir, config.Site{
			Name:          name,
			Domains:       kept,
			Path:          dir,
			Secured:       secured,
			Framework:     proxiedFramework,
			ContainerPort: proj.Container.Port,
			ContainerSSL:  proj.Container.SSL,
		})
		return plan, nil
	}
	if proxy != nil && proxy.Port > 0 {
		plan.Mode = ModeHostProxy
		plan.ProxyCommand = proxy.Command
		plan.Proxy = proxy
		plan.Site = keepRegistryState(dir, config.Site{
			Name:        name,
			Domains:     kept,
			Path:        dir,
			Secured:     secured,
			Framework:   proxiedFramework,
			HostPort:    proxy.Port,
			HostSSL:     proxy.SSL,
			HostCommand: proxy.Command,
		})
		return plan, nil
	}

	framework, known := ResolveFramework(dir, p.Prompt != nil)
	if fw, ok := config.GetFrameworkForDir(framework, dir); ok && fw.DevServer != nil && (proj == nil || proj.Container == nil) {
		return nil, fmt.Errorf("%s is served by its own dev server, and .lerd.yaml declares no proxy or container for it: run `lerd init` first", fw.Label)
	}
	publicDir := ""
	switch {
	case proj != nil && proj.PublicDir != "":
		publicDir = proj.PublicDir
	case !known:
		publicDir = config.DetectPublicDir(dir)
	}

	plan.FrameworkLabel = framework
	if framework == "" {
		plan.FrameworkLabel = "unknown (public: " + publicDir + ")"
	}

	versions := siteops.DetectSiteVersions(dir, framework, cfg.PHP.DefaultVersion, cfg.Node.DefaultVersion)
	phpVersion, nodeVersion := versions.PHP, versions.Node
	if proj != nil && proj.PHPVersion != "" {
		phpVersion = phpDet.ClampToRange(proj.PHPVersion, versions.PHPMin, versions.PHPMax)
		if phpVersion != proj.PHPVersion {
			plan.PHPPinned, plan.PHPPinnedIn = proj.PHPVersion, ".lerd.yaml"
		}
	} else if pinned := phpVersionFilePin(dir); pinned != "" && pinned != phpVersion {
		// DetectSiteVersions already clamped it; only the report was missing.
		plan.PHPPinned, plan.PHPPinnedIn = pinned, ".php-version"
	}
	// A version the framework's range moved us off is worth reporting, and when
	// a better one could be installed the caller may offer to build it.
	if versions.PHPMin != "" || versions.PHPMax != "" {
		if unclamped, _ := phpDet.DetectVersion(dir); unclamped != phpVersion {
			plan.PHPMin, plan.PHPMax = versions.PHPMin, versions.PHPMax
			if p.ImageBuild {
				plan.PHPSuggestion = versions.SuggestedPHP
			}
		}
	}

	site := config.Site{
		Name:        name,
		Domains:     kept,
		Path:        dir,
		PHPVersion:  phpVersion,
		NodeVersion: nodeVersion,
		Secured:     secured,
		Framework:   framework,
		PublicDir:   publicDir,
	}

	// A committed runtime rehydrates the site on a re-link rather than resetting
	// it to FPM. FrankenPHP publishes no image below PHP 8.2, and normalizing the
	// version up would silently run a different PHP than the site reports, so an
	// unsupported version falls back to FPM instead.
	if proj != nil && proj.Runtime != "" {
		site.Runtime = proj.Runtime
		site.RuntimeWorker = proj.RuntimeWorker
		if site.IsFrankenPHP() && !config.IsFrankenPHPVersion(site.PHPVersion) {
			site.Runtime = ""
			site.RuntimeWorker = false
			plan.FrankenPHPDeclined = true
		}
	}

	// A container section with no port on a PHP project means the site is served
	// by fastcgi from its own image. The Containerfile's FROM line fixes the PHP
	// version, so the ini mounts match the image the container really runs.
	if proj != nil && proj.Container != nil && proj.Container.Port == 0 {
		site.Runtime = "fpm-custom"
		if v := podman.CustomFPMBaseVersion(dir, proj.Container); v != "" {
			site.PHPVersion = v
		}
	}

	plan.Site = keepRegistryState(dir, site)
	switch {
	case site.IsCustomFPM():
		plan.Mode = ModeCustomFPM
	case site.IsFrankenPHP():
		plan.Mode = ModeFrankenPHP
	default:
		plan.Mode = ModeFPM
	}
	return plan, nil
}

// keepRegistryState carries an existing site's entry forward onto the one this
// link just derived. A re-link re-reads the directory, and the directory is the
// authority on what it names below; everything else in the entry is state the
// registry alone holds, approved host commands and pinned ports among it, and
// rebuilding from scratch dropped all of it. Re-linking is the only way to
// re-check a site's framework, so that is what it used to cost to pick up a
// definition the store published after the site was linked.
//
// Starting from the existing entry and overwriting what was derived, rather
// than copying the state across field by field, is what keeps a field added to
// the registry later from being forgotten here.
func keepRegistryState(dir string, derived config.Site) config.Site {
	existing, err := config.FindSiteByPath(dir)
	if err != nil || existing == nil {
		return derived
	}
	site := *existing
	site.Name = derived.Name
	site.Domains = derived.Domains
	site.Path = derived.Path
	site.PHPVersion = derived.PHPVersion
	site.NodeVersion = derived.NodeVersion
	site.Secured = derived.Secured
	site.Framework = derived.Framework
	site.PublicDir = derived.PublicDir
	site.ContainerPort = derived.ContainerPort
	site.ContainerSSL = derived.ContainerSSL
	site.Runtime = derived.Runtime
	site.RuntimeWorker = derived.RuntimeWorker
	// A port moved off this same declared one stays moved: the server may be
	// running there, and the next start goes back once the declared one is free.
	if existing.HostPortMovedFrom == 0 || existing.HostPortMovedFrom != derived.HostPort {
		site.HostPort, site.HostPortMovedFrom = derived.HostPort, 0
	}
	site.HostSSL = derived.HostSSL
	site.HostCommand = derived.HostCommand
	// An unlink inside a parked directory tombstones the entry so the watcher
	// leaves it alone. An explicit link on that directory is the undo, and
	// carrying the flag forward left the site hidden with no way back but an
	// edit of sites.yaml (#1925).
	site.Ignored = false
	return site
}

// desiredDomains builds the domain list to attempt, before conflict filtering.
// A .lerd.yaml domains list wins over the generated one, and an explicitly
// requested name is forced to the front so it becomes the primary domain.
func desiredDomains(proj *config.ProjectConfig, requested, name, tld string) []string {
	var domains []string
	if proj != nil && len(proj.Domains) > 0 {
		for _, d := range proj.Domains {
			domains = append(domains, siteops.QualifyDomain(d, tld))
		}
	} else {
		domains = []string{name + "." + tld}
	}
	if requested == "" {
		return domains
	}

	explicit := siteops.QualifyDomain(requested, tld)
	filtered := make([]string, 0, len(domains))
	for _, d := range domains {
		if d != explicit {
			filtered = append(filtered, d)
		}
	}
	return append([]string{explicit}, filtered...)
}

// relinkSecured reports whether any registration already at this path is
// secured, so a re-link carries HTTPS over. It is the read-only half of
// siteops.CleanupRelink, which Apply calls for the removal it also does.
func relinkSecured(path string) bool {
	reg, err := config.LoadSites()
	if err != nil {
		return false
	}
	for _, existing := range reg.Sites {
		if existing.Secured && config.SamePath(existing.Path, path) {
			return true
		}
	}
	return false
}

// ResolveFramework names the framework for dir. The store fallback asks the
// user which definition to install, so it is only reachable when the caller can
// put a question on screen. A project that names a framework no definition can
// be found for is still that framework, and the name is returned unresolved
// rather than dropped, so the registry records what the project committed
// instead of nothing at all. The false then says only that no definition backs
// it, which is what keeps the caller from taking a public dir or a PHP range
// from one that isn't there.
func ResolveFramework(dir string, allowStoreFallback bool) (string, bool) {
	if name, ok := config.DetectFrameworkForDir(dir); ok {
		return name, true
	}
	if allowStoreFallback {
		if name, ok := store.DetectFrameworkWithStore(dir); ok {
			return name, true
		}
	}
	if proj, err := config.LoadProjectConfig(dir); err == nil {
		return proj.Framework, false
	}
	return "", false
}

// OwningWorktree returns the site dir is a git worktree of, so a checkout under
// a registered project is not registered again as a site of its own.
func OwningWorktree(dir string) (*config.Site, string, bool) {
	reg, err := config.LoadSites()
	if err != nil {
		return nil, "", false
	}
	// Compare directories, as the registry lookup does: a checkout under a
	// symlinked parent (/var on macOS, /home on ostree) is spelled one way in
	// the registry and git's metadata and another by os.Getwd, and a
	// case-insensitive volume spells it several more.
	for i := range reg.Sites {
		s := &reg.Sites[i]
		if s.Ignored || config.SamePath(s.Path, dir) {
			continue
		}
		wts, _ := gitpkg.DetectWorktrees(s.Path, s.PrimaryDomain())
		for _, wt := range wts {
			if config.SamePath(wt.Path, dir) {
				return s, wt.Branch, true
			}
		}
	}
	return nil, "", false
}

// phpVersionFilePin is the version dir's .php-version asks for, or "".
func phpVersionFilePin(dir string) string {
	data, err := os.ReadFile(filepath.Join(dir, ".php-version"))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(data))
}
