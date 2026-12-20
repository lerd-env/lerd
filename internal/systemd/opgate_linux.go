//go:build linux

package systemd

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/geodro/lerd/internal/config"
	"golang.org/x/sys/unix"
)

// opGap is the pause after one systemd job before lerd issues the next. A burst
// of jobs pushes the user's fds in flight past the kernel cap, and the session's
// dbus-broker dies on ETOOMANYREFS with the desktop behind it.
const opGap = 150 * time.Millisecond

// crossLock is the gate's hold on the per-user lock every lerd process shares.
// It carries when the previous job ended, so the gap holds across processes.
type crossLock interface {
	lastEnd() time.Time
	release(end time.Time)
}

// opGate runs one systemd job at a time across every lerd process of the user,
// the watcher, the dashboard and any CLI call alike, with opGap after each.
type opGate struct {
	mu    sync.Mutex
	gap   time.Duration
	lock  func() (crossLock, error)
	now   func() time.Time
	sleep func(time.Duration)
	local memLock
}

func (g *opGate) run(fn func() error) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	held, err := g.lock()
	if err != nil {
		// A run dir that cannot hold the lock must not stop units from starting;
		// this process is still paced on its own.
		held = &g.local
	}
	wait := held.lastEnd().Add(g.gap).Sub(g.now())
	// A clock stepped backwards leaves lastEnd in the future; never wait longer than one gap.
	wait = min(wait, g.gap)
	if wait > 0 {
		g.sleep(wait)
	}
	defer func() { held.release(g.now()) }()
	return fn()
}

type memLock struct{ end time.Time }

func (m *memLock) lastEnd() time.Time    { return m.end }
func (m *memLock) release(end time.Time) { m.end = end }

// flockFile is the lock file held with flock(2): the kernel drops it if the
// process dies mid-job, so a crashed lerd never wedges the others.
type flockFile struct{ f *os.File }

func openFlock(path string) (crossLock, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, err
	}
	for {
		err = unix.Flock(int(f.Fd()), unix.LOCK_EX)
		if !errors.Is(err, unix.EINTR) {
			break
		}
	}
	if err != nil {
		_ = f.Close()
		return nil, err
	}
	return &flockFile{f: f}, nil
}

func (l *flockFile) lastEnd() time.Time {
	buf := make([]byte, 32)
	n, _ := l.f.ReadAt(buf, 0)
	ns, err := strconv.ParseInt(strings.TrimSpace(string(buf[:n])), 10, 64)
	if err != nil {
		return time.Time{}
	}
	return time.Unix(0, ns)
}

func (l *flockFile) release(end time.Time) {
	_ = l.f.Truncate(0)
	_, _ = l.f.WriteAt([]byte(strconv.FormatInt(end.UnixNano(), 10)), 0)
	_ = l.f.Close() // closing the descriptor drops the flock
}

var defaultGate = &opGate{
	gap: opGap,
	lock: func() (crossLock, error) {
		// A test must never write the developer's own run dir; it paces in-process.
		if config.UnderTest() {
			return nil, errors.New("no shared lock file under test")
		}
		return openFlock(filepath.Join(config.RunDir(), "systemd-ops.lock"))
	},
	now:   time.Now,
	sleep: time.Sleep,
}

// Paced runs fn as one of lerd's spaced-out systemd jobs. Unit starts, stops,
// restarts and daemon reloads go through it, and so must anything else that
// makes systemd set up a unit, such as a throwaway `podman run`.
func Paced(fn func() error) error {
	return defaultGate.run(fn)
}

// waitsForLerdReady reports whether a job on unit waits for a lerd process to
// tell systemd it is ready. That process may need the gate on its way up, so
// pacing the job would hold the gate against it until the job timed out.
func waitsForLerdReady(unit string) bool {
	data, err := unitsFS.ReadFile("units/" + unit)
	return err == nil && strings.Contains(string(data), "\nType=notify")
}
