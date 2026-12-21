package nginx

import (
	"fmt"
	"strings"

	"github.com/geodro/lerd/internal/config"
	gitpkg "github.com/geodro/lerd/internal/git"
	"github.com/geodro/lerd/internal/hostbin"
	"github.com/geodro/lerd/internal/pfredirect"
	"github.com/geodro/lerd/internal/portforward"
)

// Seams for the host-mode legs a test cannot set up for real.
var (
	hostNginxBinary = func() (string, bool) { return hostbin.Look("nginx") }
	portsForwarded  = portforward.Installed
)

// HostModeBlocker returns why nginx stays in its container, or "" when it runs on
// the host. Every leg must hold: without the forward it answers nothing on a port
// below 1024, and beside a containerised site it cannot resolve its backend.
func HostModeBlocker() string {
	cfg, err := config.LoadGlobal()
	if err != nil || cfg.NginxRuntimeMode() != config.NginxRuntimeHost {
		return "nginx is not set to run on the host"
	}
	if _, ok := hostNginxBinary(); !ok {
		return "nginx is not installed on the host: brew install nginx"
	}
	if len(pfredirect.Ports()) > 0 && !portsForwarded() {
		return "ports 80 and 443 are not forwarded to loopback: run lerd install in a terminal, it asks for your password to forward them"
	}
	return HostLayoutBlocker()
}

// HostLayoutBlocker is why lerd's paths or sites keep nginx in its container,
// whatever the host has installed, so a switch skips installing an nginx it
// could not use.
func HostLayoutBlocker() string {
	// hostForm writes these paths into include and ssl lines unquoted.
	for _, dir := range []string{config.DataDir(), config.RunDir()} {
		if strings.ContainsAny(dir, " \t") {
			return fmt.Sprintf("%s has a space in its path, which the host's nginx config cannot carry", dir)
		}
	}
	reg, err := config.LoadSites()
	if err != nil {
		return fmt.Sprintf("reading the sites: %v", err)
	}
	for _, s := range reg.Sites {
		switch {
		case s.IsCustomContainer() || s.IsCustomFPM():
			return fmt.Sprintf("%s runs in its own container, which only container nginx can reach", s.Name)
		case frankenPHPWithWorktrees(s):
			return fmt.Sprintf("%s has worktrees, which FrankenPHP serves only beside container nginx", s.Name)
		}
	}
	return ""
}

// HeldInContainer is why nginx stays in its container on an install whose
// native PHP would take it to the host, "" when it runs there or was kept out.
func HeldInContainer() string {
	if OnHost() {
		return ""
	}
	cfg, err := config.LoadGlobal()
	if err != nil || cfg.NginxRuntimeMode() != config.NginxRuntimeHost {
		return ""
	}
	return HostModeBlocker()
}

// needsContainerNginx: a FrankenPHP container is published on a loopback port the
// host's nginx proxies to, which custom containers and custom FPM are not yet.
func needsContainerNginx(s config.Site) bool {
	return s.IsCustomContainer() || s.IsCustomFPM() || frankenPHPWithWorktrees(s)
}

// siteHasWorktrees is a seam so a test needs no git checkout.
var siteHasWorktrees = func(s config.Site) bool {
	wts, _ := gitpkg.DetectWorktrees(s.Path, s.PrimaryDomain())
	return len(wts) > 0
}

// frankenPHPWithWorktrees: a worktree runs on PHP-FPM while its commands run in
// the site's FrankenPHP container, and only in containers do both reach services.
func frankenPHPWithWorktrees(s config.Site) bool {
	return s.IsFrankenPHP() && siteHasWorktrees(s)
}

// OnHost reports where nginx runs now, as Place last recorded it, not where it
// could: a registry change alone never moves it, so configs follow the nginx serving them.
func OnHost() bool { return config.NginxOnHost() }

// Place records nginx on the host when HostModeBlocker allows it and in its
// container otherwise, reporting whether that moved it. The caller rewrites the
// configs and the unit, then restarts nginx.
func Place() (bool, error) {
	want, was := HostModeBlocker() == "", OnHost()
	if want == was {
		return false, nil
	}
	if !want && config.AppleContainers() {
		return false, fmt.Errorf("services run on Apple containers, which container nginx cannot reach (%s): run lerd container:runtime podman first", HostModeBlocker())
	}
	return true, config.SetNginxOnHost(want)
}

// RefuseContainerSite refuses a site that only container nginx can reach while
// nginx runs on the host, rather than write a vhost the host's nginx rejects.
func RefuseContainerSite(s config.Site) error {
	if !OnHost() || !needsContainerNginx(s) {
		return nil
	}
	return fmt.Errorf("%s needs nginx in its container, and it runs on the host beside native PHP: run lerd php:runtime container first", s.Name)
}

// RefuseWorktree refuses a new worktree host nginx cannot serve: a FrankenPHP
// site's worktrees run on the shared PHP-FPM, reachable only from container nginx.
func RefuseWorktree(s config.Site) error {
	if !OnHost() || !s.IsFrankenPHP() {
		return nil
	}
	return fmt.Errorf("%s runs on FrankenPHP, whose worktrees need nginx in its container, and it runs on the host beside native PHP: run lerd php:runtime container first", s.Name)
}
