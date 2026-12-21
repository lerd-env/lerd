//go:build linux

package systemd

import (
	"errors"
	"path/filepath"
	"sort"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// fakeClock advances only when the gate sleeps, so the waits are exact.
type fakeClock struct {
	mu    sync.Mutex
	t     time.Time
	slept []time.Duration
}

func (c *fakeClock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *fakeClock) sleep(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.slept = append(c.slept, d)
	c.t = c.t.Add(d)
}

func (c *fakeClock) advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

func newTestGate(clock *fakeClock, lock func() (crossLock, error)) *opGate {
	return &opGate{gap: opGap, lock: lock, now: clock.now, sleep: clock.sleep}
}

func TestOpGateRunsOneJobAtATime(t *testing.T) {
	clock := &fakeClock{t: time.Unix(1000, 0)}
	shared := &memLock{}
	g := newTestGate(clock, func() (crossLock, error) { return shared, nil })

	var inFlight, peak atomic.Int32
	var wg sync.WaitGroup
	for range 9 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_ = g.run(func() error {
				n := inFlight.Add(1)
				for {
					p := peak.Load()
					if n <= p || peak.CompareAndSwap(p, n) {
						break
					}
				}
				time.Sleep(time.Millisecond)
				inFlight.Add(-1)
				return nil
			})
		}()
	}
	wg.Wait()
	if got := peak.Load(); got != 1 {
		t.Fatalf("%d jobs ran at once, want 1", got)
	}
}

func TestOpGateWaitsTheGapAfterThePreviousJob(t *testing.T) {
	clock := &fakeClock{t: time.Unix(1000, 0)}
	shared := &memLock{}
	g := newTestGate(clock, func() (crossLock, error) { return shared, nil })

	_ = g.run(func() error { clock.advance(400 * time.Millisecond); return nil })
	_ = g.run(func() error { return nil })
	clock.advance(time.Second)
	_ = g.run(func() error { return nil })

	want := []time.Duration{opGap}
	if len(clock.slept) != 1 || clock.slept[0] != want[0] {
		t.Fatalf("slept %v, want %v: the gap counts from when the job ended, and a quiet bus needs no wait", clock.slept, want)
	}
}

func TestOpGatePacesWhenTheLockFileIsUnavailable(t *testing.T) {
	clock := &fakeClock{t: time.Unix(1000, 0)}
	g := newTestGate(clock, func() (crossLock, error) { return nil, errors.New("read-only run dir") })

	ran := 0
	for range 2 {
		if err := g.run(func() error { ran++; return nil }); err != nil {
			t.Fatal(err)
		}
	}
	if ran != 2 || len(clock.slept) != 1 || clock.slept[0] != opGap {
		t.Fatalf("ran %d, slept %v: jobs must still run, one gap apart", ran, clock.slept)
	}
}

func TestOpGateNeverWaitsMoreThanOneGapAfterAClockStep(t *testing.T) {
	clock := &fakeClock{t: time.Unix(1000, 0)}
	future := &memLock{end: time.Unix(5000, 0)}
	g := newTestGate(clock, func() (crossLock, error) { return future, nil })

	_ = g.run(func() error { return nil })
	if len(clock.slept) != 1 || clock.slept[0] != opGap {
		t.Fatalf("slept %v, want one %v", clock.slept, opGap)
	}
}

func TestOpGateReturnsTheJobError(t *testing.T) {
	clock := &fakeClock{t: time.Unix(1000, 0)}
	g := newTestGate(clock, func() (crossLock, error) { return &memLock{}, nil })
	boom := errors.New("start failed")
	if err := g.run(func() error { return boom }); !errors.Is(err, boom) {
		t.Fatalf("got %v, want %v", err, boom)
	}
}

// Two gates sharing one lock file stand in for two lerd processes: flock is
// held per open file, so they exclude each other just as the watcher and the
// dashboard do, and the second sees when the first one's job ended.
func TestFlockFileSerialisesSeparateGates(t *testing.T) {
	path := filepath.Join(t.TempDir(), "systemd-ops.lock")
	lock := func() (crossLock, error) { return openFlock(path) }
	a := &opGate{gap: 50 * time.Millisecond, lock: lock, now: time.Now, sleep: time.Sleep}
	b := &opGate{gap: 50 * time.Millisecond, lock: lock, now: time.Now, sleep: time.Sleep}

	var mu sync.Mutex
	type span struct{ start, end time.Time }
	var spans []span
	job := func() error {
		s := time.Now()
		time.Sleep(20 * time.Millisecond)
		mu.Lock()
		spans = append(spans, span{s, time.Now()})
		mu.Unlock()
		return nil
	}
	var wg sync.WaitGroup
	for _, g := range []*opGate{a, b, a, b} {
		wg.Add(1)
		go func() { defer wg.Done(); _ = g.run(job) }()
	}
	wg.Wait()

	sort.Slice(spans, func(i, j int) bool { return spans[i].start.Before(spans[j].start) })
	for i := 1; i < len(spans); i++ {
		if gap := spans[i].start.Sub(spans[i-1].end); gap < 45*time.Millisecond {
			t.Fatalf("job %d started %v after the previous one ended, want the 50ms gap (negative means they overlapped)", i, gap)
		}
	}
}

func TestLerdDaemonsThatReportReadySkipTheGate(t *testing.T) {
	for unit, want := range map[string]bool{
		"lerd-watcher.service": true,
		"lerd-ui.service":      true,
		"lerd-tray.service":    false,
		"lerd-mysql.service":   false,
	} {
		if got := waitsForLerdReady(unit); got != want {
			t.Errorf("waitsForLerdReady(%q) = %v, want %v", unit, got, want)
		}
	}
}
