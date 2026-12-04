package cli

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/geodro/lerd/internal/linker"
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
// runs for cwd, once. Link, park, resume, isolate:node and lerd shell call it,
// where the one-off download has time; the exec shims never block on it.
func ensureContainerNode(cwd string, r linker.Reporter) {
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
		r.Warn("the PHP container keeps the image's own Node: %s is outside your home folder, which is all the container sees", nodeDet.MuslRoot())
		return
	}
	if _, err := os.Stat(filepath.Join(nodeDet.MuslRoot(), version, "bin", "node")); err != nil {
		step := r.Step("fetching Node " + version + " for the PHP container")
		if _, err := nodeDet.MuslBin(context.Background(), version, io.Discard); err != nil {
			step.Fail(err)
			r.Warn("the PHP container keeps the image's own Node: %v", err)
			return
		}
		step.OK("")
	}
	// The spec can name no version ("lts/iron") or match a newer cached patch
	// than the host now runs, so the shims follow what the host resolved.
	_ = nodeDet.RememberSpec(phpDet.ProjectRoot(cwd), spec, version)
}

// warnImageNode prints php.ImageNodeWarning to stderr, out of the command's output.
func warnImageNode(cwd string) {
	if w := phpDet.ImageNodeWarning(cwd); w != "" {
		fmt.Fprintln(os.Stderr, w)
	}
}
