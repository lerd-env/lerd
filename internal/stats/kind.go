package stats

import (
	"path/filepath"
	"strings"

	"github.com/geodro/lerd/internal/config"
	"github.com/geodro/lerd/internal/git"
	"github.com/geodro/lerd/internal/lifecycle"
	"github.com/geodro/lerd/internal/nativephp"
	"github.com/geodro/lerd/internal/podman"
	"github.com/geodro/lerd/internal/serviceops"
)

// What a row is. A row lerd cannot place has no kind.
const (
	KindService     = "service"
	KindSiteRuntime = "site_runtime"
	KindWorker      = "worker"
	KindNativePHP   = "native_php"
	KindLerd        = "lerd"
	KindOrphaned    = "orphaned"
)

// rowContext is what lerd knows about the names rows carry: its own units, the
// registered sites, and which services are installed or left orphaned.
type rowContext struct {
	lerd  map[string]bool
	sites []siteIdent
	// units maps each worker unit a site declares to it, "" when two sites do.
	units     map[string]string
	installed func(string) bool
	orphaned  func(string) bool
}

// siteIdent is a registered site and the unit slugs of its worktrees.
type siteIdent struct {
	name      string
	worktrees map[string]bool
}

// rowContextFn is a var so tests stand in for the registry and the services.
var rowContextFn = loadRowContext

func loadRowContext() rowContext {
	rc := rowContext{
		lerd:      map[string]bool{podman.WebServerUnit: true},
		installed: serviceops.ServiceInstalled,
		orphaned:  serviceops.ServiceOrphaned,
	}
	for _, u := range lifecycle.QuitProcessUnits() {
		rc.lerd[u] = true
	}
	reg, err := config.LoadSites()
	if err != nil || reg == nil {
		return rc
	}
	rc.units = map[string]string{}
	for _, s := range reg.Sites {
		id := siteIdent{name: s.Name, worktrees: map[string]bool{}}
		if wts, err := git.DetectWorktrees(s.Path, s.PrimaryDomain()); err == nil {
			for _, wt := range wts {
				id.worktrees[config.WorktreeUnitSlug(filepath.Base(wt.Path))] = true
			}
		}
		rc.sites = append(rc.sites, id)
		for _, u := range declaredWorkerUnits(s, id) {
			if prev, ok := rc.units[u]; ok && prev != s.Name {
				rc.units[u] = ""
			} else {
				rc.units[u] = s.Name
			}
		}
	}
	return rc
}

// declaredWorkerUnits are the units of the workers a site's .lerd.yaml lists
// and of its dev server, on the site and on each of its worktrees.
func declaredWorkerUnits(s config.Site, id siteIdent) []string {
	bases := []string{config.HostProxyWorkerUnit(s.Name)}
	if proj, err := config.LoadProjectConfig(s.Path); err == nil && proj != nil {
		for _, w := range proj.Workers {
			bases = append(bases, "lerd-"+w+"-"+s.Name)
		}
		for w := range proj.CustomWorkers {
			bases = append(bases, "lerd-"+w+"-"+s.Name)
		}
	}
	units := append([]string(nil), bases...)
	for wt := range id.worktrees {
		for _, b := range bases {
			units = append(units, b+"-"+wt)
		}
	}
	return units
}

// The per-site container names, as prefixes the site's name follows.
var siteRuntimePrefixes = []string{
	podman.FrankenPHPContainerName(""),
	podman.CustomContainerName(""),
	podman.CustomFPMContainerName(""),
}

// classify names what a row is and the site it belongs to, if any.
func classify(name string, rc rowContext) (kind, site string) {
	rest, ok := strings.CutPrefix(name, "lerd-")
	switch {
	case !ok:
		return "", ""
	case rc.lerd[name]:
		return KindLerd, ""
	case strings.HasPrefix(name, nativephp.UnitLabel("")):
		return KindNativePHP, ""
	case isSharedFPM(name):
		return KindSiteRuntime, ""
	case rc.installed != nil && rc.installed(rest):
		return KindService, ""
	case rc.orphaned != nil && rc.orphaned(rest):
		return KindOrphaned, ""
	}
	for _, p := range siteRuntimePrefixes {
		if tail, ok := strings.CutPrefix(name, p); ok {
			if s, fits := rc.ownerOf(tail); fits {
				return KindSiteRuntime, s
			}
		}
	}
	if s, ok := rc.units[name]; ok {
		return KindWorker, s
	}
	if s, fits := rc.ownerOf(workerTails(rest)...); fits {
		return KindWorker, s
	}
	return "", ""
}

// isSharedFPM matches the shared PHP-FPM containers podman.FPMUnitName names,
// lerd-php84-fpm, which serve every site on that version.
func isSharedFPM(name string) bool {
	pre, suf, _ := strings.Cut(podman.FPMUnitName("|"), "|")
	v, ok := strings.CutPrefix(name, pre)
	v, ok2 := strings.CutSuffix(v, suf)
	return ok && ok2 && v != "" && strings.Trim(v, "0123456789") == ""
}

// owns reports whether a unit name ends in this site's name or in one of its
// worktrees, <site>-<worktree>, so a worktree that does not exist never counts.
func (s siteIdent) owns(tail string) bool {
	if tail == s.name {
		return true
	}
	wt, ok := strings.CutPrefix(tail, s.name+"-")
	return ok && s.worktrees[wt]
}

// ownerOf is the one site any of the tails fits, and whether any site fits. A
// row two sites fit gets none, so streaming mode goes by its name and hides it.
func (rc rowContext) ownerOf(tails ...string) (string, bool) {
	owner, fits := "", false
	for _, s := range rc.sites {
		for _, t := range tails {
			if !s.owns(t) {
				continue
			}
			if fits && owner != s.name {
				return "", true
			}
			owner, fits = s.name, true
		}
	}
	return owner, fits
}

// workerTails are the ends of a <worker>-<site>[-<worktree>] body that could
// name the site, after each hyphen but the worker's own first word.
func workerTails(body string) []string {
	var tails []string
	for i := 1; i < len(body)-1; i++ {
		if body[i] == '-' {
			tails = append(tails, body[i+1:])
		}
	}
	return tails
}
