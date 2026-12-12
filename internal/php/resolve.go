package php

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/geodro/lerd/internal/config"
	gitpkg "github.com/geodro/lerd/internal/git"
	"github.com/geodro/lerd/internal/podman"
)

// VersionForDir resolves the PHP version a directory's commands must run on.
// This is the single answer the CLI, the MCP server and the version-scoped
// tools all use, so a command can never exec into a different PHP than the
// container serving the same directory.
//
// A worktree's own pin wins first: a worktree checked out inside its parent
// site matches that site by path, so resolving the site first would ignore the
// pin its vhost was generated from. A registered site's version comes next,
// because lerd link clamps to the framework's supported range and re-detecting
// would undo the clamp. Only then does the project's own configuration apply.
func VersionForDir(dir string) (string, error) {
	if wt, parent, ok := WorktreeRootFor(dir); ok {
		return config.WorktreePHPVersion(wt, parent.PHPVersion), nil
	}
	if site, _ := config.FindSiteByPath(SiteRootFor(dir)); site != nil && site.PHPVersion != "" {
		return site.PHPVersion, nil
	}
	version, err := DetectVersion(dir)
	if err == nil {
		return version, nil
	}
	cfg, cfgErr := config.LoadGlobal()
	if cfgErr != nil {
		return "", fmt.Errorf("cannot detect PHP version: %w", err)
	}
	return cfg.PHP.DefaultVersion, nil
}

// WorktreeRootFor returns the worktree checkout containing dir and the site it
// belongs to. Git writes .git as a file in a worktree and as a directory in the
// main checkout, so the walk stops at the first .git either way.
func WorktreeRootFor(dir string) (string, *config.Site, bool) {
	cur := filepath.Clean(dir)
	for {
		fi, err := os.Stat(filepath.Join(cur, ".git"))
		if err == nil {
			if fi.IsDir() {
				return "", nil, false
			}
			if site, ok := config.ParentSiteForWorktreeDir(cur); ok {
				return cur, site, true
			}
			return "", nil, false
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return "", nil, false
		}
		cur = parent
	}
}

// SiteEnvArgs returns the LERD_SITE exec flag for a run in dir: the debug
// bridge tags events with it and loads the site's env_provider values by it. A
// worktree checkout reports its parent site, like tinker and the worktree vhost.
func SiteEnvArgs(dir string) []string {
	if _, parent, ok := WorktreeRootFor(dir); ok && parent != nil && parent.Name != "" {
		return []string{"--env", "LERD_SITE=" + parent.Name}
	}
	if site, _ := config.FindSiteByPath(SiteRootFor(dir)); site != nil && site.Name != "" {
		return []string{"--env", "LERD_SITE=" + site.Name}
	}
	return nil
}

// InstanceEnv is the LERD_SITE, LERD_INSTANCE and worktree LERD_BRANCH pairs for
// a command booting the app in dir: name, else fallback only where the site has
// instances. The test command takes none, so it never reaches an instance's database.
func InstanceEnv(dir, name, fallback string, argv []string) ([]string, error) {
	if config.IsTestCommand(dir, argv) {
		if name != "" {
			return nil, fmt.Errorf("tests run without an instance, so they take no -i")
		}
		return nil, nil
	}
	site := owningSite(dir)
	if site == nil {
		if name != "" {
			return nil, fmt.Errorf("an instance was named, and %s is no lerd site", dir)
		}
		return nil, nil
	}
	inst, ok, err := site.ResolveInstanceOr(name, fallback)
	if !ok {
		return nil, err
	}
	// The native runtime's host exec has no other source for LERD_SITE.
	env := []string{"LERD_SITE=" + site.Name, "LERD_INSTANCE=" + inst.Name}
	if branch := worktreeBranch(dir, site); branch != "" {
		env = append(env, "LERD_BRANCH="+branch)
	}
	return env, nil
}

// worktreeBranch is the branch slug of the site's worktree holding dir, which
// picks the instance's values for that checkout, or "" in the main checkout.
func worktreeBranch(dir string, site *config.Site) string {
	root, _, ok := WorktreeRootFor(dir)
	if !ok {
		return ""
	}
	wts, _ := gitpkg.DetectWorktrees(site.Path, site.PrimaryDomain())
	for _, wt := range wts {
		if config.SamePath(wt.Path, root) {
			return wt.Branch
		}
	}
	return ""
}

// owningSite is the registered site whose checkout holds dir, the parent site
// for a worktree, or nil.
func owningSite(dir string) *config.Site {
	if _, parent, ok := WorktreeRootFor(dir); ok && parent != nil {
		return parent
	}
	site, _ := config.FindSiteByPath(SiteRootFor(dir))
	return site
}

// SiteRootFor returns the registered site path that contains dir, or dir itself
// if no registered site matches. Commands run from anywhere in a project, so
// this walks up to the project root the site was registered at.
func SiteRootFor(dir string) string {
	reg, err := config.LoadSites()
	if err != nil {
		return dir
	}
	dir = filepath.Clean(dir)
	best := ""
	for _, s := range reg.Sites {
		sitePath := filepath.Clean(s.Path)
		if config.PathWithin(dir, sitePath) {
			// Prefer the longest (most-specific) match.
			if len(sitePath) > len(best) {
				best = sitePath
			}
		}
	}
	if best != "" {
		return best
	}
	return dir
}

// customImageHasPHPFn is a seam so the routing can be tested without an image.
var customImageHasPHPFn = podman.CustomImageHasPHP

// FPMContainerForDir resolves the PHP container an exec in dir must target: the
// per-site container for custom sites that carry PHP, otherwise the shared
// lerd-php<version>-fpm container. Like VersionForDir this is the single answer
// the CLI and the MCP server share, so a command can never exec into a
// different container than the one serving the same directory. A worktree
// resolves through its parent site, so a checkout beside its project still
// reaches the parent's custom image. A custom container built from an image
// with no PHP in it (the Node and Python sites the section exists for) keeps
// the shared container, where the project is visible through the home mount and
// php is actually present.
func FPMContainerForDir(dir, version string) string {
	site := siteForDir(dir)
	if site == nil {
		return podman.SharedFPMContainerName(version)
	}
	if container, ok := ownPHPContainer(site); ok {
		return container
	}
	return podman.FPMContainerName(*site, version)
}

// RunsInOwnContainer reports whether dir belongs to a site whose PHP runs in a
// container of its own. Under the native runtime that site is not served from
// the host, so its commands go to that container rather than the host's PHP.
func RunsInOwnContainer(dir string) bool {
	site := siteForDir(dir)
	if site == nil {
		return false
	}
	_, ok := ownPHPContainer(site)
	return ok
}

// siteForDir is the registered site a command run in dir belongs to: a
// worktree's parent, else the site containing dir, else nil.
func siteForDir(dir string) *config.Site {
	if _, parent, ok := WorktreeRootFor(dir); ok {
		return parent
	}
	site, _ := config.FindSiteByPath(SiteRootFor(dir))
	return site
}

// ownPHPContainer is the per-site container a site's PHP runs in, if any: a
// custom container that carries PHP, a custom-FPM image, or FrankenPHP's under
// the native runtime, where the shared FPM container is stopped or gone.
func ownPHPContainer(site *config.Site) (string, bool) {
	switch {
	case site.IsCustomContainer() && customImageHasPHPFn(site.Name):
		return podman.CustomContainerName(site.Name), true
	case site.IsCustomFPM():
		return podman.CustomFPMContainerName(site.Name), true
	case site.IsFrankenPHP() && nativeRuntimeFn():
		return podman.FrankenPHPContainerName(site.Name), true
	}
	return "", false
}
