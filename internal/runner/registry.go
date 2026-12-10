//go:build darwin

package runner

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"time"

	"golang.org/x/sys/unix"
)

// registry keeps one file per running worker: its pid and the kernel's start
// time for that pid, which tells a survivor of a crash from a reused pid.
type registry struct{ dir string }

type entry struct {
	PID   int   `json:"pid"`
	Start int64 `json:"start"`
}

func (g registry) path(name string) string { return filepath.Join(g.dir, name+".json") }

func (g registry) write(name string, e entry) error {
	if err := os.MkdirAll(g.dir, 0o755); err != nil {
		return err
	}
	b, err := json.Marshal(e)
	if err != nil {
		return err
	}
	return os.WriteFile(g.path(name), b, 0o644)
}

func (g registry) record(name string, pid int) error {
	start, err := processStart(pid)
	if err != nil {
		return err
	}
	return g.write(name, entry{PID: pid, Start: start})
}

func (g registry) forget(name string) { _ = os.Remove(g.path(name)) }

// A marker for a worker that stopped under its own policy (a NativePHP window
// the user closed), so the next watcher doesn't bring it back.
func (g registry) donePath(name string) string { return filepath.Join(g.dir, name+".done") }

func (g registry) finish(name string) {
	if os.MkdirAll(g.dir, 0o755) == nil {
		_ = os.WriteFile(g.donePath(name), nil, 0o644)
	}
}

func (g registry) unfinish(name string) { _ = os.Remove(g.donePath(name)) }

func (g registry) finished(name string) bool {
	_, err := os.Stat(g.donePath(name))
	return err == nil
}

// Running reports whether the process recorded for name in stateDir is still
// that same process, for a caller asking while no supervisor answers.
func Running(stateDir, name string) bool {
	_, ok := registry{dir: stateDir}.live(name)
	return ok
}

// live returns the recorded pid when that same process is still running.
func (g registry) live(name string) (int, bool) {
	b, err := os.ReadFile(g.path(name))
	if err != nil {
		return 0, false
	}
	var e entry
	if json.Unmarshal(b, &e) != nil || e.PID <= 0 {
		return 0, false
	}
	start, err := processStart(e.PID)
	if err != nil || start != e.Start {
		return 0, false
	}
	return e.PID, true
}

const zombie = 5 // SZOMB in <sys/proc.h>: exited, waiting to be reaped

// processStart returns when pid started, in microseconds, or an error when no
// live process has that pid.
func processStart(pid int) (int64, error) {
	kp, err := unix.SysctlKinfoProc("kern.proc.pid", pid)
	if err != nil {
		return 0, err
	}
	if int(kp.Proc.P_pid) != pid || kp.Proc.P_stat == zombie {
		return 0, errors.New("no such process")
	}
	t := kp.Proc.P_starttime
	return int64(t.Sec)*1e6 + int64(t.Usec), nil
}

// watchExit reports on the channel once the adopted process is gone. It is not
// our child, so there is no Wait and no exit status; it reports a clean exit, so
// on-failure leaves a closed app closed rather than reopening it.
func watchExit(pid int, start int64) <-chan error {
	exited := make(chan error, 1)
	go func() {
		for {
			time.Sleep(250 * time.Millisecond)
			if s, err := processStart(pid); err != nil || s != start {
				exited <- nil
				return
			}
		}
	}()
	return exited
}
