package stats

import (
	"maps"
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
	KindVM          = "vm"
)

// rowContext is what lerd knows about the names rows carry: its own units, the
// registered sites, and which services are installed or left orphaned.
type rowContext struct {
	lerd  map[string]bool
	sites []siteIdent
	// units maps each worker unit a site declares to its owner, with no site
	// when two sites declare it.
	units     map[string]unitOwner
	installed func(string) bool
	orphaned  func(string) bool
}

// unitOwner is the site, worker, and worktree or instance a declared worker
// unit runs for.
type unitOwner struct{ site, worker, worktree, instance string }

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
	for _, s := range reg.Sites {
		wts, _ := git.DetectWorktrees(s.Path, s.PrimaryDomain())
		rc.addSite(s, wts)
	}
	return rc
}

// addSite records a site, its worktrees, and the worker units it declares; a
// unit two sites declare is left with no owner.
func (rc *rowContext) addSite(s config.Site, wts []git.Worktree) {
	id := siteIdent{name: s.Name, worktrees: map[string]bool{}}
	if rc.units == nil {
		rc.units = map[string]unitOwner{}
	}
	units := workerUnitsIn(s.Path, s.Name, "")
	for _, wt := range wts {
		slug := config.WorktreeUnitSlug(filepath.Base(wt.Path))
		id.worktrees[slug] = true
		// A worktree runs its parent's workers and those its own checkout lists.
		maps.Copy(units, workerUnitsIn(s.Path, s.Name, slug))
		maps.Copy(units, workerUnitsIn(wt.Path, s.Name, slug))
	}
	rc.sites = append(rc.sites, id)
	for unit, owner := range units {
		if prev, ok := rc.units[unit]; ok && prev.site != s.Name {
			rc.units[unit] = unitOwner{}
		} else {
			rc.units[unit] = owner
		}
	}
}

// workerUnitsIn are the units of the dev server and of the workers the
// .lerd.yaml and .lerd.local.yaml in dir list, for site and its worktree, if any.
func workerUnitsIn(dir, site, worktree string) map[string]unitOwner {
	workers := []string{config.HostProxyWorkerName}
	if proj, err := config.LoadProjectConfig(dir); err == nil && proj != nil {
		workers = append(workers, proj.WantedWorkers()...)
		for w := range proj.CustomWorkers {
			workers = append(workers, w)
		}
	}
	units := map[string]unitOwner{}
	for _, w := range workers {
		units[config.WorkerUnit(w, site, worktree)] = unitOwner{site: site, worker: w, worktree: worktree}
		if worktree != "" {
			continue
		}
		for _, inst := range config.DeclaredInstanceNames(dir) {
			units[config.InstanceWorkerUnit(w, site, inst)] = unitOwner{site: site, worker: w, instance: inst}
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
	if u, ok := rc.units[name]; ok {
		return KindWorker, u.site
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

// workerParts splits a worker row of site into its worker, and its worktree or
// instance: from the unit the site declares, else at the first tail that is the
// site or a worktree of it, so worker send-mail on site mail is not read as send.
func workerParts(name, site string, rc rowContext) (worker, worktree, instance string) {
	if u, ok := rc.units[name]; ok && u.site == site {
		return u.worker, u.worktree, u.instance
	}
	body := strings.TrimPrefix(name, "lerd-")
	for _, s := range rc.sites {
		if s.name != site {
			continue
		}
		for _, tail := range workerTails(body) {
			if s.owns(tail) {
				wt, _ := strings.CutPrefix(tail, site)
				return body[:len(body)-len(tail)-1], strings.TrimPrefix(wt, "-"), ""
			}
		}
	}
	return "", "", ""
}
