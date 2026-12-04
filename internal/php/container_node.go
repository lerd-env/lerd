package php

import (
	"os"
	"strings"

	nodeDet "github.com/geodro/lerd/internal/node"
	"github.com/geodro/lerd/internal/podman"
)

// ProjectRoot is the worktree checkout dir is in, else the registered site
// root, else dir. A worktree nested under its parent path-prefix-matches the
// parent in SiteRootFor, so the worktree is checked first.
func ProjectRoot(dir string) string {
	if wt, _, ok := WorktreeRootFor(dir); ok {
		return wt
	}
	return SiteRootFor(dir)
}

// ContainerNodeBin is the musl build of dir's Node version when one is on disk,
// so node and npm in a PHP container match the Node lerd runs for the site on
// the host instead of whatever Alpine ships; "" when there is none.
func ContainerNodeBin(dir string) string {
	if dir == "" {
		return ""
	}
	spec, _ := nodeDet.DetectVersion(dir)
	bin := nodeDet.MuslBinFor(ProjectRoot(dir), spec)
	if !ContainerSees(bin) {
		return ""
	}
	return bin
}

// WithContainerNode puts dir's Node in front of the image's PATH entries in
// path, which starts with podman.ContainerPath or carries it after a prefix.
func WithContainerNode(dir, path string) string {
	bin := ContainerNodeBin(dir)
	if bin == "" {
		return path
	}
	return strings.Replace(path, podman.ContainerPath, bin+":"+podman.ContainerPath, 1)
}

// ContainerSees reports path inside the home folder, which the PHP containers
// mount at its own path, so they see it as it is.
func ContainerSees(path string) bool {
	home, err := os.UserHomeDir()
	return err == nil && path != "" && strings.HasPrefix(path, home+string(os.PathSeparator))
}

// ImageNodeWarning names the fallback when dir asks for a Node whose musl build
// is not on disk yet, so the image's Node running instead is never silent.
func ImageNodeWarning(dir string) string {
	if dir == "" || !nodeDet.IsProject(dir) || ContainerNodeBin(dir) != "" {
		return ""
	}
	spec, _ := nodeDet.DetectVersion(dir)
	if spec == "" {
		return ""
	}
	return "lerd: Node in the PHP container is the image's own, not the site's " + spec + " yet; run `lerd shell` once to fetch it"
}
