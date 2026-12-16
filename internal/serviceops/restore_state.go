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

func restoreFile(service, ext string) string {
	return filepath.Join(config.DataDir(), "restores", service+ext)
}

// LastRestore reports the last restore on service, whichever process ran it.
func LastRestore(service string) (RestoreStatus, error) {
	// Asked before the record is read: a restore ending in between then reads
	// as running for one more check, never as interrupted.
	running, err := restoreRunning(service)
	if err != nil {
		return RestoreStatus{}, err
	}
	data, err := os.ReadFile(restoreFile(service, ".json"))
	if errors.Is(err, os.ErrNotExist) {
		return RestoreStatus{State: RestoreNone}, nil
	}
	if err != nil {
		return RestoreStatus{}, fmt.Errorf("reading the last restore on %s: %w", service, err)
	}
	var st RestoreStatus
	if err := json.Unmarshal(data, &st.RestoreRecord); err != nil {
		return RestoreStatus{}, fmt.Errorf("reading the last restore on %s: %w", service, err)
	}
	switch {
	case running:
		st.State = RestoreRunning
	case st.Finished.IsZero():
		st.State = RestoreInterrupted
	case st.Error != "":
		st.State = RestoreFailed
	default:
		st.State = RestoreDone
	}
	return st, nil
}

func writeRestoreRecord(service string, rec RestoreRecord) error {
	data, err := json.MarshalIndent(rec, "", "  ")
	if err != nil {
		return err
	}
	path := restoreFile(service, ".json")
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
	path := restoreFile(service, ".lock")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	// A status check holds the lock shared for an instant, so one refusal is
	// not yet another restore.
	for try := 0; ; try++ {
		release, err = flockNow(path, syscall.LOCK_EX)
		if !errors.Is(err, syscall.EWOULDBLOCK) {
			return release, err
		}
		if try == 10 {
			return nil, ErrRestoreRunning
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func restoreRunning(service string) (bool, error) {
	path := restoreFile(service, ".lock")
	if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	release, err := flockNow(path, syscall.LOCK_SH)
	if errors.Is(err, syscall.EWOULDBLOCK) {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	release()
	return false, nil
}

func flockNow(path string, how int) (release func(), err error) {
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
