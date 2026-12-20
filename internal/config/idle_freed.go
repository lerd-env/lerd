package config

import (
	"os"
	"path/filepath"
	"sync"

	"gopkg.in/yaml.v3"
)

// IdleFreedUnit is the memory one unit held when idle-suspend put it to sleep,
// and whether it held it inside the Podman VM rather than on the host.
type IdleFreedUnit struct {
	Bytes int64 `yaml:"bytes"`
	InVM  bool  `yaml:"in_vm,omitempty"`
}

// IdleFreedTotal is what everything one owner put to sleep held, and how much
// of it was inside the Podman VM.
type IdleFreedTotal struct {
	Bytes     int64 `json:"bytes"`
	InVMBytes int64 `json:"in_vm_bytes,omitempty"`
}

// The owners idle-suspend puts to sleep as one: a service, a site's workers, or
// a worktree's workers.
func IdleFreedService(name string) string          { return "service/" + name }
func IdleFreedSite(name string) string             { return "site/" + name }
func IdleFreedWorktree(site, wtBase string) string { return "worktree/" + site + "/" + wtBase }

func idleFreedFile() string {
	return filepath.Join(DataDir(), "idle-freed.yaml")
}

// idleFreedMu keeps the watcher's suspends, which run side by side, from
// overwriting each other's read-modify-write of the file.
var idleFreedMu sync.Mutex

// SetIdleFreed records what an owner's units held as they went to sleep, by
// unit, replacing what it held before. No units clears the owner, as a wake does.
func SetIdleFreed(owner string, units map[string]IdleFreedUnit) error {
	idleFreedMu.Lock()
	defer idleFreedMu.Unlock()
	all := loadIdleFreedUnits()
	if len(units) == 0 {
		if _, ok := all[owner]; !ok {
			return nil
		}
		delete(all, owner)
	} else {
		all[owner] = units
	}
	data, err := yaml.Marshal(all)
	if err != nil {
		return err
	}
	path := idleFreedFile()
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		return err
	}
	return writeFileAtomic(path, data, 0644)
}

// LoadIdleFreed totals what each owner freed. A missing or unreadable file reads as none.
func LoadIdleFreed() map[string]IdleFreedTotal {
	out := map[string]IdleFreedTotal{}
	for owner, units := range loadIdleFreedUnits() {
		var t IdleFreedTotal
		for _, u := range units {
			t.Bytes += u.Bytes
			if u.InVM {
				t.InVMBytes += u.Bytes
			}
		}
		out[owner] = t
	}
	return out
}

func loadIdleFreedUnits() map[string]map[string]IdleFreedUnit {
	m := map[string]map[string]IdleFreedUnit{}
	if data, err := os.ReadFile(idleFreedFile()); err == nil {
		_ = yaml.Unmarshal(data, &m)
	}
	if m == nil {
		m = map[string]map[string]IdleFreedUnit{}
	}
	return m
}
