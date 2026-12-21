package config

import (
	"fmt"
	"os"
	"path/filepath"
	"sync"

	"gopkg.in/yaml.v3"
)

// IdleFreedUnit is the memory one unit held when idle-suspend put it to sleep,
// whether it held it inside the Podman VM, and the worker it runs, if any.
type IdleFreedUnit struct {
	Bytes  int64  `yaml:"bytes"`
	InVM   bool   `yaml:"in_vm,omitempty"`
	Worker string `yaml:"worker,omitempty"`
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

// idleFreedMu and the idleFreedLock flock keep writers in this process and in
// others (the watcher's suspends, a CLI worker start) from dropping each other's edit.
var idleFreedMu sync.Mutex

const idleFreedLock = "idle-freed.lock"

func lockIdleFreed() (unlock func(), err error) {
	idleFreedMu.Lock()
	release, err := flockFile(idleFreedLock)
	if err != nil {
		idleFreedMu.Unlock()
		return nil, fmt.Errorf("locking the idle-suspend memory record: %w", err)
	}
	return func() {
		release()
		idleFreedMu.Unlock()
	}, nil
}

// SetIdleFreed records what an owner's units held as they went to sleep, by
// unit, replacing what it held before. No units clears the owner, as a wake does.
func SetIdleFreed(owner string, units map[string]IdleFreedUnit) error {
	unlock, err := lockIdleFreed()
	if err != nil {
		return err
	}
	defer unlock()
	all := loadIdleFreedUnits()
	if len(units) == 0 {
		if _, ok := all[owner]; !ok {
			return nil
		}
		delete(all, owner)
	} else {
		all[owner] = units
	}
	return saveIdleFreedUnits(all)
}

// ForgetIdleFreedWorker drops what one of an owner's workers held, instances and
// all, once something other than idle-suspend starts it again.
func ForgetIdleFreedWorker(owner, worker string) error {
	unlock, err := lockIdleFreed()
	if err != nil {
		return err
	}
	defer unlock()
	all := loadIdleFreedUnits()
	units := all[owner]
	changed := false
	for name, u := range units {
		if u.Worker == worker {
			delete(units, name)
			changed = true
		}
	}
	if !changed {
		return nil
	}
	if len(units) == 0 {
		delete(all, owner)
	}
	return saveIdleFreedUnits(all)
}

func saveIdleFreedUnits(all map[string]map[string]IdleFreedUnit) error {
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
