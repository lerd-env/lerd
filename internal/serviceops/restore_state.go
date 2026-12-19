package serviceops

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"github.com/geodro/lerd/internal/config"
)

// ErrRestoreRunning is returned when another lerd process is restoring into
// the same service.
var ErrRestoreRunning = errors.New("a snapshot restore is already running on this service")

// ErrSnapshotRunning is returned when a restore would change the data under a
// snapshot being taken.
var ErrSnapshotRunning = errors.New("a snapshot of this service is being taken, restore once it is done")

// RestoreRecord is what a restore writes about itself before it touches the
// data, and again when it ends.
type RestoreRecord struct {
	Snapshot     string    `json:"snapshot"`
	Database     string    `json:"database,omitempty"`
	AllDatabases bool      `json:"all_databases,omitempty"`
	Started      time.Time `json:"started"`
	Finished     time.Time `json:"finished,omitzero"`
	Error        string    `json:"error,omitempty"`
	Warning      string    `json:"warning,omitempty"`
}

// RestoreState says how the last restore on a service stands.
type RestoreState string

const (
	RestoreNone        RestoreState = "none"
	RestoreRunning     RestoreState = "running"
	RestoreDone        RestoreState = "done"
	RestoreFailed      RestoreState = "failed"
	RestoreInterrupted RestoreState = "interrupted"
)

// RestoreStatus is the last restore on a service and how it stands.
type RestoreStatus struct {
	RestoreRecord
	State RestoreState
}

// Covers reports whether this is a restore of snapshot name into t. The name
// may leave out the timestamp, as it may when asking for a restore.
func (st RestoreStatus) Covers(t SnapshotTarget, name string) bool {
	clean, err := resolveSnapshotName(t.Service, t.Database, name, t.AllDatabases)
	return err == nil && clean == st.Snapshot && t.AllDatabases == st.AllDatabases && (t.AllDatabases || t.Database == st.Database)
}

func restoreFile(service, ext string) (string, error) {
	if !config.IsValidServiceName(service) {
		return "", fmt.Errorf("%q is not a valid service name", service)
	}
	return filepath.Join(config.DataDir(), "restores", service+ext), nil
}

// LastRestore reports the last restore on service, whichever process ran it.
func LastRestore(service string) (RestoreStatus, error) {
	// Held while the record is read, so no restore starts or ends in between.
	release, err := lockSnapshot(service)
	if errors.Is(err, ErrRestoreRunning) {
		rec, _, err := readRestoreRecord(service)
		if err != nil {
			return RestoreStatus{}, err
		}
		if !rec.Finished.IsZero() {
			rec = RestoreRecord{} // the previous restore's, this one has yet to write its own
		}
		return RestoreStatus{RestoreRecord: rec, State: RestoreRunning}, nil
	}
	if err != nil {
		return RestoreStatus{}, err
	}
	defer release()

	rec, found, err := readRestoreRecord(service)
	if err != nil {
		return RestoreStatus{}, err
	}
	st := RestoreStatus{RestoreRecord: rec, State: RestoreDone}
	switch {
	case !found:
		st.State = RestoreNone
	case rec.Finished.IsZero():
		st.State = RestoreInterrupted
	case rec.Error != "":
		st.State = RestoreFailed
	}
	return st, nil
}

func readRestoreRecord(service string) (rec RestoreRecord, found bool, err error) {
	path, err := restoreFile(service, ".json")
	if err != nil {
		return rec, false, err
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return rec, false, nil
	}
	if err == nil {
		err = json.Unmarshal(data, &rec)
	}
	if err != nil {
		return rec, false, fmt.Errorf("reading the last restore on %s: %w", service, err)
	}
	return rec, true, nil
}

func writeRestoreRecord(service string, rec RestoreRecord) error {
	data, err := json.MarshalIndent(rec, "", "  ")
	if err != nil {
		return err
	}
	path, err := restoreFile(service, ".json")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// lockRestore marks a restore as running on service for every lerd process.
// The kernel drops the lock with the process, however it dies.
func lockRestore(service string) (release func(), err error) {
	// A status check holds the lock shared for an instant, so one refusal is
	// not yet somebody working on the service.
	for range 10 {
		release, err = flockRestore(service, syscall.LOCK_EX)
		if !errors.Is(err, syscall.EWOULDBLOCK) {
			return release, err
		}
		time.Sleep(20 * time.Millisecond)
	}
	shared, err := lockSnapshot(service)
	if err != nil {
		return nil, err
	}
	shared()
	return nil, ErrSnapshotRunning
}

// lockSnapshot keeps restores off service while its data is read. Any number
// of snapshots hold it together.
func lockSnapshot(service string) (release func(), err error) {
	release, err = flockRestore(service, syscall.LOCK_SH)
	if errors.Is(err, syscall.EWOULDBLOCK) {
		return nil, ErrRestoreRunning
	}
	return release, err
}

func flockRestore(service string, how int) (release func(), err error) {
	path, err := restoreFile(service, ".lock")
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), how|syscall.LOCK_NB); err != nil {
		_ = f.Close()
		return nil, err
	}
	return func() { _ = f.Close() }, nil
}
