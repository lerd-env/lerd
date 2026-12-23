package podman

import (
	"fmt"
	"os"
	"sort"
	"strings"

	"github.com/geodro/lerd/internal/composer"
	"github.com/geodro/lerd/internal/config"
	"github.com/geodro/lerd/internal/freeport"
	gitpkg "github.com/geodro/lerd/internal/git"
)

// FrankenPHPContainerName returns the Podman container name for a site's
// FrankenPHP container, e.g. "lerd-fp-myapp".
func FrankenPHPContainerName(siteName string) string {
	return "lerd-fp-" + siteName
}

// IsFrankenPHPUnit reports whether a unit is a site's FrankenPHP container.
func IsFrankenPHPUnit(name string) bool { return strings.HasPrefix(name, "lerd-fp-") }

// FrankenPHPImage returns the lerd-derived FrankenPHP image tag for the
// requested PHP version, e.g. "localhost/lerd-frankenphp84:local". This is the
// image the per-site quadlet runs: the dunglas base with lerd's standard
// extension set baked in (see BuildFrankenPHPImage). Versions without a
// published frankenphp base fall back to the latest one lerd knows about.
func FrankenPHPImage(phpVersion string) string {
	return FrankenPHPImageName(config.NormalizeFrankenPHPVersion(phpVersion))
}

// FrankenPHPBaseImage returns the upstream dunglas/frankenphp image tag the
// derived image is built FROM, for the requested PHP version.
func FrankenPHPBaseImage(phpVersion string) string {
	return "docker.io/dunglas/frankenphp:php" + config.NormalizeFrankenPHPVersion(phpVersion) + "-alpine"
}

// FrankenPHPPort is the port FrankenPHP listens on inside the container. Kept
// fixed so the nginx proxy target and framework entrypoints stay in sync.
const FrankenPHPPort = 8000

// frankenPHPHostPortBase is where the loopback ports for FrankenPHP containers start.
const frankenPHPHostPortBase = 18000

// Seams so a test claims no port in the developer's own registry.
var (
	claimFrankenPHPHostPortFn = config.ClaimFrankenPHPHostPort
	frankenPHPPortBindable    = freeport.Bindable
)

// FrankenPHPHostPort returns the loopback port a FrankenPHP site's container is
// published on, claiming one on first use. An nginx on the host proxies to it,
// since it cannot resolve the container by name.
func FrankenPHPHostPort(siteName string) (int, error) {
	return claimFrankenPHPHostPortFn(siteName, func(taken map[int]bool) int {
		reserved := config.ReservedHostPorts()
		return freeport.FirstFree(frankenPHPHostPortBase, func(p int) bool {
			return taken[p] || reserved[p] || !frankenPHPPortBindable(p)
		})
	})
}

// frankenPHPQuadletHostPort is the loopback port a site's quadlet publishes:
// claimed only while nginx runs on the host, the one nginx that proxies to it.
// A site not yet in the registry has none; it is published once it is.
func frankenPHPQuadletHostPort(siteName string) int {
	if !config.NginxOnHost() {
		return 0
	}
	port, _ := FrankenPHPHostPort(siteName)
	return port
}

// GenerateFrankenPHPQuadlet builds a quadlet .container file for a per-site
// FrankenPHP container. The container mounts the project at its host path,
// joins the lerd network, and runs the framework's declared entrypoint. Any
// env map entries are written as Environment= lines.
//
// A project path that cannot be bind-mounted is refused rather than rendered
// without its Volume= line, which would leave the container serving nothing
// (#884).
func GenerateFrankenPHPQuadlet(siteName, projectPath, phpVersion string, entrypoint []string, env map[string]string) (string, error) {
	return generateFrankenPHPQuadlet(siteName, projectPath, phpVersion, entrypoint, env, 0)
}

// generateFrankenPHPQuadlet publishes the container on hostPort at loopback when it is set.
func generateFrankenPHPQuadlet(siteName, projectPath, phpVersion string, entrypoint []string, env map[string]string, hostPort int) (string, error) {
	if !bindMountable(projectPath) {
		return "", fmt.Errorf("invalid project path %q for site %s: cannot be bind-mounted into a container", projectPath, siteName)
	}
	containerName := FrankenPHPContainerName(siteName)
	image := FrankenPHPImage(phpVersion)

	var b strings.Builder
	b.WriteString("[Unit]\n")
	fmt.Fprintf(&b, "Description=Lerd FrankenPHP container (%s)\n", siteName)
	b.WriteString("After=network.target\n")

	b.WriteString("\n[Container]\n")
	fmt.Fprintf(&b, "Image=%s\n", image)
	fmt.Fprintf(&b, "ContainerName=%s\n", containerName)
	b.WriteString("Network=lerd\n")
	if hostPort > 0 {
		fmt.Fprintf(&b, "PublishPort=127.0.0.1:%d:%d\n", hostPort, FrankenPHPPort)
	}
	fmt.Fprintf(&b, "Volume=%s:/etc/hosts:ro,z\n", config.ContainerHostsFile())
	fmt.Fprintf(&b, "Volume=%s:%s:rw\n", projectPath, projectPath)
	b.WriteString(frankenPHPWorktreeMounts(projectPath))
	b.WriteString(frankenPHPComposerMounts())
	// Debug tooling: bind-mount the same conf.d inis, bridge assets, and runtime
	// socket dir the FPM container gets, so dump()/dd(), the Debug window
	// (lerd_devtools), and Xdebug work for requests Octane serves from this
	// container too. The baked extensions stay inert until these inis/sentinels
	// arm them. RunDir carries the unix socket the bridges ship to; it must appear
	// at its host path, matching the dump_host ini value. SPX is omitted: it can't
	// profile Octane's resident-worker requests (see the Containerfile).
	fmt.Fprintf(&b, "Volume=%s:/usr/local/etc/lerd:ro\n", config.DumpsAssetsDir())
	fmt.Fprintf(&b, "Volume=%s:/usr/local/etc/php/conf.d/97-lerd-dump.ini:ro\n", config.DumpsIniFile())
	fmt.Fprintf(&b, "Volume=%s:/usr/local/etc/php/conf.d/96-lerd-devtools.ini:ro\n", config.DevtoolsIniFile())
	fmt.Fprintf(&b, "Volume=%s:/usr/local/etc/php/conf.d/94-lerd-mail.ini:ro\n", config.MailIniFile())
	fmt.Fprintf(&b, "Volume=%s:/usr/local/etc/php/conf.d/99-xdebug.ini:ro\n", config.PHPConfFile(phpVersion))
	// Per-site user php.ini override, edited from the site's config modal. Scoped
	// to this site (not the shared per-version file), since a FrankenPHP site runs
	// its own container.
	fmt.Fprintf(&b, "Volume=%s:/usr/local/etc/php/conf.d/98-lerd-user.ini:ro\n", config.SitePHPUserIniFile(siteName))
	// Version-agnostic shared php.ini, below the per-site file so a per-site key
	// still wins. Mounted here too so a site switched FPM->FrankenPHP keeps the
	// shared baseline instead of silently losing it.
	fmt.Fprintf(&b, "Volume=%s:/usr/local/etc/php/conf.d/95-lerd-shared.ini:ro\n", config.SharedIniFile())
	// unixODBC's driver registry, plus the directory each registered driver lives
	// in: this container mounts the project, not the whole home, so a driver named
	// in the registry would otherwise be a path it cannot see.
	if line := odbcInstMountLine(); line != "" {
		fmt.Fprintf(&b, "%s\n", line)
		for _, dir := range ODBCDriverDirs() {
			fmt.Fprintf(&b, "Volume=%s:%s:ro\n", dir, dir)
		}
	}
	fmt.Fprintf(&b, "Volume=%s:%s:rw\n", config.RunDir(), config.RunDir())
	fmt.Fprintf(&b, "PodmanArgs=--security-opt=label=disable --workdir=%s\n", projectPath)
	for _, k := range sortedKeys(env) {
		// systemd Environment= splits on whitespace unless the whole
		// KEY=value pair is quoted, so always wrap in double quotes.
		v := strings.ReplaceAll(env[k], `"`, `\"`)
		fmt.Fprintf(&b, "Environment=\"%s=%s\"\n", k, v)
	}
	if len(entrypoint) > 0 {
		fmt.Fprintf(&b, "Exec=%s\n", shellJoin(entrypoint))
	}

	b.WriteString("\n[Service]\n")
	b.WriteString("Restart=always\n")

	b.WriteString("\n[Install]\n")
	b.WriteString("WantedBy=default.target\n")

	return b.String(), nil
}

// RestartSiteContainersForVersion restarts every per-site PHP container on the
// given PHP version — custom-FPM and FrankenPHP — so a per-version ini change
// (php.ini, xdebug) reaches them too. Paused/ignored sites are skipped; the
// shared FPM container is restarted separately by the caller.
func RestartSiteContainersForVersion(version string) {
	reg, err := config.LoadSites()
	if err != nil {
		return
	}
	for _, s := range reg.Sites {
		if s.Paused || s.Ignored || s.PHPVersion != version {
			continue
		}
		switch {
		case s.IsCustomFPM():
			if err := RestartUnit(CustomFPMContainerName(s.Name)); err != nil {
				fmt.Printf("[WARN] restarting %s for xdebug: %v\n", CustomFPMContainerName(s.Name), err)
			}
		case s.IsFrankenPHP():
			if err := RestartUnit(FrankenPHPContainerName(s.Name)); err != nil {
				fmt.Printf("[WARN] restarting %s for xdebug: %v\n", FrankenPHPContainerName(s.Name), err)
			}
		}
	}
}

// RefreshFrankenPHPQuadlet rewrites a site's quadlet from its current state, so
// its worktree mounts match what is on disk, building and printing nothing. It
// reports a change so the caller can restart; a gone mount source fails a start.
func RefreshFrankenPHPQuadlet(site config.Site) (bool, error) {
	entrypoint, env := site.FrankenPHPQuadletSpec()
	changed, err := WriteFrankenPHPQuadletDiff(site.Name, site.Path, site.PHPVersion, entrypoint, env)
	if err == nil && changed {
		_ = DaemonReloadFn()
	}
	return changed, err
}

// WriteFrankenPHPQuadlet writes the quadlet for a FrankenPHP site.
func WriteFrankenPHPQuadlet(siteName, projectPath, phpVersion string, entrypoint []string, env map[string]string) error {
	_, err := WriteFrankenPHPQuadletDiff(siteName, projectPath, phpVersion, entrypoint, env)
	return err
}

// WriteFrankenPHPQuadletDiff writes the quadlet and returns whether the content
// changed on disk so callers can decide whether to restart the running
// container. It first ensures every bind-mount source exists as a regular file,
// mirroring WriteFPMQuadlet: without this, a restart through any path other than
// the full link (a php.ini save, an install-time refresh) could mount a missing
// source, letting podman auto-create a directory at a conf.d/*.ini path and
// break the container's PHP startup.
func WriteFrankenPHPQuadletDiff(siteName, projectPath, phpVersion string, entrypoint []string, env map[string]string) (bool, error) {
	_ = EnsureSitePHPUserIni(siteName)
	_ = EnsureSharedIni()
	_ = EnsureOdbcInst()
	_ = EnsureXdebugIni(phpVersion)
	_ = EnsureDumpAssets()
	_ = EnsureDevtoolsAssets()
	_ = EnsureMailAssets()
	// Created rather than left out, so `composer global` in the container writes
	// to the host's home instead of one that vanishes with the container.
	if home := composer.HomeDir(); bindMountable(home) {
		_ = os.MkdirAll(home, 0o755)
	}
	content, err := generateFrankenPHPQuadlet(siteName, projectPath, phpVersion, entrypoint, env, frankenPHPQuadletHostPort(siteName))
	if err != nil {
		return false, err
	}
	return WriteQuadletDiff(FrankenPHPContainerName(siteName), content)
}

// frankenPHPComposerMounts gives the container lerd's composer and composer's
// home at their host paths: under the native runtime the site's commands run
// here, and composer is invoked by that path. A phar not downloaded is left out.
func frankenPHPComposerMounts() string {
	var b strings.Builder
	if phar := composer.PharPath(); bindMountable(phar) {
		if info, err := os.Stat(phar); err == nil && !info.IsDir() {
			fmt.Fprintf(&b, "Volume=%s:%s:ro\n", phar, phar)
		}
	}
	if home := composer.HomeDir(); bindMountable(home) {
		fmt.Fprintf(&b, "Volume=%s:%s:rw\n", home, home)
	}
	return b.String()
}

// frankenPHPWorktreeMounts mounts the project's worktrees checked out beside
// it, so a command run in one under the native runtime finds its directory
// here. A worktree inside the project is already covered by its mount.
func frankenPHPWorktreeMounts(projectPath string) string {
	worktrees, _ := gitpkg.DetectWorktrees(projectPath, "")
	var b strings.Builder
	for _, wt := range worktrees {
		if !bindMountable(wt.Path) || config.PathWithin(wt.Path, projectPath) {
			continue
		}
		fmt.Fprintf(&b, "Volume=%s:%s:rw\n", wt.Path, wt.Path)
	}
	return b.String()
}

func sortedKeys(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// RemoveFrankenPHPQuadlet removes the unit file for a FrankenPHP site.
// RemoveQuadlet drops the launchd plist on macOS too via RemoveContainerUnitFn.
func RemoveFrankenPHPQuadlet(siteName string) error {
	return RemoveQuadlet(FrankenPHPContainerName(siteName))
}

// RemoveFrankenPHPContainer fully tears down a site's per-site FrankenPHP
// container: stop the unit (the container is Restart=always, so removing only
// the quadlet leaves it running and orphaned), drop the quadlet, and reload the
// daemon. Shared by the CLI runtime switch and siteops' demote-to-FPM so the
// teardown sequence lives in one place. Best-effort: each step is independent.
func RemoveFrankenPHPContainer(siteName string) {
	_ = StopUnit(FrankenPHPContainerName(siteName))
	_ = RemoveFrankenPHPQuadlet(siteName)
	_ = DaemonReloadFn()
}

// shellJoin quotes each argument for embedding in a quadlet Exec= line.
// Quadlet Exec values are passed through podman's argv parser which already
// handles single-word args; anything with whitespace needs quoting.
func shellJoin(args []string) string {
	out := make([]string, len(args))
	for i, a := range args {
		if strings.ContainsAny(a, " \t\"'\\") {
			// Escape backslashes before quotes so an arg ending in a backslash
			// can't turn the closing quote into an escaped one; splitSystemdExec
			// (and systemd's own Exec parser) decode \\ and \" symmetrically.
			esc := strings.ReplaceAll(a, `\`, `\\`)
			esc = strings.ReplaceAll(esc, `"`, `\"`)
			out[i] = `"` + esc + `"`
		} else {
			out[i] = a
		}
	}
	return strings.Join(out, " ")
}
