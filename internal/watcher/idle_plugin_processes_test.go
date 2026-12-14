package watcher

import (
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/geodro/lerd/internal/config"
	"github.com/geodro/lerd/internal/idle"
)

type fakeGlobalProcesses struct {
	mu      sync.Mutex
	running []string
	asleep  []string
	calls   []string
}

func installFakeGlobalProcesses(t *testing.T) *fakeGlobalProcesses {
	t.Helper()
	f := &fakeGlobalProcesses{}
	prevRun, prevAsleep, prevSus, prevWake := runningGlobalProcesses, asleepGlobalProcesses, suspendGlobalProcesses, wakeGlobalProcesses
	runningGlobalProcesses = func() []string { f.mu.Lock(); defer f.mu.Unlock(); return slices.Clone(f.running) }
	asleepGlobalProcesses = func() []string { f.mu.Lock(); defer f.mu.Unlock(); return slices.Clone(f.asleep) }
	suspendGlobalProcesses = func(units []string) []string {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.calls = append(f.calls, "suspend")
		f.asleep, f.running = append(f.asleep, units...), nil
		return units
	}
	wakeGlobalProcesses = func(units []string) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.calls = append(f.calls, "wake")
		f.running, f.asleep = append(f.running, units...), nil
	}
	t.Cleanup(func() {
		runningGlobalProcesses, asleepGlobalProcesses, suspendGlobalProcesses, wakeGlobalProcesses = prevRun, prevAsleep, prevSus, prevWake
	})
	return f
}

func (f *fakeGlobalProcesses) callLog() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.calls)
}

// A plugin process that belongs to no site sleeps like a service nobody uses
// once every site has been idle past the timeout, and wakes when one is not.
func TestTickPluginProcesses(t *testing.T) {
	now := time.Now()
	sites := []config.Site{{Name: "shop"}, {Name: "blog"}}
	cases := []struct {
		name    string
		on      bool
		idleFor map[string]time.Duration
		sites   []config.Site
		running []string
		asleep  []string
		want    []string
	}{
		{"every site idle", true, map[string]time.Duration{"shop": time.Hour, "blog": time.Hour}, sites, []string{"lerd-plugin-relay-hub"}, nil, []string{"suspend"}},
		{"one site active", true, map[string]time.Duration{"shop": time.Hour, "blog": time.Minute}, sites, []string{"lerd-plugin-relay-hub"}, nil, nil},
		{"a worktree active", true, map[string]time.Duration{"shop": time.Hour, "blog": time.Hour, "blog/feat": time.Minute}, sites, []string{"lerd-plugin-relay-hub"}, nil, nil},
		{"a pinned site", true, map[string]time.Duration{"shop": time.Hour, "blog": time.Hour}, []config.Site{{Name: "shop"}, {Name: "blog", Pinned: true}}, []string{"lerd-plugin-relay-hub"}, nil, nil},
		{"asleep and a site woke", true, map[string]time.Duration{"shop": time.Minute, "blog": time.Hour}, sites, nil, []string{"lerd-plugin-relay-hub"}, []string{"wake"}},
		{"asleep and the feature went off", false, map[string]time.Duration{"shop": time.Hour, "blog": time.Hour}, sites, nil, []string{"lerd-plugin-relay-hub"}, []string{"wake"}},
		{"nothing running", true, map[string]time.Duration{"shop": time.Hour, "blog": time.Hour}, sites, nil, nil, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := installFakeGlobalProcesses(t)
			f.running, f.asleep = tc.running, tc.asleep
			e := newIdleEngine(idleTracker(now, tc.idleFor))
			e.tickPluginProcesses(tc.on, svcTimeout, now, tc.sites)
			e.wait()
			if got := f.callLog(); !slices.Equal(got, tc.want) {
				t.Errorf("calls = %v, want %v", got, tc.want)
			}
		})
	}
}

// A request to any site wakes a sleeping plugin process right away.
func TestOnActivity_wakesSleepingPluginProcesses(t *testing.T) {
	now := time.Now()
	f := installFakeGlobalProcesses(t)
	f.running = []string{"lerd-plugin-relay-hub"}
	e := newIdleEngine(idleTracker(now, map[string]time.Duration{"shop": time.Hour}))
	e.tickPluginProcesses(true, svcTimeout, now, []config.Site{{Name: "shop"}})
	e.wait()
	e.OnActivity("shop")
	e.wait()
	if got := f.callLog(); !slices.Equal(got, []string{"suspend", "wake"}) {
		t.Errorf("calls = %v, want a suspend then a wake", got)
	}
}

// Turning idle-suspend off stops the tick, so the drain itself wakes the
// sleeping plugin processes, and keeps retrying while one is still marked asleep.
func TestResumeAllSuspended_wakesSleepingPluginProcesses(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	f := installFakeGlobalProcesses(t)
	if err := config.SetPluginProcessIdleSuspended("lerd-plugin-relay-server", true); err != nil {
		t.Fatal(err)
	}
	if !persistedIdleSuspendExists() {
		t.Error("the drain would stop with a plugin process still asleep")
	}
	f.asleep = []string{"lerd-plugin-relay-server"}

	e := newIdleEngine(idle.NewTracker(nil))
	e.ResumeAllSuspended()
	e.wait()

	if !slices.Equal(f.callLog(), []string{"wake"}) || !slices.Equal(f.running, []string{"lerd-plugin-relay-server"}) {
		t.Errorf("calls %v, running %v, want the sleeping process woken", f.callLog(), f.running)
	}
}
