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

// composerHomeMountable refuses a home that would keep the container from
// starting: podman splits a volume at ":", systemd expands "%", and lerd's bin
// directory is mounted already. Composer goes without its home there.
func composerHomeMountable(home string) bool {
	return bindMountable(home) && !strings.ContainsAny(home, ":%\n") && filepath.Clean(home) != filepath.Clean(config.BinDir())
}

// customComposerHomes returns the composer homes a site's container needs, where
// lerd points composer for its global auth.json and packages. An image without
// PHP never runs composer, so it gets none and never sees those credentials.
func customComposerHomes(siteName string) []string {
	if !CustomImageHasPHP(siteName) {
		// With podman unreachable the last answer stands, or a refresh drops the mount.
		if last, ok := readCustomTools(siteName); !ok || !last.PHP || LocalImageID(CustomImageName(siteName)) != "" {
			return nil
		}
	}
	// Podman refuses to start a container whose bind source is missing.
	known := readComposerHomes(siteName)
	homes := slices.DeleteFunc(slices.Clone(known), func(dir string) bool {
		info, err := os.Stat(dir)
		return err != nil || !info.IsDir()
	})
	home := filepath.Clean(composer.HomeDir())
	if bindMountable(home) && !slices.Contains(homes, home) && os.MkdirAll(home, 0755) == nil {
		homes = append(homes, home)
	}
	if !slices.Equal(homes, known) {
		writeComposerHomes(siteName, homes)
	}
	return homes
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
	return slices.DeleteFunc(strings.Split(string(data), "\n"), func(dir string) bool { return !bindMountable(dir) })
}

func writeComposerHomes(siteName string, homes []string) {
	path := composerHomesPath(siteName)
	if os.MkdirAll(filepath.Dir(path), 0755) == nil {
		_ = os.WriteFile(path, []byte(strings.Join(homes, "\n")+"\n"), 0644)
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
