package systemd

import (
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/geodro/lerd/internal/config"
	gitpkg "github.com/geodro/lerd/internal/git"
	"github.com/geodro/lerd/internal/plugins"
)

// WriteService writes a systemd user service unit file.
func WriteService(name, content string) error {
	dir := config.SystemdUserDir()
	if err := os.MkdirAll(dir, 0755); err != nil {
		return err
	}
	path := filepath.Join(dir, name+".service")
	config.GuardRealWrite(path)
	return os.WriteFile(path, []byte(content), 0644)
}

// WriteServiceIfChanged writes the unit file only when the content differs from
// what is already on disk. Returns true if the file was written (caller should
// run daemon-reload), false if it was unchanged (daemon-reload not needed).
func WriteServiceIfChanged(name, content string) (bool, error) {
	dir := config.SystemdUserDir()
	if err := os.MkdirAll(dir, 0755); err != nil {
		return false, err
	}
	path := filepath.Join(dir, name+".service")
	if existing, err := os.ReadFile(path); err == nil && string(existing) == content {
		return false, nil
	}
	config.GuardRealWrite(path)
	return true, os.WriteFile(path, []byte(content), 0644)
}

// WriteTimerIfChanged writes a systemd user timer unit file when its
// content differs from what is already on disk. Returns true when the
// file was written so the caller knows to run daemon-reload.
func WriteTimerIfChanged(name, content string) (bool, error) {
	dir := config.SystemdUserDir()
	if err := os.MkdirAll(dir, 0755); err != nil {
		return false, err
	}
	path := filepath.Join(dir, name+".timer")
	if existing, err := os.ReadFile(path); err == nil && string(existing) == content {
		return false, nil
	}
	config.GuardRealWrite(path)
	return true, os.WriteFile(path, []byte(content), 0644)
}

// RemoveTimer removes a systemd user timer unit file.
func RemoveTimer(name string) error {
	path := filepath.Join(config.SystemdUserDir(), name+".timer")
	config.GuardRealWrite(path)
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

// EnableService enables a systemd user service.
func EnableService(name string) error { return DBusEnableService(name) }

// StartService starts a systemd user service.
func StartService(name string) error { return DBusStartUnit(name) }

// DisableService disables a systemd user service.
func DisableService(name string) error { return DBusDisableService(name) }

// RestartService restarts a systemd user service.
func RestartService(name string) error { return DBusRestartUnit(name) }

// IsServiceEnabled returns true if the systemd user service is enabled.
func IsServiceEnabled(name string) bool { return DBusIsEnabled(name) }

// IsServiceActive returns true if the systemd user service is currently active.
func IsServiceActive(name string) bool { return DBusActiveState(name) == "active" }

// IsServiceActiveOrRestarting returns true if the service is active or in a
// restart loop (activating). Used to detect workers that should be stopped on unlink.
func IsServiceActiveOrRestarting(name string) bool {
	state := DBusActiveState(name)
	return state == "active" || state == "activating"
}

// unitBelongsToLongerSite reports whether the unit file belongs to a registered
// site whose name is longer than siteName and ends with "-<siteName>" worth of
// collision (e.g. unit "...-admin-astrolov.service" belongs to "admin-astrolov",
// not "astrolov"). Used to keep one site's workers from leaking into another
// whose name is a suffix of it.
func unitBelongsToLongerSite(unitFile, siteName string, sites []config.Site) bool {
	for _, s := range sites {
		if len(s.Name) > len(siteName) && strings.HasSuffix(unitFile, "-"+s.Name+".service") {
			return true
		}
	}
	return false
}

// WorkerUnit pairs a worker name with the unit file that carries it, so a
// caller that needs to act on the unit does not have to rebuild its name.
type WorkerUnit struct {
	Worker string
	Unit   string
}

// scanUndeclaredWorkerUnits walks the user unit directory for lerd-<worker>-<site>
// units whose worker is not in known, filtering out the units that only look like
// this site's: another site's worktree, a longer site name whose suffix collides,
// and lerd's own per-site infrastructure.
func scanUndeclaredWorkerUnits(siteName string, known map[string]bool) []WorkerUnit {
	suffix := "-" + siteName + ".service"
	prefix := "lerd-"
	entries, err := os.ReadDir(config.SystemdUserDir())
	if err != nil {
		return nil
	}
	// Pre-loaded so worktree units (lerd-<wname>-<parent>-<wt>.service) can
	// be filtered out instead of mis-attributed as orphans of <wt>.
	var sites []config.Site
	if reg, err := config.LoadSites(); err == nil {
		sites = reg.Sites
	}
	// A host-proxy site's dev server (lerd-app-<site>) is the site's main
	// process, never an orphan; recognised here so no caller has to special-case
	// it around every scan.
	hostProxySite := false
	for _, s := range sites {
		if s.Name == siteName && s.IsHostProxy() {
			hostProxySite = true
			break
		}
	}
	var found []WorkerUnit
	for _, e := range entries {
		name := e.Name()
		if !strings.HasPrefix(name, prefix) || !strings.HasSuffix(name, suffix) {
			continue
		}
		workerName := strings.TrimPrefix(name, prefix)
		workerName = strings.TrimSuffix(workerName, suffix)
		// A plugin's process (lerd-plugin-<plugin>-<process>) is never a site's worker.
		if workerName == "" || plugins.IsProcessUnit(strings.TrimSuffix(name, ".service")) {
			continue
		}
		if hostProxySite && workerName == config.HostProxyWorkerName {
			continue
		}
		// Skip non-worker units.
		switch workerName {
		case "php84-fpm", "php83-fpm", "php82-fpm", "php81-fpm", "php80-fpm",
			"nginx", "dns", "dns-forwarder", "watcher", "ui", "stripe":
			continue
		}
		if known[workerName] {
			continue
		}
		if UnitBelongsToOtherSiteWorktree(workerName, siteName, sites) {
			continue
		}
		// Skip units owned by a registered site with a longer name whose suffix
		// collides: lerd-queue-admin-astrolov is admin-astrolov's queue, not
		// astrolov's "queue-admin". Without this, a group secondary's workers
		// leak into the parent (and idle-suspend would stop them).
		if unitBelongsToLongerSite(name, siteName, sites) {
			continue
		}
		found = append(found, WorkerUnit{Worker: workerName, Unit: strings.TrimSuffix(name, ".service")})
	}
	sort.Slice(found, func(i, j int) bool { return found[i].Unit < found[j].Unit })
	return found
}

// FindOrphanedWorkers scans systemd unit files for worker units belonging to
// the given site that are running but not present in the known workers set.
func FindOrphanedWorkers(siteName string, known map[string]bool) []string {
	var orphans []string
	for _, wu := range scanUndeclaredWorkerUnits(siteName, known) {
		if IsServiceActiveOrRestarting(wu.Unit) {
			orphans = append(orphans, wu.Worker)
		}
	}
	sort.Strings(orphans)
	return orphans
}

// StaleWorkerUnits returns every unit file left behind for a worker the site no
// longer declares, running or not. FindOrphanedWorkers answers the narrower
// question of what to offer stopping right now; this one answers what is still
// on disk, which is what a definition that dropped a worker leaves behind:
// armed for boot, walked by the self-heal detector, and removable only by hand.
func StaleWorkerUnits(siteName string, declared map[string]bool) []WorkerUnit {
	return scanUndeclaredWorkerUnits(siteName, declared)
}

// UnitBelongsToOtherSiteWorktree reports whether the parsed candidate
// (workerName=<wname>-<parent>, thisSite=<wt>) is actually the worktree unit
// lerd-<wname>-<parent>-<wt>.service of another registered site.
func UnitBelongsToOtherSiteWorktree(workerName, thisSite string, sites []config.Site) bool {
	if !strings.Contains(workerName, "-") {
		return false
	}
	for off := 0; off < len(workerName); {
		idx := strings.Index(workerName[off:], "-")
		if idx == -1 {
			return false
		}
		parentName := workerName[off+idx+1:]
		off += idx + 1
		for _, s := range sites {
			if s.Name != parentName {
				continue
			}
			wts, _ := gitpkg.DetectWorktrees(s.Path, s.PrimaryDomain())
			for _, wt := range wts {
				if filepath.Base(wt.Path) == thisSite {
					return true
				}
			}
		}
	}
	return false
}
