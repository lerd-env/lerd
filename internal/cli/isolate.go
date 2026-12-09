package cli

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/geodro/lerd/internal/config"
	"github.com/geodro/lerd/internal/feedback"
	"github.com/geodro/lerd/internal/lifecycle"
	"github.com/geodro/lerd/internal/linker"
	"github.com/geodro/lerd/internal/nativephp"
	phpDet "github.com/geodro/lerd/internal/php"
	"github.com/geodro/lerd/internal/podman"
	"github.com/geodro/lerd/internal/siteops"
	"github.com/spf13/cobra"
)

// NewIsolateCmd returns the isolate command.
func NewIsolateCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "isolate <version>",
		Short: "Pin the PHP version for the current directory",
		Args:  cobra.ExactArgs(1),
		RunE:  runIsolate,
	}
	cmd.Flags().BoolVar(&isolateForce, "force", false, "pin a version the framework or the project's composer.json rules out")
	return cmd
}

var isolateForce bool

// Seams so the provisioning decision can be tested without a podman build.
var (
	isolateImageExistsFn = podman.FPMImageExists
	isolateProvisionFn   = func(version string) { ensureFPMQuadlets([]string{version}) }
	isolateNativeFn      = func() bool { return !lifecycle.FPMContainersWanted() }
)

// ensureIsolateImage builds the target version's image before the site is
// repointed at it. The switch rewrites the vhost and reloads nginx, so a
// version with no image left the site 502ing behind a command that had reported
// success and only suggested php:rebuild afterwards.
func ensureIsolateImage(version string, native bool) {
	if native {
		// A native site runs on a host build; an image kept for switching back
		// says nothing about whether that build is there.
		if nativephp.Installed(version) {
			return
		}
	} else if isolateImageExistsFn(version) {
		return
	}
	isolateProvisionFn(version)
}

// isolateServedNatively reports whether the switch lands the site on a host build.
func isolateServedNatively(site *config.Site) bool {
	return isolateNativeFn() && site.ServedNatively(config.PHPRuntimeNative)
}

// pinRefusal turns a refused pin into the command's own answer, naming the flag
// that overrides it. Nothing was written, so the user is being told what to do
// next rather than what was done to their project.
func pinRefusal(err error, requested string) error {
	var rangeErr *siteops.PHPRangeError
	if !errors.As(err, &rangeErr) {
		return err
	}
	return fmt.Errorf("%w\n       run 'lerd isolate %s --force' to pin it anyway", err, requested)
}

func runIsolate(_ *cobra.Command, args []string) error {
	version, err := config.NormalizePHPVersion(args[0])
	if err != nil {
		return err
	}
	cwd, err := os.Getwd()
	if err != nil {
		return err
	}

	// The local override file wins over everything this command writes, so a pin
	// it owns would be undone by the next link. Refuse before touching
	// .php-version or the pool, the way a refused range does.
	if owns, err := config.LocalOverrideOwns(cwd, "php_version"); err != nil {
		return err
	} else if owns {
		return config.LocalOverrideRefusal("php_version")
	}

	// Worktree path: the override travels with the branch, so the parent site's
	// own version is left alone.
	if site, branch, ok := FindParentSiteForWorktree(cwd); ok {
		ensureIsolateImage(version, isolateServedNatively(site))
		res, err := siteops.SetSitePHPVersion(site, version, siteops.PHPVersionOpts{Branch: branch, Force: isolateForce})
		if err != nil {
			return pinRefusal(err, args[0])
		}
		feedback.Begin()
		feedback.Done("PHP pinned to " + feedback.Val(res.Version) + " · worktree " + branch + " of " + site.Name)
		reportImageGap(res)
		return nil
	}

	// An unlinked directory has no site to switch, so the pin is all there is
	// to write. link picks it up when the directory is eventually linked.
	site := linkedSiteAt(cwd)
	if site == nil {
		return pinUnlinkedDir(cwd, version, args[0], isolateForce)
	}

	ensureIsolateImage(version, isolateServedNatively(site))
	res, err := siteops.SetSitePHPVersion(site, version, siteops.PHPVersionOpts{Force: isolateForce})
	if err != nil {
		return pinRefusal(err, args[0])
	}
	feedback.Begin()
	feedback.Done("PHP pinned to " + feedback.Val(res.Version))
	if res.Demoted {
		feedback.Note("FrankenPHP has no image for PHP " + res.Version + "; the site now runs on FPM")
	}
	reportImageGap(res)
	// The version the site runs on decides which composer ext-* requirements
	// its image can satisfy, so re-check them here. isolate used to get this
	// from the full re-link it no longer performs.
	if cfg, err := config.LoadGlobal(); err == nil {
		warnMissingExtensions(cwd, site.Name, res.Version, cfg)
	}
	return nil
}

// phpVersionNotInstalledNote describes a pin that names a PHP version this
// machine does not have, and returns "" when it does. A pin is legitimate on its
// own — link provisions the version when the directory becomes a site — but
// saying only "pinned" left every command run there next failing on a version
// the user was never told was missing.
func phpVersionNotInstalledNote(version string) string {
	if isolateNativeFn() {
		if nativephp.Installed(version) {
			return ""
		}
		return "PHP " + version + " has no native build yet; 'lerd link' fetches it here"
	}
	if phpDet.IsInstalled(version) {
		return ""
	}
	return "PHP " + version + " has no image yet; 'lerd link' provisions it here, or run 'lerd php:rebuild " + version + "' to add it now"
}

// reportImageGap surfaces what the new version's image is missing. Changing
// version is exactly when a site loses a custom extension, and lerd knows what
// the target image holds, so staying quiet is the bug.
func reportImageGap(res siteops.PHPVersionResult) {
	switch {
	case res.NotInstalled && res.Native:
		feedback.Note("PHP " + res.Version + " has no native build yet; run 'lerd isolate " + res.Version + "' again to fetch it")
	case res.NotInstalled:
		feedback.Note("PHP " + res.Version + " has no image yet; run 'lerd php:rebuild " + res.Version + "' to build it")
	case res.Stale:
		feedback.Warn("PHP %s's image predates your custom extensions and packages", res.Version)
		fmt.Printf("       run 'lerd php:rebuild %s' to bring it up to date\n", res.Version)
	case len(res.Missing) > 0:
		feedback.Warn("PHP %s cannot load: %s", res.Version, strings.Join(res.Missing, ", "))
		fmt.Printf("       they did not build on this version; a rebuild will not change that\n")
	}
}

// linkedSiteAt is the site served from dir, or nil when dir is not linked.
// lerd unlink keeps the entry, marked ignored, so that counts as not linked.
func linkedSiteAt(dir string) *config.Site {
	site, err := config.FindSiteByPath(dir)
	if err != nil || site.Ignored {
		return nil
	}
	return site
}

// pinUnlinkedDir pins version for a directory that is not a site yet. It holds
// the version to the same range a linked site is held to, since link clamps
// whatever it finds here into the framework's range.
func pinUnlinkedDir(dir, version, requested string, force bool) error {
	framework, _ := linker.ResolveFramework(dir, false)
	probe := &config.Site{Name: filepath.Base(dir), Path: dir, Framework: framework}
	if !force {
		if err := siteops.CheckPHPVersion(probe, version); err != nil {
			return pinRefusal(err, requested)
		}
	}
	if err := siteops.PinPHPVersionFile(dir, version); err != nil {
		return fmt.Errorf("writing .php-version: %w", err)
	}
	_ = config.SetProjectPHPVersion(dir, version)
	feedback.Begin()
	feedback.Done("PHP pinned to " + feedback.Val(version))
	if note := phpVersionNotInstalledNote(version); note != "" {
		feedback.Note(note)
	}
	versions := siteops.DetectSiteVersions(dir, framework, version, "")
	if linked := phpDet.ClampToRange(version, versions.PHPMin, versions.PHPMax); linked != version {
		feedback.Note(fmt.Sprintf("%s supports PHP %s–%s, so lerd link will run this site on PHP %s; run 'lerd isolate %s --force' again after each link to switch it",
			versions.FrameworkLabel, versions.PHPMin, versions.PHPMax, linked, requested))
	}
	return nil
}
