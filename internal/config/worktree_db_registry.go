package config

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"gopkg.in/yaml.v3"
)

// WorktreeDBEntry tracks one isolated worktree database so lerd can drop it
// later — even after `git worktree remove` deletes the worktree's .lerd.yaml.
type WorktreeDBEntry struct {
	Site    string `yaml:"site"`
	Branch  string `yaml:"branch"`
	Service string `yaml:"service"`
	DBName  string `yaml:"db_name"`
	// Provider is the plugin that made the database, which also drops it, and
	// Host where it serves it when that is not the service.
	Provider string `yaml:"provider,omitempty"`
	Host     string `yaml:"host,omitempty"`
	// Leftover marks a database the worktree never connected to and the plugin
	// could not drop, kept only so db:share can clear it.
	Leftover bool `yaml:"leftover,omitempty"`
	// InstanceDBs are the copies made of the parent's instance databases, which
	// go with the worktree's own when it is dropped.
	InstanceDBs []string `yaml:"instance_dbs,omitempty"`
}

// worktreeDBNameMax is PostgreSQL's identifier limit, one under MySQL's, so the
// name a worktree gets works on either engine.
const worktreeDBNameMax = 63

// WorktreeDBName mirrors the projectDBName convention ("acme_app" + "feat-x" is
// "acme_app_feat_x"). A name past the limit is cut and ends in a hash of the
// full one, so long branches sharing a prefix still get databases of their own.
func WorktreeDBName(parentDB, branch string) string {
	name := parentDB + "_" + SiteSlug(branch)
	if len(name) <= worktreeDBNameMax {
		return name
	}
	sum := sha256.Sum256([]byte(name))
	suffix := "_" + hex.EncodeToString(sum[:4])
	return strings.TrimRight(name[:worktreeDBNameMax-len(suffix)], "_") + suffix
}

// InstanceCopy names the entry's copy of the instance database db. A copy made
// before names were capped keeps its recorded 64 character name.
func (e WorktreeDBEntry) InstanceCopy(db string) string {
	if old := db + "_" + SiteSlug(e.Branch); slices.Contains(e.InstanceDBs, old) {
		return old
	}
	return WorktreeDBName(db, e.Branch)
}

type worktreeDBRegistry struct {
	Entries []WorktreeDBEntry `yaml:"worktree_dbs"`
}

var worktreeDBRegistryMu sync.Mutex

// WorktreeDBRegistryPath returns the path to the per-user worktree DB registry.
func WorktreeDBRegistryPath() string {
	return filepath.Join(DataDir(), "worktree-dbs.yaml")
}

// LoadWorktreeDBRegistry returns the persisted entries, an empty slice if the
// file is missing.
func LoadWorktreeDBRegistry() ([]WorktreeDBEntry, error) {
	worktreeDBRegistryMu.Lock()
	defer worktreeDBRegistryMu.Unlock()
	return loadWorktreeDBRegistryLocked()
}

func loadWorktreeDBRegistryLocked() ([]WorktreeDBEntry, error) {
	path := WorktreeDBRegistryPath()
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var reg worktreeDBRegistry
	if err := yaml.Unmarshal(data, &reg); err != nil {
		return nil, err
	}
	return reg.Entries, nil
}

func saveWorktreeDBRegistryLocked(entries []WorktreeDBEntry) error {
	path := WorktreeDBRegistryPath()
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		return err
	}
	if len(entries) == 0 {
		guardRealWrite(path)
		return os.WriteFile(path, []byte("worktree_dbs: []\n"), 0644)
	}
	data, err := yaml.Marshal(worktreeDBRegistry{Entries: entries})
	if err != nil {
		return err
	}
	guardRealWrite(path)
	return os.WriteFile(path, data, 0644)
}

// AddWorktreeDB inserts or updates an entry by (site, branch).
func AddWorktreeDB(e WorktreeDBEntry) error {
	worktreeDBRegistryMu.Lock()
	defer worktreeDBRegistryMu.Unlock()
	entries, err := loadWorktreeDBRegistryLocked()
	if err != nil {
		return err
	}
	for i, existing := range entries {
		if existing.Site == e.Site && existing.Branch == e.Branch {
			entries[i] = e
			return saveWorktreeDBRegistryLocked(entries)
		}
	}
	entries = append(entries, e)
	return saveWorktreeDBRegistryLocked(entries)
}

// RemoveWorktreeDB deletes the entry for (site, branch) and returns the
// removed entry along with whether one was found.
func RemoveWorktreeDB(site, branch string) (WorktreeDBEntry, bool, error) {
	worktreeDBRegistryMu.Lock()
	defer worktreeDBRegistryMu.Unlock()
	entries, err := loadWorktreeDBRegistryLocked()
	if err != nil {
		return WorktreeDBEntry{}, false, err
	}
	var removed WorktreeDBEntry
	found := false
	kept := entries[:0]
	for _, e := range entries {
		if !found && e.Site == site && e.Branch == branch {
			removed = e
			found = true
			continue
		}
		kept = append(kept, e)
	}
	if !found {
		return WorktreeDBEntry{}, false, nil
	}
	return removed, true, saveWorktreeDBRegistryLocked(kept)
}

// WorktreeDBInUse is the database a worktree is connected to, leaving out a
// leftover it never was.
func WorktreeDBInUse(site, branch string) (WorktreeDBEntry, bool) {
	e, ok, err := FindWorktreeDB(site, branch)
	return e, ok && err == nil && !e.Leftover
}

// FindWorktreeDB returns the entry for (site, branch), if present.
func FindWorktreeDB(site, branch string) (WorktreeDBEntry, bool, error) {
	entries, err := LoadWorktreeDBRegistry()
	if err != nil {
		return WorktreeDBEntry{}, false, err
	}
	for _, e := range entries {
		if e.Site == site && e.Branch == branch {
			return e, true, nil
		}
	}
	return WorktreeDBEntry{}, false, nil
}

// WorktreeDBsForSite returns all entries belonging to a given site.
func WorktreeDBsForSite(site string) ([]WorktreeDBEntry, error) {
	entries, err := LoadWorktreeDBRegistry()
	if err != nil {
		return nil, err
	}
	var out []WorktreeDBEntry
	for _, e := range entries {
		if e.Site == site {
			out = append(out, e)
		}
	}
	return out, nil
}

// AddWorktreeInstanceDB records db as the copy the site's worktree on branch
// made of one of the site's instance databases.
func AddWorktreeInstanceDB(site, branch, db string) error {
	return updateWorktreeDBEntries(site, func(e *WorktreeDBEntry) {
		if e.Branch == branch && !slices.Contains(e.InstanceDBs, db) {
			e.InstanceDBs = append(e.InstanceDBs, db)
		}
	})
}

// ForgetWorktreeInstanceDB takes a dropped copy out of the entry of the
// worktree on branch, which made it.
func ForgetWorktreeInstanceDB(site, branch, db string) error {
	return updateWorktreeDBEntries(site, func(e *WorktreeDBEntry) {
		if e.Branch == branch {
			e.InstanceDBs = slices.DeleteFunc(e.InstanceDBs, func(d string) bool { return d == db })
		}
	})
}

// WorktreeInstanceCopies lists the copies the site's worktrees made of the
// database db of instance, each on the service its worktree's entry records.
func WorktreeInstanceCopies(site, instance, db string) ([]DatabaseOwner, error) {
	entries, err := WorktreeDBsForSite(site)
	if err != nil {
		return nil, err
	}
	var copies []DatabaseOwner
	for _, e := range entries {
		if c := e.InstanceCopy(db); slices.Contains(e.InstanceDBs, c) {
			copies = append(copies, DatabaseOwner{Service: e.Service, Database: c, Branch: e.Branch, Instance: instance})
		}
	}
	return copies, nil
}

// updateWorktreeDBEntries applies fn to each of the site's entries under the
// registry lock and saves the result once.
func updateWorktreeDBEntries(site string, fn func(*WorktreeDBEntry)) error {
	worktreeDBRegistryMu.Lock()
	defer worktreeDBRegistryMu.Unlock()
	entries, err := loadWorktreeDBRegistryLocked()
	if err != nil {
		return err
	}
	for i := range entries {
		if entries[i].Site == site {
			fn(&entries[i])
		}
	}
	return saveWorktreeDBRegistryLocked(entries)
}
