package sitedoctor

import (
	"fmt"
	"strings"

	"github.com/geodro/lerd/internal/config"
	phpDet "github.com/geodro/lerd/internal/php"
)

// instanceRun is what a doctor run for one instance changes: the env its
// commands run with, the values its env checks read over the file, and the
// domain it is probed on. The zero value is the main.
type instanceRun struct {
	env    []string
	values map[string]string
	domain string
}

// resolveInstance refuses an instance the site does not declare, rather than
// quietly checking the main in its place. In a worktree it is the worktree's
// copy of the instance, on the worktree's domain for it.
func resolveInstance(path, name string) (instanceRun, error) {
	if name == "" {
		return instanceRun{}, nil
	}
	env, err := phpDet.InstanceEnv(path, name, "", nil)
	if err != nil {
		return instanceRun{}, err
	}
	site, err := config.FindSiteByPath(path)
	root, parent, inWorktree := phpDet.WorktreeRootFor(path)
	if inWorktree {
		site, err = parent, nil
	}
	if err != nil || site == nil {
		return instanceRun{}, fmt.Errorf("instance %s was named, and %s is no lerd site", name, path)
	}
	inst, _, err := site.ResolveInstance(name)
	if err != nil {
		return instanceRun{}, err
	}
	run := instanceRun{env: env, values: site.InstanceValues(inst), domain: inst.PrimaryDomain()}
	for _, e := range env {
		if branch, ok := strings.CutPrefix(e, "LERD_BRANCH="); ok {
			run.domain = site.WorktreeInstance(inst, branch).PrimaryDomain()
			run.values = site.WorktreeInstanceValues(inst, branch, root)
		}
	}
	return run, nil
}

// overlay reads the instance's own values before the file, as its processes do.
func (r instanceRun) overlay(read func(string) string) func(string) string {
	if len(r.values) == 0 {
		return read
	}
	return func(key string) string {
		if v, ok := r.values[key]; ok {
			return v
		}
		return read(key)
	}
}
