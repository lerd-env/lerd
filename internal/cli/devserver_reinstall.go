package cli

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/geodro/lerd/internal/config"
	gitpkg "github.com/geodro/lerd/internal/git"
	"github.com/geodro/lerd/internal/podman"
)

// installMarkers are the files package managers write as an install finishes:
// npm, pnpm, yarn 1, yarn berry with and without node_modules, and bun.
var installMarkers = []string{
	"node_modules/.package-lock.json",
	"node_modules/.modules.yaml",
	"node_modules/.yarn-integrity",
	"node_modules/.yarn-state.yml",
	".yarn/install-state.gz",
	"node_modules/.bun-tag",
}

// checkoutState is what the last check saw of one checkout.
type checkoutState struct {
	marker time.Time
	// units are the dev servers seen running, kept so one a branch change stops
	// declaring is still restarted onto the new packages.
	units []string
}

// DevServerInstalls notices a JS install under a running dev server, whatever
// ran it, by the marker the package manager writes once the install is done.
type DevServerInstalls struct {
	seen map[string]*checkoutState
	fws  map[string]detectedFramework
}

// detectedFramework is a checkout's framework, with the state of the files it
// was detected from.
type detectedFramework struct {
	fw    *config.Framework
	files string
}

// frameworkFiles are the checkout's files its framework and version are
// detected from; it is detected again only when one of them changes.
var frameworkFiles = []string{"composer.lock", "composer.json", "package.json", ".lerd.yaml", ".lerd.local.yaml"}

// detectFramework is a seam for tests.
var detectFramework = config.GetFrameworkForDir

func NewDevServerInstalls() *DevServerInstalls {
	return &DevServerInstalls{seen: map[string]*checkoutState{}, fws: map[string]detectedFramework{}}
}

// framework returns the checkout's framework, detected again only when what it
// is resolved from changed, a stat each instead of a full detection.
func (d *DevServerInstalls) framework(site *config.Site, path string) *config.Framework {
	key := frameworkKey(site.Framework, path)
	if f, ok := d.fws[path]; ok && f.files == key {
		return f.fw
	}
	fw, ok := detectFramework(site.Framework, path)
	if !ok {
		fw = nil
	}
	d.fws[path] = detectedFramework{fw: fw, files: key}
	return fw
}

// frameworkKey fingerprints everything a framework is resolved from: the
// site's framework, the checkout's files, the user's overlay of that framework,
// and the store's definitions.
func frameworkKey(name, path string) string {
	var key strings.Builder
	key.WriteString(name + ";")
	stat := func(p string) {
		if info, err := os.Stat(p); err == nil {
			fmt.Fprintf(&key, "%s:%d:%d;", p, info.Size(), info.ModTime().UnixNano())
		}
	}
	for _, f := range frameworkFiles {
		stat(filepath.Join(path, f))
	}
	stat(filepath.Join(config.FrameworksDir(), name+".yaml"))
	stat(config.StoreFrameworksDir())
	stat(config.StorePackagesDir())
	return key.String()
}

// Check restarts the running dev servers of the site's checkouts, its own and
// its worktrees', whose packages were installed again since the last check.
func (d *DevServerInstalls) Check(site *config.Site) error {
	paths := []string{site.Path}
	if wts, err := gitpkg.DetectWorktrees(site.Path, site.PrimaryDomain()); err == nil {
		for _, wt := range wts {
			paths = append(paths, wt.Path)
		}
	}
	var errs []error
	for _, path := range paths {
		running := runningDevServers(site, path, d.framework(site, path))
		st, known := d.seen[path]
		if !known {
			st = &checkoutState{}
			d.seen[path] = st
		}
		if d.reinstalled(st, path, known) {
			errs = append(errs, restartDevServers(path, union(running, st.units)))
		}
		st.units = running
	}
	return errors.Join(errs...)
}

// reinstalled reports a marker newer than the last one; the first look records,
// "none yet" included. A failed install writes none and is left alone: its
// packages are broken, and the unit writes the config back on its next start.
func (d *DevServerInstalls) reinstalled(st *checkoutState, path string, known bool) bool {
	marker := newestMarker(path)
	prev := st.marker
	if !marker.IsZero() {
		st.marker = marker
	}
	return known && marker.After(prev)
}

func newestMarker(path string) time.Time {
	var newest time.Time
	for _, m := range installMarkers {
		if info, err := os.Stat(filepath.Join(path, m)); err == nil && info.ModTime().After(newest) {
			newest = info.ModTime()
		}
	}
	return newest
}

// runningDevServers names the units of the checkout's declared dev servers that run.
func runningDevServers(site *config.Site, path string, fw *config.Framework) []string {
	if fw == nil {
		return nil
	}
	var units []string
	for name, w := range fw.Workers {
		unit := WorkerUnitName(site.Name, path, name)
		if w.Host && unitIsActiveOrActivating(unit) && config.DevServerToolForWorker(path, w, resolveWorkerCommand(path, name, w)) != nil {
			units = append(units, unit)
		}
	}
	sort.Strings(units)
	return units
}

// restartDevServers restarts the units still running. The files are written back
// first: a unit from before the pre-start step has none to do it.
func restartDevServers(path string, units []string) error {
	if len(units) == 0 {
		return nil
	}
	if err := RestoreDevServerFiles(path); err != nil {
		return err
	}
	var errs []error
	for _, unit := range units {
		if !unitIsActiveOrActivating(unit) {
			continue
		}
		if err := podman.RestartUnit(unit); err != nil {
			errs = append(errs, fmt.Errorf("restarting %s after an install: %w", unit, err))
		}
	}
	return errors.Join(errs...)
}

func union(a, b []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, s := range append(append([]string{}, a...), b...) {
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	sort.Strings(out)
	return out
}
