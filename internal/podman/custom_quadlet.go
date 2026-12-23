package podman

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/geodro/lerd/internal/composer"
	"github.com/geodro/lerd/internal/config"
)

// GenerateCustomContainerQuadlet builds a quadlet .container file for a
// per-project custom container. The container joins the lerd network so it
// can reach services (lerd-mysql, lerd-redis, etc.) and is reachable by
// nginx via its container name.
//
// A project path that cannot be bind-mounted is refused rather than rendered
// without its Volume= line, which would leave the container with a --workdir
// pointing at nothing (#884).
func GenerateCustomContainerQuadlet(siteName, projectPath string, port int, composerHomes ...string) (string, error) {
	if !bindMountable(projectPath) {
		return "", fmt.Errorf("invalid project path %q for site %s: cannot be bind-mounted into a container", projectPath, siteName)
	}
	containerName := CustomContainerName(siteName)
	imageName := CustomImageName(siteName)

	var b strings.Builder

	b.WriteString("[Unit]\n")
	fmt.Fprintf(&b, "Description=Lerd custom container (%s)\n", siteName)
	b.WriteString("After=network.target\n")

	b.WriteString("\n[Container]\n")
	fmt.Fprintf(&b, "Image=%s\n", imageName)
	fmt.Fprintf(&b, "ContainerName=%s\n", containerName)
	b.WriteString("Network=lerd\n")
	fmt.Fprintf(&b, "Volume=%s:/etc/hosts:ro,z\n", config.ContainerHostsFile())
	fmt.Fprintf(&b, "Volume=%s:%s:rw\n", projectPath, projectPath)
	// lerd's own tools are run by absolute host path (composer is a phar in
	// this directory), so an image that carries PHP can only be handed the
	// project's composer work if the directory is visible under the same path.
	fmt.Fprintf(&b, "Volume=%s:%s:ro,z\n", config.BinDir(), config.BinDir())
	for _, home := range composerHomes {
		// Compared as written: a link into the project is still missing at its own path.
		if composerHomeMountable(home) && !strings.HasPrefix(filepath.Clean(home)+"/", filepath.Clean(projectPath)+"/") {
			fmt.Fprintf(&b, "Volume=%s:%s:rw\n", home, home)
		}
	}
	fmt.Fprintf(&b, "PodmanArgs=--security-opt=label=disable --workdir=%s\n", projectPath)

	b.WriteString("\n[Service]\n")
	b.WriteString("Restart=always\n")

	b.WriteString("\n[Install]\n")
	b.WriteString("WantedBy=default.target\n")

	return b.String(), nil
}

// HostPathShared reports whether the Podman Machine sees a host path. Set on
// macOS; nil on Linux, where containers run beside the files.
var HostPathShared func(path string) bool

// composerHomeMountable refuses a home that would keep the container from
// starting: one podman or systemd misreads, lerd's bin directory, which is
// mounted already, and one the VM does not see. Composer goes without it there.
func composerHomeMountable(home string) bool {
	return bindMountable(home) && !strings.ContainsAny(home, ":%$\"\\\n") &&
		filepath.Clean(home) != filepath.Clean(config.BinDir()) &&
		(HostPathShared == nil || HostPathShared(home))
}

// customComposerHomes returns the composer homes a site's container needs. An
// image without PHP never runs composer, and one with its own user cannot read
// auth.json, which composer takes as fatal, so neither gets the credentials.
func customComposerHomes(siteName string) []string {
	if !CustomImageHasPHP(siteName) {
		// With podman unreachable the last answer stands, or a refresh drops the mount.
		if last, ok := readCustomTools(siteName); !ok || !last.PHP || LocalImageID(CustomImageName(siteName)) != "" {
			return nil
		}
	}
	if !customImageRunsAsRoot(siteName) {
		return nil
	}
	home := filepath.Clean(composer.HomeDir())
	homes := readComposerHomes(siteName)
	if composerHomeMountable(home) && os.MkdirAll(home, 0755) == nil && !slices.Contains(homes, home) {
		recordComposerHome(siteName, home)
		homes = append(homes, home)
		slices.Sort(homes)
	}
	// Podman refuses to start a container whose bind source is missing. One that is
	// gone stays recorded, it may be on a drive that comes back.
	return slices.DeleteFunc(homes, func(dir string) bool {
		info, err := os.Stat(dir)
		return err != nil || !info.IsDir()
	})
}

// composerHomesPath holds the composer homes a site was given. COMPOSER_HOME may
// be exported in the user's shell only, so a write from the dashboard or the
// watcher resolves another directory and must not take the shell's away.
func composerHomesPath(siteName string) string {
	return filepath.Join(config.DataDir(), "container-composer-homes", siteName)
}

func readComposerHomes(siteName string) []string {
	data, err := os.ReadFile(composerHomesPath(siteName))
	if err != nil {
		return nil
	}
	homes := slices.DeleteFunc(strings.Split(string(data), "\n"), func(dir string) bool { return !composerHomeMountable(dir) })
	slices.Sort(homes)
	return slices.Compact(homes)
}

// recordComposerHome appends, so the shell and the dashboard writing at once
// cannot lose each other's home.
func recordComposerHome(siteName, home string) {
	path := composerHomesPath(siteName)
	if os.MkdirAll(filepath.Dir(path), 0755) != nil {
		return
	}
	if f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0644); err == nil {
		_, _ = f.WriteString(home + "\n")
		_ = f.Close()
	}
}

// WriteCustomContainerQuadlet writes the quadlet for a custom container site
// and reports whether it changed, which a running container only picks up
// through a restart.
func WriteCustomContainerQuadlet(siteName, projectPath string, port int) (bool, error) {
	content, err := GenerateCustomContainerQuadlet(siteName, projectPath, port, customComposerHomes(siteName)...)
	if err != nil {
		return false, err
	}
	return WriteQuadletDiff(CustomContainerName(siteName), content)
}

// RemoveCustomContainerQuadlet removes the unit file for a custom container.
// RemoveQuadlet removes both the systemd .container file (Linux) and the
// launchd plist via RemoveContainerUnitFn (macOS), so this is now a thin
// wrapper kept for naming clarity at call sites.
func RemoveCustomContainerQuadlet(siteName string) error {
	_ = os.Remove(composerHomesPath(siteName))
	return RemoveQuadlet(CustomContainerName(siteName))
}

// RemoveContainerUnitFn removes the platform-specific container unit file.
// On macOS this is set to services.Mgr.RemoveContainerUnit to remove the
// launchd plist. Nil on Linux (quadlet removal is sufficient).
var RemoveContainerUnitFn func(name string) error
