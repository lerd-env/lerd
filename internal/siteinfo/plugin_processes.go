package siteinfo

import (
	"slices"
	"sort"

	"github.com/geodro/lerd/internal/plugins"
)

// declaredSiteProcesses names, as plugins.ProcessWorker does, every site
// process the plugins allowed to run in the background declare; a seam for tests.
var declaredSiteProcesses = func() []string {
	loaded, _ := plugins.Load()
	var out []string
	for _, p := range loaded {
		if plugins.PermissionState(p, plugins.PermissionProcess) != plugins.PermissionAllowed {
			continue
		}
		for _, proc := range p.Processes {
			if proc.Site {
				out = append(out, plugins.ProcessWorker(p.Name, proc.Name))
			}
		}
	}
	return out
}

// sitePluginProcesses lists every declared site process like a worker, named
// as the idle-suspended list names it and labelled plugin/process. An asleep
// one has no unit, so it comes from that list.
func sitePluginProcesses(site string, idleSuspended []string) []WorkerInfo {
	byName := map[string]WorkerInfo{}
	for unit, state := range AllUnitStates() {
		plugin, process, s, ok := plugins.ParseProcessUnit(unit)
		if !ok || s != site {
			continue
		}
		name := plugins.ProcessWorker(plugin, process)
		byName[name] = WorkerInfo{
			Name:    name,
			Label:   plugin + "/" + process,
			Running: state == "active" || state == "activating",
			Failing: state == "failed",
		}
	}
	for _, w := range slices.Concat(idleSuspended, declaredSiteProcesses()) {
		if plugin, process, ok := plugins.ProcessOfWorker(w); ok {
			if _, seen := byName[w]; !seen {
				byName[w] = WorkerInfo{Name: w, Label: plugin + "/" + process}
			}
		}
	}
	out := make([]WorkerInfo, 0, len(byName))
	for _, w := range byName {
		out = append(out, w)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}
