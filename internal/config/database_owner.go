package config

import (
	"fmt"
	"slices"
)

// DatabaseOwner is one claim on a database of the site's server: the app's,
// an instance's, or a worktree's own or its copy of an instance's.
type DatabaseOwner struct {
	Service  string
	Database string
	Branch   string // the worktree's, "" for the main checkout
	Instance string
}

func (o DatabaseOwner) String() string {
	switch {
	case o.Branch == "" && o.Instance == "":
		return "the app's database"
	case o.Branch == "":
		return "instance " + o.Instance + "'s database"
	case o.Instance == "":
		return "worktree " + o.Branch + "'s database"
	}
	return "worktree " + o.Branch + "'s copy of instance " + o.Instance + "'s database"
}

// databaseOwners lists the claims on the site's servers: the app, insts and
// the copies worktrees would make of them on the service a worktree isolates
// on, and each entry's recorded databases on the service it recorded.
func (s *Site) databaseOwners(insts []Instance, entries []WorktreeDBEntry) []DatabaseOwner {
	var out []DatabaseOwner
	svc := WorktreeDBService(s.Path)
	if t, onServer := DBTargetFor(s.Path); onServer {
		out = append(out, DatabaseOwner{Service: svc, Database: t.Database})
	} else {
		insts = nil
	}
	for _, inst := range insts {
		out = append(out, DatabaseOwner{Service: svc, Database: s.InstanceDatabase(inst), Instance: inst.Name})
	}
	for _, e := range entries {
		if e.Provider != "" {
			continue
		}
		out = append(out, DatabaseOwner{Service: e.Service, Database: e.DBName, Branch: e.Branch})
		for _, inst := range insts {
			if !e.Leftover {
				out = append(out, DatabaseOwner{Service: svc, Database: WorktreeDBName(s.InstanceDatabase(inst), e.Branch), Branch: e.Branch, Instance: inst.Name})
			}
		}
		for _, d := range e.InstanceDBs {
			out = append(out, DatabaseOwner{Service: e.Service, Database: d, Branch: e.Branch})
		}
	}
	return out
}

// databasesShared refuses a database that two checkouts claim on one service,
// since removing one checkout's databases would drop the other's.
func databasesShared(owners []DatabaseOwner) error {
	type key struct{ service, database string }
	first := map[key]DatabaseOwner{}
	for _, o := range owners {
		k := key{o.Service, o.Database}
		if f, ok := first[k]; !ok {
			first[k] = o
		} else if f.Branch != o.Branch {
			return fmt.Errorf("database %q would be both %s and %s", o.Database, f, o)
		}
	}
	return nil
}

// instanceDatabasesFree refuses instances whose databases, or the copies
// worktrees hold or would make of them, another checkout's database names.
func (s *Site) instanceDatabasesFree(all []Instance) error {
	entries, err := WorktreeDBsForSite(s.Name)
	if err != nil || len(entries) == 0 {
		return nil
	}
	return databasesShared(s.databaseOwners(all, entries))
}

// WorktreeDatabaseFree refuses to give the worktree on branch the database db
// on service, and its copies of the instances', when another checkout claims one.
func (s *Site) WorktreeDatabaseFree(branch, service, db string) error {
	entries, err := WorktreeDBsForSite(s.Name)
	if err != nil {
		return err
	}
	entries = slices.DeleteFunc(entries, func(e WorktreeDBEntry) bool { return e.Branch == branch })
	insts, _ := s.Instances()
	return databasesShared(s.databaseOwners(insts, append(entries, WorktreeDBEntry{Site: s.Name, Branch: branch, Service: service, DBName: db})))
}
