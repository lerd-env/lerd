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
// in .lerd.local.yaml, dropping the entry when it matches the team list. No-op
// without a .lerd.yaml, for which nothing was ever restored.
func SetProjectWorkerWanted(dir, name string, wanted bool) error {
	name = strings.TrimSpace(name)
	if name == "" || strings.ContainsAny(name, " \t\n\r") {
		return fmt.Errorf("invalid worker name %q", name)
	}
	if _, err := os.Stat(filepath.Join(dir, ".lerd.yaml")); err != nil {
		return nil
	}
	cfg, err := LoadProjectConfig(dir)
	if err != nil {
		return err
	}
	// Until .lerd.yaml is committed nobody else has it, so the choice is the
	// team default being written; a local file then would be committed with it.
	if !committedToGit(dir) {
		err = updateProjectConfig(dir, func(c *ProjectConfig) {
			c.Workers = slices.DeleteFunc(c.Workers, func(w string) bool { return w == name })
			if wanted {
				c.Workers = append(c.Workers, name)
			}
		})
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
