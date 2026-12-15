package plugins

import (
	"fmt"
	"maps"
	"os/exec"
	"regexp"
	"strings"

	"github.com/geodro/lerd/internal/config"
)

// Process is a long-lived executable lerd keeps running as a supervised unit
// once the plugin starts it.
type Process struct {
	Name string `yaml:"name" json:"name"`
	Run  string `yaml:"run" json:"run"`
	// Site runs it as one unit per site the plugin starts it for, which
	// suspends, pauses and unlinks with that site.
	Site bool `yaml:"site,omitempty" json:"site,omitempty"`
}

// SurfaceProcess is the surface a plugin's long-lived process runs under.
const SurfaceProcess = "process"

// processUnitPrefix starts every plugin process unit's name.
const processUnitPrefix = "lerd-plugin-"

// A process name has no dash, so the unit name splits back unambiguously.
var processNameRe = regexp.MustCompile(`^[a-z][a-z0-9]*$`)

func (p *Plugin) validateProcesses() error {
	seen := map[string]bool{}
	for _, proc := range p.Processes {
		if !processNameRe.MatchString(proc.Name) {
			return fmt.Errorf("process name %q must be lowercase letters and digits", proc.Name)
		}
		if seen[proc.Name] {
			return fmt.Errorf("process %q is declared twice", proc.Name)
		}
		seen[proc.Name] = true
		if err := p.checkExecutable(proc.Run); err != nil {
			return err
		}
	}
	return nil
}

// Process returns the process the plugin declares under name.
func (p *Plugin) Process(name string) (Process, bool) {
	for _, proc := range p.Processes {
		if proc.Name == name {
			return proc, true
		}
	}
	return Process{}, false
}

// ProcessUnit is the unit a plugin's process runs as.
func ProcessUnit(plugin, process string) string {
	return processUnitPrefix + plugin + "-" + process
}

// siteUnitSep comes before the site in a site process's unit. Neither a plugin
// nor a process name can hold it, so the site is everything after the first one.
const siteUnitSep = "_"

// SiteProcessUnit is the unit a plugin's process runs as for one site.
func SiteProcessUnit(plugin, process, site string) string {
	return ProcessUnit(plugin, process) + siteUnitSep + site
}

// ParseProcessUnit splits any plugin process unit back into plugin, process
// and site, which is empty for a process that belongs to no site.
func ParseProcessUnit(unit string) (plugin, process, site string, ok bool) {
	head, site, hasSite := strings.Cut(unit, siteUnitSep)
	if hasSite && site == "" {
		return "", "", "", false
	}
	plugin, process, ok = ProcessOfUnit(head)
	if !ok {
		return "", "", "", false
	}
	return plugin, process, site, true
}

// ProcessWorker is how a site lists one of its plugin processes beside its
// workers, among those an idle suspend or a pause stopped. Worker names may not
// start with plugin-, so it never matches a framework worker.
func ProcessWorker(plugin, process string) string {
	return strings.TrimPrefix(ProcessUnit(plugin, process), "lerd-")
}

// ProcessOfWorker splits a name from ProcessWorker back into plugin and process.
func ProcessOfWorker(worker string) (plugin, process string, ok bool) {
	return ProcessOfUnit("lerd-" + worker)
}

// IsProcessUnit reports whether unit runs a plugin's process, so the worker
// code that matches units by site name leaves it alone.
func IsProcessUnit(unit string) bool { return strings.HasPrefix(unit, processUnitPrefix) }

// ProcessOfUnit splits the unit of a process that belongs to no site back into
// plugin and process; a site process's unit does not parse.
func ProcessOfUnit(unit string) (plugin, process string, ok bool) {
	rest, ok := strings.CutPrefix(unit, processUnitPrefix)
	if !ok {
		return "", "", false
	}
	i := strings.LastIndex(rest, "-")
	if i <= 0 || !nameRe.MatchString(rest[:i]) || !processNameRe.MatchString(rest[i+1:]) {
		return "", "", false
	}
	return rest[:i], rest[i+1:], true
}

// ProcessCommand builds a declared process that belongs to no site, run in the
// plugin's folder with LERD_PROCESS naming it beside the variables every
// surface gets.
func (p *Plugin) ProcessCommand(name string) (*exec.Cmd, error) {
	return p.processCommand(name, nil)
}

// SiteProcessCommand builds a site process for site, which it learns the way
// a site command does.
func (p *Plugin) SiteProcessCommand(name string, site *config.Site) (*exec.Cmd, error) {
	return p.processCommand(name, site)
}

func (p *Plugin) processCommand(name string, site *config.Site) (*exec.Cmd, error) {
	proc, ok := p.Process(name)
	if !ok {
		return nil, fmt.Errorf("plugin %s declares no process %q", p.Name, name)
	}
	env := map[string]string{"LERD_PROCESS": name}
	switch {
	case proc.Site && site == nil:
		return nil, fmt.Errorf("process %s of plugin %s runs for a site: name one", name, p.Name)
	case !proc.Site && site != nil:
		return nil, fmt.Errorf("process %s of plugin %s belongs to no site", name, p.Name)
	case site != nil:
		maps.Copy(env, Env(SitePayload(site)))
	}
	cmd, err := p.Command(proc.Run, SurfaceProcess, nil, env)
	if err != nil {
		return nil, err
	}
	cmd.Dir = p.Dir
	return cmd, nil
}
