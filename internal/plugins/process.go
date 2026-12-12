package plugins

import (
	"fmt"
	"os/exec"
	"regexp"
	"strings"
)

// Process is a long-lived executable lerd keeps running as a supervised unit
// once the plugin starts it.
type Process struct {
	Name string `yaml:"name" json:"name"`
	Run  string `yaml:"run" json:"run"`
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

// IsProcessUnit reports whether unit runs a plugin's process, so the worker
// code that matches units by site name leaves it alone.
func IsProcessUnit(unit string) bool { return strings.HasPrefix(unit, processUnitPrefix) }

// ProcessOfUnit splits a plugin process unit back into plugin and process.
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

// ProcessCommand builds the declared process, run in the plugin's folder with
// LERD_PROCESS naming it beside the variables every surface gets.
func (p *Plugin) ProcessCommand(name string) (*exec.Cmd, error) {
	proc, ok := p.Process(name)
	if !ok {
		return nil, fmt.Errorf("plugin %s declares no process %q", p.Name, name)
	}
	cmd, err := p.Command(proc.Run, SurfaceProcess, nil, map[string]string{"LERD_PROCESS": name})
	if err != nil {
		return nil, err
	}
	cmd.Dir = p.Dir
	return cmd, nil
}
