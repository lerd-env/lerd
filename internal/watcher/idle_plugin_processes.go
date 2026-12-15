package watcher

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/geodro/lerd/internal/cli"
	"github.com/geodro/lerd/internal/config"
)

// The plugin process operations the engine drives, vars so tests can stand in.
var (
	runningGlobalProcesses = cli.RunningGlobalPluginProcesses
	asleepGlobalProcesses  = config.IdleSuspendedPluginProcesses
	suspendGlobalProcesses = cli.SuspendGlobalPluginProcesses
	wakeGlobalProcesses    = cli.WakeGlobalPluginProcesses
)

// procsKey guards the plugin processes' suspend or wake in inFlight; a site
// name never contains ":".
const procsKey = "plugin:processes"

// tickPluginProcesses sleeps the no-site plugin processes like a service once
// every site and worktree is idle past the timeout, and wakes them on activity.
// A pinned site keeps them awake; with the feature off it only wakes.
func (e *idleEngine) tickPluginProcesses(on bool, timeout time.Duration, now time.Time, sites []config.Site) {
	asleep := asleepGlobalProcesses()
	e.mu.Lock()
	e.procsAsleep = len(asleep) > 0
	e.mu.Unlock()
	var keys []string
	exempt := false
	for i := range sites {
		s := &sites[i]
		if s.Ignored || s.Paused {
			continue
		}
		exempt = exempt || neverIdles(s)
		keys = append(keys, s.Name)
	}
	// A worktree idles on its own key, site/branch.
	for k := range e.tracker.Snapshot() {
		if site, _, ok := strings.Cut(k, "/"); ok && slices.Contains(keys, site) {
			keys = append(keys, k)
		}
	}
	awake := !on || exempt || (len(keys) > 0 && e.minIdle(keys, now) < timeout)
	if awake {
		if len(asleep) > 0 {
			e.runPluginProcesses("wake-procs", func() { wakeGlobalProcesses(asleep) })
		}
		return
	}
	if running := runningGlobalProcesses(); len(running) > 0 {
		e.runPluginProcesses("suspend-procs", func() {
			if stopped := suspendGlobalProcesses(running); len(stopped) > 0 {
				fmt.Printf("[idle] suspended plugin processes: %v\n", stopped)
			}
		})
	}
}

// wakePluginProcessesAsync wakes the sleeping plugin processes on a request,
// a no-op while none sleep.
func (e *idleEngine) wakePluginProcessesAsync() {
	e.mu.Lock()
	asleep := e.procsAsleep
	e.mu.Unlock()
	if !asleep {
		return
	}
	e.runPluginProcesses("wake-procs", func() { wakeGlobalProcesses(asleepGlobalProcesses()) })
}

// runPluginProcesses runs one suspend or wake at a time in the background and
// records whether processes are left asleep.
func (e *idleEngine) runPluginProcesses(what string, fn func()) {
	e.mu.Lock()
	if e.inFlight[procsKey] {
		e.mu.Unlock()
		return
	}
	e.inFlight[procsKey] = true
	e.mu.Unlock()
	e.spawn(what, func() {
		defer e.clearInFlight(procsKey)
		fn()
		asleep := len(asleepGlobalProcesses()) > 0
		e.mu.Lock()
		e.procsAsleep = asleep
		e.mu.Unlock()
	})
}
