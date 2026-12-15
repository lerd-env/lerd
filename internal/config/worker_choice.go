package config

import (
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

// WantedWorkers returns the workers lerd should bring back for this checkout:
// the team's workers list with this developer's worker_overrides applied, so a
// worker the team adds later still reaches everyone who never touched it.
func (c *ProjectConfig) WantedWorkers() []string {
	if len(c.WorkerOverrides) == 0 {
		return c.Workers
	}
	var out []string
	for _, w := range c.Workers {
		if wanted, set := c.WorkerOverrides[w]; !set || wanted {
			out = append(out, w)
		}
	}
	for w, wanted := range c.WorkerOverrides {
		if wanted && !slices.Contains(c.Workers, w) {
			out = append(out, w)
		}
	}
	sort.Strings(out)
	return out
}

// SetProjectWorkerWanted records a worker start or stop under worker_overrides
// in .lerd.local.yaml, dropping the entry when it matches the team list.
func SetProjectWorkerWanted(dir, name string, wanted bool) error {
	name = strings.TrimSpace(name)
	if name == "" || strings.ContainsAny(name, " \t\n\r") {
		return fmt.Errorf("invalid worker name %q", name)
	}
	if _, err := os.Stat(filepath.Join(dir, ".lerd.yaml")); err != nil {
		// Setup can start workers before anything wrote the file; a start
		// creates it and then follows the same rules, instead of being lost.
		if !wanted {
			return nil
		}
		if err := os.WriteFile(filepath.Join(dir, ".lerd.yaml"), nil, 0o644); err != nil {
			return err
		}
	}
	cfg, err := LoadProjectConfig(dir)
	if err != nil {
		return err
	}
	// Until .lerd.yaml is committed the choice is the team default being
	// written. An older local workers list outranks it, so then it stays an override.
	if !committedToGit(dir) && !localSetsWorkers(dir) {
		err = updateProjectConfig(dir, func(c *ProjectConfig) {
			c.Workers = slices.DeleteFunc(c.Workers, func(w string) bool { return w == name })
			if wanted {
				c.Workers = append(c.Workers, name)
			}
		})
		if err == nil {
			// An override recorded before this rule would otherwise outvote the list.
			err = setLocalOverrideFieldNode(dir, "worker_overrides", name, nil)
		}
		invalidateProjectConfigCache(dir)
		return err
	}
	var value *yaml.Node
	if slices.Contains(cfg.Workers, name) != wanted {
		value = &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!bool", Value: strconv.FormatBool(wanted)}
	}
	err = setLocalOverrideFieldNode(dir, "worker_overrides", name, value)
	invalidateProjectConfigCache(dir)
	return err
}

// ClearInstanceWorkerOverrides drops name from every instance's worker_overrides
// in dir's local override file, since a stop the user asks of the whole site is
// the choice for every instance.
func ClearInstanceWorkerOverrides(dir, name string) error {
	return clearInstanceWorkerChoices(dir, name, func(*yaml.Node) bool { return true })
}

// ClearInstanceWorkerStops drops only the stops, for a start of the whole site,
// which takes down no copy an instance started for itself.
func ClearInstanceWorkerStops(dir, name string) error {
	return clearInstanceWorkerChoices(dir, name, func(choice *yaml.Node) bool { return choice.Value == "false" })
}

func clearInstanceWorkerChoices(dir, name string, drop func(choice *yaml.Node) bool) error {
	root, err := loadMapping(LocalOverridePath(dir))
	if err != nil {
		return err
	}
	insts := mappingValue(root, "instances")
	if insts == nil || insts.Kind != yaml.MappingNode {
		return nil
	}
	var chose []string
	for i := 0; i+1 < len(insts.Content); i += 2 {
		if choice := mappingValue(mappingValue(insts.Content[i+1], "worker_overrides"), name); choice != nil && drop(choice) {
			chose = append(chose, insts.Content[i].Value)
		}
	}
	if len(chose) == 0 {
		return nil
	}
	for _, inst := range chose {
		setNested(root, nil, []string{"instances", inst, "worker_overrides", name})
	}
	err = writeLocalMapping(dir, root)
	invalidateProjectConfigCache(dir)
	return err
}

// SetInstanceWorkerWanted records one instance's worker start or stop under its
// worker_overrides in .lerd.local.yaml, dropping the entry when the instance
// would run the worker, or not, as wanted without it.
func SetInstanceWorkerWanted(dir, instance, name string, wanted bool) error {
	cfg, err := LoadProjectConfig(dir)
	if err != nil {
		return err
	}
	inst, ok := cfg.Instances[instance]
	if !ok {
		return fmt.Errorf("%s declares no instance %q", dir, instance)
	}
	// An entry of worker_overrides alone declares nothing, so recording one would delete the instance.
	base, err := loadMapping(filepath.Join(dir, ".lerd.yaml"))
	if err != nil {
		return err
	}
	if mappingValue(mappingValue(base, "instances"), instance) == nil {
		return fmt.Errorf("instance %q is declared only in %s, so -i cannot record its choice; set its workers: list there instead", instance, LocalOverrideFile)
	}
	inst.WorkerOverrides = maps.Clone(inst.WorkerOverrides)
	delete(inst.WorkerOverrides, name)
	var value *yaml.Node
	if slices.Contains(cfg.instanceWorkers(inst), name) != wanted {
		value = &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!bool", Value: strconv.FormatBool(wanted)}
	}
	err = setLocalOverrideNested(dir, value, "instances", instance, "worker_overrides", name)
	invalidateProjectConfigCache(dir)
	return err
}

// committedToGit reports whether dir's .lerd.yaml is tracked by git.
func committedToGit(dir string) bool {
	return exec.Command("git", "-C", dir, "ls-files", "--error-unmatch", ".lerd.yaml").Run() == nil
}

// localSetsWorkers reports whether dir's .lerd.local.yaml has its own workers list.
func localSetsWorkers(dir string) bool {
	root, err := loadMapping(LocalOverridePath(dir))
	return err == nil && root != nil && mappingValue(root, "workers") != nil
}

// RunWorkers is every worker lerd runs for the checkout: WantedWorkers and
// each one an instance runs, by instanceWorkers.
func (c *ProjectConfig) RunWorkers() []string {
	out := slices.Clone(c.WantedWorkers())
	for _, inst := range c.Instances {
		for _, w := range c.instanceWorkers(inst) {
			if !slices.Contains(out, w) {
				out = append(out, w)
			}
		}
	}
	sort.Strings(out)
	return out
}

// instanceWorkers is the instance's list: its own workers: list less what the
// project's worker_overrides turns off, else none, so a new instance starts
// nothing, and then its own worker_overrides, which win.
func (c *ProjectConfig) instanceWorkers(inst InstanceConfig) []string {
	var out []string
	if inst.Workers != nil {
		out = slices.DeleteFunc(slices.Clone(*inst.Workers), func(w string) bool {
			wanted, set := c.WorkerOverrides[w]
			return set && !wanted
		})
	}
	if len(inst.WorkerOverrides) == 0 {
		return out
	}
	out = slices.DeleteFunc(slices.Clone(out), func(w string) bool {
		wanted, set := inst.WorkerOverrides[w]
		return set && !wanted
	})
	for w, wanted := range inst.WorkerOverrides {
		if wanted && !slices.Contains(out, w) {
			out = append(out, w)
		}
	}
	sort.Strings(out)
	return out
}
