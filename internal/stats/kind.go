package stats

import (
	"strings"

	"github.com/geodro/lerd/internal/config"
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
	lerd      map[string]bool
	sites     []string
	installed func(string) bool
	orphaned  func(string) bool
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
	if reg, err := config.LoadSites(); err == nil && reg != nil {
		for _, s := range reg.Sites {
			rc.sites = append(rc.sites, s.Name)
		}
	}
	return rc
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
			if s := rc.siteOf("-" + tail); s != "" {
				return KindSiteRuntime, s
			}
		}
	}
	if s := rc.siteOf(rest); s != "" {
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

// siteOf finds the registered site in a unit name's <kind>-<site> body, or
// <kind>-<site>-<worktree> for a worktree. The longest name wins, so "app"
// never claims "my-app"'s rows.
func (rc rowContext) siteOf(body string) string {
	best := ""
	for _, s := range rc.sites {
		if len(s) > len(best) && (strings.HasSuffix(body, "-"+s) || strings.Contains(body, "-"+s+"-")) {
			best = s
		}
	}
	return best
}
