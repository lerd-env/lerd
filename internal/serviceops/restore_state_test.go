package serviceops

import (
	"bytes"
	"compress/gzip"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// seedRestorable stores an all-databases snapshot and puts a podman on PATH
// whose load step runs the given shell body.
func seedRestorable(t *testing.T, load string) SnapshotTarget {
	t.Helper()
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	bin := t.TempDir()
	script := "#!/bin/sh\nif [ \"$1\" = exec ] && [ \"$2\" = -i ]; then\n" + load + "\nfi\nexit 0\n"
	if err := os.WriteFile(filepath.Join(bin, "podman"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))

	target := SnapshotTarget{Service: "mysql", Family: "mysql", AllDatabases: true}
	dir := snapshotDir("mysql", "", "big", true)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	var dump bytes.Buffer
	zw := gzip.NewWriter(&dump)
	_, _ = zw.Write([]byte(strings.Repeat("CREATE TABLE a (id int);\n", 20)))
	_ = zw.Close()
	if err := os.WriteFile(filepath.Join(dir, snapshotDumpFile), dump.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := writeSnapshotMeta(dir, Snapshot{
		Name: "big", Service: "mysql", Family: "mysql", AllDatabases: true,
		DumpFile: snapshotDumpFile, Compressed: true, SizeBytes: int64(dump.Len()),
	}); err != nil {
		t.Fatal(err)
	}
	return target
}

func mustRestoreStatus(t *testing.T, service string) RestoreStatus {
	t.Helper()
	st, err := LastRestore(service)
	if err != nil {
		t.Fatal(err)
	}
	return st
}

func TestLastRestoreReportsNoneBeforeAnyRestore(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	if st := mustRestoreStatus(t, "mysql"); st.State != RestoreNone {
		t.Errorf("state = %q, want none", st.State)
	}
}

func TestLastRestoreReportsAFinishedRestore(t *testing.T) {
	target := seedRestorable(t, "cat >/dev/null")
	if _, err := RestoreSnapshot(target, "big", nil); err != nil {
		t.Fatal(err)
	}
	if st := mustRestoreStatus(t, "mysql"); st.State != RestoreDone || st.Snapshot != "big" {
		t.Errorf("got %+v, want big done", st)
	}
}

func TestLastRestoreReportsAFailedLoadAsIncomplete(t *testing.T) {
	target := seedRestorable(t, "echo server has gone away >&2; exit 1")
	_, err := RestoreSnapshot(target, "big", nil)
	if err == nil || !strings.Contains(err.Error(), "incomplete") {
		t.Errorf("error should say the data is incomplete, got: %v", err)
	}
	st := mustRestoreStatus(t, "mysql")
	if st.State != RestoreFailed || !strings.Contains(st.Error, "gone away") {
		t.Errorf("got %+v, want failed with the engine's message", st)
	}
}

// A killed process writes no ending, so an open record nobody holds the lock
// for is what a cut-off load leaves behind.
func TestLastRestoreTellsARunningRestoreFromADeadOne(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	release, err := lockRestore("mysql")
	if err != nil {
		t.Fatal(err)
	}
	if err := writeRestoreRecord("mysql", RestoreRecord{Snapshot: "big", Database: "shop"}); err != nil {
		t.Fatal(err)
	}
	if st := mustRestoreStatus(t, "mysql"); st.State != RestoreRunning {
		t.Errorf("state = %q while the lock is held, want running", st.State)
	}
	release()
	if st := mustRestoreStatus(t, "mysql"); st.State != RestoreInterrupted {
		t.Errorf("state = %q once the process is gone, want interrupted", st.State)
	}
}

// The lock lives in a file because the second restore comes from another
// process, where lockService's mutex means nothing.
func TestARunningRestoreRefusesAnotherRestoreAndASnapshot(t *testing.T) {
	target := seedRestorable(t, "cat >/dev/null")
	release, err := lockRestore("mysql")
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if _, err := RestoreSnapshot(target, "big", nil); !errors.Is(err, ErrRestoreRunning) {
		t.Errorf("second restore: got %v, want ErrRestoreRunning", err)
	}
	if _, err := CreateSnapshot(target, "half", SnapshotMeta{}, nil); !errors.Is(err, ErrRestoreRunning) {
		t.Errorf("snapshot of a half-loaded database: got %v, want ErrRestoreRunning", err)
	}
}

func TestLastRestoreRefusesAnUnreadableRecord(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	if err := writeRestoreRecord("mysql", RestoreRecord{Snapshot: "big"}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(restoreFile("mysql", ".json"), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LastRestore("mysql"); err == nil {
		t.Error("a corrupt record was read as a state")
	}
}
