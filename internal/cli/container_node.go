package cli

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	nodeDet "github.com/geodro/lerd/internal/node"
	phpDet "github.com/geodro/lerd/internal/php"
)

// containerBindingsDeadline caps the fetch so a stalled registry delays a PHP
// command by seconds, not by download's minutes of retries.
const containerBindingsDeadline = 20 * time.Second

// ensureContainerBindings gives cwd's npm project the linux-musl builds Node in
// the PHP container loads. It only warns, under a short deadline: the PHP side
// of the run does not need them, and composer has to keep working offline.
func ensureContainerBindings(cwd string) {
	dir := nodeDet.NpmProjectDir(cwd)
	if dir == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), containerBindingsDeadline)
	defer cancel()
	if err := nodeDet.FetchContainerBindings(ctx, dir, os.Stderr); err != nil {
		fmt.Fprintf(os.Stderr, "lerd: warning: Node in the PHP container may not load native packages: %v\n", err)
	}
}

// ensureContainerNode fetches the musl build of the exact version the host
// runs for cwd, once. lerd shell, link and isolate:node call it: someone is
// there to wait for the one-off download, and the exec shims never block on it.
func ensureContainerNode(cwd string, w io.Writer) {
	spec, _ := nodeDet.DetectVersion(cwd)
	mgr := nodeDet.Active()
	if spec == "" || !mgr.Available() {
		return
	}
	out, err := mgr.Command(spec, "node", []string{"-p", "process.version"}).Output()
	if err != nil {
		return // the host has no Node for this site either, so there is nothing to match
	}
	version := strings.TrimSpace(string(out))
	if !phpDet.ContainerSees(nodeDet.MuslRoot()) {
		fmt.Fprintf(w, "  ! the PHP container keeps the image's own Node: %s is outside your home folder, which is all the container sees\n", nodeDet.MuslRoot())
		return
	}
	if _, err := os.Stat(filepath.Join(nodeDet.MuslRoot(), version, "bin", "node")); err != nil {
		fmt.Fprintf(w, "Fetching Node %s for the PHP container, once\n", version)
		if _, err := nodeDet.MuslBin(context.Background(), version, w); err != nil {
			fmt.Fprintf(w, "  ! the PHP container keeps the image's own Node: %v\n", err)
			return
		}
	}
	// The spec can name no version ("lts/iron") or match a newer cached patch
	// than the host now runs, so the shims follow what the host resolved.
	_ = nodeDet.RememberSpec(phpDet.ProjectRoot(cwd), spec, version)
}

// imageNodeWarning names the fallback when cwd asks for a Node whose musl build
// is not on disk yet, so the image's Node running instead is never silent.
func imageNodeWarning(cwd string) string {
	if cwd == "" || !isNodeProject(cwd) || phpDet.ContainerNodeBin(cwd) != "" {
		return ""
	}
	spec, _ := nodeDet.DetectVersion(cwd)
	if spec == "" {
		return ""
	}
	return fmt.Sprintf("lerd: Node in the PHP container is the image's own, not the site's %s yet; run `lerd shell` once to fetch it", spec)
}

// warnImageNode prints imageNodeWarning to stderr, out of the command's output.
func warnImageNode(cwd string) {
	if w := imageNodeWarning(cwd); w != "" {
		fmt.Fprintln(os.Stderr, w)
	}
}
