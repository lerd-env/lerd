package config

import (
	"fmt"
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
// each one an instance's workers: list names, unless worker_overrides turns it off.
func (c *ProjectConfig) RunWorkers() []string {
	out := slices.Clone(c.WantedWorkers())
	for _, inst := range c.Instances {
		if inst.Workers == nil {
			continue
		}
		for _, w := range *inst.Workers {
			if wanted, set := c.WorkerOverrides[w]; (!set || wanted) && !slices.Contains(out, w) {
				out = append(out, w)
			}
		}
	}
	sort.Strings(out)
	return out
}
