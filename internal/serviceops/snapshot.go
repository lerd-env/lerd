package serviceops

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/geodro/lerd/internal/config"
)

// Snapshot is the meta.json sidecar describing one stored database snapshot.
type Snapshot struct {
	Name         string    `json:"name"`
	Created      time.Time `json:"created"`
	Service      string    `json:"service"`
	Family       string    `json:"family"`
	Database     string    `json:"database"`
	AllDatabases bool      `json:"all_databases"`
	DumpFile     string    `json:"dump_file"`
	Compressed   bool      `json:"compressed"`
	SizeBytes    int64     `json:"size_bytes"`
	Site         string    `json:"site,omitempty"`
	GitBranch    string    `json:"git_branch,omitempty"`
	// Auto marks a snapshot the scheduler took rather than the user. Only these
	// are ever pruned by retention, and only while Kept is false.
	Auto bool `json:"auto,omitempty"`
	// Kept pins an automatic snapshot so retention leaves it alone.
	Kept bool `json:"kept,omitempty"`
	// Switch marks the copy a branch switch or pull took, which the next one
	// from the same branch replaces. One taken by hand never carries it.
	Switch bool `json:"switch,omitempty"`
}

// SnapshotTarget identifies the live database a snapshot is taken from or
// restored into. The cli and mcp layers build it from a resolved DB env.
type SnapshotTarget struct {
	Service      string
	Family       string
	Database     string
	AllDatabases bool
}

// SnapshotMeta carries the optional best-effort context recorded into a
// snapshot's meta.json.
type SnapshotMeta struct {
	Site      string
	GitBranch string
	// Auto stamps the snapshot as one the scheduler took, which is what puts it
	// under retention.
	Auto bool
	// Switch stamps the copy a branch switch or pull takes.
	Switch bool
}

const (
	snapshotDumpFile = "dump.sql.gz"
	snapshotMetaFile = "meta.json"
	snapshotDBScope  = "databases"
	snapshotAllScope = "all"
)

// snapshotRestoreTimeout is far above dumpRestoreTimeout because loading a dump
// takes many times longer than writing it, and stopping a load halfway costs
// the data it was putting back.
const snapshotRestoreTimeout = 6 * time.Hour

// reservedSnapshotName flags snapshot names that collide with command verbs,
// catching mistakes like `lerd db snapshot list` (which would otherwise create
// a snapshot literally named "list" instead of listing).
func reservedSnapshotName(name string) (hint string, reserved bool) {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "list", "ls", "snapshots":
		return "did you mean `lerd db:snapshots` to list snapshots?", true
	case "rm", "remove", "delete", "del":
		return "use `lerd db:snapshot:rm <name>` to delete a snapshot", true
	case "restore":
		return "use `lerd db:restore <name>` to restore a snapshot", true
	}
	return "", false
}

// sanitizeSnapshotName validates a user-supplied snapshot name so it is safe to
// use as a single filesystem path component.
func sanitizeSnapshotName(name string) (string, error) {
	name = strings.TrimSpace(name)
	switch {
	case name == "":
		return "", fmt.Errorf("snapshot name cannot be empty")
	case name == "." || name == "..":
		return "", fmt.Errorf("invalid snapshot name %q", name)
	case strings.HasPrefix(name, "."):
		return "", fmt.Errorf("snapshot name cannot start with a dot: %q", name)
	case strings.ContainsAny(name, `/\`):
		return "", fmt.Errorf("snapshot name cannot contain path separators: %q", name)
	}
	return name, nil
}

// snapshotScopeDir returns the directory holding every snapshot for a given
// scope. When allDatabases is set the database argument is ignored and the
// service-wide scope is used.
func snapshotScopeDir(service, database string, allDatabases bool) string {
	if allDatabases {
		return filepath.Join(config.SnapshotsDir(), service, snapshotAllScope)
	}
	return filepath.Join(config.SnapshotsDir(), service, snapshotDBScope, database)
}

// snapshotDir returns the directory for one named snapshot.
func snapshotDir(service, database, name string, allDatabases bool) string {
	return filepath.Join(snapshotScopeDir(service, database, allDatabases), name)
}

func writeSnapshotMeta(dir string, s Snapshot) error {
	data, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, snapshotMetaFile), data, 0600)
}

// readSnapshotMeta loads a snapshot's meta.json. The os.ReadFile error is
// returned unwrapped so callers can test a missing snapshot with os.IsNotExist.
func readSnapshotMeta(dir string) (Snapshot, error) {
	var s Snapshot
	data, err := os.ReadFile(filepath.Join(dir, snapshotMetaFile))
	if err != nil {
		return s, err
	}
	if err := json.Unmarshal(data, &s); err != nil {
		return s, fmt.Errorf("parsing %s: %w", snapshotMetaFile, err)
	}
	return s, nil
}

// snapshotEnv returns the podman exec env pairs carrying the container admin
// password for the target family.
func snapshotEnv(family string) []string {
	if family == "postgres" {
		return []string{"PGPASSWORD=lerd"}
	}
	return []string{"MYSQL_PWD=lerd"}
}

// snapshotDumpCommand builds the in-container shell command that writes a
// gzipped dump to stdout for the given target, wrapping the export action the
// engine's preset declares (export_all for a service-wide snapshot, which is
// self-cleaning so a restore replaces each contained database).
func snapshotDumpCommand(t SnapshotTarget) (string, error) {
	spec := EntityFor(t.Service, "databases")
	if t.AllDatabases {
		act, ok := entityAction(spec, "export_all")
		if !ok {
			return "", fmt.Errorf("service-wide snapshots are not supported for %q", t.Service)
		}
		return entitySnapshotDumpCommand(act.Exec), nil
	}
	act, ok := entityAction(spec, "export")
	if !ok {
		return "", fmt.Errorf("snapshots are not supported for %q", t.Service)
	}
	cmd, err := expandEntityCommand(act.Exec, t.Database)
	if err != nil {
		return "", err
	}
	return entitySnapshotDumpCommand(cmd), nil
}

// snapshotRestoreCommand builds the in-container shell command that loads a
// gzipped dump piped onto its stdin, through the declared import action.
func snapshotRestoreCommand(t SnapshotTarget) (string, error) {
	spec := EntityFor(t.Service, "databases")
	if t.AllDatabases {
		act, ok := entityAction(spec, importActionName(true))
		if !ok {
			return "", fmt.Errorf("service-wide snapshots are not supported for %q", t.Service)
		}
		return entitySnapshotRestoreCommand(act.Exec), nil
	}
	act, ok := entityAction(spec, importActionName(false))
	if !ok {
		return "", fmt.Errorf("snapshots are not supported for %q", t.Service)
	}
	cmd, err := expandEntityCommand(act.Exec, t.Database)
	if err != nil {
		return "", err
	}
	return entitySnapshotRestoreCommand(cmd), nil
}

// SnapshotSupported reports whether the service declares the export and import
// actions snapshots are built from, in the requested scope.
func SnapshotSupported(service string, allDatabases bool) bool {
	spec := EntityFor(service, "databases")
	suffix := ""
	if allDatabases {
		suffix = "_all"
	}
	_, exp := entityAction(spec, "export"+suffix)
	_, imp := entityAction(spec, "import"+suffix)
	return exp && imp
}

// ListSnapshots returns the stored snapshots for a service. A non-empty
// database narrows the result to that database; an empty database lists every
// database on the service. Service-wide all-databases snapshots are included
// when includeAll is set. Results are sorted newest first.
func ListSnapshots(service, database string, includeAll bool) ([]Snapshot, error) {
	var out []Snapshot

	collect := func(scopeDir string) error {
		entries, err := os.ReadDir(scopeDir)
		if err != nil {
			if os.IsNotExist(err) {
				return nil
			}
			return err
		}
		for _, e := range entries {
			if !e.IsDir() {
				continue
			}
			s, err := readSnapshotMeta(filepath.Join(scopeDir, e.Name()))
			if err != nil {
				continue // skip partial or unreadable snapshots
			}
			out = append(out, s)
		}
		return nil
	}

	if database != "" {
		if err := collect(snapshotScopeDir(service, database, false)); err != nil {
			return nil, err
		}
	} else {
		dbRoot := filepath.Join(config.SnapshotsDir(), service, snapshotDBScope)
		dbDirs, err := os.ReadDir(dbRoot)
		if err != nil && !os.IsNotExist(err) {
			return nil, err
		}
		for _, d := range dbDirs {
			if !d.IsDir() {
				continue
			}
			if err := collect(filepath.Join(dbRoot, d.Name())); err != nil {
				return nil, err
			}
		}
	}

	if includeAll {
		if err := collect(snapshotScopeDir(service, "", true)); err != nil {
			return nil, err
		}
	}

	sort.Slice(out, func(i, j int) bool { return out[i].Created.After(out[j].Created) })
	return out, nil
}

// resolveSnapshotName turns the name a user typed into the directory a snapshot
// actually lives in. CreateSnapshot stamps every name with a UTC timestamp, so
// the label someone chose is never the name on disk, and looking it up
// literally is why restoring the snapshot just taken reported it missing. An
// exact directory still wins; otherwise the newest snapshot carrying the label
// answers, which is what repeating a label is for.
func resolveSnapshotName(service, database, name string, allDatabases bool) (string, error) {
	clean, err := sanitizeSnapshotName(name)
	if err != nil {
		return "", err
	}
	if _, err := os.Stat(snapshotDir(service, database, clean, allDatabases)); err == nil {
		return clean, nil
	}
	entries, err := os.ReadDir(snapshotScopeDir(service, database, allDatabases))
	if err != nil {
		return "", fmt.Errorf("snapshot %q not found", name)
	}
	best := ""
	for _, e := range entries {
		if !e.IsDir() || !strings.HasPrefix(e.Name(), clean+"-") {
			continue
		}
		// The stamp sorts lexically in time order, so the greatest name is the
		// most recent without reading every snapshot's metadata back.
		if e.Name() > best {
			best = e.Name()
		}
	}
	if best == "" {
		return "", fmt.Errorf("snapshot %q not found", name)
	}
	return best, nil
}

// DeleteSnapshot removes a stored snapshot, erroring when it does not exist so
// callers can report the miss clearly.
func DeleteSnapshot(service, database, name string, allDatabases bool) error {
	if !allDatabases {
		if err := ValidateDatabaseName(database); err != nil {
			return err
		}
	}
	clean, err := resolveSnapshotName(service, database, name, allDatabases)
	if err != nil {
		return err
	}
	return os.RemoveAll(snapshotDir(service, database, clean, allDatabases))
}

// DeleteDatabaseSnapshots removes every snapshot stored for one database, for
// a drop that was asked to take them along.
func DeleteDatabaseSnapshots(service, database string) error {
	if err := ValidateDatabaseName(database); err != nil {
		return err
	}
	return os.RemoveAll(snapshotScopeDir(service, database, false))
}

// CreateSnapshot dumps the target database (or every database when
// t.AllDatabases is set) into a new named snapshot under config.SnapshotsDir().
// An empty name is auto-generated from the current UTC time.
func CreateSnapshot(t SnapshotTarget, name string, ctx SnapshotMeta, emit func(PhaseEvent)) (*Snapshot, error) {
	if emit == nil {
		emit = func(PhaseEvent) {}
	}
	if !t.AllDatabases {
		if err := ValidateDatabaseName(t.Database); err != nil {
			return nil, err
		}
	}
	dumpCmd, err := snapshotDumpCommand(t)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(name) == "" {
		name = "snapshot-" + timestamped()
	} else if hint, reserved := reservedSnapshotName(name); reserved {
		return nil, fmt.Errorf("%q is not a valid snapshot name — %s", strings.TrimSpace(name), hint)
	} else {
		// Stamp a user-provided name with the same UTC timestamp an auto-generated
		// one carries, so repeated snapshots of one name never collide and each
		// snapshot's time can be read straight off its name.
		name = strings.TrimSpace(name) + "-" + timestamped()
	}
	clean, err := sanitizeSnapshotName(name)
	if err != nil {
		return nil, err
	}

	// lockService only covers this process. Taken before it, so that a running
	// restore refuses the snapshot instead of making it wait its turn.
	release, err := lockSnapshot(t.Service)
	if err != nil {
		return nil, err
	}
	defer release()
	unlock := lockService(t.Service)
	defer unlock()

	dir := snapshotDir(t.Service, t.Database, clean, t.AllDatabases)
	if _, err := os.Stat(dir); err == nil {
		return nil, fmt.Errorf("snapshot %q already exists — delete it first with db:snapshot:rm", clean)
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, fmt.Errorf("creating snapshot dir: %w", err)
	}

	label := t.Database
	if t.AllDatabases {
		label = "all databases"
	}
	emit(PhaseEvent{Phase: "dumping_data", Message: "dumping " + label})
	dumpPath := filepath.Join(dir, snapshotDumpFile)
	if err := dumpToHost("lerd-"+t.Service, dumpCmd, introspectEnv(), dumpPath, dumpRestoreTimeout); err != nil {
		_ = os.RemoveAll(dir)
		return nil, fmt.Errorf("dumping %s: %w", label, err)
	}
	if err := verifyDumpHasContent(dumpPath, true); err != nil {
		_ = os.RemoveAll(dir)
		return nil, fmt.Errorf("dumping %s: %w", label, err)
	}

	var size int64
	if fi, statErr := os.Stat(dumpPath); statErr == nil {
		size = fi.Size()
	}

	database := t.Database
	if t.AllDatabases {
		database = ""
	}
	snap := Snapshot{
		Name:         clean,
		Created:      time.Now().UTC(),
		Service:      t.Service,
		Family:       t.Family,
		Database:     database,
		AllDatabases: t.AllDatabases,
		DumpFile:     snapshotDumpFile,
		Compressed:   true,
		SizeBytes:    size,
		Site:         ctx.Site,
		GitBranch:    ctx.GitBranch,
		Auto:         ctx.Auto,
		Switch:       ctx.Switch,
	}
	if err := writeSnapshotMeta(dir, snap); err != nil {
		_ = os.RemoveAll(dir)
		return nil, fmt.Errorf("writing snapshot metadata: %w", err)
	}
	emit(PhaseEvent{Phase: "done", Message: "snapshot " + clean + " created"})
	return &snap, nil
}

// snapshotBeforeDataReset dumps every database on a service into a named
// snapshot, before an operation that renames the service's data dir aside. That
// directory carries the on-disk format of the image that wrote it, so once the
// service comes back on another version it is only readable by an image that is
// no longer installed; a dump is what db:restore can actually bring back. A
// service that declares no dump, and one with no data dir yet, have nothing to
// take. Failures stop the caller: the point of the snapshot is that the user
// finds it afterwards, so silently wiping without one defeats it.
func snapshotBeforeDataReset(name, label string, emit func(PhaseEvent)) error {
	if emit == nil {
		emit = func(PhaseEvent) {}
	}
	if !SnapshotSupported(name, true) {
		return nil
	}
	if _, err := os.Stat(config.DataSubDir(name)); err != nil {
		return nil
	}
	family := familyOf(name)
	emit(PhaseEvent{Phase: "snapshotting_data", Message: "snapshotting every database on " + name + " first"})
	if err := startEngineForDump(name, family, emit); err != nil {
		return fmt.Errorf("%w — retry once it starts, or pass --no-snapshot to wipe without a snapshot", err)
	}
	target := SnapshotTarget{Service: name, Family: family, AllDatabases: true}
	snap, err := CreateSnapshot(target, label, SnapshotMeta{}, nil)
	if err != nil {
		return fmt.Errorf("snapshotting %s before its data is wiped: %w — fix it and retry, or pass --no-snapshot to wipe without a snapshot", name, err)
	}
	emit(PhaseEvent{Phase: "snapshot_taken",
		Message: "snapshot " + snap.Name + " taken; restore it with `lerd db:restore -s " + name + " -A " + snap.Name + "`"})
	return nil
}

// RestoreSnapshot loads a stored snapshot back into its database. A per-database
// restore drops and recreates the target database first so no orphan tables
// survive; an all-databases restore replays the self-cleaning dump as-is.
func RestoreSnapshot(t SnapshotTarget, name string, emit func(PhaseEvent)) (ImportReport, error) {
	if emit == nil {
		emit = func(PhaseEvent) {}
	}
	if !t.AllDatabases {
		if err := ValidateDatabaseName(t.Database); err != nil {
			return ImportReport{}, err
		}
	}
	restoreCmd, err := snapshotRestoreCommand(t)
	if err != nil {
		return ImportReport{}, err
	}
	clean, err := resolveSnapshotName(t.Service, t.Database, name, t.AllDatabases)
	if err != nil {
		return ImportReport{}, err
	}

	// Before lockService, or a second restore here would wait for the first to
	// end and then run over it.
	release, err := lockRestore(t.Service)
	if err != nil {
		return ImportReport{}, err
	}
	defer release()
	unlock := lockService(t.Service)
	defer unlock()

	dir := snapshotDir(t.Service, t.Database, clean, t.AllDatabases)
	snap, err := readSnapshotMeta(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return ImportReport{}, fmt.Errorf("snapshot %q not found", name)
		}
		return ImportReport{}, fmt.Errorf("reading snapshot %q: %w", name, err)
	}
	dumpPath := filepath.Join(dir, snap.DumpFile)

	// Checked before the drop: restore recreates the database from empty, so a
	// dump carrying nothing would replace live data with nothing. Snapshots
	// written before creation verified its dump are still on disk and still
	// list as restorable, so this is the guard that protects them.
	if err := verifyDumpHasContent(dumpPath, snap.Compressed); err != nil {
		return ImportReport{}, fmt.Errorf("refusing to restore snapshot %q: %w", name, err)
	}

	rec := RestoreRecord{Snapshot: clean, Database: t.Database, AllDatabases: t.AllDatabases, Started: time.Now().UTC()}
	if err := writeRestoreRecord(t.Service, rec); err != nil {
		return ImportReport{}, fmt.Errorf("recording the restore: %w", err)
	}
	rep, err := loadSnapshot(t, clean, restoreCmd, dumpPath, emit)
	rec.Finished = time.Now().UTC()
	if err != nil {
		rec.Error = err.Error()
	} else if rep.Errors > 0 {
		rec.Warning = rep.Summary()
	}
	if recErr := writeRestoreRecord(t.Service, rec); recErr != nil && err == nil {
		return rep, fmt.Errorf("the restore finished but could not be recorded: %w", recErr)
	}
	if err != nil {
		return rep, err
	}
	// The complaints ride back on the report rather than the phase stream, since
	// every caller here has the return value and would print them twice.
	emit(PhaseEvent{Phase: "done", Message: "snapshot " + clean + " restored"})
	return rep, nil
}

// loadSnapshot empties the target database and loads the dump into it.
func loadSnapshot(t SnapshotTarget, clean, restoreCmd, dumpPath string, emit func(PhaseEvent)) (ImportReport, error) {
	if !t.AllDatabases {
		emit(PhaseEvent{Phase: "dropping_database", Message: "recreating " + t.Database})
		if _, err := DropDatabase(t.Service, t.Database); err != nil {
			return ImportReport{}, fmt.Errorf("dropping %s: %w", t.Database, err)
		}
		if _, err := CreateDatabase(t.Service, t.Database); err != nil {
			return ImportReport{}, fmt.Errorf("recreating %s: %w", t.Database, err)
		}
	}

	emit(PhaseEvent{Phase: "restoring_data", Message: "restoring " + clean})
	expected := ExpectedImportErrors(t.Service, t.AllDatabases)
	rep, err := restoreFromHost("lerd-"+t.Service, restoreCmd, introspectEnv(), dumpPath, snapshotRestoreTimeout, expected)
	if err != nil {
		return rep, fmt.Errorf("restoring snapshot %q left the data incomplete, restore it again: %w", clean, err)
	}
	return rep, nil
}
